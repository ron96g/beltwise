// Acceptance tests for model family diversity (MM1, ADR-0181, ADR-0188).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/modelselect"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// mm1Provider is a ModelProvider whose tiers list candidates (family per model).
func mm1Provider(name string, def bool, tiers map[string][]factoryv1.ModelCandidate) *factoryv1.ModelProvider {
	models := map[string]factoryv1.TierModels{}
	for t, cs := range tiers {
		models[t] = factoryv1.TierModels{Candidates: cs}
	}
	return &factoryv1.ModelProvider{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.ModelProviderSpec{Type: "openai-compatible", BaseURL: "https://" + name + ".example.com",
			SecretRef: &factoryv1.SecretKeySelector{Name: name, Key: "token"}, Models: models, Default: def},
	}
}

// copilot mirrors the authored github-copilot provider: two families per tier.
func copilot() *factoryv1.ModelProvider {
	two := []factoryv1.ModelCandidate{{Model: "claude-opus-5.5", Family: "anthropic"}, {Model: "gpt-6.2-sol", Family: "openai"}}
	return mm1Provider("github-copilot", false, map[string][]factoryv1.ModelCandidate{"coding": two, "reasoning": two,
		"fast": {{Model: "claude-haiku-5.5", Family: "anthropic"}, {Model: "gemini-3.8-flash", Family: "google"}}})
}

func mm1Pool(c client.Client, secrets secret.Memory) *modelselect.ProviderPool {
	return &modelselect.ProviderPool{Providers: &modelprovider.K8sResolver{Client: c, Namespace: "default"}, Secrets: secrets}
}

// countingSelector counts the selections, so a test proves a run is never re-selected.
type countingSelector struct{ n int }

func (s *countingSelector) Select(pool []modelselect.Candidate, c modelselect.Constraint) modelselect.Choice {
	s.n++
	return modelselect.FirstFit{}.Select(pool, c)
}

