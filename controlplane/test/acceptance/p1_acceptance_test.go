// Acceptance tests for fan-out steps: parallel specialists joined by a judge (P1, ADR-0170).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// minimalPRReviewReport is a schema-valid pr-review-report for scripted judge runs that do not override it.
const minimalPRReviewReport = `{"verdict":"accepted","summary":"The change is accepted.","rationale":"It matches the approved plan.","accepted":[],"requiredChanges":[],"findings":[]}`

func p1Branch(name string) factoryv1.FanOutBranchSpec {
	return factoryv1.FanOutBranchSpec{Name: name, AgentRef: factoryv1.LocalRef{Name: name + "-reviewer"},
		SkillRefs: []factoryv1.LocalRef{{Name: name + "-review"}}, Model: &factoryv1.AgentModel{Tier: "fast"}, Focus: "look at " + name}
}

// p1Workflow is review: specialist-review (fan-out over branches) → judge, then done.
func p1Workflow(maxParallel int32, branches ...string) *factoryv1.Workflow {
	var bs []factoryv1.FanOutBranchSpec
	for _, b := range branches {
		bs = append(bs, p1Branch(b))
	}
	return workflowOf("fan", stage("review", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{
			{Name: "specialist-review", Inputs: []string{"signal"},
				FanOut: &factoryv1.FanOutSpec{MaxParallel: &maxParallel, Output: fanout.FindingsType, Branches: bs}},
			{Name: "judge", AgentRef: &factoryv1.LocalRef{Name: "review-judge"}, Inputs: []string{"signal", fanout.SummaryType},
				InputsFrom: []factoryv1.StepInputSpec{{Type: fanout.FindingsType, From: "specialist-review", All: true}},
				Outputs:    []string{"pr-review-report"}, Outcomes: []string{"accepted", "partially-accepted", "rejected"}},
		}
	}))
}

func p1Findings(branch string, ids ...string) string {
	var fs []string
	for _, id := range ids {
		fs = append(fs, fmt.Sprintf(`{"id":%q,"severity":"non-blocking","path":"a.go","line":1,"message":"a finding here","evidence":"the code"}`, id))
	}
	return fmt.Sprintf(`{"branch":%q,"focus":"its focus","summary":"what it found overall","findings":[%s],"notes":"checked all"}`, branch, strings.Join(fs, ","))
}

type p1Rig struct {
	c  client.Client
	dp *runtimepkg.Fake
	wi *controller.WorkItemReconciler
	ar *controller.AgentRunReconciler
}

