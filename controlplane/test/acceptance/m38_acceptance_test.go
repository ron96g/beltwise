// Acceptance tests for the design export (M38, ADR-0177): one Markdown document of a work item's design — metadata, a
// table of contents, the intent, the design artifacts in workflow order (JSON rendered as Markdown), the answered
// decisions and the submitted feedback — served read-only by the UI API.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/export"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

const m38Plan = `{"summary":"Add a rate limiter.","risks":"Clients may see 429s.",
 "resolved":[{"id":"store","question":"Where is the counter kept?","choice":"Redis","appliedIn":"Unit u1"}],
 "decisions":[{"id":"limit","question":"What is the default limit?","options":["100/min","1000/min"],"recommendation":"100/min","rationale":"Safe default.","required":true}]}`

var m38PR = func() string {
	b, _ := json.Marshal(map[string]string{"title": "Add a rate limiter", "what": "Adds middleware.", "why": "Abuse.",
		"how": "Token bucket.\n\n```mermaid\nsequenceDiagram\n  A->>B: hit\n```", "tests": "Unit tests pass.", "risk": "Low."})
	return string(b)
}()

const m38Domain = "# Domain\n\nThe limiter.\n\n```mermaid\nclassDiagram\n  class Limiter\n```\n"

func m38Artifact(name, stage, typ, content string, superseded bool, at time.Time) *factoryv1.Artifact {
	a := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: metav1.NewTime(at)},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: stage,
			ArtifactTypeRef: factoryv1.LocalRef{Name: typ}, Content: content},
	}
	if superseded {
		a.Labels = map[string]string{factoryv1.ArtifactSupersededLabel: "true"}
	}
	return a
}

func m38Resources(t *testing.T) []client.Object {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	item := itemOf("item-1", "design-flow")
	item.Spec.Title = "Rate limit the API"
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "42", URL: "https://github.com/acme/api/issues/42"}
	item.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "api"}}
	item.Spec.Revision = "abc1234def"
	item.Status.Phase = factoryv1.WorkItemPhase("AwaitingApproval")
	item.Status.Stage = "ship"
	item.Status.PullRequest = &factoryv1.PullRequestStatus{Number: 7, URL: "https://github.com/acme/api/pull/7"}
	objs := []client.Object{
		workflowOf("design-flow", stage("plan"), stage("design"), stage("ship")),
		item,
		// Created out of workflow order: the export orders by stage, not by time.
		m38Artifact("item-1-ship-pr", "ship", "pr-description", m38PR, false, at(1)),
		m38Artifact("item-1-signal", "", "signal", "Clients hammer the API; rate limit it.", false, at(2)),
		m38Artifact("item-1-design-domain", "design", "domain-model", m38Domain, false, at(3)),
		m38Artifact("item-1-plan-spec-old", "plan", "spec", "OLD SPEC TEXT", true, at(4)),
		m38Artifact("item-1-plan-spec", "plan", "spec", "## Stories\n\nAs a client I get a 429.", false, at(5)),
		m38Artifact("item-1-plan-plan", "plan", "implementation-plan", m38Plan, false, at(6)),
		m38Artifact("item-1-plan-notes", "plan", "research-notes", "RESEARCH NOTES TEXT", false, at(7)),
		&factoryv1.Clarification{
			ObjectMeta: metav1.ObjectMeta{Name: "item-1-plan-decisions", Namespace: "default", CreationTimestamp: metav1.NewTime(at(8))},
			Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "plan", Questions: []string{"decisions"},
				Decisions:       []factoryv1.DecisionQuestion{{ID: "store", Question: "Where is the counter kept?", Options: []string{"Redis", "memory"}}},
				DecisionAnswers: []factoryv1.DecisionAnswer{{DecisionID: "store", Choice: "Redis", Note: "we run Redis already"}}, AnsweredBy: "alice"},
		},
		&factoryv1.Feedback{
			ObjectMeta: metav1.ObjectMeta{Name: "item-1-fb-1", Namespace: "default", CreationTimestamp: metav1.NewTime(at(9))},
			Spec: factoryv1.FeedbackSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, TargetRef: factoryv1.LocalRef{Name: "item-1-plan-spec"},
				ProducedBy: factoryv1.FeedbackProducer{Stage: "plan"}, Quote: "I get a 429", Comment: "Also send Retry-After.", Author: "bob", Submitted: true},
		},
		&factoryv1.Feedback{
			ObjectMeta: metav1.ObjectMeta{Name: "item-1-fb-2", Namespace: "default", CreationTimestamp: metav1.NewTime(at(10))},
			Spec: factoryv1.FeedbackSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, TargetRef: factoryv1.LocalRef{Name: "item-1-plan-spec"},
				ProducedBy: factoryv1.FeedbackProducer{Stage: "plan"}, Comment: "DRAFT NOTE TEXT"},
		},
	}
	for _, n := range []string{"signal", "spec", "implementation-plan", "domain-model", "pr-description", "research-notes"} {
		objs = append(objs, artifactTypeResource(t, n))
	}
	return objs
}

