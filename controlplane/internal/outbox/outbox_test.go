package outbox

import (
	"context"
	"encoding/json"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

// StoreOutbox creates the OutboxMessage named after the key and treats a duplicate as success.
func TestStoreOutboxIsIdempotent(t *testing.T) {
	scheme := testScheme(t)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	store := &StoreOutbox{Client: c}
	payload := json.RawMessage(`{"body":"hello"}`)

	msg := Message{Key: "item-1-questions", Namespace: "default", Source: "github-issues", ExternalID: "42", Action: "comment", Payload: payload}
	if err := store.Enqueue(context.Background(), msg); err != nil {
		t.Fatalf("first enqueue: %v", err)
	}
	if err := store.Enqueue(context.Background(), msg); err != nil {
		t.Fatalf("duplicate enqueue should be a no-op, got: %v", err)
	}

	var got factoryv1alpha1.OutboxMessage
	if err := c.Get(context.Background(), types.NamespacedName{Name: "item-1-questions", Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Action != "comment" || got.Spec.ExternalID != "42" {
		t.Fatalf("spec = %+v, want action comment externalId 42", got.Spec)
	}
	if got.Spec.SourceRef == nil || got.Spec.SourceRef.Name != "github-issues" {
		t.Fatalf("sourceRef = %+v, want github-issues", got.Spec.SourceRef)
	}
	if string(got.Spec.Payload.Raw) != string(payload) {
		t.Fatalf("payload = %s, want %s", got.Spec.Payload.Raw, payload)
	}
	if got.Labels[LabelAction] != "comment" || got.Labels[LabelSource] != "github-issues" {
		t.Fatalf("labels = %v, want the action and source labels", got.Labels)
	}

	var list factoryv1alpha1.OutboxMessageList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("messages = %d, want exactly 1 (enqueue is idempotent)", len(list.Items))
	}
}

// The registry resolves a handler by action and rejects a duplicate.
func TestRegistryRegisterAndGet(t *testing.T) {
	reg := NewRegistry()
	h := &RecordingHandler{ActionName: "comment"}
	reg.Register(h)

	got, ok := reg.Get("comment")
	if !ok || got != h {
		t.Fatalf("Get(comment) = %v, %v; want the registered handler", got, ok)
	}
	if _, ok := reg.Get("missing"); ok {
		t.Fatalf("Get(missing) reported a handler")
	}

	defer func() {
		if recover() == nil {
			t.Fatalf("registering a duplicate action did not panic")
		}
	}()
	reg.Register(&RecordingHandler{ActionName: "comment"})
}

// The fake outbox is idempotent by key and records deliveries through a recording handler.
func TestFakeAndRecordingHandler(t *testing.T) {
	f := NewFake()
	ctx := context.Background()
	m := Message{Key: "k1", Namespace: "default", Action: "comment"}
	if err := f.Enqueue(ctx, m); err != nil {
		t.Fatal(err)
	}
	if err := f.Enqueue(ctx, m); err != nil {
		t.Fatal(err)
	}
	if msgs := f.Messages(); len(msgs) != 1 {
		t.Fatalf("fake messages = %d, want 1", len(msgs))
	}

	h := &RecordingHandler{ActionName: "comment", Result: json.RawMessage(`{"url":"x"}`)}
	res, err := h.Deliver(ctx, Delivery{Action: "comment", ExternalID: "42"})
	if err != nil {
		t.Fatal(err)
	}
	if string(res) != `{"url":"x"}` {
		t.Fatalf("result = %s", res)
	}
	if ds := h.Deliveries(); len(ds) != 1 || ds[0].ExternalID != "42" {
		t.Fatalf("deliveries = %+v, want one for #42", ds)
	}
}
