// Acceptance test: real work-item names are long, so every name the factory derives from them is longer than a label
// value may be (63 bytes). The shared test client validates labels and names like the API server does, and this test
// runs an item with a realistic long name through runs, artifacts, a passage ask, a draft note and a step restart.

package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// longItemName is the live item that exposed the problem: its derived run names exceed 63 bytes.
const longItemName = "spectre-must-only-cache-and-watch-its-ow-moiqe"

// AC-M29-10: an item with a long name flows end to end: no label holds a derived name, so nothing is rejected.
func TestAC_M29_10_LongItemNamesFitKubernetesLimits(t *testing.T) {
	rig := newStepRigFor(t, longItemName)
	rig.drive(atVerdict)

	research := stepRuns(t, rig.c, "research")
	if len(research) != 1 || len(research[0].Name) <= 63 {
		t.Fatalf("want one research run with a name longer than 63 bytes, got %d", len(research))
	}

	base := uiServer(t, feedbackHandler(rig.c, nil))
	ask, _ := json.Marshal(map[string]string{"workItem": longItemName, "run": research[0].Name, "via": "popover",
		"quote": "The manager caches every namespace.", "question": "Why?"})
	if code, out := uiPostJSON(t, base, "/api/v1/explanations", string(ask)); code != http.StatusOK {
		t.Fatalf("ask about a run of a long-named item = %d %s", code, out)
	}

	var artifacts factoryv1.ArtifactList
	if err := rig.c.List(context.Background(), &artifacts, client.InNamespace("default")); err != nil || len(artifacts.Items) == 0 {
		t.Fatalf("artifacts: %v (%d)", err, len(artifacts.Items))
	}
	if code, fb := postDraft(t, base, longItemName, artifacts.Items[0].Name, "Notes", "a note"); code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("draft note on a long-named item = %d %+v", code, fb)
	}

	item := getItem(t, rig.c, longItemName)
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "long-1", Stage: "analyze", Step: "explain"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, rig.wi, longItemName)
	if got := getItem(t, rig.c, longItemName); got.Status.RestartHandled != "long-1" {
		t.Fatalf("restart of a long-named item not handled: %+v", got.Status)
	}
}
