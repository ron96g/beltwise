// Acceptance tests for C21 — the verification report has a schema (ADR-0159). Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// verificationExample is the verification skill's example (its ```json block), so the schema and the skill cannot
// drift apart.
func verificationExample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(definitionsRoot, "skills", "verification.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("the skill has no JSON example")
	}
	return m[1]
}

// The live drift (spectre-…-moiqe, as JSON): evidence_status, repository and an invented status.
const driftReport = `{"commit":"3f9c2ab","repository":"controlplane","outcome":"partial","evidence_status":"partial",` +
	`"criteria":[{"id":"AC1","status":"unverified-execution","evidence":"not run"}],"gaps":[]}`

// AC-C21-1: the verification-report ArtifactType is JSON with a schema that accepts the skill's example, admits exactly
// the six criterion statuses and refuses the live drift shape, naming the offending fields.
func TestAC_C21_1_VerificationReportSchema(t *testing.T) {
	c := testClient(t, testScheme(t), artifactTypeResource(t, "verification-report"))
	typ, err := artifactResolver(c).Resolve(context.Background(), "verification-report")
	if err != nil || typ.Schema == nil || typ.Format != "json" {
		t.Fatalf("verification-report = %+v, %v; want a JSON type with a schema", typ, err)
	}
	if err := typ.Schema.ValidateJSON(verificationExample(t)); err != nil {
		t.Fatalf("the skill's example is rejected: %v", err)
	}
	for _, status := range []string{"verified", "failed", "satisfied-by-inspection", "awaiting-evidence", "manual-review-pending", "not-covered"} {
		doc := `{"commit":"3f9c2ab","outcome":"partial","evidenceSummary":"s","criteria":[{"id":"AC1","status":"` + status + `","evidence":"e"}],"gaps":[]}`
		if err := typ.Schema.ValidateJSON(doc); err != nil {
			t.Errorf("status %q rejected: %v", status, err)
		}
	}
	err = typ.Schema.ValidateJSON(driftReport)
	if err == nil {
		t.Fatal("the drift shape was accepted")
	}
	for _, field := range []string{"evidence_status", "repository", "status"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("the violation does not name %q: %v", field, err)
		}
	}
}

// AC-C21-2: at publish, a report with an invented criterion status is refused with a structured repair error naming
// the status field and nothing is recorded; a conforming report is accepted and recorded.
func TestAC_C21_2_PublishRefusesInventedStatus(t *testing.T) {
	run := planRun("run-1", "verify")
	run.Spec.Outputs = []string{"verification-report"}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "verification-report"), planItem("item-1"), run)
	srv, issuer := toolSurface(c)

	invented := `{"commit":"3f9c2ab","outcome":"partial","evidenceSummary":"s",` +
		`"criteria":[{"id":"AC1","status":"unverified-execution","evidence":"not run"}],"gaps":[]}`
	got, _ := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("verification-report", invented))
	text := toJSON(got)
	if got["accepted"] != false || !strings.Contains(text, "/criteria/0/status") {
		t.Fatalf("invented status = %s", text)
	}
	if n := len(listArtifacts(t, c)); n != 0 {
		t.Fatalf("artifacts after a refusal = %d", n)
	}
	got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("verification-report", verificationExample(t)))
	if got["accepted"] != true {
		t.Fatalf("conforming report = %s", toJSON(got))
	}
	if arts := listArtifacts(t, c); len(arts) != 1 || arts[0].Spec.ArtifactTypeRef.Name != "verification-report" {
		t.Fatalf("artifacts = %+v", arts)
	}
}
