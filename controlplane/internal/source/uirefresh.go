package source

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// UIRefresher adapts the syncer's per-item refresh to the UI API's ItemRefresher port (ADR-0141 §2): an unknown item
// is not found, an item with no source to refresh from (a manual item) is a conflict.
type UIRefresher struct {
	Syncer *Syncer
}

// Refresh re-fetches one item and reports the observed upstream state.
func (r UIRefresher) Refresh(ctx context.Context, namespace, item string) (ui.RefreshResult, error) {
	res, err := r.Syncer.Refresh(ctx, namespace, item)
	switch {
	case apierrors.IsNotFound(err):
		return ui.RefreshResult{}, fmt.Errorf("work item %q: %w", item, ui.ErrNotFound)
	case errors.Is(err, ErrNotSynced):
		return ui.RefreshResult{}, fmt.Errorf("%v: %w", err, ui.ErrConflict)
	case err != nil:
		return ui.RefreshResult{}, err
	}
	return ui.RefreshResult{Revision: res.Revision, Latest: res.Latest, Changed: res.Changed}, nil
}
