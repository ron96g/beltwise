package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/evidence"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	redactpkg "github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/reviewdelta"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// inputProducer records a control-plane-produced input artifact on demand, when a run declaring it starts (ADR-0157).
// It returns the artifact to deliver, or nil when there is nothing to record — the input is then reported missing,
// never fabricated (and an older artifact of the type is never delivered in its place).
type inputProducer func(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error)

// inputProducers is the registry of produced inputs, keyed by ArtifactType (rule 4).
var inputProducers = map[string]inputProducer{
	evidence.Type:          produceCheckEvidence,
	source.PRContextType:   producePRContext,
	ChangeSummaryType:      produceChangeSummary,
	reviewdelta.Type:       produceReviewDelta,
	fanout.SummaryType:     produceFanOutSummary,
	source.BaseContextType: produceBaseContext,
	OriginReviewType:       produceOriginReview,
}

// fanOutSummary is the fan-out-summary artifact (its ArtifactType's schema, ADR-0170 §3).
type fanOutSummary struct {
	Stage    string         `json:"stage"`
	Step     string         `json:"step"`
	Branches []fanOutBranch `json:"branches"`
}

type fanOutBranch struct {
	// Branch is the branch id the judge cites: the declared branch, or `<branch>@<family>` under each-family (ADR-0207).
	Branch string `json:"branch"`
	Agent  string `json:"agent"`
	Run    string `json:"run"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
	// Family is the branch run's observed model family (ADR-0188 §3), so a lost specialty's family is visible.
	Family string `json:"family,omitempty"`
	// Findings is the number of findings the branch published (branch-findings only).
	Findings int `json:"findings"`
}

// produceFanOutSummary records, for a judge, which branches of its fan-out step's newest round succeeded or failed and
// why (ADR-0170 §3), once per round. A run reading no fan-out step records nothing: the input is missing.
func produceFanOutSummary(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	if len(run.Spec.InputsFrom) == 0 {
		return nil, nil
	}
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	from := run.Spec.InputsFrom[0]
	name := fmt.Sprintf("%s-%s-%s-fan-out-summary-r%d", item.Name, run.Spec.Stage, dnsName(from.From), item.Status.Round)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	outs, err := fanout.Collect(ctx, r.Client, item.Namespace, item.Name, run.Spec.Stage, from.From, from.Type)
	if err != nil || len(outs) == 0 {
		return nil, err
	}
	summary := fanOutSummary{Stage: run.Spec.Stage, Step: from.From}
	for _, o := range outs {
		b := fanOutBranch{Branch: o.ID, Agent: o.Agent, Run: o.Run, State: "succeeded", Reason: o.Reason, Family: o.Family}
		switch {
		case o.Phase == factoryv1.RunFailed:
			b.State = "failed"
		case o.Artifact == nil:
			b.State, b.Reason = "no-output", "the branch published no "+from.Type
		default:
			b.Findings = len(fanout.FindingIDs(o.Artifact.Spec.Content))
		}
		summary.Branches = append(summary.Branches, b)
	}
	return r.recordProduced(ctx, run, &item, name, fanout.SummaryType, summary)
}

// produceCheckEvidence records the item's check evidence for its candidate commit, once per round (deterministic name).
func produceCheckEvidence(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	name := fmt.Sprintf("%s-check-evidence-r%d", item.Name, item.Status.Round)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	var list factoryv1.CheckRunList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	content, ok := evidence.Build(item.Name, item.Status.CandidateCommit, list.Items, func(cr *factoryv1.CheckRun) string { return r.checkLog(ctx, cr) })
	if !ok {
		return nil, nil
	}
	return r.recordProduced(ctx, run, &item, name, evidence.Type, content)
}

// ChangeSummaryType is the ArtifactType of the item's whole change — its repository's pinned base to its candidate,
// paths and line counts, never content — produced for the run that describes the pull request (ADR-0166).
const ChangeSummaryType = "change-summary"

// changeSummaryContent is the change-summary artifact (its ArtifactType's schema).
type changeSummaryContent struct {
	Repository string   `json:"repository"`
	Base       string   `json:"base"`
	Head       string   `json:"head"`
	Files      int      `json:"files"`
	Added      int      `json:"added"`
	Deleted    int      `json:"deleted"`
	Paths      []string `json:"paths"`
	Truncated  bool     `json:"truncated,omitempty"`
}

// produceChangeSummary records the item's change from its first repository's pinned base to its candidate commit, once
// per round. Only the first repository is summarised: the item's candidate commit is that repository's. No candidate, no workspace base or a failed summary records nothing: the input is missing.
func produceChangeSummary(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	if r.Changes == nil {
		return nil, nil
	}
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if item.Status.CandidateCommit == "" || len(item.Spec.RepositoryRefs) == 0 {
		return nil, nil
	}
	repo := item.Spec.RepositoryRefs[0].Name
	var ws factoryv1.Workspace
	if err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: workspaceName(&item, repo)}, &ws); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if ws.Status.BaseCommit == "" {
		return nil, nil
	}
	name := fmt.Sprintf("%s-change-summary-r%d", item.Name, item.Status.Round)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	c, err := r.Changes.Summarize(ctx, ws.Status.BaseCommit, item.Status.CandidateCommit)
	if err != nil {
		logf.FromContext(ctx).Info("change-summary not recorded", "item", item.Name, "error", redactpkg.String(err.Error()))
		return nil, nil
	}
	paths, truncated := c.Paths, c.Truncated
	if paths == nil {
		paths = []string{}
	}
	if len(paths) > ingest.MaxChangePaths {
		paths, truncated = paths[:ingest.MaxChangePaths], true
	}
	return r.recordProduced(ctx, run, &item, name, ChangeSummaryType, changeSummaryContent{
		Repository: repo, Base: ws.Status.BaseCommit, Head: item.Status.CandidateCommit,
		Files: c.Files, Added: c.Added, Deleted: c.Deleted, Paths: paths, Truncated: truncated,
	})
}

// existingArtifact reads a produced input already recorded this round (the round's snapshot is reused).
func (r *AgentRunReconciler) existingArtifact(ctx context.Context, namespace, name string, out *factoryv1.Artifact) (bool, error) {
	err := r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: name}, out)
	if err == nil {
		return true, nil
	}
	return false, client.IgnoreNotFound(err)
}

// recordProduced records a produced input as an Artifact owned by the item.
func (r *AgentRunReconciler) recordProduced(ctx context.Context, run *factoryv1.AgentRun, item *factoryv1.WorkItem, name, typ string, content any) (*factoryv1.Artifact, error) {
	body, err := json.MarshalIndent(content, "", "  ")
	if err != nil {
		return nil, err
	}
	a := factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: item.Namespace, Labels: runLabels(item), OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
			Stage:           run.Spec.Stage,
			ArtifactTypeRef: factoryv1.LocalRef{Name: typ, Namespace: item.Namespace},
			Content:         string(body),
		},
	}
	if err := r.Create(ctx, &a); err != nil && !apierrors.IsAlreadyExists(err) {
		return nil, err
	}
	return &a, nil
}

// PRContextConnectors resolves a source type's pull-request-context capability (ISP; *source.Registry satisfies it).
type PRContextConnectors interface {
	PullRequestContextGetter(sourceType string) (source.PullRequestContextGetter, bool)
	source.PRPublishers
}

// producePRContext records a snapshot of the item's pull request (discussion and CI at the pinned revision), once per
// round (ADR-0158). No pull request source, no capability or a failed fetch records nothing: the input is missing.
func producePRContext(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	if r.Produced.Sources == nil || r.Produced.PRContexts == nil {
		return nil, nil
	}
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	// The item's pull request is the one it opened (ADR-0161) when it has one, else the pull request it was synced from
	// (a pr-review item, pinned at its revision).
	number, revision := "", item.Spec.Revision
	if pr := item.Status.PullRequest; pr != nil && pr.Number > 0 {
		number, revision = strconv.FormatInt(pr.Number, 10), pr.Head
	} else if item.Spec.ExternalRef != nil {
		number = item.Spec.ExternalRef.ID
	}
	if number == "" || item.Spec.SourceRef.Name == "" {
		return nil, nil
	}
	name := fmt.Sprintf("%s-pr-context-r%d", item.Name, item.Status.Round)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	var src source.Source
	var err error
	if item.Status.PullRequest != nil {
		// The item's own pull request lives on its source, or on its repository's host for a manual item (ADR-0161 §8).
		repo := ""
		if len(item.Spec.RepositoryRefs) > 0 {
			repo = item.Spec.RepositoryRefs[0].Name
		}
		src, err = source.PullRequestTarget(ctx, r.Produced.Sources, r.Produced.PRContexts, r.Produced.Hosts, item.Spec.SourceRef.Name, repo)
	} else {
		src, err = r.Produced.Sources.Resolve(ctx, item.Spec.SourceRef.Name)
	}
	if err != nil {
		logf.FromContext(ctx).Info("pr-context not recorded: the source does not resolve", "item", item.Name, "source", item.Spec.SourceRef.Name, "error", redactpkg.String(err.Error()))
		return nil, nil
	}
	getter, ok := r.Produced.PRContexts.PullRequestContextGetter(src.Type)
	if !ok {
		return nil, nil
	}
	snapshot, err := getter.PullRequestContext(ctx, src, number, revision)
	if err != nil {
		logf.FromContext(ctx).Info("pr-context not recorded: the fetch failed", "item", item.Name, "error", redactpkg.String(err.Error()))
		return nil, nil
	}
	snapshot.Attribute(item.Name)
	if fu := item.Status.ReviewFollowUp; fu != nil {
		// A review's follow-up round: the replies above the last round's mark await the factory (ADR-0172 §3).
		snapshot.AwaitReplies(fu.RepliesSince)
	}
	return r.recordProduced(ctx, run, &item, name, source.PRContextType, snapshot)
}

// RevisionComparers resolves a source type's revision-comparison capability (ISP; *source.Registry satisfies it).
type RevisionComparers interface {
	RevisionComparer(sourceType string) (source.RevisionComparer, bool)
}

// produceReviewDelta records a review follow-up round's delta — the last reviewed revision to the pinned head — once
// per round (ADR-0172 §4). An item with no follow-up record, an unresolvable source or a failed comparison records
// nothing: the input is missing, and publish then allows no new finding.
func produceReviewDelta(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	fu := item.Status.ReviewFollowUp
	if fu == nil || fu.ReviewedRevision == "" || item.Spec.Revision == "" {
		return nil, nil
	}
	name := fmt.Sprintf("%s-%s-r%d", item.Name, reviewdelta.Type, item.Status.Round)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	var files []source.FileDiff
	truncated := false
	if fu.ReviewedRevision != item.Spec.Revision {
		if r.Produced.Sources == nil || r.Produced.Comparers == nil {
			return nil, nil
		}
		src, err := r.Produced.Sources.Resolve(ctx, item.Spec.SourceRef.Name)
		if err != nil {
			return nil, nil
		}
		cmp, ok := r.Produced.Comparers.RevisionComparer(src.Type)
		if !ok {
			return nil, nil
		}
		if files, truncated, err = cmp.CompareRevisions(ctx, src, fu.ReviewedRevision, item.Spec.Revision); err != nil {
			logf.FromContext(ctx).Info("review-delta not recorded: the comparison failed", "item", item.Name, "error", redactpkg.String(err.Error()))
			return nil, nil
		}
	}
	return r.recordProduced(ctx, run, &item, name, reviewdelta.Type, reviewdelta.Build(fu.ReviewedRevision, item.Spec.Revision, files, truncated))
}

// checkLog is a check's full recorded output (the live log), else its clipped evidence.
func (r *AgentRunReconciler) checkLog(ctx context.Context, cr *factoryv1.CheckRun) string {
	if r.Produced.Transcripts != nil {
		if entries, err := r.Produced.Transcripts.Entries(ctx, transcript.CheckLogKey(cr.Name)); err == nil && len(entries) > 0 {
			var b strings.Builder
			for _, e := range entries {
				b.WriteString(e.Content)
			}
			return b.String()
		}
	}
	if cr.Status.Evidence != nil {
		return cr.Status.Evidence.Log
	}
	return cr.Status.Message
}
