// Acceptance tests for each-family fan-outs (MM4, ADR-0207).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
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
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

var mm4Branches = []string{"security", "correctness", "design", "api-compat"}

// eachFamilyWorkflow is spreadWorkflow with `spread: each-family` and a maxParallel bound.
func eachFamilyWorkflow(differ bool, maxParallel int32) *factoryv1.Workflow {
	wf := spreadWorkflow(differ)
	step := &wf.Spec.Phases[0].Stages[1].Steps[0]
	step.Model.Spread = workflow.SpreadEachFamily
	step.FanOut.MaxParallel = &maxParallel
	return wf
}

// tri is a provider with three coding families.
func tri() *factoryv1.ModelProvider {
	return mm1Provider("tri", false, map[string][]factoryv1.ModelCandidate{"coding": {
		{Model: "claude", Family: "anthropic"}, {Model: "gpt", Family: "openai"}, {Model: "gemini", Family: "google"}}})
}

// newMM4 is an MM1 rig whose WorkItem reconciler expands over the same pool the AgentRun reconciler selects from.
func newMM4(t *testing.T, wf *factoryv1.Workflow, providers ...client.Object) *mm1Rig {
	rig := newMM1(t, wf, providers...)
	pool := mm1Pool(rig.c, secret.Memory{"github-copilot/token": "k", "solo/token": "k", "tri/token": "k"})
	rig.ar.ModelPool = pool
	rig.wi.ModelPool = pool
	rig.wi.Events = rig.events
	return rig
}

