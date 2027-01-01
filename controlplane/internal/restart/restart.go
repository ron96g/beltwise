// Package restart writes a human's restart request onto a WorkItem's spec (ADR-0133). It is the adapter behind the UI
// API's Restarter port: it validates the stage against the item's workflow and patches spec.restart only; the
// WorkItem controller handles the request exactly once per id.
package restart

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
	"github.com/ron96g/beltwise/controlplane/internal/itemstate"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// Requester writes WorkItem.spec.restart.
type Requester struct {
	Client client.Client
	// Now is the clock the id is derived from; nil means time.Now.
	Now func() time.Time
	// Lock serializes with gate decisions and ownership changes (shared in the composition root). Optional.
	Lock *collab.Mutex
}

// Restart validates the stage (empty: the first stage) against the item's workflow and records a new restart request.
func (q *Requester) Restart(ctx context.Context, namespace, name, stage, step string) (string, error) {
	if q.Lock != nil {
		q.Lock.Lock()
		defer q.Lock.Unlock()
	}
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

// Refresher re-fetches an item's current state from its source before the Rebaser re-pins it (ADR-0186 §1). It is the
// same per-item refresh as the console's "Refresh from source" button (the connector's ItemGetter, else a source
// fetch); it returns the WorkItem the refresh wrote, with its current resourceVersion, so the re-pin patches from the
// observed object rather than a possibly lagging cached read. A nil Refresher refuses the re-review (fail closed).
// The Rebaser depends on this narrow port (ISP).
type Refresher interface {
	Refresh(ctx context.Context, namespace, item string) (*factoryv1.WorkItem, error)
}

// Rebaser re-pins an item at its source's latest revision and restarts it from its first stage (ADR-0141 §3,
// ADR-0186): it refreshes the item from its source first, then one spec patch sets spec.revision and spec.restart
// together, so the engine supersedes the old review and every run starts from a workspace prepared at the new
// revision. It refuses while a publication of the old revision is in flight (before any fetch), so a review never
// lands on a commit it did not read, and a failed fetch refuses instead of re-pinning at a stale observed head.
type Rebaser struct {
	Client    client.Client
	Refresher Refresher
	Now       func() time.Time
	// Lock serializes with gate decisions and ownership changes. Optional.
	Lock *collab.Mutex
}

// Rebase moves the pinned revision to the head its source reports now and requests a restart from the first stage.
func (b *Rebaser) Rebase(ctx context.Context, namespace, name string) (ui.RebaseResult, error) {
	id, err := (&Requester{Client: b.Client, Now: b.Now}).newID()
	if err != nil {
		return ui.RebaseResult{}, err
	}
	return b.rebase(ctx, namespace, name, "", id, "", false)
}

// RebaseTo is the automatic re-review (ADR-0211, autorebase.Rebaser): the same refresh, re-pin and restart, only when
// the source's fresh head is still revision, with a deterministic restart id and a reason the engine shows as the
// item's message.
func (b *Rebaser) RebaseTo(ctx context.Context, namespace, name, revision, restartID, reason string) error {
	_, err := b.rebase(ctx, namespace, name, revision, restartID, reason, true)
	return err
}

func (b *Rebaser) rebase(ctx context.Context, namespace, name, revision, id, reason string, auto bool) (ui.RebaseResult, error) {
	if b.Lock != nil {
		b.Lock.Lock()
		defer b.Lock.Unlock()
	}
	var item factoryv1.WorkItem
	if err := b.get(ctx, namespace, name, &item); err != nil {
		return ui.RebaseResult{}, err
	}
	// Preconditions are ordered so a refused request changes nothing (ADR-0186 §2): an item with no source to refresh
	// from (a manual item), then a publication of the current review in flight — checked before any fetch, so a refused
	// request never writes.
	if item.Spec.ExternalRef == nil || item.Spec.ExternalRef.ID == "" || item.Spec.SourceRef.Name == "" {
		return ui.RebaseResult{}, fmt.Errorf("the item has no source to refresh from (it was not synced): %w", ui.ErrConflict)
	}
	if err := b.inFlight(ctx, &item); err != nil {
		return ui.RebaseResult{}, err
	}
	// The automatic re-review never overtakes a human's approval made after it decided (ADR-0211); a human's own
	// re-review may still supersede an approved, not yet published verdict (ADR-0141 §3).
	if auto {
		if err := b.approvedVerdict(ctx, &item); err != nil {
			return ui.RebaseResult{}, err
		}
	}
	// Fetch the head the source reports now before re-pinning; a failed fetch refuses and never falls back to the
	// stored upstream, because that fallback is the stale re-pin (ADR-0186 §1/§2).
	if b.Refresher == nil {
		return ui.RebaseResult{}, fmt.Errorf("the refresh from the source is unavailable: %w", ui.ErrUnavailable)
	}
	observed, err := b.Refresher.Refresh(ctx, namespace, name)
	if err != nil {
		return ui.RebaseResult{}, refreshError(name, err)
	}
	// Patch from the object the refresh wrote (with its current resourceVersion), never a fresh cached read that may
	// lag behind the write (ADR-0186 §1): the optimistic lock still rejects a write concurrent with the refresh.
	if observed == nil || observed.Name != name || observed.Namespace != namespace {
		return ui.RebaseResult{}, fmt.Errorf("the refresh did not return the item: %w", ui.ErrConflict)
	}
	item = *observed.DeepCopy()
	up := item.Spec.Upstream
	switch {
	case up == nil || up.Revision == "":
		return ui.RebaseResult{}, fmt.Errorf("the item has no upstream revision to re-review at: %w", ui.ErrConflict)
	case up.Revision == item.Spec.Revision:
		return ui.RebaseResult{}, fmt.Errorf("the item is already at the latest revision %s: %w", short(up.Revision), ui.ErrConflict)
	case revision != "" && up.Revision != revision:
		return ui.RebaseResult{}, fmt.Errorf("the source moved on to %s since %s was decided: %w", short(up.Revision), short(revision), ui.ErrConflict)
	}
	// A publication or an approval may have started during the fetch; re-check right before the patch.
	if err := b.inFlight(ctx, &item); err != nil {
		return ui.RebaseResult{}, err
	}
	if auto {
		if err := b.approvedVerdict(ctx, &item); err != nil {
			return ui.RebaseResult{}, err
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

func (b *Rebaser) get(ctx context.Context, namespace, name string, item *factoryv1.WorkItem) error {
	if err := b.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, item); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("work item %q: %w", name, ui.ErrNotFound)
		}
		return err
	}
	return nil
}

func (b *Rebaser) inFlight(ctx context.Context, item *factoryv1.WorkItem) error {
	var list factoryv1.OutboxMessageList
	if err := b.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	if inFlight, _ := itemstate.Publications(item, list.Items); inFlight != "" {
		return fmt.Errorf("a publication of the current review (%s) is still being delivered; re-review after it is posted: %w", inFlight, ui.ErrConflict)
	}
	return nil
}

func (b *Rebaser) approvedVerdict(ctx context.Context, item *factoryv1.WorkItem) error {
	var approvals factoryv1.ApprovalList
	if err := b.Client.List(ctx, &approvals, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	if a := itemstate.ApprovedVerdict(item, approvals.Items); a != "" {
		return fmt.Errorf("the verdict was approved (%s); not re-reviewing automatically: %w", a, ui.ErrConflict)
	}
	return nil
}

// refreshError classifies a refresh failure (ADR-0186 §2): an adapter's not-found, conflict or unavailable is kept; a
// raw Kubernetes not-found is 404 and a raw write conflict is 409 — never a forge outage; any other failure (a forge
// error) is an upstream error (502 in the UI) carrying the connector's readable message. There is no fallback to the
// stored upstream.
func refreshError(name string, err error) error {
	switch {
	case errors.Is(err, ui.ErrNotFound), errors.Is(err, ui.ErrConflict), errors.Is(err, ui.ErrInvalid), errors.Is(err, ui.ErrUnavailable), errors.Is(err, ui.ErrUpstream):
		return err
	case apierrors.IsNotFound(err):
		return fmt.Errorf("work item %q: %w", name, ui.ErrNotFound)
	case apierrors.IsConflict(err):
		return fmt.Errorf("the item changed concurrently, reload and retry: %v: %w", err, ui.ErrConflict)
	default:
		return fmt.Errorf("refresh the item from its source: %v: %w", err, ui.ErrUpstream)
	}
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
