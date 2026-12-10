package controller

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// The backoff grows as 1s·2^attempts and is capped at 15m (ADR-0104 §2).
func TestDeliveryBackoff(t *testing.T) {
	cases := map[int32]time.Duration{
		1: 2 * time.Second,
		2: 4 * time.Second,
		4: 16 * time.Second,
		8: 256 * time.Second,
	}
	for attempts, want := range cases {
		if got := deliveryBackoff(attempts); got != want {
			t.Fatalf("deliveryBackoff(%d) = %s, want %s", attempts, got, want)
		}
	}
	if got := deliveryBackoff(30); got != maxDeliveryBackoff {
		t.Fatalf("deliveryBackoff(30) = %s, want the %s cap", got, maxDeliveryBackoff)
	}
}

// blockingHandler blocks in Deliver until released, so a test can observe the in-flight phase.
type blockingHandler struct {
	entered chan struct{}
	release chan struct{}
}

func (h *blockingHandler) Action() string { return "comment" }

func (h *blockingHandler) Deliver(context.Context, outbox.Delivery) (json.RawMessage, error) {
	close(h.entered)
	<-h.release
	return json.RawMessage(`{"ok":true}`), nil
}

// The phase is Delivering while the handler is in flight (a crash mid-delivery is visible and not terminal), then
// Delivered on success (ADR-0104 §1, rule 6).
func TestOutboxPhaseIsDeliveringWhileInFlight(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = factoryv1alpha1.AddToScheme(scheme)

	msg := &factoryv1alpha1.OutboxMessage{
		ObjectMeta: metav1.ObjectMeta{Name: "m1", Namespace: "default"},
		Spec:       factoryv1alpha1.OutboxMessageSpec{Action: "comment"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(msg).
		WithStatusSubresource(&factoryv1alpha1.OutboxMessage{}).
		Build()

	h := &blockingHandler{entered: make(chan struct{}), release: make(chan struct{})}
	reg := outbox.NewRegistry()
	reg.Register(h)
	r := &OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: reg}

	key := types.NamespacedName{Name: "m1", Namespace: "default"}
	done := make(chan error, 1)
	go func() {
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key})
		done <- err
	}()

	<-h.entered // the handler is in flight; the status must already say Delivering
	var got factoryv1alpha1.OutboxMessage
	if err := c.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != factoryv1alpha1.OutboxDelivering {
		t.Fatalf("phase while the handler is in flight = %q, want Delivering", got.Status.Phase)
	}

	close(h.release)
	if err := <-done; err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if err := c.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != factoryv1alpha1.OutboxDelivered {
		t.Fatalf("phase after delivery = %q, want Delivered", got.Status.Phase)
	}
}