// succeedEach scripts every (branch, family) run of a round to publish one finding.
func (r *mm1Rig) succeedEach(round int, families ...string) {
	for _, b := range mm4Branches {
		for _, f := range families {
			id := fanout.BranchID(b, f)
			r.dp.Results[fmt.Sprintf("item-1-review-specialist-review-%s-%s-r%d", b, f, round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded,
				Artifacts: []runtimepkg.Artifact{{Type: fanout.FindingsType, Format: "json", Content: p1Findings(id, b[:3]+"-1")}}}
		}
		r.dp.Results[fmt.Sprintf("item-1-review-specialist-review-%s-r%d", b, round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded,
			Artifacts: []runtimepkg.Artifact{{Type: fanout.FindingsType, Format: "json", Content: p1Findings(b, b[:3]+"-1")}}}
	}
}

// expanded lists the round's branch runs as `branch@family=observed family`, sorted.
func expanded(t *testing.T, c client.Client, round string) []string {
	var out []string
	for _, r := range branchRuns(t, c) {
		if r.Labels[factoryv1.RunRoundLabel] != round {
			continue
		}
		obs := ""
		if r.Status.Model != nil {
			obs = r.Status.Model.Family
		}
		out = append(out, fanout.RunBranchID(&r)+"="+obs)
	}
	slices.Sort(out)
	return out
}

func eventsOf(rig *mm1Rig, reason string) []string {
	var out []string
	for len(rig.events.Events) > 0 {
		if e := <-rig.events.Events; strings.HasPrefix(e, "Warning "+reason) {
			out = append(out, e)
		}
	}
	return out
}

// holdBranches reconciles the item n times and only its non-branch runs, so the fan-out's runs stay unfinished.
func (r *mm1Rig) holdBranches(t *testing.T, n int) {
	t.Helper()
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	for i := 0; i < n; i++ {
		if _, err := r.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		for _, run := range listAgentRuns(t, r.c) {
			if run.Spec.FanOut != nil {
				continue
			}
			if _, err := r.ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: run.Name, Namespace: "default"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// AC-MM4-1: each declared branch runs once per usable family, pinned and named deterministically, bounded by
// maxParallel, with the family set recorded on the item.
func TestAC_MM4_1_EachBranchRunsOncePerFamily(t *testing.T) {
	rig := newMM4(t, eachFamilyWorkflow(false, 3), copilot())
	rig.holdBranches(t, 6)
	if n := len(branchRuns(t, rig.c)); n != 3 {
		t.Fatalf("unfinished expanded runs = %d, want maxParallel 3", n)
	}
	round := getItem(t, rig.c, "item-1").Status.Round
	rig.succeedEach(int(round), "anthropic", "openai")
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))

	var want []string
	for _, b := range mm4Branches {
		for _, f := range []string{"anthropic", "openai"} {
			want = append(want, b+"@"+f+"="+f)
		}
	}
	slices.Sort(want)
	if got := expanded(t, rig.c, fmt.Sprint(round)); !slices.Equal(got, want) {
		t.Fatalf("expanded runs = %v, want %v", got, want)
	}
	run := runNamed(t, rig.c, "item-1-review-specialist-review-api-compat-openai-r")
	if run.Spec.FanOut.Branch != "api-compat" || run.Spec.FanOut.Family != "openai" || run.Spec.AgentRef.Name != "api-compat-reviewer" ||
		run.Status.Model.Model != "gpt-6.2-sol" || run.Status.Model.Diversity != factoryv1.DiversityMet {
		t.Fatalf("expanded run = %s %+v %+v", run.Name, run.Spec.FanOut, run.Status.Model)
	}
	rec := getItem(t, rig.c, "item-1").Status.FanOutFamilies
	if len(rec) != 1 || rec[0].Stage != "review" || rec[0].Step != "specialist-review" || rec[0].Round != round ||
		!slices.Equal(rec[0].Families, []string{"anthropic", "openai"}) || rec[0].Diversity != factoryv1.DiversityMet {
		t.Fatalf("status.fanOutFamilies = %+v", rec)
	}
}

// AC-MM4-2: the family set is resolved once per round: a pool change (or a lost status record) mid-round never
// re-expands it; a restart's new round expands over the current pool.
func TestAC_MM4_2_FamilySetIsResolvedOncePerRound(t *testing.T) {
	rig := newMM4(t, eachFamilyWorkflow(false, 2), copilot())
	rig.holdBranches(t, 6)
	// The pool gains a third family and the status record is lost: the round keeps its two families.
	if err := rig.c.Create(context.Background(), tri()); err != nil {
		t.Fatal(err)
	}
	item := getItem(t, rig.c, "item-1")
	item.Status.FanOutFamilies = nil
	if err := rig.c.Status().Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	round := item.Status.Round
	rig.succeedEach(int(round), "anthropic", "openai", "google")
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	if got := expanded(t, rig.c, fmt.Sprint(round)); len(got) != 8 || slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "google") }) {
		t.Fatalf("the round re-expanded: %v", got)
	}
	if rec := getItem(t, rig.c, "item-1").Status.FanOutFamilies; len(rec) != 1 || !slices.Equal(rec[0].Families, []string{"anthropic", "openai"}) {
		t.Fatalf("the recovered record = %+v", rec)
	}

	// A restart from the fan-out step is a new round: it expands over the pool as it is now.
	item = getItem(t, rig.c, "item-1")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "again", Stage: "review", Step: "specialist-review"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	next := getItem(t, rig.c, "item-1").Status.Round + 1
	rig.succeedEach(int(next), "anthropic", "openai", "google")
	drive(t, rig.wi, rig.ar, rig.c, "item-1", func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Done" && i.Status.Round > round })
	got := expanded(t, rig.c, fmt.Sprint(getItem(t, rig.c, "item-1").Status.FanOutFamilies[0].Round))
	if len(got) != 12 {
		t.Fatalf("the restarted round = %v, want 4 branches × 3 families", got)
	}
}

// AC-MM4-3: one usable family runs every branch once, unmet with a Warning; differFrom excludes the avoided family,
// falling back (unmet) when that leaves fewer than two.
func TestAC_MM4_3_OneFamilyAndDifferFrom(t *testing.T) {
	solo := mm1Provider("solo", false, map[string][]factoryv1.ModelCandidate{"coding": {{Model: "only", Family: "anthropic"}}})
	one := newMM4(t, eachFamilyWorkflow(false, 4), solo)
	one.succeedEach(2)
	drive(t, one.wi, one.ar, one.c, "item-1", reached("Done"))
	runs := branchRuns(t, one.c)
	if len(runs) != 4 {
		t.Fatalf("one family: %d runs, want each branch once", len(runs))
	}
	for _, r := range runs {
		if r.Spec.FanOut.Family != "" || r.Status.Model == nil || r.Status.Model.Diversity != factoryv1.DiversityUnmet {
			t.Fatalf("one-family run %s = %+v %+v", r.Name, r.Spec.FanOut, r.Status.Model)
		}
	}
	if rec := getItem(t, one.c, "item-1").Status.FanOutFamilies; len(rec) != 1 || rec[0].Diversity != factoryv1.DiversityUnmet {
		t.Fatalf("one-family record = %+v", rec)
	}
	if len(eventsOf(one, controller.ModelDiversityUnmetReason)) == 0 {
		t.Fatal("no ModelDiversityUnmet warning")
	}

	// Three families, differFrom implement (anthropic): every branch runs on openai and google.
	three := newMM4(t, eachFamilyWorkflow(true, 8), tri())
	three.succeedEach(2, "openai", "google")
	drive(t, three.wi, three.ar, three.c, "item-1", reached("Done"))
	got := expanded(t, three.c, "2")
	if len(got) != 8 || slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, "anthropic") }) {
		t.Fatalf("differFrom expansion = %v", got)
	}
	// Two families minus the implementer's: one left, each branch once on it, unmet.
	two := newMM4(t, eachFamilyWorkflow(true, 4), copilot())
	two.succeedEach(2)
	drive(t, two.wi, two.ar, two.c, "item-1", reached("Done"))
	if got := expanded(t, two.c, "2"); len(got) != 4 || slices.ContainsFunc(got, func(s string) bool { return !strings.HasSuffix(s, "=openai") }) {
		t.Fatalf("differFrom fallback = %v", got)
	}
	if rec := getItem(t, two.c, "item-1").Status.FanOutFamilies; rec[0].Diversity != factoryv1.DiversityUnmet {
		t.Fatalf("differFrom fallback record = %+v", rec)
	}
}

