package acceptance

import (
	"context"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/watch"
)

// mergedWatcher reports the item's pull request merged at once: a flow that only proves the stages before the feedback
// loop ends Done.
type mergedWatcher struct{}

func (mergedWatcher) Observe(context.Context, *factoryv1.WorkItem, *factoryv1.GateSpec) (watch.Observation, error) {
	return watch.Observation{Outcome: "merged", Message: "pull request merged"}, nil
}

func mergedWatchers() *watch.Registry {
	r := watch.NewRegistry()
	r.Register(gate.TypePullRequestFeedback, mergedWatcher{})
	return r
}

// doneOrPublishing holds when the item finished its workflow: Done, or — while a publication it enqueued is still
// undelivered — Waiting for it (an item is never Done before its publications are delivered, ADR-0161 §7).
func doneOrPublishing(i *factoryv1.WorkItem) bool {
	return i.Status.Phase == "Done" || (i.Status.Phase == "Waiting" && strings.HasPrefix(i.Status.Message, "waiting for publication"))
}