// deleteJudgeReports removes the scripted default judge report so a test can publish its own report artifact.
func deleteJudgeReports(t *testing.T, c client.Client) {
	t.Helper()
	for _, a := range listArtifacts(t, c) {
		if a.Spec.ArtifactTypeRef.Name == "pr-review-report" && a.Spec.ProducedBy != nil && strings.Contains(a.Spec.ProducedBy.Name, "review-judge") {
			if err := c.Delete(context.Background(), &a); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func newP1(t *testing.T, wf *factoryv1.Workflow) *p1Rig {
	scheme := testScheme(t)
	c := testClient(t, scheme, wf, itemOf("item-1", wf.Name),
		artifactTypeResource(t, fanout.FindingsType), artifactTypeResource(t, fanout.SummaryType), artifactTypeResource(t, "pr-review-report"))
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "accepted",
		Artifacts: []runtimepkg.Artifact{{Type: "pr-review-report", Format: "json", Content: minimalPRReviewReport}}}
	dp.Results = map[string]runtimepkg.RunResult{}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	return &p1Rig{c: c, dp: dp, wi: wi, ar: ar}
}

// succeed scripts a branch run of round r to publish its findings.
func (r *p1Rig) succeed(branch string, round int, ids ...string) {
	r.dp.Results[fmt.Sprintf("item-1-review-specialist-review-%s-r%d", branch, round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded,
		Artifacts: []runtimepkg.Artifact{{Type: fanout.FindingsType, Format: "json", Content: p1Findings(branch, ids...)}}}
}

func (r *p1Rig) reconcileItem(t *testing.T) {
	t.Helper()
	if _, err := r.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
}

func (r *p1Rig) reconcileRuns(t *testing.T) {
	t.Helper()
	for _, run := range listAgentRuns(t, r.c) {
		if _, err := r.ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: run.Name, Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
	}
}

func branchRuns(t *testing.T, c client.Client) []factoryv1.AgentRun {
	var out []factoryv1.AgentRun
	for _, run := range listAgentRuns(t, c) {
		if run.Spec.FanOut != nil && !factoryv1.IsSuperseded(run.Labels) {
			out = append(out, run)
		}
	}
	return out
}

// AC-P1-1: the workflow schema and compiler.
func TestAC_P1_1_FanOutStepCompilesAndIsValidated(t *testing.T) {
	if _, err := workflow.Compile(p1Workflow(2, "security", "design")); err != nil {
		t.Fatalf("a valid fan-out workflow does not compile: %v", err)
	}
	bad := map[string]func(w *factoryv1.Workflow){
		"agentRef and fanOut": func(w *factoryv1.Workflow) {
			w.Spec.Phases[0].Stages[0].Steps[0].AgentRef = &factoryv1.LocalRef{Name: "x"}
		},
		"duplicate branch": func(w *factoryv1.Workflow) {
			fo := w.Spec.Phases[0].Stages[0].Steps[0].FanOut
			fo.Branches = append(fo.Branches, fo.Branches[0])
		},
		"no branches":       func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[0].Steps[0].FanOut.Branches = nil },
		"unregistered":      func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[0].Steps[0].FanOut.Source = "per-unit" },
		"outcomes":          func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[0].Steps[0].Outcomes = []string{"x"} },
		"no output":         func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[0].Steps[0].FanOut.Output = "" },
		"inputsFrom type":   func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[0].Steps[1].InputsFrom[0].Type = "spec" },
		"inputsFrom step":   func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[0].Steps[1].InputsFrom[0].From = "nope" },
		"inputsFrom no all": func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[0].Steps[1].InputsFrom[0].All = false },
	}
	for name, mutate := range bad {
		w := p1Workflow(2, "security", "design")
		mutate(w)
		if _, err := workflow.Compile(w); err == nil {
			t.Errorf("%s: compiled, want a rejection", name)
		}
	}
	// A new branch source is a registration, not a core edit (rule 4).
	reg := fanout.Default()
	reg.Register("per-unit", fanout.Static{})
	w := p1Workflow(2, "security")
	w.Spec.Phases[0].Stages[0].Steps[0].FanOut.Source = "per-unit"
	if _, err := workflow.CompileWith(w, nil, nil, reg); err != nil {
		t.Fatalf("a registered branch source is refused: %v", err)
	}
}

