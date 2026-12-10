// Acceptance test for M39 — a readable item detail (ADR-0190): the UI API marks the design types the Plan & Design tab
// shows. Registry: acceptance/criteria.yaml (AC-M39-2).
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/artifact"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AC-M39-2: the item detail exposes `exportDesign` for a type flagged `export.design`, and omits it for any other.
func TestAC_M39_2_ItemDetailMarksDesignTypes(t *testing.T) {
	scheme := testScheme(t)
	run := planRun("run-1", "plan")
	run.Spec.Outputs = []string{"implementation-plan", "pr-review-report"}
	item := planItem("item-1")
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), artifactTypeResource(t, "pr-review-report"), item, run)
	ctx := context.Background()
	if _, err := artifact.Record(ctx, c, item, run, "pr-review-report", `{"verdict":"accepted"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := artifact.Record(ctx, c, item, run, "implementation-plan", `{"summary":"s","risks":"r","decisions":[]}`); err != nil {
		t.Fatal(err)
	}
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", ArtifactTypes: artifactResolver(c)})
	code, body := uiGet(t, base, "/api/v1/workitems/item-1")
	if code != http.StatusOK {
		t.Fatalf("detail = %d", code)
	}
	var d ui.ItemDetail
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if !d.ArtifactTypes["implementation-plan"].ExportDesign {
		t.Fatalf("implementation-plan not marked as design: %+v", d.ArtifactTypes)
	}
	if d.ArtifactTypes["pr-review-report"].ExportDesign {
		t.Fatal("pr-review-report marked as design")
	}
}
