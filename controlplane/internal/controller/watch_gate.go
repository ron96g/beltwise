package controller

import (
	"context"
	"fmt"
	"time"

	"k8s.io/apimachinery/pkg/api/equality"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	redactpkg "github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// phaseWaiting is an item waiting on something outside the factory (a watch gate, ADR-0161).
const phaseWaiting factoryv1.WorkItemPhase = "Waiting"

// reconcileWatch applies a `watch` gate (ADR-0161): the gate type's registered watcher observes the external state; no
// outcome keeps the item Waiting and re-checks it after WatchInterval, an outcome routes through the gate's routes (a
// `close` route ends the item as Closed). What the watcher recorded on the status is written together with the routing
// decision, so the same observation never routes twice (rule 6).
func (r *WorkItemReconciler) reconcileWatch(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage) (ctrl.Result, error) {
	watcher, ok := r.Watchers.Get(stage.Gate.Type)
	if !ok {
		return r.fail(ctx, item, fmt.Errorf("gate %q of stage %q has no registered watcher", stage.Gate.Type, stage.Name))
	}
	before := item.Status.DeepCopy()
	obs, err := watcher.Observe(ctx, item, stage.Gate)
	if err != nil {
		// A failed observation (the source is unreachable) is transient: the item keeps waiting and says why. A forge's
		// error may echo request details, so it is redacted before it reaches the status.
		obs.Outcome, obs.Message = "", "watching: "+redactpkg.String(err.Error())
	}
	if obs.Outcome == "" {
		item.Status.Phase = phaseWaiting
		item.Status.Message = obs.Message
		// Nothing changed: no status write (a periodic re-check must not churn the resource).
		after := r.watchInterval()
		if obs.RequeueAfter > 0 && obs.RequeueAfter < after {
			after = obs.RequeueAfter
		}
		if equality.Semantic.DeepEqual(before, &item.Status) {
			return ctrl.Result{RequeueAfter: after}, nil
		}
		if _, err := r.updateStatus(ctx, item); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: after}, nil
	}
	if compiled.Closes(stage.Name, obs.Outcome) {
		item.Status.Phase = phaseClosed
		item.Status.Message = obs.Message
		return r.updateStatus(ctx, item)
	}
	next, end := compiled.Route(stage.Name, obs.Outcome)
	if end || next == "" {
		return r.finish(ctx, item, obs.Message)
	}
	return r.enterStage(ctx, item, next, obs.Outcome)
}

func (r *WorkItemReconciler) watchInterval() time.Duration {
	if r.WatchInterval > 0 {
		return r.WatchInterval
	}
	return 2 * time.Minute
}
