// Acceptance tests for RT1 — retrospectives that act (ADR-0196). Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/planvalidate"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/retro"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// retroActionItem is an analyst-shaped action item (a decision of the sheet).
func retroActionItem(id string) map[string]any {
	return map[string]any{
		"id": id, "question": "Apply: tighten the planner's acceptance criteria (" + id + ")?", "options": []string{"accept", "reject"},
		"recommendation": "accept", "rationale": "Two spec-review rejections cite vague criteria.", "required": true,
		"target":  map[string]any{"kind": "Agent", "name": "planner"},
		"problem": "Spec reviews reject vague criteria.", "evidence": []string{"old-1-spec-review-r1"},
		"proposal": "Require one observable statement per criterion in the planner prompt.",
		"expectedEffect": map[string]any{"metric": "gate-rejections", "scope": map[string]any{"kind": "stage", "name": "factory-plan/spec-review"},
			"target": 0.2, "minSamples": 3, "baseline": map[string]any{"value": 99, "samples": 99}},
	}
}

// retroReport is a retrospective-report with the given open action items (and resolved ones from the answers).
func retroReport(open []map[string]any, resolved ...map[string]any) string {
	if open == nil {
		open = []map[string]any{}
	}
	doc := map[string]any{"window": "7 days", "summary": "Spec reviews are the main loss.", "wentWell": []string{"Checks pass first time."},
		"issues": []map[string]any{{"title": "Vague criteria", "evidence": []string{"old-1-spec-review-r1"}}}, "decisions": open}
	if len(resolved) > 0 {
		doc["resolved"] = resolved
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

func ago(d time.Duration) metav1.Time {
	return metav1.NewTime(time.Now().Add(-d).Truncate(time.Second))
}

// seededRecord is another item's observed record in the window: a Blocked factory-plan item with a rejected gate, a
// submitted note, two attempts, a failed check and a refused publish; plus an earlier retrospective item (excluded).
func seededRecord() []client.Object {
	day := 24 * time.Hour
	item := itemOf("old-1", "factory-plan")
	item.CreationTimestamp = ago(day)
	item.Status.Phase, item.Status.Stage, item.Status.Message = "Blocked", "implement", "the implement loop used all 3 attempts"
	other := itemOf("retro-0", "factory-retrospective")
	other.CreationTimestamp = ago(day)
	run := func(name, stage, step, agentName string, created metav1.Time, hash string) *factoryv1.AgentRun {
		r := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: created},
			Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "old-1"}, AgentRef: factoryv1.LocalRef{Name: agentName}, Stage: stage, Step: step},
			Status: factoryv1.AgentRunStatus{Phase: factoryv1.RunSucceeded,
				Definitions: []factoryv1.DefinitionVersion{{Kind: "Agent", Name: agentName, Hash: hash}},
				Conditions:  []metav1.Condition{{Type: "Ready", Status: "True", Reason: "Done", LastTransitionTime: metav1.NewTime(created.Add(90 * time.Second))}}}}
		return r
	}
	rejected := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "old-1-spec-review-r1", Namespace: "default", CreationTimestamp: ago(day)},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "old-1"}, Stage: "spec-review", Workflow: "factory-plan",
			Decision: "reject", Comment: "The criteria are not observable."}}
	approved := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "old-1-spec-review-r2", Namespace: "default", CreationTimestamp: ago(day)},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "old-1"}, Stage: "spec-review", Workflow: "factory-plan", Decision: "approve"}}
	note := &factoryv1.Feedback{ObjectMeta: metav1.ObjectMeta{Name: "old-1-note-1", Namespace: "default", CreationTimestamp: ago(day)},
		Spec: factoryv1.FeedbackSpec{WorkItemRef: factoryv1.LocalRef{Name: "old-1"}, Comment: "Name the check.", Quote: "criteria", Submitted: true,
			ProducedBy: factoryv1.FeedbackProducer{Run: "old-1-plan-produce-plan-r1", Agent: "planner", Stage: "plan"}}}
	check := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "old-1-unit-tests-r3", Namespace: "default", CreationTimestamp: ago(day),
		Labels: map[string]string{factoryv1.CheckRunStageLabel: "implement"}},
		Spec:   factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "old-1"}, Check: "unit-tests"},
		Status: factoryv1.CheckRunStatus{Phase: factoryv1.CheckRunFailed, FailureClass: "check", Message: "2 tests failed"}}
	answered := &factoryv1.Clarification{ObjectMeta: metav1.ObjectMeta{Name: "old-1-q-1", Namespace: "default", CreationTimestamp: ago(day)},
		Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "old-1"}, Stage: "plan", Questions: []string{"Which?"}, Answers: []string{"A"}}}
	excludedRun := run("retro-0-analyze-propose-r1", "analyze", "propose", "retrospective-analyst", ago(day), "aaa")
	excludedRun.Spec.WorkItemRef.Name = "retro-0"
	return []client.Object{item, other, rejected, approved, note, check, answered, excludedRun,
		run("old-1-plan-produce-plan-r1", "plan", "produce-plan", "planner", ago(day), "p1"),
		run("old-1-implement-u1-r3", "implement", "implement", "developer", ago(day), "d1"),
		run("old-1-implement-u1-r3-a2", "implement", "implement", "developer", ago(day), "d1"),
	}
}

