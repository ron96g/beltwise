// Package retry writes a human's retry request onto a WorkItem's spec (ADR-0178 §2). It is the adapter behind the UI
// API's Retrier port: it validates the Unit or step against the item's current stage and patches spec.retry only; the
// WorkItem controller handles the request exactly once per id.
package retry

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/units"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// Requester writes WorkItem.spec.retry.
type Requester struct {
	Client client.Client
	// Now is the clock the id is derived from; nil means time.Now.
	Now func() time.Time
}

// Retry validates the target against the item's current stage and records a new retry request.
func (q *Requester) Retry(ctx context.Context, namespace, name, unit, step string) (string, error) {
	var item factoryv1.WorkItem
	if err := q.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			return "", ui.ErrItemNotFound
		}
		return "", err
	}
	switch item.Status.Phase {
	case factoryv1.WorkItemPhase("AwaitingApproval"), factoryv1.WorkItemPhase("Done"), factoryv1.WorkItemPhase("Closed"):
		return "", fmt.Errorf("cannot retry while the item is %s: %w", item.Status.Phase, ui.ErrConflict)
	}
	if item.Spec.WorkflowRef == nil {
		return "", fmt.Errorf("%w: the item has no workflow", ui.ErrUnknownStage)
	}
	var wf factoryv1.Workflow
	key := client.ObjectKey{Namespace: item.Spec.WorkflowRef.Namespace, Name: item.Spec.WorkflowRef.Name}
	if key.Namespace == "" {
		key.Namespace = item.Namespace
	}
	if err := q.Client.Get(ctx, key, &wf); err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("%w: workflow %q", ui.ErrUnknownStage, item.Spec.WorkflowRef.Name)
		}
		return "", err
	}
	compiled, err := workflow.Compile(&wf)
	if err != nil {
		return "", fmt.Errorf("compile workflow %q: %w", wf.Name, err)
	}
	if unit != "" {
		if compiled.UnitStage != item.Status.Stage {
			return "", fmt.Errorf("%w %q at stage %q", ui.ErrUnknownUnit, unit, item.Status.Stage)
		}
		u, err := q.findUnit(ctx, &item, compiled.UnitManifest, unit)
		if err != nil {
			return "", err
		}
		if u == nil {
			return "", fmt.Errorf("%w %q", ui.ErrUnknownUnit, unit)
		}
		ready, err := q.unitReady(ctx, &item, item.Status.Stage, *u)
		if err != nil {
			return "", err
		}
		if ready {
			return "", fmt.Errorf("unit %q is already ready: %w", unit, ui.ErrConflict)
		}
	} else {
		st, ok := compiled.Get(item.Status.Stage)
		if !ok {
			return "", fmt.Errorf("%w %q", ui.ErrUnknownStage, item.Status.Stage)
		}
		if len(st.Steps) == 0 {
			if step != item.Status.Stage {
				return "", fmt.Errorf("%w %q of stage %q", ui.ErrUnknownStep, step, item.Status.Stage)
			}
		} else {
			found := false
			for _, s := range st.Steps {
				if s.Name == step {
					found = true
					break
				}
			}
			if !found {
				return "", fmt.Errorf("%w %q of stage %q", ui.ErrUnknownStep, step, item.Status.Stage)
			}
		}
	}
	id, err := q.newID()
	if err != nil {
		return "", err
	}
	base := item.DeepCopy()
	item.Spec.Retry = &factoryv1.RetryRequest{ID: id, Unit: unit, Step: step}
	if err := q.Client.Patch(ctx, &item, client.MergeFrom(base)); err != nil {
		return "", err
	}
	return id, nil
}

// findUnit returns the declared Unit from the item's live manifest, or nil.
func (q *Requester) findUnit(ctx context.Context, item *factoryv1.WorkItem, manifestType, unit string) (*units.Unit, error) {
	var list factoryv1.ArtifactList
	if err := q.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	var content string
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.ArtifactTypeRef.Name != manifestType || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		content = a.Spec.Content
	}
	if content == "" {
		return nil, nil
	}
	m, err := units.ParseUnitManifest(content, nil, units.Allowlist{})
	if err != nil {
		return nil, err
	}
	for i := range m.Units {
		if m.Units[i].ID == unit {
			return &m.Units[i], nil
		}
	}
	return nil, nil
}

// unitReady reports whether the Unit's latest live attempt is complete with its unit-result and every readiness check
// passed — a ready Unit is refused a retry (ADR-0178 §2).
func (q *Requester) unitReady(ctx context.Context, item *factoryv1.WorkItem, stage string, u units.Unit) (bool, error) {
	var runs factoryv1.AgentRunList
	if err := q.Client.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	var run *factoryv1.AgentRun
	for i := range runs.Items {
		r := &runs.Items[i]
		if r.Spec.WorkItemRef.Name != item.Name || r.Spec.Stage != stage || r.Spec.Unit != u.ID || factoryv1.IsSuperseded(r.Labels) {
			continue
		}
		if run == nil || r.CreationTimestamp.After(run.CreationTimestamp.Time) ||
			(r.CreationTimestamp.Equal(&run.CreationTimestamp) && r.Name > run.Name) {
			run = r
		}
	}
	if run == nil || run.Status.Phase != factoryv1.RunSucceeded {
		return false, nil
	}
	var arts factoryv1.ArtifactList
	if err := q.Client.List(ctx, &arts, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	complete := false
	for i := range arts.Items {
		a := &arts.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.ArtifactTypeRef.Name != "unit-result" ||
			a.Spec.ProducedBy == nil || a.Spec.ProducedBy.Name != run.Name || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		var body struct {
			Unit    string `json:"unit"`
			Outcome string `json:"outcome"`
		}
		if json.Unmarshal([]byte(a.Spec.Content), &body) == nil && body.Unit == u.ID && body.Outcome == "complete" {
			complete = true
		}
	}
	if !complete {
		return false, nil
	}
	var checks factoryv1.CheckRunList
	if err := q.Client.List(ctx, &checks, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	for _, identity := range units.Checks(u) {
		repo, name, ok := units.SplitCheck(identity)
		if !ok {
			return false, nil
		}
		passed := false
		for i := range checks.Items {
			cr := &checks.Items[i]
			if cr.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(cr.Labels) ||
				cr.Spec.RepositoryRef.Name != repo || cr.Spec.Check != name || cr.Spec.Commit != run.Status.CheckCommit() {
				continue
			}
			if cr.Status.Phase == factoryv1.CheckRunSucceeded && (cr.Status.Result == "" || cr.Status.Result == factoryv1.CheckPass) {
				passed = true
			}
		}
		if !passed {
			return false, nil
		}
	}
	return true, nil
}

func (q *Requester) newID() (string, error) {
	now := time.Now
	if q.Now != nil {
		now = q.Now
	}
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%s", now().UTC().Format("20060102t150405"), hex.EncodeToString(b)), nil
}
