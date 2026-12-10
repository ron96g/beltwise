package source

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Syncer maps a source's items to WorkItems (the anti-corruption layer, ADR-0104 §4). Re-syncing is idempotent: an
// item's WorkItem has a deterministic name per (source, externalId), so a second sync creates no duplicate and
// updates the title/description and the observed upstream state when the fetched item changed. The revision is set only
// on create: an item reviews the commit it was pinned to (ADR-0094, ADR-0129 §3), so a later push to a pull request does
// not move a running review — it is recorded as spec.upstream.revision (ADR-0141). A connector never creates a resource
// itself.
type Syncer struct {
	Client client.Client
	// Sources resolves Source definitions.
	Sources Resolver
	// Connectors resolves a source type's fetcher.
	Connectors *Registry
	// Namespace is where synced WorkItems live; empty means "default".
	Namespace string
}

// Sync fetches a source's items and reconciles them into WorkItems, returning how many were created and updated.
func (s *Syncer) Sync(ctx context.Context, sourceName string) (created, updated int, err error) {
	src, err := s.Sources.Resolve(ctx, sourceName)
	if err != nil {
		return 0, 0, err
	}
	fetcher, ok := s.Connectors.Fetcher(src.Type)
	if !ok {
		return 0, 0, fmt.Errorf("source %q has no fetcher for type %q", sourceName, src.Type)
	}
	items, err := fetcher.Fetch(ctx, src)
	if err != nil {
		return 0, 0, fmt.Errorf("fetch %q: %w", sourceName, err)
	}

	ns := s.Namespace
	if ns == "" {
		ns = "default"
	}
	for _, it := range items {
		c, u, err := s.reconcileItem(ctx, src, ns, it, false)
		if err != nil {
			return created, updated, err
		}
		created += c
		updated += u
	}
	return created, updated, nil
}

// reconcileItem creates or updates one item's WorkItem (ADR-0104 §4, ADR-0141 §1). On create the item is pinned at the
// fetched revision. On a re-sync the title and description follow the source, and the observed upstream state (the
// latest revision and update time) is recorded in spec.upstream — but spec.revision never moves: a running review keeps
// the commit it was pinned to until a human re-reviews at the latest revision. touch also refreshes the observed time
// when nothing changed (an explicit per-item refresh); a plain sync writes only on a change, so polling makes no churn.
func (s *Syncer) reconcileItem(ctx context.Context, src Source, ns string, it Item, touch bool) (created, updated int, err error) {
	name := workItemName(src.Name, it.ExternalID)
	desired := s.spec(src, ns, it)
	var existing factoryv1alpha1.WorkItem
	getErr := s.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &existing)
	switch {
	case apierrors.IsNotFound(getErr):
		item := &factoryv1alpha1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: desired}
		if err := s.Client.Create(ctx, item); err != nil {
			if apierrors.IsAlreadyExists(err) {
				return 0, 0, nil // a concurrent sync won; enqueuing is idempotent
			}
			return 0, 0, err
		}
		return 1, 0, nil
	case getErr != nil:
		return 0, 0, getErr
	}
	contentChanged := existing.Spec.Title != desired.Title || existing.Spec.Description != desired.Description
	upstreamChanged := !sameUpstream(existing.Spec.Upstream, desired.Upstream)
	if !contentChanged && !upstreamChanged && !touch {
		return 0, 0, nil // unchanged: a re-sync is a no-op
	}
	existing.Spec.Title = desired.Title
	existing.Spec.Description = desired.Description
	existing.Spec.Upstream = desired.Upstream
	if err := s.Client.Update(ctx, &existing); err != nil {
		return 0, 0, err
	}
	return 0, 1, nil
}

// sameUpstream compares the observed state, ignoring when it was observed.
func sameUpstream(a, b *factoryv1alpha1.UpstreamState) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Revision == b.Revision && timeEqual(a.UpdatedAt, b.UpdatedAt)
}

func timeEqual(a, b *metav1.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(b)
}

// RefreshResult is what a per-item refresh observed (ADR-0141 §2).
type RefreshResult struct {
	// Revision is the item's pinned revision (unchanged by the refresh).
	Revision string
	// Latest is the source's current state.
	Latest *factoryv1alpha1.UpstreamState
	// Changed reports whether the source's revision differs from the pinned one.
	Changed bool
}

