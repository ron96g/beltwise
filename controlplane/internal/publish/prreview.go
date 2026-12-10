package publish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
)

// Review is the built-in `prReview` effect (ADR-0094 §5, ADR-0129 §1): it posts one pull request review built from the
// item's `pr-review-report` artifact (its `artifactRef`; the workflow sets `pr-review-report`) through the outbox
// (`publish-pr-review`). The engine enqueues it only after the effect's `reviewStage` human gate approved, and it
// targets `targetRef` (else the item's own source). The verdict maps to a review event (accepted → approve, otherwise
// request-changes); the review is pinned to the item's `spec.revision` (the reviewed head). A review changes nothing, so
// it never needs an exported commit.
type Review struct{}

// Type is the registry key; it equals PublishEffectSpec.type.
func (Review) Type() string { return "prReview" }

// reviewReport is the `pr-review-report` JSON document (ADR-0094 §4): the schema-validated report the reviewer wrote.
type reviewReport struct {
	// Round is initial or follow-up (v5, ADR-0172); a follow-up round carries one verdict per answered thread.
	Round           string              `json:"round"`
	Threads         []reviewThread      `json:"threads"`
	Verdict         string              `json:"verdict"`
	Summary         string              `json:"summary"`
	Rationale       string              `json:"rationale"`
	Accepted        []string            `json:"accepted"`
	RequiredChanges []string            `json:"requiredChanges"`
	Findings        []reviewReportFound `json:"findings"`
}

// reviewThread is one thread verdict of a follow-up round.
type reviewThread struct {
	ThreadID string `json:"threadId"`
	Verdict  string `json:"verdict"`
	Body     string `json:"body"`
}

