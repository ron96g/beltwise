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
		_, c, u, err := s.reconcileItem(ctx, src, ns, it, false, true)
		if err != nil {
			return created, updated, err
		}
		created += c
		updated += u
	}
	return created, updated, nil
}

// reconcileItem creates or updates one item's WorkItem (ADR-0104 §4, ADR-0141 §1) and returns the object the write
// observed (with the server's current resourceVersion). On create the item is pinned at the fetched revision. On a
// re-sync the title and description follow the source, and the observed upstream state (the latest revision and update
// time) is recorded in spec.upstream — but spec.revision never moves: a running review keeps the commit it was pinned
// to until a human re-reviews at the latest revision. touch also refreshes the observed time when nothing changed (an
// explicit per-item refresh); a plain sync writes only on a change, so polling makes no churn.
func (s *Syncer) reconcileItem(ctx context.Context, src Source, ns string, it Item, touch, create bool) (*factoryv1alpha1.WorkItem, int, int, error) {
	name := workItemName(src.Name, it.ExternalID)
	desired := s.spec(src, ns, it)
	var existing factoryv1alpha1.WorkItem
	getErr := s.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &existing)
	switch {
	case apierrors.IsNotFound(getErr):
		if !create {
			// A per-item refresh is update-only: the item disappeared after Refresh's first read, so fail as not
			// found rather than recreating it (ADR-0186 §2).
			return nil, 0, 0, apierrors.NewNotFound(factoryv1alpha1.GroupVersion.WithResource("workitems").GroupResource(), name)
		}
		item := &factoryv1alpha1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Spec: desired}
		if err := s.Client.Create(ctx, item); err != nil {
			if apierrors.IsAlreadyExists(err) {
				return nil, 0, 0, nil // a concurrent sync won; enqueuing is idempotent
			}
			return nil, 0, 0, err
		}
		return item, 1, 0, nil
	case getErr != nil:
		return nil, 0, 0, getErr
	}
	contentChanged := existing.Spec.Title != desired.Title || existing.Spec.Description != desired.Description
	upstreamChanged := !sameUpstream(existing.Spec.Upstream, desired.Upstream)
	if !contentChanged && !upstreamChanged && !touch {
		return &existing, 0, 0, nil // unchanged: a re-sync is a no-op
	}
	existing.Spec.Title = desired.Title
	existing.Spec.Description = desired.Description
	existing.Spec.Upstream = desired.Upstream
	if err := s.Client.Update(ctx, &existing); err != nil {
		return nil, 0, 0, err
	}
	return &existing, 0, 1, nil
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
	// Item is the WorkItem as written by the refresh, with its current resourceVersion, so a re-pin can patch from
	// the observed object rather than a possibly lagging cached read (ADR-0186 §1).
	Item *factoryv1alpha1.WorkItem
}

// ErrNotSynced reports an item that has no source to refresh from (a manual item).
var ErrNotSynced = fmt.Errorf("the item was not synced from a source")

// ErrSourceUnavailable reports an item whose source definition could not be resolved (e.g. a deleted Source). It is
// an upstream failure, never a missing WorkItem (ADR-0186 §2).
var ErrSourceUnavailable = fmt.Errorf("the item's source could not be resolved")

// ErrNotListed reports a per-item refresh through a source fetch that did not list the item: it must fail closed
// rather than leave a stored upstream state in place (ADR-0186 §2).
var ErrNotListed = fmt.Errorf("the source no longer lists the item")

// Refresh re-fetches one item from its source (ADR-0141 §2): through the connector's ItemGetter when it has one, else
// by fetching the source's items for it. It records the observed upstream state and never moves spec.revision. It
// returns the WorkItem the refresh wrote, with its current resourceVersion. A per-item refresh is update-only: an item
// that disappears during the fetch is reported not found, never recreated.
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
		return RefreshResult{}, fmt.Errorf("%w: %v", ErrSourceUnavailable, err)
	}
	fetcher, ok := s.Connectors.Fetcher(src.Type)
	if !ok {
		return RefreshResult{}, ErrNotSynced
	}
	var observed *factoryv1alpha1.WorkItem
	if getter, ok := fetcher.(ItemGetter); ok {
		it, err := getter.Get(ctx, src, item.Spec.ExternalRef.ID)
		if err != nil {
			return RefreshResult{}, fmt.Errorf("fetch %s #%s: %w", src.Name, item.Spec.ExternalRef.ID, err)
		}
		observed, _, _, err = s.reconcileItem(ctx, src, ns, it, true, false)
		if err != nil {
			return RefreshResult{}, err
		}
	} else {
		// A connector without ItemGetter has no per-item read: fetch the source's items and refresh the one for this
		// WorkItem. A fetch that does not list it (or a reconcile that wrote nothing) must fail closed rather than
		// leave the stored upstream revision in place to be re-pinned.
		items, err := fetcher.Fetch(ctx, src)
		if err != nil {
			return RefreshResult{}, fmt.Errorf("fetch %q: %w", src.Name, err)
		}
		found := false
		for _, it := range items {
			if it.ExternalID != item.Spec.ExternalRef.ID {
				continue
			}
			found = true
			if observed, _, _, err = s.reconcileItem(ctx, src, ns, it, true, false); err != nil {
				return RefreshResult{}, err
			}
			break
		}
		if !found {
			return RefreshResult{}, fmt.Errorf("source %q no longer lists item %q: %w", src.Name, item.Spec.ExternalRef.ID, ErrNotListed)
		}
	}
	if observed == nil {
		return RefreshResult{}, fmt.Errorf("the refresh did not observe the item: %w", ErrNotListed)
	}
	out := RefreshResult{Revision: observed.Spec.Revision, Latest: observed.Spec.Upstream, Item: observed}
	out.Changed = observed.Spec.Upstream != nil && observed.Spec.Upstream.Revision != "" && observed.Spec.Upstream.Revision != observed.Spec.Revision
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
