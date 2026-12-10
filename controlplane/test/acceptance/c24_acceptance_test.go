// Acceptance tests for C24 — the pull request has a real description (ADR-0166). Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/diagram"
	"github.com/ron96g/beltwise/controlplane/internal/publish"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

// prDescriptionExample is the pull-request-description skill's example (its ```json block), so the schema and the
// skill cannot drift apart.
func prDescriptionExample(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(definitionsRoot, "skills", "pull-request-description.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("(?s)```json\n(.*?)\n```").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("the skill has no JSON example")
	}
	return m[1]
}

func prDescription(round string) string {
	b, _ := json.Marshal(publish.PRDescription{
		Title: "Watch only the own namespace (" + round + ")", What: "What " + round + ": `cmd/main.go`.", Why: "Why " + round,
		How: "How " + round, Tests: "Tests " + round, Risk: "Risk " + round, AdditionalContext: "Context " + round,
	})
	return string(b)
}

// AC-C24-1: pr-description is a JSON type whose schema accepts the skill's example; at publish a drift (an unknown
// field, a missing section) is refused with a repair error naming the fields and nothing is recorded.
func TestAC_C24_1_PRDescriptionSchema(t *testing.T) {
	run := planRun("run-1", "ship")
	run.Spec.Outputs = []string{"pr-description"}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "pr-description"), planItem("item-1"), run)
	typ, err := artifactResolver(c).Resolve(context.Background(), "pr-description")
	if err != nil || typ.Schema == nil || typ.Format != "json" {
		t.Fatalf("pr-description = %+v, %v; want a JSON type with a schema", typ, err)
	}
	if err := typ.Schema.ValidateJSON(prDescriptionExample(t)); err != nil {
		t.Fatalf("the skill's example is rejected: %v", err)
	}
	srv, issuer := toolSurface(c)
	drift := `{"title":"t","what":"w","why":"y","how":"h","risk":"r","description":"free text"}`
	got, _ := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("pr-description", drift))
	text := toJSON(got)
	if got["accepted"] != false || !strings.Contains(text, "description") || !strings.Contains(text, "tests") {
		t.Fatalf("drift = %s", text)
	}
	if n := len(listArtifacts(t, c)); n != 0 {
		t.Fatalf("artifacts after a refusal = %d", n)
	}
	got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("pr-description", prDescriptionExample(t)))
	if got["accepted"] != true {
		t.Fatalf("conforming description = %s", toJSON(got))
	}
}