// AC-MM1-1: a tier is a string or a list of {model, family}; the authored providers apply; malformed tiers are refused.
func TestAC_MM1_1_TierMapsToFamilyTaggedCandidates(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()
	const ns = "mm1"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil && !strings.Contains(err.Error(), "already exists") {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(definitionsRoot, "model-providers", "providers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		obj := map[string]any{}
		if err := dec.Decode(&obj); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		if len(obj) == 0 {
			continue
		}
		u := &unstructured.Unstructured{Object: obj}
		u.SetNamespace(ns)
		if err := c.Create(ctx, u, client.FieldValidation(metav1.FieldValidationStrict)); err != nil && !strings.Contains(err.Error(), "already exists") {
			t.Fatalf("apply %s: %v", u.GetName(), err)
		}
	}
	r := &modelprovider.K8sResolver{Client: c, Namespace: ns}
	gc, err := r.Resolve(ctx, "github-copilot")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]modelprovider.Candidate{
		// Claude through chat completions, GPT through the Responses API (ADR-0189 §4).
		"reasoning": {{Model: "claude-opus-5.5", Family: "anthropic"}, {Model: "gpt-6.2-sol", Family: "openai"}},
		"coding":    {{Model: "claude-opus-5.5", Family: "anthropic"}, {Model: "gpt-6.2-sol", Family: "openai"}},
		"fast":      {{Model: "claude-haiku-5.5", Family: "anthropic"}, {Model: "gpt-6-luna", Family: "openai"}},
	}
	for tier, cs := range want {
		if !slices.Equal(gc.Candidates(tier), cs) {
			t.Fatalf("github-copilot %s = %v, want %v", tier, gc.Candidates(tier), cs)
		}
	}
	// A plain string is one candidate of the provider's own family.
	or, err := r.Resolve(ctx, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if got := or.Candidates("fast"); len(got) != 1 || got[0] != (modelprovider.Candidate{Model: "google/gemini-3.8-flash", Family: "openrouter"}) || or.Models["fast"] != "google/gemini-3.8-flash" {
		t.Fatalf("openrouter fast = %v", got)
	}
	// Malformed tiers are refused when decoded.
	for _, bad := range []string{`""`, `[]`, `[{"model":"x"}]`, `[{"model":"x","family":"a"},{"model":"x","family":"b"}]`, `42`} {
		var tm factoryv1.TierModels
		if err := json.Unmarshal([]byte(bad), &tm); err == nil {
			t.Errorf("tier %s was accepted", bad)
		}
	}
	// Both forms round-trip as authored.
	for _, good := range []string{`"m"`, `[{"model":"m","family":"f"}]`} {
		var tm factoryv1.TierModels
		if err := json.Unmarshal([]byte(good), &tm); err != nil {
			t.Fatal(err)
		}
		if out, _ := json.Marshal(tm); string(out) != good {
			t.Errorf("round-trip %s = %s", good, out)
		}
	}
}

// AC-MM1-2: the pool unions every usable provider, defaults first, and an earlier provider owns a family.
func TestAC_MM1_2_CandidatePoolAcrossProviders(t *testing.T) {
	anthropic := &factoryv1.ModelProvider{ObjectMeta: metav1.ObjectMeta{Name: "anthropic", Namespace: "default"},
		Spec: factoryv1.ModelProviderSpec{Type: "anthropic", SecretRef: &factoryv1.SecretKeySelector{Name: "anthropic", Key: "token"},
			Models: factoryv1.TierStrings(map[string]string{"coding": "claude-sonnet-5"}), Default: true}}
	openai := mm1Provider("openai", false, map[string][]factoryv1.ModelCandidate{"coding": {{Model: "sol", Family: "openai"}}})
	c := testClient(t, testScheme(t), copilot(), anthropic, openai)
	// openai's secret does not resolve: unusable.
	res, err := mm1Pool(c, secret.Memory{"anthropic/token": "k", "github-copilot/token": "k"}).Candidates(context.Background(), "coding")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range res.Candidates {
		got = append(got, p.Provider+"/"+p.Model+"/"+p.Family)
	}
	// anthropic (default) owns the anthropic family; Copilot still adds openai.
	if strings.Join(got, ",") != "anthropic/claude-sonnet-5/anthropic,github-copilot/gpt-6.2-sol/openai" {
		t.Fatalf("pool = %v", got)
	}
	if _, err := mm1Pool(c, secret.Memory{}).Candidates(context.Background(), "coding"); err == nil {
		t.Fatal("a pool with no usable provider must be an error")
	}
}

// AC-MM1-3: the pure selector.
func TestAC_MM1_3_SelectorIsPureAndFallsBack(t *testing.T) {
	a, o, g := modelselect.Candidate{Model: "opus", Family: "anthropic"}, modelselect.Candidate{Model: "sol", Family: "openai"}, modelselect.Candidate{Model: "flash", Family: "google"}
	a2 := modelselect.Candidate{Model: "sonnet", Family: "anthropic"}
	pool := []modelselect.Candidate{a, a2, o, g}
	sel := modelselect.FirstFit{}
	cases := []struct {
		name string
		pool []modelselect.Candidate
		c    modelselect.Constraint
		want modelselect.Candidate
		div  modelselect.Diversity
	}{
		{"unconstrained", pool, modelselect.Constraint{}, a, modelselect.Unconstrained},
		{"avoid anthropic", pool, modelselect.Constraint{Avoid: []string{"anthropic"}}, o, modelselect.Met},
		{"avoid all", []modelselect.Candidate{a, a2}, modelselect.Constraint{Avoid: []string{"anthropic"}}, a, modelselect.Unmet},
		{"spread 0", pool, modelselect.Constraint{Spread: true, Slot: 0}, a, modelselect.Met},
		{"spread 1", pool, modelselect.Constraint{Spread: true, Slot: 1}, o, modelselect.Met},
		{"spread 2", pool, modelselect.Constraint{Spread: true, Slot: 2}, g, modelselect.Met},
		{"spread 3 wraps", pool, modelselect.Constraint{Spread: true, Slot: 3}, a, modelselect.Met},
		{"spread after avoid", pool, modelselect.Constraint{Avoid: []string{"anthropic"}, Spread: true, Slot: 1}, g, modelselect.Met},
		{"spread one family", []modelselect.Candidate{a, a2}, modelselect.Constraint{Spread: true, Slot: 1}, a, modelselect.Unmet},
	}
	for _, tc := range cases {
		got := sel.Select(tc.pool, tc.c)
		if got.Candidate != tc.want || got.Diversity != tc.div {
			t.Errorf("%s: %+v, want %v %s", tc.name, got, tc.want, tc.div)
		}
		if tc.div == modelselect.Unmet && got.Reason == "" {
			t.Errorf("%s: unmet without a reason", tc.name)
		}
		if again := sel.Select(tc.pool, tc.c); again != got {
			t.Errorf("%s: not deterministic", tc.name)
		}
	}
}

// mm1Rig drives an item with a pool-aware AgentRun reconciler.
type mm1Rig struct {
	c      client.Client
	dp     *runtimepkg.Fake
	wi     *controller.WorkItemReconciler
	ar     *controller.AgentRunReconciler
	sel    *countingSelector
	events *record.FakeRecorder
}

func newMM1(t *testing.T, wf *factoryv1.Workflow, providers ...client.Object) *mm1Rig {
	scheme := testScheme(t)
	objs := append([]client.Object{wf, itemOf("item-1", wf.Name), artifactTypeResource(t, fanout.FindingsType),
		artifactTypeResource(t, fanout.SummaryType), artifactTypeResource(t, "pr-review-report")}, providers...)
	c := testClient(t, scheme, objs...)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "accepted",
		Artifacts: []runtimepkg.Artifact{{Type: "pr-review-report", Format: "json", Content: minimalPRReviewReport}}}
	dp.Results = map[string]runtimepkg.RunResult{}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	sel := &countingSelector{}
	events := record.NewFakeRecorder(50)
	ar.ModelPool = mm1Pool(c, secret.Memory{"github-copilot/token": "k", "solo/token": "k"})
	ar.ModelSelector = sel
	ar.Events = events
	return &mm1Rig{c: c, dp: dp, wi: wi, ar: ar, sel: sel, events: events}
}

