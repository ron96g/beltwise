package collab

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete

// LeaseLocker serializes ownership transfers on one item ACROSS processes using a Kubernetes Lease (AGENTS.md rule 6:
// cross-process coordination uses Lease). The in-process Mutex still serializes goroutines cheaply; the Lease is the
// cross-process guard an ownership transfer must acquire before reading and committing. Gate decisions do not take
// this Lease: they share the in-process mutex and use optimistic locking (resourceVersion). The Lease is never held
// across a human wait.
type LeaseLocker struct {
	Client client.Client
	// TTL bounds a crashed holder's lease (seconds); zero uses 15s. Acquisitions wait at most WaitFor (default 2s).
	TTL     time.Duration
	WaitFor time.Duration
	Now     func() time.Time
}

func (l *LeaseLocker) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

// LeaseName is the deterministic (valid DNS) Lease name for an item's ownership lock.
func LeaseName(item string) string {
	sum := sha256.Sum256([]byte(item))
	return "sf-collab-" + hex.EncodeToString(sum[:])[:16]
}

// Acquire takes the item's ownership Lease, returning a release func. It fails with ErrConflict when another holder
// keeps the lease past the wait bound.
func (l *LeaseLocker) Acquire(ctx context.Context, namespace, item string) (func(), error) {
	if l == nil || l.Client == nil {
		return func() {}, nil
	}
	ttl := int32(15)
	if l.TTL > 0 {
		ttl = int32(l.TTL.Seconds())
		if ttl < 1 {
			ttl = 1
		}
	}
	wait := l.WaitFor
	if wait <= 0 {
		wait = 2 * time.Second
	}
	token := randomHex(8)
	name := LeaseName(item)
	deadline := time.Now().Add(wait)
	for {
		now := metav1.NewMicroTime(l.now().UTC())
		var lease coordinationv1.Lease
		err := l.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &lease)
		switch {
		case apierrors.IsNotFound(err):
			lease = coordinationv1.Lease{
				ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
				Spec: coordinationv1.LeaseSpec{
					HolderIdentity: &token, LeaseDurationSeconds: &ttl, AcquireTime: &now, RenewTime: &now,
				},
			}
			err = l.Client.Create(ctx, &lease)
			if err == nil {
				return l.releaseFunc(namespace, name, token), nil
			}
			if !apierrors.IsAlreadyExists(err) {
				return nil, err
			}
		case err != nil:
			return nil, err
		default:
			expired := false
			if lease.Spec.RenewTime == nil || lease.Spec.LeaseDurationSeconds == nil {
				expired = true
			} else {
				expiry := lease.Spec.RenewTime.Time.Add(time.Duration(*lease.Spec.LeaseDurationSeconds) * time.Second)
				expired = !l.now().Before(expiry)
			}
			if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity == "" || expired {
				base := lease.DeepCopy()
				lease.Spec.HolderIdentity = &token
				lease.Spec.LeaseDurationSeconds = &ttl
				lease.Spec.AcquireTime = &now
				lease.Spec.RenewTime = &now
				if err := l.Client.Patch(ctx, &lease, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err == nil {
					return l.releaseFunc(namespace, name, token), nil
				}
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("the item's ownership lease is held by another transfer: %w", ErrConflict)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func (l *LeaseLocker) releaseFunc(namespace, name, token string) func() {
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		var lease coordinationv1.Lease
		if err := l.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &lease); err != nil {
			return
		}
		if lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity != token {
			return
		}
		empty := ""
		base := lease.DeepCopy()
		lease.Spec.HolderIdentity = &empty
		lease.Spec.RenewTime = nil
		_ = l.Client.Patch(ctx, &lease, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{}))
	}
}
