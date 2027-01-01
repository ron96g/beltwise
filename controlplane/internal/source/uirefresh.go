package source

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// mapRefreshError classifies a refresh failure for both refresh adapters: a Kubernetes not-found is 404 and a write
// conflict is 409 (never reported as a forge outage); an item with no source is a conflict; a source that cannot be
// resolved or no longer lists the item is an upstream fetch failure (502) so it is never a missing WorkItem and the
// automatic re-review backs off; every other fetch error stays a fetch error for the caller to classify.
func mapRefreshError(item string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrSourceUnavailable):
		return fmt.Errorf("%v: %w", err, ui.ErrUpstream)
	case errors.Is(err, ErrNotListed):
		return fmt.Errorf("%v: %w", err, ui.ErrUpstream)
	case apierrors.IsNotFound(err):
		return fmt.Errorf("work item %q: %w", item, ui.ErrNotFound)
	case apierrors.IsConflict(err):
		return fmt.Errorf("the item changed concurrently, reload and retry: %v: %w", err, ui.ErrConflict)
	case errors.Is(err, ErrNotSynced):
		return fmt.Errorf("%v: %w", err, ui.ErrConflict)
	default:
		return err
	}
}

// UIRefresher adapts the syncer's per-item refresh to the UI API's ItemRefresher port (ADR-0141 §2): an unknown item
// is not found, an item with no source to refresh from (a manual item) is a conflict.
type UIRefresher struct {
	Syncer *Syncer
}

// Refresh re-fetches one item and reports the observed upstream state.
func (r UIRefresher) Refresh(ctx context.Context, namespace, item string) (ui.RefreshResult, error) {
	res, err := r.Syncer.Refresh(ctx, namespace, item)
	if err := mapRefreshError(item, err); err != nil {
		return ui.RefreshResult{}, err
	}
	return ui.RefreshResult{Revision: res.Revision, Latest: res.Latest, Changed: res.Changed}, nil
}

// RebaseRefresher adapts the syncer's per-item refresh to restart.Refresher (ADR-0186 §1): the Rebaser fetches the
// head from the source before re-pinning and patches from the WorkItem the refresh wrote (with its fresh
// resourceVersion), so a lagging cached read cannot cause a false conflict or a stale re-pin.
type RebaseRefresher struct {
	Syncer *Syncer
}

// Refresh re-fetches one item from its source and returns the observed WorkItem it wrote.
func (r RebaseRefresher) Refresh(ctx context.Context, namespace, item string) (*factoryv1alpha1.WorkItem, error) {
	res, err := r.Syncer.Refresh(ctx, namespace, item)
	if err := mapRefreshError(item, err); err != nil {
		return nil, err
	}
	if res.Item == nil {
		return nil, fmt.Errorf("the refresh did not observe the item: %w", ui.ErrConflict)
	}
	return res.Item, nil
}
