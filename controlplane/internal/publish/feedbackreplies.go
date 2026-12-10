package publish

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// FeedbackPlanType is the ArtifactType of a triaged round of pull request feedback (ADR-0161).
const FeedbackPlanType = "feedback-plan"

// FeedbackPlan is the part of a feedback-plan artifact the replies need (the schema is enforced at publish).
type FeedbackPlan struct {
	PullRequest int64              `json:"pullRequest"`
	Items       []FeedbackPlanItem `json:"items"`
}

// FeedbackPlanItem is one triaged piece of feedback.
type FeedbackPlanItem struct {
	Kind     string `json:"kind"`
	ID       int64  `json:"id"`
	Feedback string `json:"feedback"`
	Decision string `json:"decision"`
	Reason   string `json:"reason"`
	Change   string `json:"change,omitempty"`
	Reply    string `json:"reply,omitempty"`
}

// FeedbackReplies is the `prFeedbackReplies` effect (ADR-0161): one `publish-pr-reply` message per entry of the item's
// approved feedback-plan, on the item's recorded pull request, keyed by the entry (kind and id) so each piece of
// feedback is answered exactly once however often the stage publishes. An item with no recorded pull request or no
// feedback-plan replies to nothing.
type FeedbackReplies struct{}

// Type is the registry key.
func (FeedbackReplies) Type() string { return "prFeedbackReplies" }

// Build is unused: FeedbackReplies is an Expander.
func (FeedbackReplies) Build(context.Context, Request) (Message, error) {
	return Message{}, fmt.Errorf("prFeedbackReplies expands to one message per feedback entry")
}

// BuildAll returns one reply per feedback-plan entry.
func (FeedbackReplies) BuildAll(_ context.Context, req Request) ([]Message, error) {
	pr := req.Item.Status.PullRequest
	if pr == nil || pr.Number == 0 || req.Artifact == nil {
		return nil, nil
	}
	var plan FeedbackPlan
	if err := json.Unmarshal([]byte(req.Artifact.Spec.Content), &plan); err != nil {
		return nil, fmt.Errorf("feedback-plan %s: %w", req.Artifact.Name, err)
	}
	out := make([]Message, 0, len(plan.Items))
	for _, it := range plan.Items {
		if it.ID <= 0 || (it.Kind != "thread" && it.Kind != "review") {
			continue
		}
		fields := map[string]any{"pullRequest": pr.Number, "kind": it.Kind, "id": it.ID, "body": ReplyBody(it, req.Item.Status.CandidateCommit)}
		if len(req.Item.Spec.RepositoryRefs) > 0 {
			fields["repository"] = req.Item.Spec.RepositoryRefs[0].Name
		}
		payload, err := json.Marshal(fields)
		if err != nil {
			return nil, err
		}
		out = append(out, Message{Action: "publish-pr-reply", Payload: payload, Key: fmt.Sprintf("prreply-%s-%d%s", it.Kind, it.ID, restartNonce(req.Item))})
	}
	return out, nil
}

// ReplyBody is the reply to one triaged entry: the commit that addresses it, the answer, or the reason it is declined.
func ReplyBody(it FeedbackPlanItem, commit string) string {
	var b strings.Builder
	switch it.Decision {
	case "address":
		fmt.Fprintf(&b, "Addressed in %s: %s", commit, it.Change)
	case "reply-only":
		b.WriteString(it.Reply)
	default:
		fmt.Fprintf(&b, "Not changed: %s", it.Reason)
	}
	b.WriteString("\n\n_— the software factory_")
	return b.String()
}

// restartNonce distinguishes the replies of a restarted item from those of the run it superseded (ADR-0161 §5): within
// one restart generation an entry is answered exactly once; after a restart the fresh round answers it again.
func restartNonce(item *factoryv1.WorkItem) string {
	if item.Status.RestartHandled == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(item.Status.RestartHandled))
	return "-" + hex.EncodeToString(sum[:4])
}