func buildPR(t *testing.T, req publish.Request) map[string]any {
	t.Helper()
	msg, err := publish.PullRequest{}.Build(context.Background(), req)
	if err != nil || msg.Action != "publish-pr" {
		t.Fatalf("build = %+v, %v", msg, err)
	}
	var payload map[string]any
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func prRequest(artifact *factoryv1.Artifact) publish.Request {
	item := planItem("item-1")
	item.Spec.Title = "spectre must only cache and watch its own namespace"
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	item.Status.CandidateCommit = "abc1234"
	return publish.Request{Item: item, Stage: "ship", Artifact: artifact,
		Effect:    factoryv1.PublishEffectSpec{Type: "pullRequest", Draft: true, ArtifactRef: publish.PRDescriptionType},
		Checklist: "## Reviewer checklist\n\n- [ ] O1"}
}

// AC-C24-2: with a pr-description, the pull request's title is the description's and its body is the sections What,
// Why, How, Tests, Risk and Additional context in that order, followed by the factory's sections (the reviewer checklist
// with the human decisions, then who opened it).
func TestAC_C24_2_TheBodyRendersTheSectionsThenTheFactorySections(t *testing.T) {
	a := &factoryv1.Artifact{Spec: factoryv1.ArtifactSpec{ArtifactTypeRef: factoryv1.LocalRef{Name: publish.PRDescriptionType}, Content: prDescription("r1")}}
	p := buildPR(t, prRequest(a))
	if p["title"] != "Watch only the own namespace (r1)" {
		t.Fatalf("title = %v", p["title"])
	}
	body := p["body"].(string)
	last := -1
	for _, part := range []string{"## What\n\nWhat r1", "## Why\n\nWhy r1", "## How\n\nHow r1", "## Tests\n\nTests r1",
		"## Risk\n\nRisk r1", "## Additional context\n\nContext r1", "## Reviewer checklist", "Opened by the software factory for work item item-1."} {
		i := strings.Index(body, part)
		if i <= last {
			t.Fatalf("%q missing or out of order in:\n%s", part, body)
		}
		last = i
	}
}

// AC-C24-3: without a pr-description (an item from before ADR-0166) the body is the earlier one — who opened it, then
// the checklist — and the title is the item's.
func TestAC_C24_3_WithoutADescriptionTheBodyFallsBack(t *testing.T) {
	p := buildPR(t, prRequest(nil))
	if want := "Opened by the software factory for work item item-1.\n\n## Reviewer checklist\n\n- [ ] O1"; p["body"] != want {
		t.Fatalf("body = %q, want %q", p["body"], want)
	}
	if p["title"] != "spectre must only cache and watch its own namespace" {
		t.Fatalf("title = %v", p["title"])
	}
}

// AC-C24-4: factory-plan's ship stage runs describe-change (the release manager with the pull-request-description skill,
// reading the item's artifacts, change summary, check evidence, verification report and feedback plan) and publishes
// the pull request with that pr-description; the ship gate covers the pr-description and a rejection redoes ship.
func TestAC_C24_4_ShipDescribesTheChangeAndTheGateCoversIt(t *testing.T) {
	wf := workflowFromFile(t, "factory-plan.yaml")
	compiled, err := workflow.Compile(wf)
	if err != nil {
		t.Fatal(err)
	}
	ship, _ := compiled.Get("ship")
	if len(ship.Steps) != 1 || ship.Steps[0].Name != "describe-change" || ship.Steps[0].AgentRef.Name != "release-manager" ||
		ship.Steps[0].SkillRefs[0].Name != "pull-request-description" || strings.Join(ship.Steps[0].Outputs, ",") != "pr-description" {
		t.Fatalf("ship steps = %+v", ship.Steps)
	}
	for _, in := range []string{"signal", "spec", "implementation-plan", "change-summary", "check-evidence", "verification-report", "feedback-plan"} {
		if !strings.Contains(","+strings.Join(ship.Steps[0].Inputs, ",")+",", ","+in+",") {
			t.Errorf("describe-change lacks input %q", in)
		}
	}
	if eff := ship.Publish.Effects[0]; eff.Type != "pullRequest" || eff.ArtifactRef != "pr-description" {
		t.Fatalf("ship publish = %+v", ship.Publish)
	}
	if next, _ := compiled.RejectRoute("ship"); next != "ship" {
		t.Fatalf("ship rejects to %q, want ship", next)
	}
	item := itemWithRepos("item-1", "factory-plan", "repo-a")
	c := testClient(t, testScheme(t), wf, item)
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	code, body := uiGet(t, base, "/api/v1/workitems/item-1")
	if code != http.StatusOK {
		t.Fatalf("detail = %d", code)
	}
	var d ui.ItemDetail
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	for _, g := range d.Workflow.Gates {
		if g.Stage == "ship" {
			if len(g.Reviews) == 0 || g.Reviews[0] != "pr-description" {
				t.Fatalf("ship gate covers %v, want pr-description", g.Reviews)
			}
			return
		}
	}
	t.Fatal("no ship gate in the item detail")
}

// c24Rig is the M37 feedback-loop rig with ship describing the change first and the forge able to update a pull
// request, as the composition root wires it.
func c24Rig(t *testing.T) (*m37Rig, string, string) {
	t.Helper()
	return c24RigFor(t, m37Item("github-issues"))
}

func c24RigFor(t *testing.T, item *factoryv1.WorkItem) (*m37Rig, string, string) {
	t.Helper()
	rig, h1, h2 := newM37Rig(t, item, nil, artifactTypeResource(t, "pr-description"), artifactTypeResource(t, "change-summary"))
	ctx := context.Background()
	var wf factoryv1.Workflow
	if err := rig.c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "m37"}, &wf); err != nil {
		t.Fatal(err)
	}
	for i := range wf.Spec.Phases[0].Stages {
		s := &wf.Spec.Phases[0].Stages[i]
		if s.Name == "ship" {
			s.Steps = []factoryv1.StageStepSpec{{Name: "describe", AgentRef: &factoryv1.LocalRef{Name: "release-manager"},
				Inputs: []string{"change-summary", "feedback-plan"}, Outputs: []string{"pr-description"}}}
			s.Publish.Effects[0].ArtifactRef = "pr-description"
		}
	}
	if err := rig.c.Update(ctx, &wf); err != nil {
		t.Fatal(err)
	}
	for round := 1; round < 40; round++ {
		rig.fake.Results[fmt.Sprintf("item-1-ship-describe-r%d", round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-description", Format: "json", Content: prDescription(fmt.Sprintf("r%d", round))}}}
	}
	gh, _ := rig.reg.PullRequestPublisher("github")
	rig.reg.RegisterPullRequestUpdates("github", gh.(*source.GitHub))
	// The workspace pins the first candidate, so the feedback round's change summary is the address commit.
	rig.ws.Preparer.(*workspace.FakePreparer).Results = map[string]workspace.Prepared{"repo-a": {Path: t.TempDir(), BaseCommit: h1, HeadCommit: h1}}
	rig.ar.Changes = rig.ar.Ingestor.(controller.ChangeSummarizer)
	return rig, h1, h2
}

// AC-C24-5: the first ship opens the pull request with the described body (no update); a feedback round re-describes
// the change and its re-publish rewrites the same pull request's title and body (with the checklist) exactly once,
// never opening a second pull request; re-reconciling rewrites nothing more.
func TestAC_C24_5_AFeedbackRoundUpdatesThePRDescriptionOnce(t *testing.T) {
	rig, _, _ := c24Rig(t)
	rig.forge.set(noise)
	rig.drive(t, approveShip, awaiting)
	if rig.forge.opened != 1 || len(rig.forge.patches) != 0 {
		t.Fatalf("opened %d, patched %d; want 1, 0", rig.forge.opened, len(rig.forge.patches))
	}
	opened, _ := rig.forge.openedBody["body"].(string)
	if !strings.HasPrefix(opened, "## What\n\nWhat r") || !strings.Contains(opened, "Opened by the software factory") {
		t.Fatalf("opened body = %q", opened)
	}
	rig.forge.set(humanFeedback)
	got := rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool { return i.Status.Round > 4 && awaiting(i) })
	for i := 0; i < 3; i++ {
		rig.drive(t, approveAll, awaiting)
	}
	if rig.forge.opened != 1 || len(rig.forge.patches) != 1 {
		t.Fatalf("opened %d, patched %d; want 1, 1", rig.forge.opened, len(rig.forge.patches))
	}
	patch := rig.forge.patches[0]
	want := fmt.Sprintf("r%d", got.Status.Round-1)
	body, _ := patch["body"].(string)
	if !strings.Contains(patch["title"].(string), "("+want+")") || !strings.Contains(body, "## What\n\nWhat "+want) ||
		body == opened || !strings.Contains(body, "Opened by the software factory") {
		t.Fatalf("patch = %v (ship round %s)", patch, want)
	}
}

