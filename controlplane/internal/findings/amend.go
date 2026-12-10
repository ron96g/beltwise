package findings

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
)

// Annotations a confirmed finding's report version carries (traceable to the discussion, ADR-0191 §5).
const (
	AnnotationDiscussion  = "factory.ai-dlc.io/discussion"
	AnnotationProposal    = "factory.ai-dlc.io/proposal"
	AnnotationConfirmedBy = "factory.ai-dlc.io/confirmed-by"
	AnnotationAmends      = "factory.ai-dlc.io/amends"
)

var (
	// ErrNoReport means the item has no live report a finding can be added to.
	ErrNoReport = errors.New("the item has no live review report a finding can be added to")
	// ErrDecided means the report's gate was decided or its publication enqueued: the review is no longer open.
	ErrDecided = errors.New("the review was already approved or published; add the point in a later round")
)

// LiveReport is the item's newest live artifact whose type the registry can append to, with its Appender.
func (r Registry) LiveReport(ctx context.Context, c client.Reader, ns, item string) (*factoryv1.Artifact, Appender, error) {
	var list factoryv1.ArtifactList
	if err := c.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	var candidates []factoryv1.Artifact
	for _, a := range list.Items {
		if a.Spec.WorkItemRef.Name != item || factoryv1.IsSuperseded(a.Labels) || a.Labels[factoryv1.ArtifactBranchLabel] != "" {
			continue
		}
		if _, ok := r[a.Spec.ArtifactTypeRef.Name]; ok {
			candidates = append(candidates, a)
		}
	}
	if len(candidates) == 0 {
		return nil, nil, ErrNoReport
	}
	sort.SliceStable(candidates, func(i, j int) bool { return newer(&candidates[i], &candidates[j]) })
	a := candidates[0]
	return &a, r[a.Spec.ArtifactTypeRef.Name], nil
}

// newer orders report versions: an amendment is newer than the version it amends (the fake API server sets no
// timestamps, and two versions can share a second), else the later creation wins.
func newer(a, b *factoryv1.Artifact) bool {
	if a.Annotations[AnnotationAmends] == b.Name {
		return true
	}
	if b.Annotations[AnnotationAmends] == a.Name {
		return false
	}
	return b.CreationTimestamp.Before(&a.CreationTimestamp)
}

// liveVersions are the item's live, non-branch report versions of the registry's types.
func (r Registry) liveVersions(ctx context.Context, c client.Reader, ns, item string) ([]factoryv1.Artifact, error) {
	var list factoryv1.ArtifactList
	if err := c.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, err
	}
	var out []factoryv1.Artifact
	for _, a := range list.Items {
		if a.Spec.WorkItemRef.Name == item && !factoryv1.IsSuperseded(a.Labels) && a.Labels[factoryv1.ArtifactBranchLabel] == "" {
			if _, ok := r[a.Spec.ArtifactTypeRef.Name]; ok {
				out = append(out, a)
			}
		}
	}
	return out, nil
}

// Decided reports whether the report is past its review: a live Approval of its stage was decided, or a publication
// owned by the item was enqueued, after the report was recorded. The publication check is deliberately item-wide: the
// stage that posts a report is the workflow's choice (a later stage's effect names it by artifactRef), so any
// publication after the report closes it — a later round can still add the point.
func Decided(ctx context.Context, c client.Reader, report *factoryv1.Artifact) (bool, error) {
	ns, item := report.Namespace, report.Spec.WorkItemRef.Name
	var approvals factoryv1.ApprovalList
	if err := c.List(ctx, &approvals, client.InNamespace(ns)); err != nil {
		return false, err
	}
	for _, ap := range approvals.Items {
		if ap.Spec.WorkItemRef.Name != item || ap.Spec.Stage != report.Spec.Stage || factoryv1.IsSuperseded(ap.Labels) {
			continue
		}
		if ap.Spec.Decision != "" && !ap.CreationTimestamp.Before(&report.CreationTimestamp) {
			return true, nil
		}
	}
	var msgs factoryv1.OutboxMessageList
	if err := c.List(ctx, &msgs, client.InNamespace(ns)); err != nil {
		return false, err
	}
	for _, m := range msgs.Items {
		if factoryv1.IsSuperseded(m.Labels) || m.CreationTimestamp.Before(&report.CreationTimestamp) {
			continue
		}
		for _, o := range m.OwnerReferences {
			if o.Kind == "WorkItem" && o.Name == item {
				return true, nil
			}
		}
	}
	return false, nil
}

// Amendment is a confirmed finding to add to the item's live report.
type Amendment struct {
	Namespace  string
	WorkItem   string
	Discussion string
	Proposal   string
	Finding    Finding
	By         string
}

// Amender records a new version of the item's live review report with a confirmed finding appended.
type Amender struct {
	Client   client.Client
	Types    artifacttype.Resolver
	Registry Registry
}

