// Package ownership is the accountability seam for a WorkItem (ADR-0220 §2): one human owner recorded as a typed
// principal snapshot on the item. Claim, assignment and transfer are explicit, authorized (by the caller's
// SubjectAccessReview on the item), optimistic-locked and audited; ownership is never a Kubernetes ownerReference and
// grants neither namespace access nor a gate-approver role.
package ownership

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
)

// Audit annotations the ownership command sets so the WorkItem controller records the change in status.ownerHistory
// with its actor (controllers write status; handlers write spec).
const (
	ChangedByAnnotation = "factory.ai-dlc.io/owner-changed-by"
	ActionAnnotation    = "factory.ai-dlc.io/owner-action"
	// AuditAnnotation queues the audited ownership changes the controller folds into status.ownerHistory (the
	// controller clears it; it is the spec-write → status-write bridge, bounded to the newest entries).
	AuditAnnotation = "factory.ai-dlc.io/owner-audit"
	// RequestIDAnnotation stores the last owner command's idempotency key, so replaying a request is a no-op.
	RequestIDAnnotation = "factory.ai-dlc.io/owner-request-id"
	// maxAuditEntries bounds the pending audit queue carried on the annotation.
	maxAuditEntries = 20
)

// ChangeOwner implements the UI listener's OwnerCommands port (the adapter lives in the composition root).
func (s *Store) ChangeOwner(ctx context.Context, namespace, name, action string, target *factoryv1.PrincipalSnapshot, resourceVersion, requestID string, actor auth.Principal) (*factoryv1.WorkItem, error) {
	return s.Change(ctx, namespace, name, Command{Action: action, Target: target, ResourceVersion: resourceVersion, RequestID: requestID, Actor: actor})
}

// Store performs ownership commands on WorkItems. It shares the process-wide collab.Mutex with gate decisions, so a
// concurrent owner transfer and a decision are serialized.
type Store struct {
	Client client.Client
	// Events records an Event per ownership change; nil records none.
	Events record.EventRecorder
	// Lock serializes with gate decisions; nil means no shared lock.
	Lock *collab.Mutex
	// Now stamps the audit entry; nil means time.Now.
	Now func() time.Time
	// Reader is the uncached fresh reader; defaults to Client in tests.
	Reader client.Reader
	// Leases is the cross-process guard serializing owner transfers (optional in tests).
	Leases *collab.LeaseLocker
}

func (s *Store) reader() client.Reader {
	if s.Reader != nil {
		return s.Reader
	}
	return s.Client
}

// Command is one ownership change request.
type Command struct {
	Action string // claim, assign or transfer
	// Target is the principal to assign/transfer to; claim ignores it (the caller claims for themselves).
	Target *factoryv1.PrincipalSnapshot
	// ResourceVersion, when provided, must match the item's current resourceVersion (optimistic lock).
	ResourceVersion string
	// RequestID is an optional idempotency key: replaying the same request returns the current item unchanged.
	RequestID string
	// Actor is the authenticated principal making the change.
	Actor auth.Principal
}

// Change applies a claim, assignment or transfer and returns the updated item.
func (s *Store) Change(ctx context.Context, namespace, name string, cmd Command) (*factoryv1.WorkItem, error) {
	actor := cmd.Actor.Snapshot()
	if !auth.IsHuman(actor) {
		return nil, fmt.Errorf("only an authenticated human can change ownership: %w", collab.ErrForbidden)
	}
	if s.Lock != nil {
		s.Lock.Lock()
		defer s.Lock.Unlock()
	}
	if s.Leases != nil {
		release, err := s.Leases.Acquire(ctx, namespace, name)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	for attempt := 0; attempt < 6; attempt++ {
		var item factoryv1.WorkItem
		if err := s.reader().Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &item); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, fmt.Errorf("work item %q: %w", name, collab.ErrNotFound)
			}
			return nil, err
		}
		if cmd.RequestID != "" && item.Annotations[RequestIDAnnotation] == cmd.RequestID {
			return &item, nil
		}
		if cmd.ResourceVersion != "" && cmd.ResourceVersion != item.ResourceVersion {
			return nil, fmt.Errorf("the item changed concurrently (resourceVersion %s != %s), reload and retry: %w",
				cmd.ResourceVersion, item.ResourceVersion, collab.ErrConflict)
		}
		from := item.Spec.Owner
		var to factoryv1.PrincipalSnapshot
		switch cmd.Action {
		case "claim":
			if from != nil {
				return nil, fmt.Errorf("the item already has an owner (%s); use transfer: %w", ownerName(from), collab.ErrConflict)
			}
			to = actor
		case "assign":
			if from != nil {
				return nil, fmt.Errorf("the item already has an owner (%s); use transfer: %w", ownerName(from), collab.ErrConflict)
			}
			if cmd.Target == nil || !auth.IsHuman(*cmd.Target) {
				return nil, fmt.Errorf("assign needs a human target principal {issuer, subject}: %w", collab.ErrInvalid)
			}
			to = *cmd.Target
		case "transfer":
			if from == nil {
				return nil, fmt.Errorf("the item is unassigned; claim it or assign it first: %w", collab.ErrConflict)
			}
			if cmd.Target == nil || !auth.IsHuman(*cmd.Target) {
				return nil, fmt.Errorf("transfer needs a human target principal {issuer, subject}: %w", collab.ErrInvalid)
			}
			if from.Issuer == cmd.Target.Issuer && from.Subject == cmd.Target.Subject {
				return nil, fmt.Errorf("the target is already the owner: %w", collab.ErrConflict)
			}
			to = *cmd.Target
		default:
			return nil, fmt.Errorf("action must be claim, assign or transfer: %w", collab.ErrInvalid)
		}
		base := item.DeepCopy()
		item.Spec.Owner = &to
		if item.Annotations == nil {
			item.Annotations = map[string]string{}
		}
		item.Annotations[ChangedByAnnotation] = cmd.Actor.AuditName()
		item.Annotations[ActionAnnotation] = cmd.Action
		if cmd.RequestID != "" {
			item.Annotations[RequestIDAnnotation] = cmd.RequestID
		}
		now := time.Now
		if s.Now != nil {
			now = s.Now
		}
		var audit []factoryv1.OwnershipChange
		if raw := item.Annotations[AuditAnnotation]; raw != "" {
			_ = json.Unmarshal([]byte(raw), &audit)
		}
		audit = append(audit, factoryv1.OwnershipChange{
			Action: cmd.Action, From: from, To: to, Actor: cmd.Actor.AuditName(), At: metav1.NewTime(now().UTC()),
		})
		if len(audit) > maxAuditEntries {
			audit = audit[len(audit)-maxAuditEntries:]
		}
		if b, err := json.Marshal(audit); err == nil {
			item.Annotations[AuditAnnotation] = string(b)
		}
		if err := s.Client.Patch(ctx, &item, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
			if apierrors.IsConflict(err) {
				// A concurrent status write or another optimistic change: retry on a fresh item (still under the Lease).
				continue
			}
			return nil, err
		}
		if s.Events != nil {
			s.Events.Eventf(&item, corev1.EventTypeNormal, "OwnerChanged", "%s: %s → %s (by %s)",
				cmd.Action, ownerName(from), ownerName(&to), cmd.Actor.AuditName())
		}
		return &item, nil
	}
	return nil, fmt.Errorf("the item changed concurrently repeatedly, reload and retry: %w", collab.ErrConflict)
}

func ownerName(p *factoryv1.PrincipalSnapshot) string {
	if p == nil {
		return "unassigned"
	}
	if p.Email != "" {
		return p.Email
	}
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Subject
}