// AC-P1-2: parallel, bounded, read-only branch runs; the judge waits for all.
func TestAC_P1_2_BranchesRunInParallelBoundedAndReadOnly(t *testing.T) {
	rig := newP1(t, p1Workflow(2, "api-compat", "correctness", "design"))
	rig.dp.Done = false
	rig.reconcileItem(t) // enter the stage
	rig.reconcileItem(t)
	rig.reconcileItem(t) // idempotent
	runs := branchRuns(t, rig.c)
	if len(runs) != 2 {
		t.Fatalf("branch runs = %d, want maxParallel 2", len(runs))
	}
	run := runs[0]
	if run.Name != "item-1-review-specialist-review-api-compat-r1" || run.Spec.FanOut.Branch != "api-compat" || run.Spec.FanOut.Step != "specialist-review" ||
		run.Spec.AgentRef.Name != "api-compat-reviewer" || run.Spec.ModelTier != "fast" || run.Spec.SkillRefs[0].Name != "api-compat-review" ||
		run.Spec.Inputs[0] != "signal" || run.Spec.Outputs[0] != fanout.FindingsType || !strings.Contains(run.Spec.Task, "look at api-compat") {
		t.Fatalf("branch run = %s %+v", run.Name, run.Spec)
	}
	// A branch's export is never ingested (no Ingestor is wired: ingesting would panic).
	rig.dp.Exports = map[string]runtimepkg.Export{run.Name: {Path: "/nonexistent.bundle"}}
	rig.dp.Done = true
	for _, b := range []string{"api-compat", "correctness", "design"} {
		rig.succeed(b, 1, b[:3]+"-1")
	}
	rig.reconcileRuns(t)
	rig.reconcileRuns(t)
	if len(listAgentRuns(t, rig.c)) != 2 {
		t.Fatal("the judge started before every branch was terminal")
	}
	rig.reconcileItem(t) // the third branch starts as slots free
	if n := len(branchRuns(t, rig.c)); n != 3 {
		t.Fatalf("branch runs = %d, want 3", n)
	}
	for _, r := range branchRuns(t, rig.c) {
		if r.Status.ExportRef != "" {
			t.Fatalf("branch %s ingested an export", r.Name)
		}
	}
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	judgeJob, ok := rig.dp.Spec("default", "item-1", "item-1-review-judge-r1")
	if !ok || judgeJob.ReadOnly {
		t.Fatalf("the judge did not run, or ran read-only (%v)", judgeJob.ReadOnly)
	}
	// Every branch's run job is read-only: the data plane withholds its editing and shell tools.
	for _, r := range branchRuns(t, rig.c) {
		if job, ok := rig.dp.Spec("default", "item-1", r.Name); !ok || !job.ReadOnly {
			t.Fatalf("branch %s's run job is not read-only", r.Name)
		}
	}

	// Branch run names are DNS-safe and bounded, deterministically.
	long := strings.Repeat("x", 150)
	n1, n2 := fanout.RunName("Item_1", "review", "Specialist.Review", long, 3), fanout.RunName("Item_1", "review", "Specialist.Review", long, 3)
	if n1 != n2 || len(n1) > fanout.MaxRunName || !strings.HasSuffix(n1, "-r3") || strings.ContainsAny(n1, "_.ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		t.Fatalf("RunName = %q (len %d)", n1, len(n1))
	}
	if fanout.RunName("item-1", "review", "specialist-review", long+"y", 3) == n1 {
		t.Fatal("distinct long names collide")
	}

	// The global cap bounds running branches across steps.
	rig2 := newP1(t, p1Workflow(4, "a", "b", "c"))
	rig2.wi.MaxConcurrentBranches = 1
	rig2.dp.Done = false
	rig2.reconcileItem(t)
	res, err := rig2.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}})
	if err != nil || len(branchRuns(t, rig2.c)) != 1 || res.RequeueAfter == 0 {
		t.Fatalf("global cap: runs=%d requeue=%v err=%v, want 1 and a requeue", len(branchRuns(t, rig2.c)), res.RequeueAfter, err)
	}
}

// AC-P1-3: best effort — a failed branch is reported to the judge; none succeeded blocks.
func TestAC_P1_3_FailedBranchesAreBestEffort(t *testing.T) {
	rig := newP1(t, p1Workflow(4, "security", "design"))
	rig.succeed("design", 1, "des-1")
	rig.dp.Results["item-1-review-specialist-review-security-r1"] = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "model unavailable"}
	got := drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	if got.Status.Phase != "Done" {
		t.Fatalf("phase = %s", got.Status.Phase)
	}
	if len(rig.dp.StartedRuns("default", "item-1")) != 3 {
		t.Fatalf("runs = %v, want two branches (no retry) and the judge", rig.dp.StartedRuns("default", "item-1"))
	}
	job, _ := rig.dp.Spec("default", "item-1", "item-1-review-judge-r1")
	var summary struct {
		Branches []struct{ Branch, State, Reason, Agent string }
	}
	for _, in := range job.Inputs {
		if in.Type == fanout.SummaryType {
			_ = json.Unmarshal([]byte(in.Content), &summary)
		}
	}
	if len(summary.Branches) != 2 || summary.Branches[1].Branch != "security" || summary.Branches[1].State != "failed" ||
		!strings.Contains(summary.Branches[1].Reason, "model unavailable") || summary.Branches[0].State != "succeeded" || summary.Branches[1].Agent != "security-reviewer" {
		t.Fatalf("fan-out-summary = %+v", summary)
	}

	rig2 := newP1(t, p1Workflow(4, "security", "design"))
	rig2.dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "boom"}
	got = drive(t, rig2.wi, rig2.ar, rig2.c, "item-1", reached("Blocked"))
	if !strings.Contains(got.Status.Message, "no branch succeeded") || !strings.Contains(got.Status.Message, "security: ") {
		t.Fatalf("blocked message = %q", got.Status.Message)
	}
}