// Amend appends the finding: it checks it against the type, validates the new content against the type's JSON Schema
// (the publish validator), records it as a new Artifact owned by the item with the same stage and producer, and marks
// the old version superseded. Violations are returned (nothing recorded); ErrDecided when the review is past its gate.
func (a *Amender) Amend(ctx context.Context, am Amendment) (string, []string, error) {
	// An earlier confirm that created its version but did not supersede the old one is healed first, so a retry is
	// deterministic: exactly one live version remains, the newest.
	if err := a.heal(ctx, am.Namespace, am.WorkItem); err != nil {
		return "", nil, err
	}
	report, app, err := a.Registry.LiveReport(ctx, a.Client, am.Namespace, am.WorkItem)
	if err != nil {
		return "", nil, err
	}
	// A retried confirm finds its own version live: it is already applied.
	if report.Annotations[AnnotationProposal] == am.Proposal && am.Proposal != "" {
		return report.Name, nil, nil
	}
	if v := app.Check(am.Finding); len(v) > 0 {
		return "", v, nil
	}
	decided, err := Decided(ctx, a.Client, report)
	if err != nil {
		return "", nil, err
	}
	if decided {
		return "", nil, ErrDecided
	}
	content, err := app.Append(report.Spec.Content, am.Finding, am.Proposal)
	if err != nil {
		return "", nil, err
	}
	typ, err := a.Types.Resolve(ctx, report.Spec.ArtifactTypeRef.Name)
	if err != nil {
		return "", nil, err
	}
	if typ.Schema != nil {
		violations, err := typ.Schema.ValidateContent(content)
		if err != nil {
			return "", nil, err
		}
		if len(violations) > 0 {
			out := make([]string, 0, len(violations))
			for _, v := range violations {
				out = append(out, strings.TrimPrefix(v.Path+": "+v.Message, ": "))
			}
			return "", out, nil
		}
	}
	name := amendedName(report.Name, am.Proposal)
	labels := map[string]string{}
	for k, v := range report.Labels {
		if k != factoryv1.ArtifactSupersededLabel {
			labels[k] = v
		}
	}
	next := factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       report.Namespace,
			Labels:          labels,
			OwnerReferences: report.OwnerReferences,
			Annotations: map[string]string{
				AnnotationDiscussion:  am.Discussion,
				AnnotationProposal:    am.Proposal,
				AnnotationConfirmedBy: am.By,
				AnnotationAmends:      report.Name,
			},
		},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     report.Spec.WorkItemRef,
			Stage:           report.Spec.Stage,
			ArtifactTypeRef: report.Spec.ArtifactTypeRef,
			Content:         content,
			ProducedBy:      report.Spec.ProducedBy,
		},
	}
	if err := a.Client.Create(ctx, &next); err != nil && !apierrors.IsAlreadyExists(err) {
		return "", nil, err
	}
	// The gate may have been decided between the check and the create: re-check, and roll the new version back so the
	// decided review is exactly what the human approved.
	if decided, err := Decided(ctx, a.Client, report); err != nil || decided {
		if derr := a.Client.Delete(ctx, &next); derr != nil && !apierrors.IsNotFound(derr) {
			return "", nil, derr
		}
		if err != nil {
			return "", nil, err
		}
		return "", nil, ErrDecided
	}
	if err := supersede(ctx, a.Client, report); err != nil {
		return "", nil, err
	}
	return name, nil, nil
}

// heal supersedes every live report version but the newest (a confirm interrupted between create and supersede).
func (a *Amender) heal(ctx context.Context, ns, item string) error {
	live, err := a.Registry.liveVersions(ctx, a.Client, ns, item)
	if err != nil || len(live) < 2 {
		return err
	}
	sort.SliceStable(live, func(i, j int) bool { return newer(&live[i], &live[j]) })
	for i := 1; i < len(live); i++ {
		if err := supersede(ctx, a.Client, &live[i]); err != nil {
			return err
		}
	}
	return nil
}

func supersede(ctx context.Context, c client.Client, a *factoryv1.Artifact) error {
	if a.Labels == nil {
		a.Labels = map[string]string{}
	}
	a.Labels[factoryv1.ArtifactSupersededLabel] = "true"
	return c.Update(ctx, a)
}

// amendedName is the new version's deterministic name: the base report name (without an earlier amendment suffix)
// plus the proposal, bounded to a valid resource name.
func amendedName(report, proposal string) string {
	base := report
	if i := strings.Index(base, "-amend-"); i > 0 {
		base = base[:i]
	}
	name := base + "-amend-" + proposal
	if len(name) <= 253 {
		return name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(base))
	return fmt.Sprintf("%s-%x-amend-%s", base[:200], h.Sum32(), proposal)
}