// seededTranscript records the planner's refused and accepted publish_artifact calls (the observed record, C28).
func seededTranscript(t *testing.T) *transcript.Memory {
	t.Helper()
	m := transcript.NewMemory()
	ctx := context.Background()
	for _, e := range [][2]string{
		{"tool:publish_artifact", `{"artifactType":"implementation-plan","content":"{}"}`},
		{"tool-result:publish_artifact", `{"accepted":false,"violations":["decisions[0].options: minItems 2"]}`},
		{"tool:publish_artifact", `{"artifactType":"implementation-plan","content":"{}"}`},
		{"tool-result:publish_artifact", `{"accepted":true}`},
	} {
		if err := m.Observe(ctx, "old-1-plan-produce-plan-r1", e[0], e[1]); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// AC-RT1-1: a started run records its definition versions; a changed prompt changes the hash.
func TestAC_RT1_1_RunRecordsDefinitionVersions(t *testing.T) {
	hashFor := func(prompt string) []factoryv1.DefinitionVersion {
		wf := workflowOf("wf", stage("work", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{Name: "do", AgentRef: &factoryv1.LocalRef{Name: "planner"}}}
		}))
		scheme := testScheme(t)
		c := testClient(t, scheme, wf, itemOf("item-v", "wf"), stepAgent("planner", prompt, "reasoning"))
		wi, ar := reconcilers(scheme, c, doneFake())
		ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}
		drive(t, wi, ar, c, "item-v", reached(factoryv1.WorkItemPhase("Done")))
		return getRun(t, c, "item-v-work-do-r1").Status.Definitions
	}
	a, b := hashFor("prompt one"), hashFor("prompt two")
	if len(a) == 0 || a[0].Kind != "Agent" || a[0].Name != "planner" || len(a[0].Hash) != 12 {
		t.Fatalf("definitions = %+v, want the planner Agent with a 12-digit content hash", a)
	}
	if a[0].Hash == b[0].Hash {
		t.Fatalf("a changed prompt kept hash %s", a[0].Hash)
	}
}

// retroData is the seeded record as the pure package reads it.
func retroData(t *testing.T) *retro.Data {
	t.Helper()
	d := &retro.Data{Publishes: map[string]map[string]int{}}
	for _, o := range seededRecord() {
		switch x := o.(type) {
		case *factoryv1.WorkItem:
			d.Items = append(d.Items, *x)
		case *factoryv1.AgentRun:
			d.Runs = append(d.Runs, *x)
		case *factoryv1.Approval:
			d.Approvals = append(d.Approvals, *x)
		case *factoryv1.Feedback:
			d.Feedback = append(d.Feedback, *x)
		case *factoryv1.CheckRun:
			d.Checks = append(d.Checks, *x)
		case *factoryv1.Clarification:
			d.Clarifications = append(d.Clarifications, *x)
		}
	}
	entries, _ := seededTranscript(t).Entries(context.Background(), "old-1-plan-produce-plan-r1")
	var roles, contents []string
	for _, e := range entries {
		roles, contents = append(roles, e.Role), append(contents, e.Content)
	}
	calls, refusals := retro.ParseRefusals("old-1-plan-produce-plan-r1", roles, contents)
	d.Publishes["old-1-plan-produce-plan-r1"], d.Refusals = calls, refusals
	return d
}