// AC-P1-4: the judge receives every branch's output, one file per branch.
func TestAC_P1_4_JudgeReceivesEveryBranchOutput(t *testing.T) {
	rig := newP1(t, p1Workflow(4, "security", "correctness", "design"))
	for _, b := range []string{"security", "correctness", "design"} {
		rig.succeed(b, 1, b[:3]+"-1", b[:3]+"-2")
	}
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	job, _ := rig.dp.Spec("default", "item-1", "item-1-review-judge-r1")
	names := map[string]bool{}
	for _, in := range job.Inputs {
		if in.Type == fanout.FindingsType {
			names[in.Name] = strings.Contains(in.Content, in.Name[len(fanout.FindingsType)+1:])
		}
	}
	if len(names) != 3 || !names["branch-findings-security"] || !names["branch-findings-correctness"] || !names["branch-findings-design"] {
		t.Fatalf("judge's branch inputs = %v", names)
	}
	// Branch artifacts are all live: one branch never supersedes another.
	var arts factoryv1.ArtifactList
	_ = rig.c.List(context.Background(), &arts)
	live := 0
	for _, a := range arts.Items {
		if a.Spec.ArtifactTypeRef.Name == fanout.FindingsType && !factoryv1.IsSuperseded(a.Labels) {
			live++
		}
	}
	if live != 3 {
		t.Fatalf("live branch-findings = %d, want 3", live)
	}
}

// AC-P1-5: publish refuses a judge report that loses or invents attribution.
func TestAC_P1_5_PublishChecksAttribution(t *testing.T) {
	rig := newP1(t, p1Workflow(4, "security", "design"))
	rig.succeed("security", 1, "sec-1", "sec-2")
	rig.succeed("design", 1, "des-1")
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done")) // the judge run exists
	deleteJudgeReports(t, rig.c)
	publish := (&tools.ArtifactPublisher{Client: rig.c, Types: artifactResolver(rig.c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{"pr-review-report": tools.ValidatorChain{&fanout.Validator{Client: rig.c}}}}).Tool()
	call := func(run, findings, dropped string) map[string]any {
		content := fmt.Sprintf(`{"verdict":"accepted","summary":"the change adds a thing to the code","rationale":"nothing blocks this change at all","accepted":["the thing"],"requiredChanges":[],"findings":[%s],"dropped":[%s]}`, findings, dropped)
		args, _ := json.Marshal(map[string]string{"artifactType": "pr-review-report", "content": content})
		out, err := publish(context.Background(), run, args)
		if err != nil {
			t.Fatal(err)
		}
		return out.(map[string]any)
	}
	f := func(refs string) string {
		return `{"severity":"non-blocking","path":"a.go","line":1,"message":"merged finding","raisedBy":[` + refs + `]}`
	}
	judge := "item-1-review-judge-r1"
	cases := map[string][2]string{
		"unknown branch":  {f(`{"branch":"perf","findingId":"p-1"}`) + "," + f(`{"branch":"security","findingId":"sec-1"},{"branch":"security","findingId":"sec-2"},{"branch":"design","findingId":"des-1"}`), ""},
		"unknown finding": {f(`{"branch":"security","findingId":"sec-9"},{"branch":"security","findingId":"sec-1"},{"branch":"security","findingId":"sec-2"},{"branch":"design","findingId":"des-1"}`), ""},
		"lost finding":    {f(`{"branch":"security","findingId":"sec-1"}`), `{"branch":"design","findingId":"des-1","reason":"wrong"}`},
		"family supplied": {f(`{"branch":"security","findingId":"sec-1","family":"openai"},{"branch":"security","findingId":"sec-2"},{"branch":"design","findingId":"des-1"}`), ""},
	}
	for name, c := range cases {
		if out := call(judge, c[0], c[1]); out["accepted"] != false || out["violations"] == nil {
			t.Errorf("%s: %v, want a repair error", name, out)
		}
	}
	ok := call(judge, f(`{"branch":"security","findingId":"sec-1"},{"branch":"design","findingId":"des-1"}`), `{"branch":"security","findingId":"sec-2","reason":"duplicate of security/sec-1"}`)
	if ok["accepted"] != true {
		t.Fatalf("a fully attributed report was refused: %v", ok)
	}
	// A run that is not a judge may not cite branches.
	plain := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "item-1-plain", Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "reviewer"}, Stage: "other", Step: "x", Outputs: []string{"pr-review-report"}}}
	if err := rig.c.Create(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
	if out := call("item-1-plain", f(`{"branch":"security","findingId":"sec-1"}`), ""); out["accepted"] != false {
		t.Fatalf("a non-judge citing branches was accepted: %v", out)
	}
}

