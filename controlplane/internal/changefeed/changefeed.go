// Package changefeed turns the manager's informer cache (a Kubernetes watch) into small change notices for the
// console's live updates (ADR-0133 §4). It adds no polling of the API server: it registers event handlers on the
// informers the manager's cache already shares with the controllers.
package changefeed

import (
	"context"
	"sync"

	"k8s.io/apimachinery/pkg/runtime"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// Broadcaster fans change notices out to subscribers. It satisfies ui.EventStream.
type Broadcaster struct {
	// Namespace scopes the feed (rule 9): a notice from another namespace is dropped. Empty means every namespace.
	Namespace string
	mu        sync.Mutex
	subs      map[chan ui.ChangeEvent]struct{}
}

// NewBroadcaster returns an empty broadcaster.
func NewBroadcaster(namespace string) *Broadcaster {
	return &Broadcaster{Namespace: namespace, subs: map[chan ui.ChangeEvent]struct{}{}}
}

// Subscribe registers a buffered subscriber; cancel releases it.
func (b *Broadcaster) Subscribe() (<-chan ui.ChangeEvent, func()) {
	ch := make(chan ui.ChangeEvent, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	return ch, func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			b.mu.Unlock()
		})
	}
}

// Publish delivers a notice to every subscriber without blocking: a full subscriber misses it (notices are hints).
func (b *Broadcaster) Publish(ev ui.ChangeEvent) {
	if b.Namespace != "" && ev.Namespace != b.Namespace {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Kinds are the resources whose changes the console shows: a work item and its children.
func Kinds() []client.Object {
	return []client.Object{
		&factoryv1.WorkItem{}, &factoryv1.AgentRun{}, &factoryv1.Approval{}, &factoryv1.Clarification{},
		&factoryv1.CheckRun{}, &factoryv1.Artifact{}, &factoryv1.Workspace{}, &factoryv1.Feedback{},
		&factoryv1.OutboxMessage{},
	}
}

// Watch registers the broadcaster on the cache's informers for the given kinds. It implements manager.Runnable's
// Start shape through Runnable below.
func (b *Broadcaster) Watch(ctx context.Context, c cache.Informers, scheme *runtime.Scheme, kinds []client.Object) error {
	for _, obj := range kinds {
		// The kind comes from the scheme, so a new watched kind needs no edit here (rule 4).
		gvk, err := apiutil.GVKForObject(obj, scheme)
		if err != nil {
			return err
		}
		kind := gvk.Kind
		inf, err := c.GetInformer(ctx, obj)
		if err != nil {
			return err
		}
		h := func(typ string) func(any) {
			return func(o any) {
				if ev, ok := notice(typ, kind, o); ok {
					b.Publish(ev)
				}
			}
		}
		if _, err := inf.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
			AddFunc:    h("added"),
			UpdateFunc: func(_, n any) { h("modified")(n) },
			DeleteFunc: h("deleted"),
		}); err != nil {
			return err
		}
	}
	return nil
}

// Runnable adapts Watch to a manager runnable: it registers the handlers once the manager starts, then waits.
type Runnable struct {
	Broadcaster *Broadcaster
	Cache       cache.Informers
	Scheme      *runtime.Scheme
}

// Start registers the handlers and blocks until the manager stops.
func (r *Runnable) Start(ctx context.Context) error {
	if err := r.Broadcaster.Watch(ctx, r.Cache, r.Scheme, Kinds()); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

// notice projects an object to a change notice: its kind, name, namespace and the work item it belongs to (the item
// itself, or its WorkItem owner). Nothing else leaves the cache.
func notice(typ, kind string, o any) (ui.ChangeEvent, bool) {
	if tomb, ok := o.(toolscache.DeletedFinalStateUnknown); ok {
		o = tomb.Obj
	}
	obj, ok := o.(client.Object)
	if !ok {
		return ui.ChangeEvent{}, false
	}
	ev := ui.ChangeEvent{Type: typ, Kind: kind, Name: obj.GetName(), Namespace: obj.GetNamespace()}
	if kind == "WorkItem" {
		ev.Item = obj.GetName()
	} else {
		for _, ref := range obj.GetOwnerReferences() {
			if ref.Kind == "WorkItem" {
				ev.Item = ref.Name
				break
			}
		}
	}
	return ev, true
}