// runNamed finds the run of stage/step (any round) by its name prefix `<item>-<stage>-<step>-r`.
func runNamed(t *testing.T, c client.Client, prefix string) factoryv1.AgentRun {
	t.Helper()
	for _, r := range listAgentRuns(t, c) {
		if strings.HasPrefix(r.Name, prefix) {
			return r
		}
	}
	t.Fatalf("no run %s*", prefix)
	return factoryv1.AgentRun{}
}

// implementThenReview is implement (one step) → review (one step differing from implement).
func implementThenReview() *factoryv1.Workflow {
	return workflowOf("div",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{Name: "write", AgentRef: &factoryv1.LocalRef{Name: "developer"}, Model: &factoryv1.StepModel{Tier: "coding"}}}
		}),
		stage("review", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{Name: "check", AgentRef: &factoryv1.LocalRef{Name: "reviewer"},
				Model: &factoryv1.StepModel{Tier: "coding", DifferFrom: []string{"implement"}}}}
		}))
}

// AC-MM1-4: differFrom avoids the implementer's observed family; chosen once; unmet is a Warning, never a block.
func TestAC_MM1_4_DifferFromAvoidsTheImplementersFamily(t *testing.T) {
	rig := newMM1(t, implementThenReview(), copilot())
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	impl := runNamed(t, rig.c, "item-1-implement-write-r")
	rev := runNamed(t, rig.c, "item-1-review-check-r")
	if m := impl.Status.Model; m == nil || m.Family != "anthropic" || m.Provider != "github-copilot" || m.Model != "claude-opus-5.5" || m.Tier != "coding" || m.Diversity != factoryv1.DiversityUnconstrained {
		t.Fatalf("implement model = %+v", impl.Status.Model)
	}
	if s := rev.Spec.ModelSelection; s == nil || !slices.Equal(s.AvoidFamilies, []string{"anthropic"}) || !slices.Equal(s.DifferFrom, []string{"implement"}) {
		t.Fatalf("review selection = %+v", rev.Spec.ModelSelection)
	}
	if m := rev.Status.Model; m == nil || m.Family != "openai" || m.Model != "gpt-6.2-sol" || m.Diversity != factoryv1.DiversityMet || !strings.Contains(m.Reason, "implement") {
		t.Fatalf("review model = %+v", rev.Status.Model)
	}
	// Chosen once per run: further reconciles never re-select.
	if rig.sel.n != 2 {
		t.Fatalf("selections = %d, want 2 (one per run)", rig.sel.n)
	}
	rig.reconcileRuns(t)
	if rig.sel.n != 2 {
		t.Fatalf("a reconcile re-selected: %d", rig.sel.n)
	}

	// With one family, the review falls back, records unmet, warns, and still runs to Done.
	solo := mm1Provider("solo", false, map[string][]factoryv1.ModelCandidate{"coding": {{Model: "only", Family: "anthropic"}}})
	one := newMM1(t, implementThenReview(), solo)
	if got := drive(t, one.wi, one.ar, one.c, "item-1", reached("Done")); got.Status.Phase != "Done" {
		t.Fatalf("one family blocked the item: %s", got.Status.Phase)
	}
	m := runNamed(t, one.c, "item-1-review-check-r").Status.Model
	if m == nil || m.Family != "anthropic" || m.Diversity != factoryv1.DiversityUnmet || m.Reason == "" {
		t.Fatalf("unmet model = %+v", m)
	}
	// No usable pool: the run still starts, with a ModelPoolUnavailable Warning and no status.model.
	none := newMM1(t, implementThenReview())
	if got := drive(t, none.wi, none.ar, none.c, "item-1", reached("Done")); got.Status.Phase != "Done" {
		t.Fatalf("no pool blocked the item: %s", got.Status.Phase)
	}
	poolWarned := false
	for len(none.events.Events) > 0 {
		e := <-none.events.Events
		poolWarned = poolWarned || strings.HasPrefix(e, "Warning "+controller.ModelPoolUnavailableReason)
	}
	if !poolWarned || runNamed(t, none.c, "item-1-review-check-r").Status.Model != nil {
		t.Fatal("no ModelPoolUnavailable warning, or a model was recorded without a pool")
	}
	warned := false
	for len(one.events.Events) > 0 {
		e := <-one.events.Events
		warned = warned || strings.HasPrefix(e, "Warning "+controller.ModelDiversityUnmetReason)
	}
	if !warned {
		t.Fatal("no ModelDiversityUnmet warning")
	}
}