// ErrNotSynced reports an item that has no source to refresh from (a manual item).
var ErrNotSynced = fmt.Errorf("the item was not synced from a source")

// Refresh re-fetches one item from its source (ADR-0141 §2): through the connector's ItemGetter when it has one, else
// by syncing the whole source. It records the observed upstream state and never moves spec.revision.
func (s *Syncer) Refresh(ctx context.Context, ns, name string) (RefreshResult, error) {
	var item factoryv1alpha1.WorkItem
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &item); err != nil {
		return RefreshResult{}, err
	}
	if item.Spec.ExternalRef == nil || item.Spec.ExternalRef.ID == "" || item.Spec.SourceRef.Name == "" {
		return RefreshResult{}, ErrNotSynced
	}
	src, err := s.Sources.Resolve(ctx, item.Spec.SourceRef.Name)
	if err != nil {
		return RefreshResult{}, err
	}
	fetcher, ok := s.Connectors.Fetcher(src.Type)
	if !ok {
		return RefreshResult{}, ErrNotSynced
	}
	if getter, ok := fetcher.(ItemGetter); ok {
		it, err := getter.Get(ctx, src, item.Spec.ExternalRef.ID)
		if err != nil {
			return RefreshResult{}, fmt.Errorf("fetch %s #%s: %w", src.Name, item.Spec.ExternalRef.ID, err)
		}
		if _, _, err := s.reconcileItem(ctx, src, ns, it, true); err != nil {
			return RefreshResult{}, err
		}
	} else if _, _, err := s.Sync(ctx, src.Name); err != nil {
		return RefreshResult{}, err
	}
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &item); err != nil {
		return RefreshResult{}, err
	}
	out := RefreshResult{Revision: item.Spec.Revision, Latest: item.Spec.Upstream}
	out.Changed = item.Spec.Upstream != nil && item.Spec.Upstream.Revision != "" && item.Spec.Upstream.Revision != item.Spec.Revision
	return out, nil
}

// spec builds the WorkItem spec for a fetched item: the item's content, its external reference, and the source's
// defaults (workflow and repositories).
func (s *Syncer) spec(src Source, ns string, it Item) factoryv1alpha1.WorkItemSpec {
	spec := factoryv1alpha1.WorkItemSpec{
		Title:       it.Title,
		Description: it.Description,
		SourceRef:   factoryv1alpha1.LocalRef{Name: src.Name, Namespace: ns},
		ExternalRef: &factoryv1alpha1.ExternalRef{ID: it.ExternalID, URL: it.URL},
		Revision:    it.Revision,
		Upstream:    upstreamOf(it),
	}
	if src.Defaults.WorkflowRef != "" {
		spec.WorkflowRef = &factoryv1alpha1.LocalRef{Name: src.Defaults.WorkflowRef, Namespace: ns}
	}
	for _, repo := range src.Defaults.RepositoryRefs {
		spec.RepositoryRefs = append(spec.RepositoryRefs, factoryv1alpha1.LocalRef{Name: repo, Namespace: ns})
	}
	return spec
}

// workItemName is the deterministic, DNS-safe name of the WorkItem for a (source, externalId).
func workItemName(sourceName, externalID string) string {
	return sanitizeName(sourceName + "-" + externalID)
}

// sanitizeName lowercases s and replaces every run of characters outside [a-z0-9] with a single '-', trimming the
// edges, so the result is a valid Kubernetes resource name.
func sanitizeName(s string) string {
	var b strings.Builder
	lastDash := false
	for _, c := range strings.ToLower(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "item"
	}
	return out
}

// upstreamOf is the observed upstream state of a fetched item, stamped with the time it was observed.
func upstreamOf(it Item) *factoryv1alpha1.UpstreamState {
	now := metav1.Now()
	up := &factoryv1alpha1.UpstreamState{Revision: it.Revision, ObservedAt: &now}
	if !it.UpdatedAt.IsZero() {
		t := metav1.NewTime(it.UpdatedAt)
		up.UpdatedAt = &t
	}
	return up
}
