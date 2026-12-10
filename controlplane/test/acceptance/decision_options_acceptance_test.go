// Acceptance test: a plan's decision may not list "other" as an option — the console always offers Other with a
// free-text answer, so an echoed "other" option would show twice (AC-M28-13).

package acceptance

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
)

func TestAC_M28_13_DecisionOptionsNeverListOther(t *testing.T) {
	at := artifactTypeResource(t, "implementation-plan")
	var doc map[string]any
	if err := json.Unmarshal(at.Spec.Schema.JSONSchema.Raw, &doc); err != nil {
		t.Fatal(err)
	}
	schema, err := artifacttype.CompileSchema(at.Spec.Schema.Version, doc)
	if err != nil {
		t.Fatal(err)
	}
	plan := func(options ...string) string {
		b, _ := json.Marshal(map[string]any{"risks": "r", "decisions": []any{map[string]any{
			"id": "D4", "question": "How?", "options": options, "rationale": "why", "required": false,
		}}})
		return string(b)
	}
	if err := schema.ValidateJSON(plan("Metadata-only watches", "API reader")); err != nil {
		t.Fatalf("a plan without other was refused: %v", err)
	}
	for _, other := range []string{"other", "Other", " OTHER "} {
		err := schema.ValidateJSON(plan("Metadata-only watches", "API reader", other))
		if err == nil || !strings.Contains(err.Error(), "options") {
			t.Fatalf("option %q was accepted (err %v)", other, err)
		}
	}
}