func (r *mm1Rig) reconcileRuns(t *testing.T) {
	(&p1Rig{c: r.c, ar: r.ar}).reconcileRuns(t)
}

// AC-MM1-5: the proxy routes a run's token to its recorded model and records provider and family.
func TestAC_MM1_5_ProxyRoutesTheRunToItsChosenModel(t *testing.T) {
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec:   factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "review", Step: "check"},
		Status: factoryv1.AgentRunStatus{Model: &factoryv1.RunModel{Provider: "github-copilot", Model: "gpt-6.2-sol", Family: "openai", Tier: "coding"}}}
	c := testClient(t, testScheme(t), copilot(), run)
	providers := &modelprovider.K8sResolver{Client: c, Namespace: "default"}
	issuer := tokens.NewIssuer()
	recorder := transcript.NewMemory()
	upstream := &capturingUpstream{}
	p := &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder,
		Resolver: &proxy.ProviderResolver{Providers: providers, Secrets: secret.Memory{"github-copilot/token": "k"}},
		Runs:     &proxy.AgentRunModels{Runs: c, Providers: providers, Namespace: "default"}}
	token, _ := issuer.Issue("run-1", tokens.Grant{})
	for _, asked := range []string{"tier:coding", "tier:fast", "claude-opus-5.5"} {
		if w := postModel(t, p, token, `{"model":"`+asked+`","messages":[]}`); w.Code != 200 {
			t.Fatalf("%s: %d %s", asked, w.Code, w.Body.String())
		}
		if !strings.Contains(string(upstream.body), `"model":"gpt-6.2-sol"`) {
			t.Fatalf("%s: the run switched models: %s", asked, upstream.body)
		}
	}
	rec := recorder.Snapshot("run-1")
	e := rec[0].Content
	if !strings.Contains(e, `"provider":"github-copilot"`) || !strings.Contains(e, `"family":"openai"`) || strings.Contains(e, "requestedDiffers") {
		t.Fatalf("observed record = %s", e)
	}
	// A request naming another tier or model is recorded as differing, and still routed to the chosen model.
	for _, r := range rec[1:] {
		if !strings.Contains(r.Content, `"requestedDiffers":true`) {
			t.Fatalf("a differing request was not recorded: %s", r.Content)
		}
	}
	if w := postModel(t, p, token, `not json`); w.Code != 400 {
		t.Fatalf("a non-JSON body = %d, want 400", w.Code)
	}
	// A token with no recorded model resolves through the providers as before.
	other, _ := issuer.Issue("chat-1", tokens.Grant{})
	if w := postModel(t, p, other, `{"model":"tier:coding","messages":[]}`); w.Code != 200 || !strings.Contains(string(upstream.body), `"model":"claude-opus-5.5"`) {
		t.Fatalf("unrecorded run: %d %s", w.Code, upstream.body)
	}
	if e := recorder.Snapshot("chat-1")[0].Content; !strings.Contains(e, `"family":"anthropic"`) {
		t.Fatalf("observed record without family: %s", e)
	}
}