// AC-RT1-2: every registered metric computes from the seeded record; time and version filters exclude runs.
func TestAC_RT1_2_MetricsComputeFromTheRecord(t *testing.T) {
	d := retroData(t)
	want := []struct {
		metric string
		scope  retro.Scope
		value  float64
		n      int
	}{
		{"publish-refusals", retro.Scope{Kind: "agent", Name: "planner"}, 1, 1},
		{"publish-refusals", retro.Scope{Kind: "artifactType", Name: "implementation-plan"}, 0.5, 2},
		{"gate-rejections", retro.Scope{Kind: "stage", Name: "factory-plan/spec-review"}, 0.5, 2},
		{"attempts-to-ready", retro.Scope{Kind: "agent", Name: "developer"}, 2, 1},
		{"blocked-or-failed", retro.Scope{Kind: "workflow", Name: "factory-plan"}, 1, 1},
		{"feedback-notes", retro.Scope{Kind: "agent", Name: "planner"}, 1, 1},
		{"run-duration", retro.Scope{Kind: "agent", Name: "developer"}, 90, 2},
	}
	if len(retro.MetricNames()) != 6 {
		t.Fatalf("registered metrics = %v", retro.MetricNames())
	}
	for _, w := range want {
		v, ok := retro.Metrics[w.metric].Compute(d, w.scope, retro.Filter{})
		if !ok || v.Value != w.value || v.Samples != w.n {
			t.Fatalf("%s %+v = %+v (applies=%v), want %v over %d", w.metric, w.scope, v, ok, w.value, w.n)
		}
	}
	if v, _ := retro.Metrics["run-duration"].Compute(d, retro.Scope{Kind: "agent", Name: "developer"}, retro.Filter{OldHashes: map[string]bool{"d1": true}}); v.Samples != 0 {
		t.Fatalf("old-version runs counted: %+v", v)
	}
	if v, _ := retro.Metrics["run-duration"].Compute(d, retro.Scope{Kind: "agent", Name: "developer"}, retro.Filter{Since: time.Now()}); v.Samples != 0 {
		t.Fatalf("runs before Since counted: %+v", v)
	}
}

// retroRig drives the real factory-retrospective workflow over the seeded record.
// retroCheckExec is the next retroRig's check executor (reset to passing after each rig).
var retroCheckExec = &checks.FakeExecutor{Result: &checks.Result{Passed: true, Log: "ok"}}

func retroRig(t *testing.T, dp *runtimepkg.Fake, objs ...client.Object) *factoryPlanRig {
	t.Helper()
	item := itemOf("retro-1", "factory-retrospective")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	// The retrospective Source's default repository: the definitions repository (ADR-0196 §6).
	item.Spec.RepositoryRefs = retroSource(t).Spec.Defaults.RepositoryRefs
	item.Spec.Description = "Focus on planning.\nwindow: 7d\n"
	all := []client.Object{workflowFromFile(t, "factory-retrospective.yaml"), item,
		stepAgent("retrospective-analyst", "analyst", "reasoning"), stepAgent("retrospective-reviewer", "reviewer", "reasoning"),
		stepAgent("developer", "developer", "coding"), stepAgent("release-manager", "release manager", "reasoning")}
	for _, typ := range []string{"signal", "retrospective-evidence", "retrospective-report", "improvement-review", "accepted-action-items",
		"source-code", "pr-description", "change-summary", "check-evidence"} {
		all = append(all, artifactTypeResource(t, typ))
	}
	all = append(all, seededRecord()...)
	all = append(all, objs...)
	repo := retroRepository(t)
	repos := map[string]repository.Repository{repo: {Name: repo, DefaultBranch: "aaaa",
		Checks: map[string]repository.Check{"definitions": {Command: "python tools/validate.py"}}}}
	rig := newFactoryPlanRigWith(t, dp, retroCheckExec, t.TempDir(), repos, all...)
	retroCheckExec = &checks.FakeExecutor{Result: &checks.Result{Passed: true, Log: "ok"}}
	rig.ar.Produced.Transcripts = seededTranscript(t)
	return rig
}

func inputOf(spec runtimepkg.RunSpec, typ string) string {
	for _, in := range spec.Inputs {
		if in.Type == typ {
			return in.Content
		}
	}
	return ""
}

