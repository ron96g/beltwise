package reviewfollowup

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/reviewdelta"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

// ReportType is the ArtifactType the validator checks.
const ReportType = "pr-review-report"

// Rounds of a pr-review-report (ADR-0172 §5).
const (
	RoundInitial  = "initial"
	RoundFollowUp = "follow-up"
)

// Report is the part of a pr-review-report the follow-up checks read (the schema is enforced before).
type Report struct {
	Round    string          `json:"round"`
	Threads  []ThreadVerdict `json:"threads"`
	Findings []struct {
		Path      string `json:"path"`
		Line      int    `json:"line"`
		StartLine int    `json:"startLine"`
		Side      string `json:"side"`
	} `json:"findings"`
}

// ThreadVerdict is one thread's verdict in a follow-up round.
type ThreadVerdict struct {
	ThreadID string `json:"threadId"`
	Verdict  string `json:"verdict"`
	Body     string `json:"body,omitempty"`
}

// Validator enforces a follow-up round's bounds at publish (ADR-0172 §3/§4): one verdict per awaiting thread, the
// follow-up budget counted by the factory, and new findings only on the review delta. It reads the round's produced
// pr-context and review-delta — the factory's own records, never the agent's claims.
type Validator struct {
	Client client.Reader
}

// Validate implements tools.ArtifactValidator.
func (v *Validator) Validate(ctx context.Context, item *factoryv1.WorkItem, run *factoryv1.AgentRun, _, content string) ([]string, map[string]any, error) {
	var report Report
	if err := json.Unmarshal([]byte(content), &report); err != nil {
		return []string{"the report is not a JSON object: " + err.Error()}, nil, nil
	}
	followUp := slices.Contains(run.Spec.Inputs, reviewdelta.Type)
	switch {
	case followUp && report.Round != RoundFollowUp:
		return []string{`this run is a follow-up round: set "round": "follow-up"`}, repair(), nil
	case !followUp && report.Round == RoundFollowUp:
		return []string{`this run is a pull request's first review: set "round": "initial" and give no thread verdicts`}, repair(), nil
	case !followUp:
		return nil, nil, nil
	}
	round := run.Labels[factoryv1.RunRoundLabel]
	if round == "" {
		round = strconv.Itoa(int(item.Status.Round))
	}
	var snap source.PRContext
	found, err := v.produced(ctx, item, source.PRContextType, round, &snap)
	if err != nil {
		return nil, nil, err
	}
	if !found {
		return []string{"the round has no pr-context snapshot, so no thread verdict can be checked; declare the pr-context input"}, repair(), nil
	}
	var delta reviewdelta.Delta
	if _, err := v.produced(ctx, item, reviewdelta.Type, round, &delta); err != nil {
		return nil, nil, err
	}
	violations := CheckRound(report, snap, delta)
	if len(violations) == 0 {
		return nil, nil, nil
	}
	return violations, repair(), nil
}

func repair() map[string]any {
	return map[string]any{"repair": "give every thread in pr-context with awaitingFactory a verdict (addressed, follow-up only while factoryComments < 2, else hand-over), raise new findings only on the review-delta's changed lines, and call publish_artifact again"}
}

// CheckRound is the pure follow-up check of a report against the round's snapshot and delta.
func CheckRound(report Report, snap source.PRContext, delta reviewdelta.Delta) []string {
	var out []string
	threads := map[string]source.PRThread{}
	for _, t := range snap.ReviewThreads {
		threads[t.ThreadID] = t
	}
	seen := map[string]bool{}
	for _, tv := range report.Threads {
		t, ok := threads[tv.ThreadID]
		switch {
		case seen[tv.ThreadID]:
			out = append(out, fmt.Sprintf("thread %s has more than one verdict", tv.ThreadID))
			continue
		case !ok || !t.FactoryThread():
			out = append(out, fmt.Sprintf("thread %s is not a thread the factory opened on this pull request", tv.ThreadID))
			continue
		}
		seen[tv.ThreadID] = true
		eligible := t.AwaitingFactory || (delta.NewCommits && !t.Resolved && !t.Acknowledged && tv.Verdict == forge.ThreadAddressed)
		if !eligible {
			out = append(out, fmt.Sprintf("thread %s has no new reply to answer (only a thread addressed by the new commits may be marked addressed without one)", tv.ThreadID))
			continue
		}
		if tv.Verdict == forge.ThreadFollowUp && t.FactoryComments >= forge.FollowUpBudget {
			out = append(out, fmt.Sprintf("thread %s already has the factory's follow-up (%d factory comments): mark it addressed or hand it over", tv.ThreadID, t.FactoryComments))
		}
	}
	for _, t := range snap.ReviewThreads {
		if t.AwaitingFactory && !seen[t.ThreadID] {
			out = append(out, fmt.Sprintf("thread %s (%s) has a new reply and no verdict", t.ThreadID, t.Path))
		}
	}
	for i, f := range report.Findings {
		switch {
		case !delta.NewCommits:
			out = append(out, fmt.Sprintf("findings[%d]: no new commits since the last review, so this round may raise no new finding", i))
		case f.Path == "":
			out = append(out, fmt.Sprintf("findings[%d]: a follow-up round raises no general finding — only findings on lines the new commits changed", i))
		case f.Side == forge.SideOld || !delta.Covers(f.Path, f.StartLine, f.Line):
			out = append(out, fmt.Sprintf("findings[%d]: %s:%d is not a line the new commits changed (see review-delta)", i, f.Path, f.Line))
		}
	}
	return out
}

// produced reads the round's produced artifact of typ (its deterministic name); found is false when none exists.
func (v *Validator) produced(ctx context.Context, item *factoryv1.WorkItem, typ, round string, out any) (bool, error) {
	var a factoryv1.Artifact
	if err := v.Client.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: fmt.Sprintf("%s-%s-r%s", item.Name, typ, round)}, &a); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	return true, json.Unmarshal([]byte(a.Spec.Content), out)
}