// AC-MM4-4: each-family has the families refusals (branch tiers, a plain step) and needs the step's tier — in the
// compiler and in the CRD schema.
func TestAC_MM4_4_EachFamilyRefusals(t *testing.T) {
	bad := map[string]func(w *factoryv1.Workflow){
		"branch tier": func(w *factoryv1.Workflow) {
			w.Spec.Phases[0].Stages[1].Steps[0].FanOut.Branches[0].Model = &factoryv1.AgentModel{Tier: "fast"}
		},
		"plain step": func(w *factoryv1.Workflow) {
			w.Spec.Phases[0].Stages[1].Steps[1].Model.Spread = workflow.SpreadEachFamily
		},
		"no tier": func(w *factoryv1.Workflow) { w.Spec.Phases[0].Stages[1].Steps[0].Model.Tier = "" },
	}
	for name, mutate := range bad {
		wf := eachFamilyWorkflow(false, 4)
		mutate(wf)
		if _, err := workflow.Compile(wf); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	if _, err := workflow.Compile(eachFamilyWorkflow(true, 4)); err != nil {
		t.Fatalf("a valid each-family workflow was refused: %v", err)
	}

	c := definitionClient(t)
	apply := func(name string, mutate func(*factoryv1.StepModel)) error {
		wf := eachFamilyWorkflow(false, 4)
		wf.ObjectMeta = metav1.ObjectMeta{Name: name, Namespace: "default"}
		mutate(wf.Spec.Phases[0].Stages[1].Steps[0].Model)
		return c.Create(context.Background(), wf)
	}
	if err := apply("mm4-ok", func(*factoryv1.StepModel) {}); err != nil {
		t.Fatalf("the API server refused each-family: %v", err)
	}
	if err := apply("mm4-no-tier", func(m *factoryv1.StepModel) { m.Tier = "" }); err == nil || !strings.Contains(err.Error(), "each-family needs model.tier") {
		t.Fatalf("each-family without a tier = %v", err)
	}
	if err := apply("mm4-bogus", func(m *factoryv1.StepModel) { m.Spread = "every" }); err == nil {
		t.Fatal("an unknown spread was accepted")
	}
}

// AC-MM4-5: best effort per (branch, family): a failed run is not retried and is named in the fan-out summary by its
// id; no successful run blocks the item.
func TestAC_MM4_5_FailedFamilyRunsAreBestEffort(t *testing.T) {
	rig := newMM4(t, eachFamilyWorkflow(false, 8), copilot())
	rig.succeedEach(2, "anthropic", "openai")
	rig.dp.Results["item-1-review-specialist-review-security-openai-r2"] = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "model unavailable"}
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	n := 0
	for _, r := range listAgentRuns(t, rig.c) {
		if strings.HasPrefix(r.Name, "item-1-review-specialist-review-security-openai") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("the failed run ran %d times", n)
	}
	var arts factoryv1.ArtifactList
	if err := rig.c.List(context.Background(), &arts); err != nil {
		t.Fatal(err)
	}
	var s struct {
		Branches []struct{ Branch, State, Family string } `json:"branches"`
	}
	for _, a := range arts.Items {
		if a.Spec.ArtifactTypeRef.Name == fanout.SummaryType {
			_ = json.Unmarshal([]byte(a.Spec.Content), &s)
		}
	}
	states := map[string]string{}
	for _, b := range s.Branches {
		states[b.Branch] = b.State
	}
	if len(s.Branches) != 8 || states["security@openai"] != "failed" || states["security@anthropic"] != "succeeded" {
		t.Fatalf("fan-out-summary = %+v", s.Branches)
	}

	all := newMM4(t, eachFamilyWorkflow(false, 8), copilot())
	all.dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "down"}
	all.dp.Results["item-1-implement-write-r1"] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "accepted"}
	got := drive(t, all.wi, all.ar, all.c, "item-1", reached("Blocked"))
	if !strings.Contains(got.Status.Message, "no branch succeeded") || !strings.Contains(got.Status.Message, "security@openai") {
		t.Fatalf("blocked message = %q", got.Status.Message)
	}
}

