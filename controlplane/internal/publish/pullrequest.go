package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// PullRequest is the built-in `pullRequest` effect (ADR-0117 §5, ADR-0129 §1, ADR-0161): it publishes the item's
// exported commit through the outbox (`publish-pr`) on the item's branch — opening the pull request the first time,
// and only pushing to the same branch once the item has recorded its pull request.
type PullRequest struct{}

// Type is the registry key; it equals PublishEffectSpec.type.
func (PullRequest) Type() string { return "pullRequest" }

// Build produces the `publish-pr` message from the item's exported commit (the candidate). A publish stage with no
// source or no exported commit is a visible failure, never a silent no-op.
func (PullRequest) Build(_ context.Context, req Request) (Message, error) {
	if req.Item.Spec.SourceRef.Name == "" {
		return Message{}, fmt.Errorf("publish effect pullRequest at stage %q has no source to open a pull request against", req.Stage)
	}
	if req.Item.Status.CandidateCommit == "" {
		return Message{}, fmt.Errorf("publish effect pullRequest at stage %q has no exported commit to publish", req.Stage)
	}
	fields := map[string]any{
		"head":   req.Item.Status.CandidateCommit,
		"branch": Branch(req.Item),
		"base":   req.Effect.Base,
		"draft":  req.Effect.Draft,
		"title":  prTitle(req),
		"body":   prBody(req),
	}
	if len(req.Item.Spec.RepositoryRefs) > 0 {
		fields["repository"] = req.Item.Spec.RepositoryRefs[0].Name
	}
	// The item already has its pull request (ADR-0161): this publish only pushes the new candidate to its branch.
	if pr := req.Item.Status.PullRequest; pr != nil && pr.Number > 0 {
		fields["number"], fields["url"] = pr.Number, pr.URL
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return Message{}, err
	}
	return Message{Action: "publish-pr", Payload: payload}, nil
}

// Branch is the item's pull request branch: the recorded one, else the deterministic `factory/<item>` (ADR-0161).
func Branch(item *factoryv1.WorkItem) string {
	if pr := item.Status.PullRequest; pr != nil && pr.Branch != "" {
		return pr.Branch
	}
	return "factory/" + item.Name
}

// PRDescriptionType is the ArtifactType of the pull request's description an agent writes before ship (ADR-0166).
const PRDescriptionType = "pr-description"

// PRDescription is a pr-description artifact (the schema is enforced at publish).
type PRDescription struct {
	Title             string `json:"title"`
	What              string `json:"what"`
	Why               string `json:"why"`
	How               string `json:"how"`
	Tests             string `json:"tests"`
	Risk              string `json:"risk"`
	AdditionalContext string `json:"additionalContext,omitempty"`
}

// description is the effect's pr-description artifact, or nil when the item has none (an item from before ADR-0166) or
// it does not parse.
func description(req Request) *PRDescription {
	if req.Artifact == nil || req.Artifact.Spec.ArtifactTypeRef.Name != PRDescriptionType {
		return nil
	}
	var d PRDescription
	if err := json.Unmarshal([]byte(req.Artifact.Spec.Content), &d); err != nil || d.What == "" {
		return nil
	}
	return &d
}

// prTitle is the description's title, else the item's.
func prTitle(req Request) string {
	if d := description(req); d != nil && strings.TrimSpace(d.Title) != "" {
		return strings.TrimSpace(d.Title)
	}
	return req.Item.Spec.Title
}

// prBody is the pull request's description (ADR-0166): the agent-written sections What, Why, How, Tests, Risk and
// Additional context, then the factory's own — the reviewer checklist with the human decisions (ADR-0153) and who
// opened it. Without a pr-description (an item from before ADR-0166) it is the earlier body.
func prBody(req Request) string {
	opened := fmt.Sprintf("Opened by the software factory for work item %s.", req.Item.Name)
	d := description(req)
	if d == nil {
		// The body before ADR-0166: who opened it, then the checklist.
		if req.Checklist != "" {
			return opened + "\n\n" + req.Checklist
		}
		return opened
	}
	var b strings.Builder
	for _, s := range []struct{ heading, text string }{
		{"What", d.What}, {"Why", d.Why}, {"How", d.How}, {"Tests", d.Tests}, {"Risk", d.Risk},
		{"Additional context", d.AdditionalContext},
	} {
		if t := strings.TrimSpace(s.text); t != "" {
			fmt.Fprintf(&b, "## %s\n\n%s\n\n", s.heading, t)
		}
	}
	b.WriteString("---\n\n")
	if req.Checklist != "" {
		b.WriteString(req.Checklist)
		b.WriteString("\n\n")
	}
	b.WriteString("_" + opened + "_")
	return b.String()
}