// spreadWorkflow is implement → review (fan-out spread over families, optionally differing from implement) → judge.
func spreadWorkflow(differ bool) *factoryv1.Workflow {
	wf := implementThenReview()
	var bs []factoryv1.FanOutBranchSpec
	for _, b := range []string{"security", "correctness", "design", "api-compat"} {
		br := p1Branch(b)
		br.Model = nil
		bs = append(bs, br)
	}
	m := &factoryv1.StepModel{Tier: "coding", Spread: workflow.SpreadFamilies}
	if differ {
		m.DifferFrom = []string{"implement"}
	}
	wf.Spec.Phases[0].Stages[1].Steps = []factoryv1.StageStepSpec{
		{Name: "specialist-review", Inputs: []string{"signal"}, Model: m,
			FanOut: &factoryv1.FanOutSpec{Output: fanout.FindingsType, Branches: bs}},
		{Name: "judge", AgentRef: &factoryv1.LocalRef{Name: "review-judge"}, Inputs: []string{"signal", fanout.SummaryType},
			Model:      &factoryv1.StepModel{Tier: "coding", DifferFrom: []string{"implement"}},
			InputsFrom: []factoryv1.StepInputSpec{{Type: fanout.FindingsType, From: "specialist-review", All: true}},
			Outputs:    []string{"pr-review-report"}, Outcomes: []string{"accepted", "partially-accepted", "rejected"}},
	}
	return wf
}

func branchFamilies(t *testing.T, c client.Client) string {
	var out []string
	for _, b := range []string{"security", "correctness", "design", "api-compat"} {
		for _, r := range branchRuns(t, c) {
			if r.Spec.FanOut.Branch == b && r.Status.Model != nil {
				out = append(out, b+"="+r.Status.Model.Family)
			}
		}
	}
	return strings.Join(out, ",")
}

