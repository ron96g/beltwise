// Acceptance test for M26 — readable artifacts (ADR-0137): the UI API exposes each listed artifact's type.
// Registry: acceptance/criteria.yaml (ADR-0100).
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

// AC-M26-1: the item detail carries, read-only, the format, description and JSON Schema of each artifact type it lists.
func TestAC_M26_1_ItemDetailExposesArtifactTypes(t *testing.T) {
	scheme := testScheme(t)
	run := planRun("run-1", "analyze")
	run.Spec.Outputs = []string{"pr-review-report"}
	item := planItem("item-1")
	c := testClient(t, scheme, artifactTypeResource(t, "pr-review-report"), item, run)
	if _, err := artifact.Record(context.Background(), c, item, run, "pr-review-report", `{"verdict":"accepted"}`); err != nil {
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
	typ, ok := d.ArtifactTypes["pr-review-report"]
	if !ok || typ.Format != "json" || typ.Description == "" {
		t.Fatalf("artifact types = %+v", d.ArtifactTypes)
	}
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(typ.Schema, &schema); err != nil || schema.Properties["findings"] == nil {
		t.Fatalf("schema = %s (%v)", typ.Schema, err)
	}
}