// AC-RT1-3: the analyze step receives the window's record, naming each resource, without the retrospectives' items.
func TestAC_RT1_3_EvidenceIsTheObservedRecord(t *testing.T) {
	dp := doneFake()
	dp.Results = map[string]runtimepkg.RunResult{"retro-1-analyze-propose-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
		Artifacts: []runtimepkg.Artifact{{Type: "retrospective-report", Format: "json", Content: retroReport(nil)}}}}
	rig := retroRig(t, dp)
	driveFactoryPlanSteps(t, rig, "retro-1", 10)
	spec, _ := dp.Spec("default", "retro-1", "retro-1-analyze-propose-r1")
	raw := inputOf(spec, "retrospective-evidence")
	var ev retro.Content
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		t.Fatalf("retrospective-evidence = %q: %v", raw, err)
	}
	for _, want := range []string{"old-1-spec-review-r1", "The criteria are not observable.", "old-1-note-1", "Name the check.",
		"minItems 2", "old-1-unit-tests-r3", `"failureClass": "check"`, "the implement loop used all 3 attempts", `"maxAttempts": 2`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("evidence lacks %q:\n%s", want, raw)
		}
	}
	if strings.Contains(raw, "retro-0") || ev.AnsweredClarifications != 1 || ev.Window.Days != 7 || len(ev.Metrics) == 0 {
		t.Fatalf("evidence = %+v, want the retrospectives excluded, 1 answered clarification, a 7-day window and metrics", ev)
	}
	if _, ok := retro.Lookup(ev.Metrics, "gate-rejections", retro.Scope{Kind: "stage", Name: "factory-plan/spec-review"}); !ok {
		t.Fatalf("metric table lacks gate-rejections for factory-plan/spec-review: %+v", ev.Metrics)
	}
	// An empty window is recorded with empty sets, never fabricated.
	empty := retro.Build(retro.Input{Item: "x", Workflow: "factory-retrospective", Now: time.Now(), Window: time.Hour}, retroData(t))
	b, _ := json.Marshal(empty)
	if len(empty.Items) != 0 || len(empty.Groups) != 0 || len(empty.Metrics) != 0 || !strings.Contains(string(b), `"items":[]`) {
		t.Fatalf("empty window = %s", b)
	}
}

// AC-RT1-4: each verdict, from a previous accepted action item measured on new-version runs since its decision.
func TestAC_RT1_4_PreviousActionItemsYieldEachVerdict(t *testing.T) {
	decided := time.Now().Add(-48 * time.Hour)
	run := func(i int, hash string, minutes int) factoryv1.AgentRun {
		created := metav1.NewTime(decided.Add(time.Duration(i+1) * time.Hour))
		return factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("r-%s-%d", hash, i), CreationTimestamp: created},
			Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "w"}, AgentRef: factoryv1.LocalRef{Name: "dev"}, Stage: "s", Step: fmt.Sprint(i)},
			Status: factoryv1.AgentRunStatus{Phase: factoryv1.RunSucceeded, Definitions: []factoryv1.DefinitionVersion{{Kind: "Agent", Name: "dev", Hash: hash}},
				Conditions: []metav1.Condition{{Type: "Ready", LastTransitionTime: metav1.NewTime(created.Add(time.Duration(minutes) * time.Minute))}}}}
	}
	item := func(minutes, n int, hash string, merged bool) retro.Previous {
		return retro.Previous{Item: "retro-0", Merged: merged, Decided: decided, Items: []retro.ActionItem{{ID: "ai-1", Proposal: "p",
			ExpectedEffect: &retro.Effect{Metric: "run-duration", Scope: retro.Scope{Kind: "agent", Name: "dev"}, Target: 300, MinSamples: 3,
				Baseline: &retro.Baseline{Value: 600, Samples: 10, Versions: []string{"old"}}}}}}
	}
	cases := []struct {
		name    string
		minutes int
		n       int
		hash    string
		merged  bool
		want    string
	}{
		{"faster", 4, 3, "new", true, retro.Improved},
		{"slower", 20, 3, "new", true, retro.Regressed},
		{"same", 10, 3, "new", true, retro.NoChange},
		{"few runs", 4, 2, "new", true, retro.InsufficientData},
		{"old version only", 4, 3, "old", false, retro.NotApplied},
	}
	for _, tc := range cases {
		d := &retro.Data{}
		for i := 0; i < tc.n; i++ {
			d.Runs = append(d.Runs, run(i, tc.hash, tc.minutes))
		}
		// A run on the baseline version is never counted as the new one.
		d.Runs = append(d.Runs, run(9, "old", 1))
		got := retro.Compare([]retro.Previous{item(tc.minutes, tc.n, tc.hash, tc.merged)}, d)
		if len(got) != 1 || got[0].Verdict != tc.want {
			t.Fatalf("%s: %+v, want %s", tc.name, got, tc.want)
		}
	}
}