func (r *mm1Rig) succeedAll(round int) {
	for _, b := range []string{"security", "correctness", "design", "api-compat"} {
		r.dp.Results[fmt.Sprintf("item-1-review-specialist-review-%s-r%d", b, round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded,
			Artifacts: []runtimepkg.Artifact{{Type: fanout.FindingsType, Format: "json", Content: p1Findings(b, b[:3]+"-1")}}}
	}
}

// AC-MM1-6: a fan-out spreads its branches over the families left after differFrom; deterministic; compiler refusals.
func TestAC_MM1_6_FanOutSpreadsBranchesAcrossFamilies(t *testing.T) {
	rig := newMM1(t, spreadWorkflow(false), copilot())
	rig.succeedAll(2)
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	if got := branchFamilies(t, rig.c); got != "security=anthropic,correctness=openai,design=anthropic,api-compat=openai" {
		t.Fatalf("spread = %s", got)
	}
	// A restart from the fan-out step gives every branch the same family again.
	item := getItem(t, rig.c, "item-1")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "again", Stage: "review", Step: "specialist-review"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	round := getItem(t, rig.c, "item-1").Status.Round + 1
	rig.succeedAll(int(round))
	drive(t, rig.wi, rig.ar, rig.c, "item-1", func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Done" && i.Status.Round > 1 })
	if got := branchFamilies(t, rig.c); got != "security=anthropic,correctness=openai,design=anthropic,api-compat=openai" {
		t.Fatalf("restarted spread = %s", got)
	}

	// differFrom wins over spread: every specialist runs on the family that did not implement.
	diff := newMM1(t, spreadWorkflow(true), copilot())
	diff.succeedAll(2)
	drive(t, diff.wi, diff.ar, diff.c, "item-1", reached("Done"))
	if got := branchFamilies(t, diff.c); got != "security=openai,correctness=openai,design=openai,api-compat=openai" {
		t.Fatalf("differFrom+spread = %s", got)
	}
	// One family: the spread falls back and is unmet.
	solo := mm1Provider("solo", false, map[string][]factoryv1.ModelCandidate{"coding": {{Model: "only", Family: "anthropic"}}})
	one := newMM1(t, spreadWorkflow(false), solo)
	one.succeedAll(2)
	drive(t, one.wi, one.ar, one.c, "item-1", reached("Done"))
	for _, r := range branchRuns(t, one.c) {
		if r.Status.Model == nil || r.Status.Model.Diversity != factoryv1.DiversityUnmet {
			t.Fatalf("one-family branch %s = %+v", r.Name, r.Status.Model)
		}
	}

	// The compiler refuses a spread with branch tiers, a spread on a plain step, and an unknown differFrom.
	bad := map[string]func(w *factoryv1.Workflow){
		"branch tier with spread": func(w *factoryv1.Workflow) {
			w.Spec.Phases[0].Stages[1].Steps[0].FanOut.Branches[0].Model = &factoryv1.AgentModel{Tier: "fast"}
		},
		"spread on a plain step": func(w *factoryv1.Workflow) {
			w.Spec.Phases[0].Stages[1].Steps[1].Model.Spread = workflow.SpreadFamilies
		},
		"unknown stage": func(w *factoryv1.Workflow) {
			w.Spec.Phases[0].Stages[1].Steps[1].Model.DifferFrom = []string{"nowhere"}
		},
		"unknown step": func(w *factoryv1.Workflow) {
			w.Spec.Phases[0].Stages[1].Steps[1].Model.DifferFrom = []string{"implement/nope"}
		},
	}
	for name, mutate := range bad {
		wf := spreadWorkflow(false)
		mutate(wf)
		if _, err := workflow.Compile(wf); err == nil {
			t.Errorf("%s: compiled", name)
		}
	}
	ok := spreadWorkflow(true)
	ok.Spec.Phases[0].Stages[1].Steps[1].Model.DifferFrom = []string{"implement/write"}
	if _, err := workflow.Compile(ok); err != nil {
		t.Fatalf("stage/step differFrom refused: %v", err)
	}
}

// AC-MM1-7: raisedBy families and the fan-out-summary families are observed, written by the factory.
func TestAC_MM1_7_FamiliesInReportsAreObserved(t *testing.T) {
	rig := newMM1(t, spreadWorkflow(false), copilot())
	rig.succeedAll(2)
	rig.dp.Results["item-1-review-specialist-review-design-r2"] = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "model unavailable"}
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	deleteJudgeReports(t, rig.c)

	var arts factoryv1.ArtifactList
	if err := rig.c.List(context.Background(), &arts); err != nil {
		t.Fatal(err)
	}
	var summary string
	for _, a := range arts.Items {
		if a.Spec.ArtifactTypeRef.Name == fanout.SummaryType {
			summary = a.Spec.Content
		}
	}
	var s struct {
		Branches []struct{ Branch, State, Family string } `json:"branches"`
	}
	_ = json.Unmarshal([]byte(summary), &s)
	got := map[string]string{}
	for _, b := range s.Branches {
		got[b.Branch+"/"+b.State] = b.Family
	}
	if got["design/failed"] != "anthropic" || got["correctness/succeeded"] != "openai" || got["security/succeeded"] != "anthropic" {
		t.Fatalf("fan-out-summary families = %v (%s)", got, summary)
	}

	publish := (&tools.ArtifactPublisher{Client: rig.c, Types: artifactResolver(rig.c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{"pr-review-report": &fanout.Validator{Client: rig.c}},
		Enrichers:  map[string]tools.ArtifactEnricher{"pr-review-report": &fanout.FamilyStamper{Client: rig.c}}}).Tool()
	f := func(refs string) string {
		return `{"severity":"non-blocking","path":"a.go","line":1,"message":"merged finding","raisedBy":[` + refs + `]}`
	}
	content := `{"verdict":"accepted","summary":"the change adds a thing to the code","rationale":"nothing blocks this change at all","accepted":["the thing"],"requiredChanges":[],"findings":[` +
		f(`{"branch":"security","findingId":"sec-1"},{"branch":"correctness","findingId":"cor-1"}`) + `],"dropped":[{"branch":"api-compat","findingId":"api-1","reason":"duplicate"}]}`
	args, _ := json.Marshal(map[string]string{"artifactType": "pr-review-report", "content": content})
	// An agent-supplied (false) family is refused at publish: the validator runs before the stamp, nothing is recorded.
	bad, _ := json.Marshal(map[string]string{"artifactType": "pr-review-report", "content": strings.Replace(content, `"findingId":"sec-1"`, `"findingId":"sec-1","family":"google"`, 1)})
	if out, _ := publish(context.Background(), "item-1-review-judge-r2", bad); out.(map[string]any)["accepted"] != false || out.(map[string]any)["duplicate"] == true {
		t.Fatalf("an agent-supplied family was accepted: %v", out)
	}
	out, err := publish(context.Background(), "item-1-review-judge-r2", args)
	if err != nil || out.(map[string]any)["accepted"] != true {
		t.Fatalf("publish = %v %v", out, err)
	}
	var rec factoryv1.Artifact
	if err := rig.c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: out.(map[string]any)["name"].(string)}, &rec); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Findings []struct{ RaisedBy []fanout.Ref } `json:"findings"`
	}
	_ = json.Unmarshal([]byte(rec.Spec.Content), &report)
	refs := report.Findings[0].RaisedBy
	if len(refs) != 2 || refs[0].Family != "anthropic" || refs[1].Family != "openai" {
		t.Fatalf("raisedBy = %+v", refs)
	}
	// The stamper itself never keeps a non-observed family (defence in depth, rule 14).
	stamped, err := fanout.StampFamilies(`{"findings":[{"raisedBy":[{"branch":"design","findingId":"d","family":"google"},{"branch":"ghost","findingId":"g","family":"xai"}]}]}`, map[string]string{"design": ""})
	if err != nil || strings.Contains(stamped, "family") {
		t.Fatalf("a non-observed family survived: %s %v", stamped, err)
	}
}