// AC-MM4-6: the judge receives every expanded branch output; it cites `<branch>@<family>` ids, and the recorded report
// attributes each finding to the declared branch with its observed family.
func TestAC_MM4_6_JudgeSeesEveryFamily(t *testing.T) {
	rig := newMM4(t, eachFamilyWorkflow(false, 8), copilot())
	rig.succeedEach(2, "anthropic", "openai")
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	job, ok := rig.dp.Spec("default", "item-1", "item-1-review-judge-r2")
	if !ok {
		t.Fatal("the judge did not run")
	}
	var names []string
	for _, in := range job.Inputs {
		if in.Type == fanout.FindingsType {
			names = append(names, in.Name)
			if !strings.Contains(in.Description, "cite it as branch") {
				t.Fatalf("input %s does not name its id: %q", in.Name, in.Description)
			}
		}
	}
	if len(names) != 8 || !slices.Contains(names, "branch-findings-security-openai") {
		t.Fatalf("judge inputs = %v", names)
	}
	deleteJudgeReports(t, rig.c)

	publish := (&tools.ArtifactPublisher{Client: rig.c, Types: artifactResolver(rig.c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{"pr-review-report": &fanout.Validator{Client: rig.c}},
		Enrichers:  map[string]tools.ArtifactEnricher{"pr-review-report": &fanout.FamilyStamper{Client: rig.c}}}).Tool()
	var dropped []string
	for _, b := range mm4Branches[1:] {
		for _, f := range []string{"anthropic", "openai"} {
			dropped = append(dropped, fmt.Sprintf(`{"branch":"%s@%s","findingId":"%s-1","reason":"duplicate"}`, b, f, b[:3]))
		}
	}
	report := func(refs string) []byte {
		content := `{"verdict":"accepted","summary":"the change adds a thing to the code","rationale":"nothing blocks this change at all","accepted":["the thing"],"requiredChanges":[],"findings":[` +
			`{"severity":"non-blocking","path":"a.go","line":1,"message":"merged finding","raisedBy":[` + refs + `]}],"dropped":[` + strings.Join(dropped, ",") + `]}`
		b, _ := json.Marshal(map[string]string{"artifactType": "pr-review-report", "content": content})
		return b
	}
	// The bare declared branch is not a branch id of an each-family round.
	if out, _ := publish(context.Background(), "item-1-review-judge-r2", report(`{"branch":"security","findingId":"sec-1"}`)); out.(map[string]any)["accepted"] != false {
		t.Fatalf("a bare branch was accepted: %v", out)
	}
	out, err := publish(context.Background(), "item-1-review-judge-r2", report(`{"branch":"security@anthropic","findingId":"sec-1"},{"branch":"security@openai","findingId":"sec-1"}`))
	if err != nil || out.(map[string]any)["accepted"] != true {
		t.Fatalf("publish = %v %v", out, err)
	}
	var rec factoryv1.Artifact
	if err := rig.c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: out.(map[string]any)["name"].(string)}, &rec); err != nil {
		t.Fatal(err)
	}
	var r struct {
		Findings []struct{ RaisedBy []fanout.Ref } `json:"findings"`
	}
	_ = json.Unmarshal([]byte(rec.Spec.Content), &r)
	refs := r.Findings[0].RaisedBy
	if len(refs) != 2 || refs[0] != (fanout.Ref{Branch: "security", FindingID: "sec-1", Family: "anthropic"}) ||
		refs[1] != (fanout.Ref{Branch: "security", FindingID: "sec-1", Family: "openai"}) {
		t.Fatalf("raisedBy = %+v", refs)
	}
}

// AC-MM4-7: the item detail lists each branch with its runs, one per family.
func TestAC_MM4_7_ItemDetailShowsBranchFamilies(t *testing.T) {
	rig := newMM4(t, eachFamilyWorkflow(false, 8), copilot())
	rig.succeedEach(2, "anthropic", "openai")
	rig.dp.Results["item-1-review-specialist-review-security-openai-r2"] = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "model unavailable"}
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	base := uiServer(t, &ui.Handler{Client: rig.c, Recorder: transcript.NewMemory(), Namespace: "default"})
	code, body := uiGet(t, base, "/api/v1/workitems/item-1")
	var d ui.ItemDetail
	if code != http.StatusOK || json.Unmarshal(body, &d) != nil {
		t.Fatalf("detail = %d", code)
	}
	branches := d.Stages[1].Steps[0].Branches
	if len(branches) != 4 || branches[0].Name != "security" || branches[0].Run != "" || len(branches[0].Runs) != 2 {
		t.Fatalf("branches = %+v", branches)
	}
	a, o := branches[0].Runs[0], branches[0].Runs[1]
	if a.Family != "anthropic" || a.Phase != "Succeeded" || a.Findings == nil || *a.Findings != 1 ||
		o.Family != "openai" || o.Phase != "Failed" || !strings.Contains(o.Message, "model unavailable") || o.Run != "item-1-review-specialist-review-security-openai-r2" {
		t.Fatalf("security runs = %+v", branches[0].Runs)
	}
}
