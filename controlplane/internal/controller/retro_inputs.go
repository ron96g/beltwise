package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/retro"
)

func init() {
	inputProducers[retro.EvidenceType] = produceRetrospectiveEvidence
	inputProducers[retro.ActionItemsType] = produceAcceptedActionItems
	// Nothing accepted means nothing to implement: a stage requiring the input is skipped (ADR-0196 §7).
	availableInputs[retro.ActionItemsType] = func(ctx context.Context, c client.Reader, item *factoryv1.WorkItem) (bool, error) {
		accepted, err := acceptedActionItems(ctx, c, item)
		return len(accepted) > 0, err
	}
}

// retroNow is the clock of the retrospective's window (a seam for tests).
var retroNow = time.Now

// produceRetrospectiveEvidence records the factory's observed record over the retrospective's window — every item
// except the retrospectives — with the metric table and the measured effect of earlier accepted action items, once per
// round (ADR-0196 §1). An empty window is recorded with empty sets, never fabricated.
func produceRetrospectiveEvidence(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	name := retroName(&item, retro.EvidenceType)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	ns := client.InNamespace(item.Namespace)
	var items factoryv1.WorkItemList
	var runs factoryv1.AgentRunList
	var approvals factoryv1.ApprovalList
	var feedback factoryv1.FeedbackList
	var clarifications factoryv1.ClarificationList
	var checks factoryv1.CheckRunList
	var artifacts factoryv1.ArtifactList
	for _, l := range []client.ObjectList{&items, &runs, &approvals, &feedback, &clarifications, &checks, &artifacts} {
		if err := r.List(ctx, l, ns); err != nil {
			return nil, err
		}
	}
	workflow := ""
	if item.Spec.WorkflowRef != nil {
		workflow = item.Spec.WorkflowRef.Name
	}
	in := retro.Input{Item: item.Name, Workflow: workflow, Now: retroNow(), Window: retro.Window(item.Spec.Description)}
	data := &retro.Data{Items: items.Items, Runs: runs.Items, Approvals: approvals.Items, Feedback: feedback.Items,
		Clarifications: clarifications.Items, Checks: checks.Items, Publishes: map[string]map[string]int{}, Unavailable: map[string]bool{}}

	// Earlier retrospectives: their accepted action items, measured since they were decided.
	var prev []retro.Previous
	earliest := in.Now.Add(-in.Window)
	for _, other := range items.Items {
		if other.Name == item.Name || other.Spec.WorkflowRef == nil || other.Spec.WorkflowRef.Name != workflow {
			continue
		}
		ledger := decisions.Build(other.Name, clarifications.Items)
		accepted := retro.Accepted(itemReports(artifacts.Items, other.Name), ledger)
		if len(accepted) == 0 {
			continue
		}
		p := retro.Previous{Item: other.Name, Items: accepted,
			Merged: other.Status.PullRequest != nil && other.Status.PullRequest.State == "merged"}
		for _, x := range accepted {
			if at := ledger[x.ID].At; at.After(p.Decided) {
				p.Decided = at
			}
		}
		if p.Decided.Before(earliest) {
			earliest = p.Decided
		}
		prev = append(prev, p)
	}
	// Earlier action items are measured at most MaxLookBack into the past.
	if floor := in.Now.Add(-retro.MaxLookBack); earliest.Before(floor) {
		earliest = floor
	}
	// The observed publish_artifact answers of every run the evidence or a comparison reads.
	if r.Produced.Transcripts != nil {
		for _, ar := range runs.Items {
			if ar.CreationTimestamp.Time.Before(earliest) {
				continue
			}
			entries, err := r.Produced.Transcripts.Entries(ctx, ar.Name)
			if err != nil {
				// Unreadable is not "no refusals": recorded as unavailable and left out of the samples.
				data.Unavailable[ar.Name] = true
				continue
			}
			var roles, contents []string
			for _, e := range entries {
				if strings.HasSuffix(e.Role, ":publish_artifact") {
					roles, contents = append(roles, e.Role), append(contents, e.Content)
				}
			}
			calls, refusals := retro.ParseRefusals(ar.Name, roles, contents)
			data.Publishes[ar.Name] = calls
			data.Refusals = append(data.Refusals, refusals...)
		}
	}
	content := retro.Build(in, data)
	for i := range prev {
		if prev[i].Decided.Before(earliest) {
			prev[i].Decided = earliest
		}
	}
	content.PreviousActionItems = retro.Compare(prev, data)
	return r.recordProduced(ctx, run, &item, name, retro.EvidenceType, content)
}

// produceAcceptedActionItems records the action items a human accepted or edited on the item's retrospective report —
// never a rejected or undecided one — once per round (ADR-0196 §3). None accepted records nothing: the input is
// missing.
func produceAcceptedActionItems(r *AgentRunReconciler, ctx context.Context, run *factoryv1.AgentRun) (*factoryv1.Artifact, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	name := retroName(&item, retro.ActionItemsType)
	var existing factoryv1.Artifact
	if found, err := r.existingArtifact(ctx, item.Namespace, name, &existing); found || err != nil {
		return &existing, err
	}
	accepted, err := acceptedActionItems(ctx, r.Client, &item)
	if err != nil || len(accepted) == 0 {
		return nil, err
	}
	return r.recordProduced(ctx, run, &item, name, retro.ActionItemsType, map[string]any{"actionItems": accepted})
}

func retroName(item *factoryv1.WorkItem, typ string) string {
	return fmt.Sprintf("%s-%s-r%d", item.Name, typ, item.Status.Round)
}

// acceptedActionItems are the item's accepted action items (its live reports joined with its decision ledger).
func acceptedActionItems(ctx context.Context, c client.Reader, item *factoryv1.WorkItem) ([]retro.ActionItem, error) {
	var artifacts factoryv1.ArtifactList
	var clarifications factoryv1.ClarificationList
	if err := c.List(ctx, &artifacts, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	if err := c.List(ctx, &clarifications, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	return retro.Accepted(itemReports(artifacts.Items, item.Name), decisions.Build(item.Name, clarifications.Items)), nil
}

// itemReports are an item's live retrospective reports in creation order.
func itemReports(all []factoryv1.Artifact, item string) []factoryv1.Artifact {
	var out []factoryv1.Artifact
	for _, a := range all {
		if a.Spec.WorkItemRef.Name == item && a.Spec.ArtifactTypeRef.Name == retro.ReportType && !factoryv1.IsSuperseded(a.Labels) {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].CreationTimestamp.Equal(&out[j].CreationTimestamp) {
			return out[i].CreationTimestamp.Before(&out[j].CreationTimestamp)
		}
		return out[i].Name < out[j].Name
	})
	return out
}