// AC-RT1-5: the schema accepts the report and refuses a bad action item; publish fills the factory's baseline.
func TestAC_RT1_5_ReportSchemaAndFactoryBaseline(t *testing.T) {
	c := testClient(t, testScheme(t), artifactTypeResource(t, "retrospective-report"))
	typ, err := (&artifacttype.K8sResolver{Client: c, Namespace: "default"}).Resolve(context.Background(), "retrospective-report")
	if err != nil {
		t.Fatal(err)
	}
	if v, err := typ.Schema.ValidateContent(retroReport([]map[string]any{retroActionItem("ai-1")})); err != nil || len(v) > 0 {
		t.Fatalf("a valid report was refused: %v %v", v, err)
	}
	noEffect := retroActionItem("ai-2")
	delete(noEffect, "expectedEffect")
	badMetric := retroActionItem("ai-3")
	badMetric["expectedEffect"].(map[string]any)["metric"] = "vibes"
	for _, bad := range []map[string]any{noEffect, badMetric} {
		if v, _ := typ.Schema.ValidateContent(retroReport([]map[string]any{bad})); len(v) == 0 {
			t.Fatalf("report with %v was accepted", bad["id"])
		}
	}
	ev := retro.Content{Metrics: []retro.MetricRow{{Metric: "gate-rejections", Scope: retro.Scope{Kind: "stage", Name: "factory-plan/spec-review"},
		Value: 0.5, Samples: 2, Versions: []string{}}}, PreviousActionItems: []retro.PreviousEffect{{ActionItem: "ai-0", Verdict: retro.Improved}}}
	evBody, _ := json.Marshal(ev)
	item := itemOf("retro-1", "factory-retrospective")
	evidence := &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: "retro-1-retrospective-evidence-r1", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "retro-1"}, ArtifactTypeRef: factoryv1.LocalRef{Name: retro.EvidenceType}, Content: string(evBody)}}
	c = testClient(t, testScheme(t), item, evidence)
	out, err := (&planvalidate.RetroBaselines{Client: c}).Enrich(context.Background(), item, nil, retro.ReportType, retroReport([]map[string]any{retroActionItem("ai-1")}))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"baseline":{"value":0.5,"samples":2}`) || !strings.Contains(out, `"previousEffects":[{`) ||
		!strings.Contains(out, `"verdict":"improved"`) ||
		!strings.Contains(out, `"display":{"label":"Rejected gates","unit":"percent","direction":"lower","sampleNoun":"gate decisions"}`) {
		t.Fatalf("enriched report = %s", out)
	}
}

// AC-RT1-6: end to end — action items decided one by one, only the accepted one implemented, a draft PR on the
// definitions repository stating its expected effect.
func TestAC_RT1_6_RetrospectiveImplementsAcceptedItems(t *testing.T) {
	bundle, _ := m4Bundle(t)
	dp := doneFake()
	dp.Export = runtimepkg.Export{}
	review := runtimepkg.Artifact{Type: "improvement-review", Format: "markdown", Content: "# Review\n\nSound.\n"}
	open := retroReport([]map[string]any{retroActionItem("ai-1"), retroActionItem("ai-2")})
	accepted, rejected := retroActionItem("ai-1"), retroActionItem("ai-2")
	for _, r := range []map[string]any{accepted, rejected} {
		for _, k := range []string{"options", "recommendation", "rationale", "required"} {
			delete(r, k)
		}
		r["appliedIn"] = "implement"
	}
	accepted["choice"], rejected["choice"] = "accept", "reject"
	decided := retroReport(nil, accepted, rejected)
	dp.Results = map[string]runtimepkg.RunResult{}
	dp.Exports = map[string]runtimepkg.Export{}
	for round := 1; round <= 8; round++ {
		r := fmt.Sprintf("-r%d", round)
		report := decided
		if round == 1 {
			report = open
		}
		dp.Results["retro-1-analyze-propose"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "retrospective-report", Format: "json", Content: report}}}
		dp.Results["retro-1-analyze-challenge"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "approve", Artifacts: []runtimepkg.Artifact{review}}
		dp.Exports["retro-1-implement-apply-action-items"+r] = runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}
		dp.Results["retro-1-ship-describe-change"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-description", Format: "json", Content: prDescription("retro")}}}
		dp.Results["retro-1-implement-apply-action-items"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "source-code", Format: "git-ref", Content: "refs/heads/main"}}}
	}
	rig := retroRig(t, dp)
	ctx := context.Background()
	// The human decides each action item: ai-1 accepted, ai-2 rejected.
	answer := func() {
		for _, cl := range listClarifications(t, rig.c) {
			if len(cl.Spec.Decisions) == 0 || len(cl.Spec.DecisionAnswers) > 0 {
				continue
			}
			if len(cl.Spec.Decisions) != 2 || cl.Spec.Decisions[0].ID != "ai-1" || cl.Spec.Decisions[1].ID != "ai-2" {
				t.Fatalf("decision sheet = %+v, want one decision per action item", cl.Spec.Decisions)
			}
			cl.Spec.DecisionAnswers = []factoryv1.DecisionAnswer{{DecisionID: "ai-1", Choice: "accept"}, {DecisionID: "ai-2", Choice: "reject"}}
			cl.Spec.Answers = []string{"accept", "reject"}
			if err := rig.c.Update(ctx, &cl); err != nil {
				t.Fatal(err)
			}
		}
	}
	var got *factoryv1.WorkItem
	for i := 0; i < 40 && (got == nil || got.Status.Phase != "Done"); i++ {
		answer()
		got = driveFactoryPlanSteps(t, rig, "retro-1", 25)
	}
	if got.Status.Phase != "Done" {
		t.Fatalf("phase/stage = %s/%s: %s", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	var implement string
	for _, r := range listAgentRuns(t, rig.c) {
		if r.Spec.Stage == "implement" {
			implement = r.Name
		}
	}
	spec, _ := dp.Spec("default", "retro-1", implement)
	items := inputOf(spec, retro.ActionItemsType)
	if !strings.Contains(items, `"id": "ai-1"`) || strings.Contains(items, "ai-2") || !strings.Contains(items, `"choice": "accept"`) {
		t.Fatalf("accepted-action-items = %s, want ai-1 only", items)
	}
	if rig.prs.count() != 1 {
		t.Fatalf("draft PRs = %d, want 1", rig.prs.count())
	}
	body := rig.prs.reqs[0].Body
	if !strings.Contains(body, "## Expected effects") || !strings.Contains(body, "| ai-1 | gate-rejections | stage factory-plan/spec-review |") ||
		strings.Contains(body, "| ai-2 |") {
		t.Fatalf("PR body lacks the accepted item's expected effect:\n%s", body)
	}
	var onManifests bool
	for _, m := range listOutboxMessages(t, rig.c) {
		if strings.Contains(string(m.Spec.Payload.Raw), retroRepository(t)) {
			onManifests = true
		}
	}
	if !onManifests {
		t.Fatalf("no outbox message names the %s repository", retroRepository(t))
	}
}

// retroSource is the fixture's retrospective Source.
func retroSource(t *testing.T) factoryv1.Source {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(definitionsRoot, "sources", "retrospective.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var src factoryv1.Source
	if err := yaml.UnmarshalStrict(data, &src); err != nil {
		t.Fatal(err)
	}
	if src.Spec.Defaults == nil || len(src.Spec.Defaults.RepositoryRefs) != 1 {
		t.Fatalf("the retrospective source names no default repository: %+v", src.Spec.Defaults)
	}
	return src
}

// retroRepository is the repository a retrospective implements its action items on.
func retroRepository(t *testing.T) string { return retroSource(t).Spec.Defaults.RepositoryRefs[0].Name }

// AC-RT1-5: without evidence every baseline is "no baseline" (the agent's number never survives); unparseable
// evidence is an error, never a silent fallback.
func TestAC_RT1_5_NoEvidenceMeansNoBaseline(t *testing.T) {
	item := itemOf("retro-1", "factory-retrospective")
	report := retroReport([]map[string]any{retroActionItem("ai-1")})
	out, err := (&planvalidate.RetroBaselines{Client: testClient(t, testScheme(t), item)}).Enrich(context.Background(), item, nil, retro.ReportType, report)
	if err != nil || !strings.Contains(out, `"baseline":{"value":0,"samples":0}`) || strings.Contains(out, `99`) {
		t.Fatalf("enriched without evidence = %s (%v), want a zero-sample baseline", out, err)
	}
	broken := &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: "retro-1-retrospective-evidence-r1", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "retro-1"}, ArtifactTypeRef: factoryv1.LocalRef{Name: retro.EvidenceType}, Content: "{not json"}}
	if _, err := (&planvalidate.RetroBaselines{Client: testClient(t, testScheme(t), item, broken)}).Enrich(context.Background(), item, nil, retro.ReportType, report); err == nil {
		t.Fatal("unparseable evidence was accepted")
	}
}

// failingTranscripts fails to read one run's record.
type failingTranscripts struct {
	*transcript.Memory
	fail string
}

func (f failingTranscripts) Entries(ctx context.Context, run string) ([]transcript.Entry, error) {
	if run == f.fail {
		return nil, fmt.Errorf("store unavailable")
	}
	return f.Memory.Entries(ctx, run)
}

// AC-RT1-3: a run whose observed record cannot be read is listed as unavailable and left out of publish-refusals'
// samples — never counted as zero refusals.
func TestAC_RT1_3_UnreadableTranscriptIsUnavailable(t *testing.T) {
	dp := doneFake()
	dp.Results = map[string]runtimepkg.RunResult{"retro-1-analyze-propose-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
		Artifacts: []runtimepkg.Artifact{{Type: "retrospective-report", Format: "json", Content: retroReport(nil)}}}}
	rig := retroRig(t, dp)
	rig.ar.Produced.Transcripts = failingTranscripts{Memory: seededTranscript(t), fail: "old-1-implement-u1-r3"}
	driveFactoryPlanSteps(t, rig, "retro-1", 10)
	spec, _ := dp.Spec("default", "retro-1", "retro-1-analyze-propose-r1")
	var ev retro.Content
	if err := json.Unmarshal([]byte(inputOf(spec, "retrospective-evidence")), &ev); err != nil {
		t.Fatal(err)
	}
	if len(ev.TranscriptUnavailable) != 1 || ev.TranscriptUnavailable[0] != "old-1-implement-u1-r3" {
		t.Fatalf("transcriptUnavailable = %v", ev.TranscriptUnavailable)
	}
	row, ok := retro.Lookup(ev.Metrics, "publish-refusals", retro.Scope{Kind: "agent", Name: "developer"})
	if !ok || row.Samples != 1 {
		t.Fatalf("developer publish-refusals = %+v (found %v), want 1 sample (the unreadable run excluded)", row, ok)
	}
}

// AC-RT1-7: a retrospective with nothing accepted — no action items, or every one rejected — ends Done with a clear
// message without running implement, checking or publishing.
func TestAC_RT1_7_NothingAcceptedEndsWithoutImplementing(t *testing.T) {
	for _, tc := range []struct {
		name   string
		report string
	}{
		{"no action items", retroReport(nil)},
		{"all rejected", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			review := runtimepkg.Artifact{Type: "improvement-review", Format: "markdown", Content: "# Review\n\nSound.\n"}
			first, later := tc.report, tc.report
			if tc.report == "" {
				first = retroReport([]map[string]any{retroActionItem("ai-1")})
				rejected := retroActionItem("ai-1")
				for _, k := range []string{"options", "recommendation", "rationale", "required"} {
					delete(rejected, k)
				}
				rejected["choice"], rejected["appliedIn"] = "reject", "implement"
				later = retroReport(nil, rejected)
			}
			dp := doneFake()
			dp.Export = runtimepkg.Export{}
			dp.Results = map[string]runtimepkg.RunResult{}
			for round := 1; round <= 4; round++ {
				report := later
				if round == 1 {
					report = first
				}
				r := fmt.Sprintf("-r%d", round)
				dp.Results["retro-1-analyze-propose"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
					Artifacts: []runtimepkg.Artifact{{Type: "retrospective-report", Format: "json", Content: report}}}
				dp.Results["retro-1-analyze-challenge"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "approve", Artifacts: []runtimepkg.Artifact{review}}
			}
			rig := retroRig(t, dp)
			var got *factoryv1.WorkItem
			for i := 0; i < 20 && (got == nil || got.Status.Phase != "Done"); i++ {
				for _, cl := range listClarifications(t, rig.c) {
					if len(cl.Spec.Decisions) > 0 && len(cl.Spec.DecisionAnswers) == 0 {
						cl.Spec.DecisionAnswers = []factoryv1.DecisionAnswer{{DecisionID: "ai-1", Choice: "reject"}}
						cl.Spec.Answers = []string{"reject"}
						if err := rig.c.Update(context.Background(), &cl); err != nil {
							t.Fatal(err)
						}
					}
				}
				got = driveFactoryPlanSteps(t, rig, "retro-1", 20)
			}
			if got.Status.Phase != "Done" || got.Status.Message != "no action items accepted; nothing to implement" {
				t.Fatalf("phase/message = %s/%q, want Done with the requirement's message", got.Status.Phase, got.Status.Message)
			}
			for _, r := range listAgentRuns(t, rig.c) {
				if r.Spec.WorkItemRef.Name == "retro-1" && r.Spec.Stage != "analyze" {
					t.Fatalf("run %s ran on stage %s; only analyze may run", r.Name, r.Spec.Stage)
				}
			}
			if len(listCheckRuns(t, rig.c)) != 1 || rig.prs.count() != 0 { // the one seeded check of old-1
				t.Fatal("a check ran or a pull request was opened with nothing accepted")
			}
		})
	}
}

// driveRetroToImplement runs a retrospective whose ai-1 is accepted through implement with the given check result.
func driveRetroToImplement(t *testing.T, result *checks.Result) (*factoryPlanRig, *factoryv1.WorkItem) {
	t.Helper()
	bundle, _ := m4Bundle(t)
	dp := doneFake()
	dp.Export = runtimepkg.Export{}
	accepted := retroActionItem("ai-1")
	for _, k := range []string{"options", "recommendation", "rationale", "required"} {
		delete(accepted, k)
	}
	accepted["choice"], accepted["appliedIn"] = "accept", "implement"
	review := runtimepkg.Artifact{Type: "improvement-review", Format: "markdown", Content: "# Review\n\nSound.\n"}
	dp.Results, dp.Exports = map[string]runtimepkg.RunResult{}, map[string]runtimepkg.Export{}
	for round := 1; round <= 40; round++ {
		r := fmt.Sprintf("-r%d", round)
		report := retroReport(nil, accepted)
		if round == 1 {
			report = retroReport([]map[string]any{retroActionItem("ai-1")})
		}
		dp.Results["retro-1-analyze-propose"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "retrospective-report", Format: "json", Content: report}}}
		dp.Results["retro-1-analyze-challenge"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "approve", Artifacts: []runtimepkg.Artifact{review}}
		dp.Results["retro-1-implement-apply-action-items"+r] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "source-code", Format: "git-ref", Content: "refs/heads/main"}}}
	}
	dp.Exports["retro-1-implement-apply-action-items-r3"] = runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}
	retroCheckExec = &checks.FakeExecutor{Result: result}
	rig := retroRig(t, dp)
	var got *factoryv1.WorkItem
	for i := 0; i < 30; i++ {
		for _, cl := range listClarifications(t, rig.c) {
			if len(cl.Spec.Decisions) > 0 && len(cl.Spec.DecisionAnswers) == 0 {
				cl.Spec.DecisionAnswers = []factoryv1.DecisionAnswer{{DecisionID: "ai-1", Choice: "accept"}}
				cl.Spec.Answers = []string{"accept"}
				if err := rig.c.Update(context.Background(), &cl); err != nil {
					t.Fatal(err)
				}
			}
		}
		got = driveFactoryPlanSteps(t, rig, "retro-1", 40)
		if got.Status.Phase == "Blocked" && got.Status.Stage == "implement" || got.Status.Phase == "Done" {
			break
		}
	}
	return rig, got
}

// AC-RT1-14: a check that could not run (its tool was not provisioned) blocks the item with the reason; the stage is
// not re-entered (the live retro-002 loop: the definitions check's python was unavailable).
func TestAC_RT1_14_InfrastructureCheckFailureBlocks(t *testing.T) {
	rig, got := driveRetroToImplement(t, &checks.Result{Passed: false, ExitCode: 127, Log: "python: not found", ToolFailure: "tool python could not be provisioned"})
	if got.Status.Phase != "Blocked" || !strings.Contains(got.Status.Message, "could not run (infrastructure)") {
		t.Fatalf("phase/message = %s/%q, want Blocked naming the infrastructure failure", got.Status.Phase, got.Status.Message)
	}
	n := 0
	for _, r := range listAgentRuns(t, rig.c) {
		if r.Spec.WorkItemRef.Name == "retro-1" && r.Spec.Stage == "implement" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("implement ran %d times, want once (an infrastructure failure never re-enters the stage)", n)
	}
}

// AC-RT1-15: a route that keeps re-entering a stage (a check that always fails, `fail: {next: implement}`) is bounded:
// after MaxStageVisits the item is Blocked with a readable reason, never an unbounded series of rounds.
func TestAC_RT1_15_RoundsAreBounded(t *testing.T) {
	rig, got := driveRetroToImplement(t, &checks.Result{Passed: false, ExitCode: 1, Log: "FAIL definitions"})
	if got.Status.Phase != "Blocked" || !strings.Contains(got.Status.Message, "without converging") {
		t.Fatalf("phase/message = %s/%q, want Blocked: stage entered too often", got.Status.Phase, got.Status.Message)
	}
	n := 0
	for _, r := range listAgentRuns(t, rig.c) {
		if r.Spec.WorkItemRef.Name == "retro-1" && r.Spec.Stage == "implement" {
			n++
		}
	}
	if n != controller.MaxStageVisits {
		t.Fatalf("implement ran %d times, want %d", n, controller.MaxStageVisits)
	}
}