// reviewReportFound is one finding of the report.
type reviewReportFound struct {
	Severity   string `json:"severity"`
	Path       string `json:"path"`
	Line       int    `json:"line"`
	StartLine  int    `json:"startLine"`
	Side       string `json:"side"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
}

// reviewEvent maps a verdict to the neutral review event it posts (ADR-0163; the connector translates it): an accepted change is approved, anything else
// requests changes (ADR-0094 §5).
func reviewEvent(verdict string) (string, error) {
	switch verdict {
	case "accepted":
		return forge.ReviewEventApprove, nil
	case "partially-accepted", "rejected":
		return forge.ReviewEventRequestChanges, nil
	default:
		return "", fmt.Errorf("unknown review verdict %q (want accepted, partially-accepted or rejected)", verdict)
	}
}

// Build is unused: Review is an Expander.
func (Review) Build(context.Context, Request) (Message, error) {
	return Message{}, fmt.Errorf("prReview expands to the review and one message per answered thread")
}

// BuildAll produces the round's messages from the approved report: the `publish-pr-review` review — unless a follow-up
// round raises no new finding (a round of only reactions and replies posts no review) — and, in a follow-up round, one
// `publish-review-thread` message per thread verdict, keyed by item, round and thread so each is delivered once
// (ADR-0172 §6). The review payload is `{verdict, event, commitId, body, findings}`: the verdict and the review event,
// the reviewed revision, a rendered Markdown body (verdict first) and the structured findings for the inline ones.
func (Review) BuildAll(_ context.Context, req Request) ([]Message, error) {
	if req.Artifact == nil {
		return nil, fmt.Errorf("publish effect prReview at stage %q needs artifact %q, which the item has not produced", req.Stage, req.Effect.ArtifactRef)
	}
	var report reviewReport
	if err := json.Unmarshal([]byte(req.Artifact.Spec.Content), &report); err != nil {
		return nil, fmt.Errorf("publish effect prReview: artifact %q is not a pr-review-report JSON document: %w", req.Artifact.Name, err)
	}
	round := req.Item.Status.Round
	var out []Message
	if report.Round != "follow-up" || len(report.Findings) > 0 {
		msg, err := buildReview(req, report)
		if err != nil {
			return nil, err
		}
		// The pre-Expander key (`<item>-<stage>-prreview-<index>-publish-r<round>`, index 0 in every authored workflow), so
		// an item whose review was enqueued before the change is not posted twice. A restart bumps the round.
		msg.Key = fmt.Sprintf("%s-prreview-0-publish-r%d", req.Stage, round)
		out = append(out, msg)
	}
	if report.Round != "follow-up" {
		return out, nil
	}
	for _, t := range report.Threads {
		body := ""
		if t.Verdict == forge.ThreadFollowUp {
			body = t.Body + "\n\n" + reviewmarker.FormatReply(req.Item.Name, req.Item.Spec.Revision, reviewmarker.KindFollowUp)
		}
		payload, err := json.Marshal(ThreadPayload{Item: req.Item.Name, Revision: req.Item.Spec.Revision, ThreadID: t.ThreadID, Verdict: t.Verdict, Body: body})
		if err != nil {
			return nil, err
		}
		out = append(out, Message{Action: ThreadAction, Payload: payload, TargetSource: derefName(req.Effect.TargetRef),
			Key: fmt.Sprintf("reviewthread-r%d-%s%s", round, keySegment(t.ThreadID), restartNonce(req.Item))})
	}
	return out, nil
}

// ThreadAction is the outbox action of one follow-up thread verdict (ADR-0172 §6).
const ThreadAction = "publish-review-thread"

// ThreadPayload is the `publish-review-thread` request body: the verdict on one factory thread, the item (whose marker
// attributes the factory's posts) and the revision the round reviewed. Body is the follow-up comment, marked.
type ThreadPayload struct {
	Item     string `json:"item"`
	Revision string `json:"revision"`
	ThreadID string `json:"threadId"`
	Verdict  string `json:"verdict"`
	Body     string `json:"body,omitempty"`
}

// keySegment makes a neutral thread id safe in a resource name: kept when it is short and DNS-safe, else hashed.
func keySegment(id string) string {
	safe := len(id) > 0 && len(id) <= 40
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			safe = false
		}
	}
	if safe {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:6])
}

// buildReview is the round's `publish-pr-review` message.
func buildReview(req Request, report reviewReport) (Message, error) {
	event, err := reviewEvent(report.Verdict)
	if err != nil {
		return Message{}, fmt.Errorf("publish effect prReview: artifact %q: %w", req.Artifact.Name, err)
	}
	findings := make([]map[string]any, 0, len(report.Findings))
	for _, f := range report.Findings {
		finding := map[string]any{"message": f.Message}
		if f.Path != "" {
			finding["path"] = f.Path
		}
		if f.Line > 0 {
			finding["line"] = f.Line
		}
		if f.StartLine > 0 {
			finding["startLine"] = f.StartLine
		}
		if f.Side != "" {
			// A report published before v5 may still carry RIGHT/LEFT; the payload is neutral.
			side, ok := forge.NormalizeSide(f.Side)
			if !ok {
				return Message{}, fmt.Errorf("publish effect prReview: artifact %q: finding on %q has unknown side %q (want new or old)", req.Artifact.Name, f.Path, f.Side)
			}
			finding["side"] = side
		}
		if f.Suggestion != "" {
			finding["suggestion"] = f.Suggestion
		}
		findings = append(findings, finding)
	}
	payload, err := json.Marshal(map[string]any{
		"verdict":  report.Verdict,
		"event":    event,
		"commitId": req.Item.Spec.Revision,
		"body":     renderReviewBody(report) + reviewMarker(req.Item),
		"findings": findings,
	})
	if err != nil {
		return Message{}, err
	}
	return Message{Action: "publish-pr-review", Payload: payload, TargetSource: derefName(req.Effect.TargetRef)}, nil
}

// renderReviewBody renders the report as the review body, verdict first (ADR-0094 §5), so the posted review states its
// verdict even when it carries inline comments.
func renderReviewBody(report reviewReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Review verdict: %s**\n\n", report.Verdict)
	if report.Summary != "" {
		b.WriteString(report.Summary)
		b.WriteString("\n\n")
	}
	if report.Rationale != "" {
		b.WriteString(report.Rationale)
		b.WriteString("\n")
	}
	writeList(&b, "Accepted", report.Accepted)
	writeList(&b, "Required changes", report.RequiredChanges)
	if len(report.Findings) > 0 {
		b.WriteString("\n**Findings**\n")
		for _, f := range report.Findings {
			where := f.Path
			if where == "" {
				where = "general"
			} else if f.Line > 0 {
				where = fmt.Sprintf("%s:%d", f.Path, f.Line)
			}
			fmt.Fprintf(&b, "- `%s` (%s) — %s\n", where, f.Severity, f.Message)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// writeList writes a titled bullet list, skipping an empty one.
func writeList(b *strings.Builder, title string, items []string) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(b, "\n**%s**\n", title)
	for _, item := range items {
		fmt.Fprintf(b, "- %s\n", item)
	}
}

// reviewMarker is the hidden marker that attributes a posted review to the factory in a later pr-context snapshot
// (ADR-0158 §4), whichever token posted it.
func reviewMarker(item *factoryv1.WorkItem) string {
	if item == nil {
		return ""
	}
	return "\n\n" + reviewmarker.Format(item.Name, item.Spec.Revision)
}