// AC-C24-6: the describing run receives the item's change summary — its repository's pinned base to the candidate,
// the changed paths and line counts, never content.
func TestAC_C24_6_TheDescribingRunReceivesTheChangeSummary(t *testing.T) {
	rig, h1, h2 := c24Rig(t)
	rig.forge.set(noise)
	rig.drive(t, approveShip, awaiting)
	rig.forge.set(humanFeedback)
	got := rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool { return i.Status.Round > 4 && awaiting(i) })
	name := fmt.Sprintf("item-1-ship-describe-r%d", got.Status.Round-1)
	spec, ok := rig.fake.Spec("default", "item-1", name)
	if !ok {
		t.Fatalf("no run %s", name)
	}
	var summary struct {
		Base, Head string
		Files      int
		Paths      []string
	}
	var types []string
	for _, in := range spec.Inputs {
		types = append(types, in.Type)
		if in.Type == controller.ChangeSummaryType {
			_ = json.Unmarshal([]byte(in.Content), &summary)
		}
	}
	if summary.Base != h1 || summary.Head != h2 || summary.Files != 1 || len(summary.Paths) != 1 || summary.Paths[0] != "main.go" {
		t.Fatalf("change-summary = %+v (inputs %v)", summary, types)
	}
	if !strings.Contains(strings.Join(types, ","), "feedback-plan") {
		t.Fatalf("the feedback round's description lacks the feedback-plan: %v", types)
	}
}

