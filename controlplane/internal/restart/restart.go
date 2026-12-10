// Package restart writes a human's restart request onto a WorkItem's spec (ADR-0133). It is the adapter behind the UI
// API's Restarter port: it validates the stage against the item's workflow and patches spec.restart only; the
// WorkItem controller handles the request exactly once per id.
package restart

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/itemstate"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// Requester writes WorkItem.spec.restart.
type Requester struct {
	Client client.Client
	// Now is the clock the id is derived from; nil means time.Now.
	Now func() time.Time
}

// Restart validates the stage (empty: the first stage) against the item's workflow and records a new restart request.
func (q *Requester) Restart(ctx context.Context, namespace, name, stage, step string) (string, error) {
	var item factoryv1.WorkItem
	if err := q.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			return "", ui.ErrItemNotFound
		}
		return "", err
	}
	if stage != "" {
		steps, ok, err := q.stageSteps(ctx, &item, stage)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("%w %q", ui.ErrUnknownStage, stage)
		}
		// A step must be one of the stage's declared steps (an agent stage's only step is the stage itself).
		if step != "" && !containsStep(steps, step) && !(len(steps) == 0 && step == stage) {
			return "", fmt.Errorf("%w %q of stage %q", ui.ErrUnknownStep, step, stage)
		}
	}
	id, err := q.newID()
	if err != nil {
		return "", err
	}
	base := item.DeepCopy()
	item.Spec.Restart = &factoryv1.RestartRequest{ID: id, Stage: stage, Step: step}
	if err := q.Client.Patch(ctx, &item, client.MergeFrom(base)); err != nil {
		return "", err
	}
	return id, nil
}

func (q *Requester) stageSteps(ctx context.Context, item *factoryv1.WorkItem, stage string) ([]string, bool, error) {
	if item.Spec.WorkflowRef == nil {
		return nil, false, nil
	}
	ns := item.Spec.WorkflowRef.Namespace
	if ns == "" {
		ns = item.Namespace
	}
	var wf factoryv1.Workflow
	if err := q.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: item.Spec.WorkflowRef.Name}, &wf); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	// The same compiler the engine uses, so a stage the engine would not run is not accepted here.
	compiled, err := workflow.Compile(&wf)
	if err != nil {
		return nil, false, fmt.Errorf("compile workflow %q: %w", wf.Name, err)
	}
	st, ok := compiled.Get(stage)
	if !ok {
		return nil, false, nil
	}
	steps := make([]string, 0, len(st.Steps))
	for _, s := range st.Steps {
		steps = append(steps, s.Name)
	}
	return steps, true, nil
}

// newID is a sortable, unique restart id: the request time plus a random suffix.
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

func containsStep(steps []string, step string) bool {
	for _, s := range steps {
		if s == step {
			return true
		}
	}
	return false
}

// Rebaser re-pins an item at its source's latest observed revision and restarts it from its first stage (ADR-0141 §3):
// one spec patch sets spec.revision and spec.restart together, so the engine supersedes the old review and every run
// starts from a workspace prepared at the new revision. It refuses while a publication of the old revision is in
// flight (an approved review being posted), so a review never lands on a commit it did not read.
type Rebaser struct {
	Client client.Client
	Now    func() time.Time
}

// Rebase moves the pinned revision to spec.upstream.revision and requests a restart from the first stage.
func (b *Rebaser) Rebase(ctx context.Context, namespace, name string) (ui.RebaseResult, error) {
	id, err := (&Requester{Client: b.Client, Now: b.Now}).newID()
	if err != nil {
		return ui.RebaseResult{}, err
	}
	return b.rebase(ctx, namespace, name, "", id, "", false)
}

// RebaseTo is the automatic re-review (ADR-0211, autorebase.Rebaser): the same re-pin and restart, only when the
// upstream is still revision, with a deterministic restart id and a reason the engine shows as the item's message.
func (b *Rebaser) RebaseTo(ctx context.Context, namespace, name, revision, restartID, reason string) error {
	_, err := b.rebase(ctx, namespace, name, revision, restartID, reason, true)
	return err
}

func (b *Rebaser) rebase(ctx context.Context, namespace, name, revision, id, reason string, auto bool) (ui.RebaseResult, error) {
	var item factoryv1.WorkItem
	if err := b.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			return ui.RebaseResult{}, fmt.Errorf("work item %q: %w", name, ui.ErrNotFound)
		}
		return ui.RebaseResult{}, err
	}
	up := item.Spec.Upstream
	switch {
	case item.Spec.ExternalRef == nil || up == nil || up.Revision == "":
		return ui.RebaseResult{}, fmt.Errorf("the item has no upstream revision to re-review at (refresh it from its source first): %w", ui.ErrConflict)
	case up.Revision == item.Spec.Revision:
		return ui.RebaseResult{}, fmt.Errorf("the item is already at the latest revision %s: %w", short(up.Revision), ui.ErrConflict)
	case revision != "" && up.Revision != revision:
		return ui.RebaseResult{}, fmt.Errorf("the source moved on to %s since %s was decided: %w", short(up.Revision), short(revision), ui.ErrConflict)
	}
	var list factoryv1.OutboxMessageList
	if err := b.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return ui.RebaseResult{}, err
	}
	if inFlight, _ := itemstate.Publications(&item, list.Items); inFlight != "" {
		return ui.RebaseResult{}, fmt.Errorf("a publication of the current review (%s) is still being delivered; re-review after it is posted: %w", inFlight, ui.ErrConflict)
	}
	// The automatic re-review never overtakes a human's approval made after it decided (ADR-0211); a human's own
	// re-review may still supersede an approved, not yet published verdict (ADR-0141 §3).
	if auto {
		var approvals factoryv1.ApprovalList
		if err := b.Client.List(ctx, &approvals, client.InNamespace(item.Namespace)); err != nil {
			return ui.RebaseResult{}, err
		}
		if a := itemstate.ApprovedVerdict(&item, approvals.Items); a != "" {
			return ui.RebaseResult{}, fmt.Errorf("the verdict was approved (%s); not re-reviewing automatically: %w", a, ui.ErrConflict)
		}
	}
	base := item.DeepCopy()
	from := item.Spec.Revision
	item.Spec.Revision = up.Revision
	item.Spec.Restart = &factoryv1.RestartRequest{ID: id, Reason: reason}
	if err := b.Client.Patch(ctx, &item, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		if apierrors.IsConflict(err) {
			return ui.RebaseResult{}, fmt.Errorf("the item changed concurrently, reload and retry: %w", ui.ErrConflict)
		}
		return ui.RebaseResult{}, err
	}
	return ui.RebaseResult{From: from, To: up.Revision, Restart: id}, nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