// AC-P1-6: restart from the fan-out step re-runs every branch and the judge; from the judge only the judge.
func TestAC_P1_6_RestartFromFanOutOrJudge(t *testing.T) {
	rig := newP1(t, p1Workflow(4, "security", "design"))
	rig.succeed("security", 1, "sec-1")
	rig.succeed("design", 1, "des-1")
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))

	item := getItem(t, rig.c, "item-1")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "j", Stage: "review", Step: "judge"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	got := drive(t, rig.wi, rig.ar, rig.c, "item-1", func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Done" && i.Status.Round > 1 })
	round := got.Status.Round
	if n := len(branchRuns(t, rig.c)); n != 2 {
		t.Fatalf("restart from the judge re-ran branches: %d live", n)
	}
	job, ok := rig.dp.Spec("default", "item-1", fmt.Sprintf("item-1-review-judge-r%d", round))
	if !ok {
		t.Fatal("the judge did not re-run")
	}
	count := 0
	for _, in := range job.Inputs {
		if in.Type == fanout.FindingsType {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("re-run judge got %d branch inputs, want the kept 2", count)
	}

	item = getItem(t, rig.c, "item-1")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "f", Stage: "review", Step: "specialist-review"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	next := round + 1
	rig.succeed("security", int(next), "sec-1")
	rig.succeed("design", int(next), "des-1")
	got = drive(t, rig.wi, rig.ar, rig.c, "item-1", func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Done" && i.Status.Round > round })
	for _, r := range branchRuns(t, rig.c) {
		if !strings.HasSuffix(r.Name, fmt.Sprintf("-r%d", got.Status.Round)) {
			t.Fatalf("live branch %s is not of the restarted round %d", r.Name, got.Status.Round)
		}
	}
	if _, ok := rig.dp.Spec("default", "item-1", fmt.Sprintf("item-1-review-judge-r%d", got.Status.Round)); !ok {
		t.Fatal("the judge did not re-run after the fan-out restart")
	}
}

// AC-P1-7: the shipped workflows use the fan-out → judge pattern with the generic specialists.
func TestAC_P1_7_WorkflowsUseSpecialistsAndJudge(t *testing.T) {
	for file, judgeStep := range map[string]string{"pr-review.yaml": "review-change", "factory-plan.yaml": "ai-code-review"} {
		wf := workflowFromFile(t, file)
		c, err := workflow.Compile(wf)
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		stageName := map[string]string{"pr-review.yaml": "analyze", "factory-plan.yaml": "code-review"}[file]
		st, _ := c.Get(stageName)
		var fan, judge *workflow.Step
		for i := range st.Steps {
			switch st.Steps[i].Name {
			case "specialist-review":
				fan = &st.Steps[i]
			case judgeStep:
				judge = &st.Steps[i]
			}
		}
		if fan == nil || fan.FanOut == nil || judge == nil || judge.AgentRef.Name != "review-judge" || len(judge.InputsFrom) != 1 {
			t.Fatalf("%s: no specialist fan-out joined by review-judge", file)
		}
		var names []string
		for _, b := range fan.FanOut.Branches {
			names = append(names, b.Name+"="+b.AgentRef.Name)
		}
		if strings.Join(names, ",") != "security=security-reviewer,correctness=correctness-reviewer,design=design-reviewer,api-compat=api-compat-reviewer" {
			t.Fatalf("%s: branches = %v", file, names)
		}
	}
}

// AC-P1-8 (UI API half): a fan-out step exposes its branches with state, agent, run, finding count and failure reason.
func TestAC_P1_8_ItemDetailShowsFanOutBranches(t *testing.T) {
	rig := newP1(t, p1Workflow(4, "security", "design"))
	rig.succeed("design", 1, "des-1", "des-2")
	rig.dp.Results["item-1-review-specialist-review-security-r1"] = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "model unavailable"}
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	base := uiServer(t, &ui.Handler{Client: rig.c, Recorder: transcript.NewMemory(), Namespace: "default"})
	code, body := uiGet(t, base, "/api/v1/workitems/item-1")
	var d ui.ItemDetail
	if code != http.StatusOK || json.Unmarshal(body, &d) != nil {
		t.Fatalf("detail = %d", code)
	}
	steps := d.Stages[0].Steps
	if len(steps) != 2 || steps[0].Run != "" || len(steps[0].Branches) != 2 || steps[1].Run != "item-1-review-judge-r1" {
		t.Fatalf("steps = %+v", steps)
	}
	sec, des := steps[0].Branches[0], steps[0].Branches[1]
	if sec.Name != "security" || sec.Phase != "Failed" || !strings.Contains(sec.Message, "model unavailable") || sec.Agent != "security-reviewer" {
		t.Fatalf("security branch = %+v", sec)
	}
	if des.Phase != "Succeeded" || des.Findings == nil || *des.Findings != 2 || des.Run != "item-1-review-specialist-review-design-r1" {
		t.Fatalf("design branch = %+v", des)
	}
}

// withReviewAgents adds the review specialists and the judge (ADR-0170) to a test's objects.
func withReviewAgents(objs ...client.Object) []client.Object {
	for _, name := range []string{"security-reviewer", "correctness-reviewer", "design-reviewer", "api-compat-reviewer", "review-judge"} {
		objs = append(objs, stepAgent(name, name+" system prompt", "reasoning"))
	}
	return objs
}

// failingSource is a branch source that cannot resolve its branches.
type failingSource struct{}

func (failingSource) Branches(context.Context, fanout.Request) ([]fanout.Branch, error) {
	return nil, fmt.Errorf("the module list is unavailable")
}

// AC-P1-3 (source errors): a branch source that cannot resolve blocks the item with the reason, never fails it.
func TestAC_P1_3_UnresolvableBranchSourceBlocks(t *testing.T) {
	wf := p1Workflow(2, "security")
	wf.Spec.Phases[0].Stages[0].Steps[0].FanOut.Source = "broken"
	rig := newP1(t, wf)
	reg := fanout.Default()
	reg.Register("broken", failingSource{})
	rig.wi.BranchSources = reg
	got := drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Blocked"))
	if !strings.Contains(got.Status.Message, "the module list is unavailable") {
		t.Fatalf("message = %q", got.Status.Message)
	}
}

type staticViolations []string

func (v staticViolations) Validate(context.Context, *factoryv1.WorkItem, *factoryv1.AgentRun, string, string) ([]string, map[string]any, error) {
	return v, map[string]any{"repair": "fix " + v[0]}, nil
}

// AC-P1-5 (chained validators): every validator of a type reports, in one repair error.
func TestAC_P1_5_ValidatorChainReportsEverything(t *testing.T) {
	vs, details, err := tools.ValidatorChain{staticViolations{"a"}, staticViolations{"b"}}.Validate(context.Background(), nil, nil, "", "")
	if err != nil || len(vs) != 2 || !strings.Contains(details["repair"].(string), "fix a") || !strings.Contains(details["repair"].(string), "fix b") {
		t.Fatalf("chain = %v %v %v", vs, details, err)
	}
}