// AC-C24-7: a Mermaid diagram in a JSON artifact's Markdown field (a pr-description's how) that Mermaid refuses is a
// repair error naming the diagram, and nothing is recorded.
func TestAC_C24_7_ADiagramInTheDescriptionMustParse(t *testing.T) {
	surface, issuer, c := explanationPublisher(t, diagram.Validator(fakeMermaid), "pr-description")
	var d publish.PRDescription
	_ = json.Unmarshal([]byte(prDescriptionExample(t)), &d)
	d.How = "The flow:\n\n" + fenced(badFlow)
	b, _ := json.Marshal(d)
	got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-description", string(b)))
	vs := parseViolations(t, got)
	if got["accepted"] != false || len(vs) != 1 || vs[0]["check"] != "mermaid-parse" || got["repair"] == nil ||
		vs[0]["field"] != "/how" || vs[0]["fieldLine"] != 5.0 || !strings.HasPrefix(vs[0]["message"].(string), "/how: ") {
		t.Fatalf("publish = %s", toJSON(got))
	}
	if n := len(listArtifacts(t, c)); n != 0 {
		t.Fatalf("recorded %d artifacts", n)
	}
	// A fence split across two fields is never joined into one diagram: each field is parsed on its own.
	d.How = "```mermaid\nflowchart LR"
	d.Risk = "  B -. human x .-> R\n```"
	b, _ = json.Marshal(d)
	got, _ = callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-description", string(b)))
	if got["accepted"] != true {
		t.Fatalf("split fence = %s", toJSON(got))
	}
}

// AC-C24-8: a manual item's pull request lives on its repository's host (type github), so a feedback round rewrites
// its description through the updater registered for github.
func TestAC_C24_8_AManualItemsPRDescriptionIsUpdated(t *testing.T) {
	rig, _, _ := c24RigFor(t, m37Item("manual"))
	host := strings.TrimPrefix(rig.forgeURL(t), "http://")
	rig.rehost(t, map[string]repository.Repository{"repo-a": {Name: "repo-a", DefaultBranch: "aaaa", GitURL: "https://" + host + "/acme/app.git"}})
	rig.forge.set(noise)
	rig.drive(t, approveShip, awaiting)
	rig.forge.set(humanFeedback)
	rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool { return i.Status.Round > 4 && awaiting(i) })
	if rig.forge.opened != 1 || len(rig.forge.patches) != 1 {
		t.Fatalf("opened %d, patched %d; want 1, 1", rig.forge.opened, len(rig.forge.patches))
	}
	if body, _ := rig.forge.patches[0]["body"].(string); !strings.Contains(body, "## What") {
		t.Fatalf("patch = %v", rig.forge.patches[0])
	}
}
