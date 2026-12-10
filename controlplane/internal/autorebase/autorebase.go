// Package autorebase decides when a pull request review item is re-reviewed at its source's new head without a human
// click (ADR-0211). The decision is pure; the WorkItem auto-rebase reconciler gathers the facts and acts through the
// same Rebaser port as the console's "Re-review at latest" (ADR-0141 §3).
package autorebase

import (
	"context"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// DefaultSettle is the quiet period when the repository declares none — the feedback watcher's (ADR-0164 §2).
const DefaultSettle = 2 * time.Minute

// Rebaser re-pins an item at revision and restarts it from its first stage, refusing (an error) when the item's
// upstream is no longer that revision or a publication is in flight. restart.Rebaser implements it.
type Rebaser interface {
	RebaseTo(ctx context.Context, namespace, name, revision, restartID, reason string) error
}

// Facts are what the decision reads, gathered by the reconciler from the item and its children.
type Facts struct {
	// Enabled: every repository of the item opts in (Repository.spec.pullRequests.review.autoRebase).
	Enabled bool
	Settle  time.Duration
	Item    *factoryv1.WorkItem
	// InFlight names a publication of the item still being delivered; Posted is set once one was delivered (the
	// review is out — P2's follow-up watcher handles new commits from then on).
	InFlight string
	Posted   bool
	// Approved names a live approved Approval of the item: the verdict is decided and about to be posted.
	Approved string
	Now      time.Time
}

// Decision is what to do now: Act, or wait Wait and look again (0: nothing to wait for).
type Decision struct {
	Act  bool
	Wait time.Duration
	Why  string
}

// Decide says whether the item is re-reviewed at its upstream head now.
func Decide(f Facts) Decision {
	item := f.Item
	up := item.Spec.Upstream
	// The branches without a Wait need no requeue: each state is terminal (opt-out, Done/Closed/Failed, posted,
	// decided) or ends with a WorkItem spec change — a sync recording a new head, a restart, a repository opt-in
	// re-evaluated on the item's next spec change — that triggers the next reconcile. An in-flight publication ends in
	// posted (terminal) or failed (the item blocks; a human acts on its spec).
	switch {
	case !f.Enabled:
		return Decision{Why: "auto re-review is off for the repository"}
	case item.Spec.ExternalRef == nil || up == nil || up.Revision == "" || item.Spec.Revision == "":
		return Decision{Why: "not a pinned pull request item"}
	case up.Revision == item.Spec.Revision:
		return Decision{Why: "at the latest revision"}
	case terminal(item.Status.Phase):
		return Decision{Why: "the item is " + string(item.Status.Phase)}
	case f.Posted:
		return Decision{Why: "the review was posted; new commits are the follow-up watcher's"}
	case f.Approved != "":
		return Decision{Why: "the verdict is decided (" + f.Approved + ")"}
	case f.InFlight != "":
		return Decision{Why: "publication " + f.InFlight + " is in flight"}
	case item.Spec.Restart != nil && item.Spec.Restart.ID != item.Status.RestartHandled:
		return Decision{Wait: 5 * time.Second, Why: "a restart is pending"}
	}
	settle := f.Settle
	if settle <= 0 {
		settle = DefaultSettle
	}
	if since := headSince(up); !since.IsZero() {
		if left := since.Add(settle).Sub(f.Now); left > 0 {
			return Decision{Wait: left, Why: "the new head is settling"}
		}
	}
	return Decision{Act: true, Why: Reason(up.Revision)}
}

// RestartID is the deterministic restart id of the re-review at head: one restart per head, however often reconciled.
func RestartID(head string) string {
	if len(head) > 12 {
		head = head[:12]
	}
	return "rebase-" + head
}

// Reason is the item message of an automatic re-review.
func Reason(head string) string {
	if len(head) > 7 {
		head = head[:7]
	}
	return "re-reviewing at " + head + ": the pull request moved"
}

// headSince is when the source last changed the item (spec.upstream.updatedAt), falling back to the factory's
// observation when the source reports no time. ObservedAt alone is not used when updatedAt exists: every refresh
// stamps it ("last checked"), which would restart the window without the head moving.
func headSince(up *factoryv1.UpstreamState) time.Time {
	if up.UpdatedAt != nil {
		return up.UpdatedAt.Time
	}
	if up.ObservedAt != nil {
		return up.ObservedAt.Time
	}
	return time.Time{}
}

func terminal(phase factoryv1.WorkItemPhase) bool {
	return phase == factoryv1.WorkItemDone || phase == factoryv1.WorkItemClosed || phase == factoryv1.WorkItemFailed
}
