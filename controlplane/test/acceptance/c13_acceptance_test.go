// Acceptance tests for C13 — the validation plan has a schema (ADR-0150). Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// skillExample is the validation-planning skill's canonical example (its ```json block), so the schema and the skill
// cannot drift apart.
func skillExample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(definitionsRoot, "skills", "validation-planning.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("the skill has no JSON example")
	}
	return m[1]
}

// The live drift (spectre-…-moiqe): criterion/manual strings, prerequisites, manualReview{reviewFocus, review}.
const driftPlan = `{"criteria":[{"criterion":"AC1","checks":["controlplane/build"],"manual":"review the values"}],` +
	`"checks":["controlplane/build"],"prerequisites":["Go toolchain"],"manualReview":[{"reviewFocus":"values","review":"MR1"}]}`

// AC-C13-1: the validation-plan ArtifactType's JSON Schema accepts the skill's canonical example and refuses the live
// drift shape, naming the offending fields.
func TestAC_C13_1_ValidationPlanSchema(t *testing.T) {
	c := testClient(t, testScheme(t), artifactTypeResource(t, "validation-plan"))
	typ, err := artifactResolver(c).Resolve(context.Background(), "validation-plan")
	if err != nil || typ.Schema == nil {
		t.Fatalf("validation-plan = %+v, %v; want a JSON Schema", typ, err)
	}
	if err := typ.Schema.ValidateJSON(skillExample(t)); err != nil {
		t.Fatalf("the skill's example is rejected: %v", err)
	}
	err = typ.Schema.ValidateJSON(driftPlan)
	if err == nil {
		t.Fatal("the drift shape was accepted")
	}
	for _, field := range []string{"criterion", "prerequisites", "reviewFocus"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("the violation does not name %q: %v", field, err)
		}
	}
	// A criterion with no check needs a manual review.
	if err := typ.Schema.ValidateJSON(`{"criteria":[{"id":"AC1","description":"d","checks":[]}],"checks":[]}`); err == nil {
		t.Fatal("a criterion with neither a check nor a manual review was accepted")
	}
}

// AC-C13-2: at publish, the drift shape is refused with structured violations; a criterion's manualReviews and a
// manual obligation's review must name a manualReview id of the plan, and a manual review must cover listed criteria.
func TestAC_C13_2_CrossReferencesAtPublish(t *testing.T) {
	srv, issuer, _ := planPublisher(t, "units-of-work", "validation-plan")
	got, _ := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("validation-plan", driftPlan))
	if got["accepted"] != false || !strings.Contains(toJSON(got), "prerequisites") {
		t.Fatalf("drift = %s", toJSON(got))
	}
	dangling := `{"criteria":[{"id":"AC1","description":"d","checks":[],"manualReviews":["MR2"]}],"checks":["controlplane/build"],` +
		`"manualReview":[{"id":"MR1","focus":"values","criteria":["AC9"]}]}`
	got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("validation-plan", dangling))
	text := toJSON(got)
	if got["accepted"] != false || !strings.Contains(text, `names manual review \"MR2\"`) || !strings.Contains(text, `covers criterion \"AC9\"`) {
		t.Fatalf("dangling = %s", text)
	}
	plan := `{"criteria":[{"id":"AC1","description":"d","checks":["controlplane/build"],"manualReviews":["MR1"]}],` +
		`"checks":["controlplane/build"],"manualReview":[{"id":"MR1","focus":"values","criteria":["AC1"]}]}`
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("validation-plan", plan)); got["accepted"] != true {
		t.Fatalf("canonical plan = %s", toJSON(got))
	}
	noReview := strings.Replace(manualManifest, `,"review":"MR1"`, ``, 1)
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("units-of-work", noReview)); got["accepted"] != false {
		t.Fatalf("a manual obligation without review = %s", toJSON(got))
	}
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("units-of-work", manualManifest)); got["accepted"] != true {
		t.Fatalf("manual obligation referencing MR1 = %s", toJSON(got))
	}
}
