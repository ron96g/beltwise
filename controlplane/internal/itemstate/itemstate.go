// Package itemstate classifies a WorkItem's children for decisions that must not race a human or a delivery: whether
// a publication of the item is in flight or delivered, and whether a live Approval of it is approved. It is shared by
// the console's re-review (restart.Rebaser) and the automatic re-review (ADR-0211), so both refuse on the same facts.
package itemstate

import (
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Publications classifies the item's outbound publications (outbox actions publish*): the name of one still pending
// or being delivered, and whether any was delivered.
func Publications(item *factoryv1.WorkItem, msgs []factoryv1.OutboxMessage) (inFlight string, posted bool) {
	for _, m := range msgs {
		if !ownedBy(m.OwnerReferences, item.Name) || !strings.HasPrefix(m.Spec.Action, "publish") {
			continue
		}
		switch m.Status.Phase {
		case factoryv1.OutboxDelivered:
			posted = true
		case factoryv1.OutboxFailed:
		default:
			if inFlight == "" {
				inFlight = m.Name
			}
		}
	}
	return inFlight, posted
}

// ApprovedVerdict names a live (not superseded) Approval of the item whose decision is approve, or "".
func ApprovedVerdict(item *factoryv1.WorkItem, approvals []factoryv1.Approval) string {
	for _, a := range approvals {
		if a.Spec.WorkItemRef.Name == item.Name && !factoryv1.IsSuperseded(a.Labels) &&
			a.Status.Phase != factoryv1.ApprovalSuperseded && a.Spec.Decision == factoryv1.ApprovalDecisionApprove {
			return a.Name
		}
	}
	return ""
}

func ownedBy(refs []metav1.OwnerReference, name string) bool {
	for _, o := range refs {
		if o.Kind == "WorkItem" && o.Name == name {
			return true
		}
	}
	return false
}
