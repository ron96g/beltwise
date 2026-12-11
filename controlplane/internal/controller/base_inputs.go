package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/findings"
	redactpkg "github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

// errInputNotApplicable is a producer's answer for an item the input does not concern (an item without a base, a
// follow-up without an origin): the input is neither delivered nor reported missing (ADR-0168 §3, ADR-0221).
var errInputNotApplicable = errors.New("input not applicable to the item")

// BaseLogReaders resolves a host type's base log capability (ISP; *source.Registry satisfies it).
type BaseLogReaders interface {
	BaseLogReader(sourceType string) (source.BaseLogReader, bool)
}

// OriginReviewType is the ArtifactType a follow-up's origin review is delivered as (ADR-0221).
const OriginReviewType = "origin-review"

// baseContent is the base-context artifact (ADR-0168 §3).
type baseContent struct {
	Repository  string `json:"repository"`
	Kind        string `json:"kind"`
	PullRequest int64  `json:"pullRequest,omitempty"`
	Branch      string `json:"branch,omitempty"`
	// Commit is the pinned commit the base resolved to (spec.revision).
	Commit string `json:"commit"`
	// PullRequestContext is the base change request's discussion and CI at the pinned commit (the pr-context shape).
	PullRequestContext *source.PRContext `json:"pullRequestContext,omitempty"`
	// Log is a branch/commit base's commits since the default branch.
	Log *source.BaseLog `json:"log,omitempty"`
}

// produceBaseContext records the item's base — a change request's context, or a branch/commit's log — once per round.
// An item without a base gets nothing and no missing-input noise; a failed read records nothing (the input is missing).
func produceBaseContext(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	base := item.Spec.Base
	if base == nil {
		return nil, errInputNotApplicable
	}
	name := fmt.Sprintf("%s-%s-r%d", item.Name, source.BaseContextType, item.Status.Round)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	if r.Produced.Hosts == nil {
		return nil, nil
	}
	log := logf.FromContext(ctx).WithValues("item", item.Name, "repository", base.Repository)
	src, ok, err := r.Produced.Hosts.Target(ctx, base.Repository)
	if err != nil || !ok {
		log.Info("base-context not recorded: the repository has no forge host", "error", errString(err))
		return nil, nil
	}
	content := baseContent{Repository: base.Repository, Kind: base.Kind, PullRequest: base.PullRequest, Branch: base.Branch, Commit: item.Spec.Revision}
	read, ok := baseReaders[base.Kind]
	if !ok {
		return nil, nil
	}
	if err := read(r, ctx, &item, src, &content); err != nil {
		// Recorded as a missing input by the caller: the item has a base, so its absence is visible (never silent).
		log.Info("base-context not recorded", "error", errString(err))
		return nil, nil
	}
	return r.recordProduced(ctx, run, &item, name, source.BaseContextType, content)
}

// baseReader fills a base-context from the forge for one base kind.
type baseReader func(r *AgentRunReconciler, ctx context.Context, item *factoryv1.WorkItem, src source.Source, out *baseContent) error

// baseReaders reads each base kind (a change request's context; a branch's or commit's log).
var baseReaders = map[string]baseReader{
	factoryv1.BaseKindPullRequest: readPullRequestBase,
	factoryv1.BaseKindBranch:      readBaseLog,
	factoryv1.BaseKindCommit:      readBaseLog,
}

var errNoCapability = errors.New("the repository's host type has no such capability")

func readPullRequestBase(r *AgentRunReconciler, ctx context.Context, item *factoryv1.WorkItem, src source.Source, out *baseContent) error {
	if r.Produced.PRContexts == nil {
		return errNoCapability
	}
	getter, ok := r.Produced.PRContexts.PullRequestContextGetter(src.Type)
	if !ok {
		return errNoCapability
	}
	snapshot, err := getter.PullRequestContext(ctx, src, fmt.Sprint(out.PullRequest), item.Spec.Revision)
	if err != nil {
		return err
	}
	snapshot.Attribute(item.Name)
	out.PullRequestContext = &snapshot
	return nil
}

func readBaseLog(r *AgentRunReconciler, ctx context.Context, item *factoryv1.WorkItem, src source.Source, out *baseContent) error {
	if r.Produced.BaseLogs == nil {
		return errNoCapability
	}
	reader, ok := r.Produced.BaseLogs.BaseLogReader(src.Type)
	if !ok {
		return errNoCapability
	}
	bl, err := reader.BaseLog(ctx, src, item.Spec.Revision)
	if err != nil {
		return err
	}
	out.Log = &bl
	return nil
}

// originReviewContent is the origin-review artifact (ADR-0221): the origin's newest live review report, as recorded.
type originReviewContent struct {
	Origin       string          `json:"origin"`
	OriginTitle  string          `json:"originTitle"`
	ArtifactType string          `json:"artifactType"`
	Artifact     string          `json:"artifact"`
	Report       json.RawMessage `json:"report"`
}

// produceOriginReview records a follow-up's origin review once per round: the origin item's newest live report of a
// review type (the findings registry, keyed by ArtifactType — never a workflow name). An item without an origin gets
// nothing and no noise; an origin without a review records nothing (the input is missing).
func produceOriginReview(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if item.Spec.Origin == nil {
		return nil, errInputNotApplicable
	}
	name := fmt.Sprintf("%s-%s-r%d", item.Name, OriginReviewType, item.Status.Round)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	origin := item.Spec.Origin.WorkItemRef.Name
	var o factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: origin}, &o); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	report, _, err := findings.Default().LiveReport(ctx, r.Client, item.Namespace, origin)
	if errors.Is(err, findings.ErrNoReport) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	body := json.RawMessage(report.Spec.Content)
	if !json.Valid(body) {
		body, _ = json.Marshal(report.Spec.Content)
	}
	return r.recordProduced(ctx, run, &item, name, OriginReviewType, originReviewContent{
		Origin: origin, OriginTitle: o.Spec.Title, ArtifactType: report.Spec.ArtifactTypeRef.Name, Artifact: report.Name, Report: body,
	})
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return redactpkg.String(err.Error())
}