func m38Server(t *testing.T, mutate ...func(*ui.Handler)) *httptest.Server {
	t.Helper()
	c := testClient(t, testScheme(t), m38Resources(t)...)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
		ArtifactTypes: &artifacttype.K8sResolver{Client: c, Namespace: "default"}}
	for _, m := range mutate {
		m(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func m38Export(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	code, body := uiGet(t, srv.URL, "/api/v1/workitems/item-1/export.md")
	if code != http.StatusOK {
		t.Fatalf("GET export.md = %d: %s", code, body)
	}
	return string(body)
}

func inOrder(t *testing.T, doc string, parts ...string) {
	t.Helper()
	at := 0
	for _, p := range parts {
		i := strings.Index(doc[at:], p)
		if i < 0 {
			t.Fatalf("%q missing or out of order (after offset %d) in:\n%s", p, at, doc)
		}
		at += i + len(p)
	}
}

// AC-M38-1: the design set is declared on the type — the authored definitions mark exactly the design types, and only
// a marked type's artifacts are exported.
func TestAC_M38_1_TheDesignSetIsDeclaredOnTheType(t *testing.T) {
	for _, n := range []string{"signal", "spec", "implementation-plan", "domain-model", "units-of-work", "validation-plan", "verification-report", "pr-description"} {
		if at := artifactTypeResource(t, n); at.Spec.Export == nil || !at.Spec.Export.Design {
			t.Errorf("ArtifactType %s is not marked spec.export.design", n)
		}
	}
	for _, n := range []string{"research-notes", "unit-result", "check-evidence", "pr-review-report", "classification"} {
		if at := artifactTypeResource(t, n); at.Spec.Export != nil && at.Spec.Export.Design {
			t.Errorf("ArtifactType %s must not be in the design set", n)
		}
	}
	doc := m38Export(t, m38Server(t))
	if strings.Contains(doc, "RESEARCH NOTES TEXT") || strings.Contains(doc, "Research notes") {
		t.Fatalf("an unmarked type was exported:\n%s", doc)
	}
}

// AC-M38-2: the route is a read: text/markdown, a `<item>-design.md` filename, 404 for an unknown item, 405 otherwise.
func TestAC_M38_2_ExportRouteIsARead(t *testing.T) {
	srv := m38Server(t)
	resp, err := http.Get(srv.URL + "/api/v1/workitems/item-1/export.md")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("content-type = %q", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="item-1-design.md"` {
		t.Fatalf("content-disposition = %q", cd)
	}
	if code, _ := uiGet(t, srv.URL, "/api/v1/workitems/nope/export.md"); code != http.StatusNotFound {
		t.Fatalf("unknown item = %d, want 404", code)
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodDelete} {
		req, _ := http.NewRequest(m, srv.URL+"/api/v1/workitems/item-1/export.md", nil)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed || r.Header.Get("Allow") != http.MethodGet {
			t.Fatalf("%s = %d (Allow %q), want 405 GET", m, r.StatusCode, r.Header.Get("Allow"))
		}
	}
}

// AC-M38-3: the document has the metadata, a table of contents, the intent, the artifacts in workflow order, the
// answered decisions and the submitted feedback — in that order.
func TestAC_M38_3_DocumentSectionsInOrder(t *testing.T) {
	doc := m38Export(t, m38Server(t))
	inOrder(t, doc,
		"# Rate limit the API — design",
		"[github-issues 42](https://github.com/acme/api/issues/42)", "| Repositories | api |", "`abc1234def`",
		"[#7](https://github.com/acme/api/pull/7)", "| Workflow | design-flow |", "AwaitingApproval / ship", "| Exported |",
		"## Contents", "- [Intent](#intent)", "- [Spec (plan)](#spec-plan)", "- [Decisions](#decisions)", "- [Feedback](#feedback)",
		"## Intent", "Clients hammer the API",
		"## Spec (plan)", "## Implementation plan (plan)", "## Domain model (design)", "## Pr description (ship)",
		"## Decisions", "### store", "Where is the counter kept?", "**Choice:** Redis", "we run Redis already", "by alice",
		"## Feedback", "> I get a 429", "Also send Retry-After.",
	)
}

// AC-M38-4: a JSON artifact reads as Markdown, never raw JSON; Mermaid diagrams stay fenced ```mermaid blocks.
func TestAC_M38_4_JSONRenderedAsMarkdownAndMermaidKept(t *testing.T) {
	doc := m38Export(t, m38Server(t))
	for _, raw := range []string{`"summary"`, `{"`, `"decisions":`, `"what":`} {
		if strings.Contains(doc, raw) {
			t.Fatalf("raw JSON %s in the export:\n%s", raw, doc)
		}
	}
	inOrder(t, doc, "### Summary", "Add a rate limiter.", "### Decided", "**store**", "**Applied in:** Unit u1",
		"### Open decisions", "**limit** (required)", "  - 100/min", "**Recommendation:** 100/min")
	inOrder(t, doc, "**Add a rate limiter**", "### What", "Adds middleware.", "### How", "```mermaid\nsequenceDiagram", "### Risk")
	inOrder(t, doc, "## Domain model (design)", "### Domain", "```mermaid\nclassDiagram\n  class Limiter\n```")

	// A JSON type without a dedicated renderer goes through the schema-driven fallback.
	md := string(export.Document(export.Input{Artifacts: []export.Artifact{{Name: "v", Type: "verification-report", Format: "json",
		Content: `{"outcome":"pass","criteria":[{"id":"AC-1","status":"verified","evidence":"go test ok"}],"gaps":[]}`,
		Schema:  artifactTypeResource(t, "verification-report").Spec.Schema.JSONSchema.Raw}}}, nil, export.Limits{}))
	inOrder(t, md, "## Verification report", "- **Outcome:** pass", "| Id | Evidence | Status |", "| AC-1 | go test ok | verified |")
	if strings.Contains(md, `"outcome"`) {
		t.Fatalf("raw JSON in the generic rendering:\n%s", md)
	}
}

// AC-M38-5: only live artifacts and submitted notes are exported — a superseded artifact and a draft note never.
func TestAC_M38_5_OnlyLiveArtifactsAndSubmittedFeedback(t *testing.T) {
	doc := m38Export(t, m38Server(t))
	for _, gone := range []string{"OLD SPEC TEXT", "item-1-plan-spec-old", "DRAFT NOTE TEXT"} {
		if strings.Contains(doc, gone) {
			t.Fatalf("%q exported:\n%s", gone, doc)
		}
	}
	if !strings.Contains(doc, "As a client I get a 429.") {
		t.Fatalf("the live spec is missing:\n%s", doc)
	}
}

// AC-M38-6: the same state exports the same bytes apart from the timestamp, and the document is bounded with the cut
// stated.
func TestAC_M38_6_DeterministicAndBounded(t *testing.T) {
	stamp := regexp.MustCompile(`\| Exported \| [^|]+ \|`)
	srv := m38Server(t)
	a, b := stamp.ReplaceAllString(m38Export(t, srv), ""), stamp.ReplaceAllString(m38Export(t, srv), "")
	if a != b {
		t.Fatal("two exports of the same state differ")
	}
	fixed := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	if doc := m38Export(t, m38Server(t, func(h *ui.Handler) { h.Now = func() time.Time { return fixed } })); !strings.Contains(doc, "| Exported | 2026-12-02T00:00:00Z |") {
		t.Fatalf("export time not stated:\n%s", doc)
	}

	small := m38Export(t, m38Server(t, func(h *ui.Handler) { h.ExportLimits = export.Limits{PerArtifact: 120, Total: 4000} }))
	if !strings.Contains(small, "> **Cut:** this artifact is") {
		t.Fatalf("a per-artifact cut is not stated:\n%s", small)
	}
	if strings.Count(small, "```")%2 != 0 {
		t.Fatalf("a cut left an open code fence:\n%s", small)
	}
	tiny := m38Export(t, m38Server(t, func(h *ui.Handler) { h.ExportLimits = export.Limits{PerArtifact: 120, Total: 1200} }))
	if len(tiny) > 1200+300 || !strings.Contains(tiny, "> **Cut:** the document reached its size limit") || !strings.Contains(tiny, "omitted sections:") {
		t.Fatalf("the total cut is not stated (%d bytes):\n%s", len(tiny), tiny)
	}
}