// AC-MM1-8: the authored workflows declare the relation, never a vendor.
func TestAC_MM1_8_AuthoredWorkflowsDeclareDiversity(t *testing.T) {
	step := func(c *workflow.Compiled, stage, name string) workflow.Step {
		st, ok := c.Get(stage)
		if !ok {
			t.Fatalf("no stage %s", stage)
		}
		for _, s := range st.Steps {
			if s.Name == name {
				return s
			}
		}
		t.Fatalf("no step %s/%s", stage, name)
		return workflow.Step{}
	}
	fp, err := workflow.Compile(workflowFromFile(t, "factory-plan.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for ref, want := range map[string]string{
		"code-review/specialist-review": "implement", "code-review/ai-code-review": "implement", "verify/verify-against-spec": "implement",
		"feedback-review/review-feedback-change": "address-feedback", "feedback-verify/verify-feedback-change": "address-feedback",
	} {
		st, name, _ := strings.Cut(ref, "/")
		if got := step(fp, st, name).DifferFrom; !slices.Equal(got, []string{want}) {
			t.Errorf("factory-plan %s differFrom = %v, want [%s]", ref, got, want)
		}
	}
	pr, err := workflow.Compile(workflowFromFile(t, "pr-review.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if s := step(pr, "analyze", "specialist-review"); !s.Spread || len(s.DifferFrom) != 0 {
		t.Fatalf("pr-review specialists = spread %v differFrom %v", s.Spread, s.DifferFrom)
	}
	if s := step(pr, "analyze", "review-change"); len(s.DifferFrom) != 0 {
		t.Fatalf("pr-review judge differFrom = %v", s.DifferFrom)
	}
}
