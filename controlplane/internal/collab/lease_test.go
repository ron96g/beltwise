// AC-M45-11: the per-item ownership Lease excludes a concurrent holder and releases cleanly.
package collab

import (
	"context"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestLeaseLockerExcludesConcurrentHolders(t *testing.T) {
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).Build()
	lock := &LeaseLocker{Client: c, WaitFor: 100 * time.Millisecond}
	release, err := lock.Acquire(context.Background(), "default", "item-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.Acquire(context.Background(), "default", "item-1"); err == nil {
		t.Fatalf("a second holder acquired the item's collaboration lease")
	}
	release()
	release2, err := lock.Acquire(context.Background(), "default", "item-1")
	if err != nil {
		t.Fatalf("the lease was not released: %v", err)
	}
	release2()
}
