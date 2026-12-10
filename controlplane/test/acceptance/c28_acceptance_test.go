// Acceptance tests for C28 — a run never finishes over an unrecorded output, and the tool's answer is recorded
// (ADR-0176). The finish-side regression (publish + finish in one step) is the data plane's
// dataplane/test/acceptance/c28-finish.test.ts. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

func c28Run(outputs ...string) *factoryv1.AgentRun {
	return &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-implement-u2-r1", Namespace: "default"},
		Spec:       factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "implement", Outputs: outputs},
	}
}

// AC-C28-2: the factory answers finish's ledger query for the token's run only: declared, recorded and missing.
func TestAC_C28_2_OutputsRouteAnswersWhatIsRecorded(t *testing.T) {
	run := c28Run("source-code", "unit-result")
	recorded := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: run.Name + "-source-code", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: run.Spec.WorkItemRef, Stage: "implement",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "source-code"}, Content: "# code"},
	}
	c := testClient(t, testScheme(t), run, recorded)
	issuer := tokens.NewIssuer()
	srv := httptest.NewServer(&tools.OutputsHandler{Verifier: issuer, Outputs: &tools.RecordedOutputs{Client: c, Namespace: "default"}})
	defer srv.Close()

	if res, _ := http.Get(srv.URL + tools.OutputsPath); res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("no token: status %d, want 401", res.StatusCode)
	}
	tok, err := issuer.Issue(run.Name, tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+tools.OutputsPath, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("status %v %v", res, err)
	}
	var got tools.OutputStatus
	if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Declared, ",") != "source-code,unit-result" || strings.Join(got.Recorded, ",") != "source-code" ||
		strings.Join(got.Missing, ",") != "unit-result" {
		t.Fatalf("outputs = %+v", got)
	}
}

// incompleteRig: unit u1's first attempt succeeds but records no unit-result (the incident); later attempts do.
func incompleteRig(t *testing.T, loop *factoryv1.StageLoopSpec, all bool) *m4Rig {
	t.Helper()
	bundle, _ := m4Bundle(t)
	missing := runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "complete"}
	results := map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1":    missing,
		"item-1-implement-u1-r1-a2": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1":    unitRunResult("u2", "o2"),
	}
	if all {
		results["item-1-implement-u1-r1-a2"] = missing
	}
	wf := unitsWorkflow("units")
	wf.Spec.Phases[0].Stages[0].Loop = loop
	rig := newM4Rig(t, &checks.FakeExecutor{Sequence: []checks.Result{{Passed: true}}}, artifactTypeResource(t, "unit-result"), wf,
		itemWithRepos("item-1", "units", "repo-a"), unitsManifestArtifact("item-1", unitsManifest))
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Provider = unitsFake(bundle, results)
	return rig
}

// AC-C28-3: a Unit attempt that succeeded without recording its unit-result is incomplete: the run says what is
// missing, and the Unit is retried as `-a2` through the stage's loop instead of the item waiting forever.
func TestAC_C28_3_IncompleteUnitAttemptIsRetried(t *testing.T) {
	rig := incompleteRig(t, &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 2}, false)
	got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool { return len(unitRuns(t, rig, "u2")) > 0 })
	var a1 *factoryv1.AgentRun
	names := []string{}
	for _, r := range unitRuns(t, rig, "u1") {
		names = append(names, r.Name)
		if r.Name == "item-1-implement-u1-r1" {
			a1 = &r
		}
	}
	if len(names) != 2 || got.Status.Phase == "Blocked" {
		t.Fatalf("u1 runs = %v, item %s %q; want the incomplete attempt retried as -a2", names, got.Status.Phase, got.Status.Message)
	}
	c := meta.FindStatusCondition(a1.Status.Conditions, controller.OutputsRecordedCondition)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != controller.MissingOutputReason || !strings.Contains(c.Message, "unit-result") {
		t.Fatalf("a1 condition = %+v", c)
	}
}

// AC-C28-3: with no attempt left — or no loop at all — an incomplete attempt blocks the item with a readable message.
func TestAC_C28_3_IncompleteAttemptBlocksWhenNoAttemptIsLeft(t *testing.T) {
	for name, loop := range map[string]*factoryv1.StageLoopSpec{
		"exhausted": {When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 1},
		"no loop":   nil,
	} {
		t.Run(name, func(t *testing.T) {
			rig := incompleteRig(t, loop, true)
			got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool { return wi.Status.Phase == "Blocked" })
			if got.Status.Phase != "Blocked" || !strings.Contains(got.Status.Message, "unit u1 of stage implement") ||
				!strings.Contains(got.Status.Message, "unit-result") {
				t.Fatalf("item = %s %q", got.Status.Phase, got.Status.Message)
			}
		})
	}
}

// AC-C28-4: the tool surface records each factory tool's answer next to its request — a refusal and an error alike.
func TestAC_C28_4_ToolAnswerIsObserved(t *testing.T) {
	run := c28Run("unit-result")
	c := testClient(t, testScheme(t), run)
	recorder := transcript.NewMemory()
	surface := tools.NewSurface(recorder)
	surface.Register(tools.PublishArtifactDescriptor(), (&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default"}).Tool())

	_, _ = surface.Call(context.Background(), run.Name, "publish_artifact", json.RawMessage(`{"artifactType":"source-code","content":"x"}`))
	_, _ = surface.Call(context.Background(), run.Name, "publish_artifact", json.RawMessage(`{"content":"token=ghp_abcdefghijklmnopqrstuvwxyz0123456789"}`))

	var answers []string
	for _, e := range recorder.Snapshot(run.Name) {
		if e.Source == transcript.Observed && e.Role == "tool-result:publish_artifact" {
			answers = append(answers, e.Content)
		}
	}
	if len(answers) != 2 {
		t.Fatalf("answers = %v, want two tool-result entries", answers)
	}
	if !strings.Contains(answers[0], `"accepted":false`) || !strings.Contains(answers[0], "not one of the run's declared outputs") {
		t.Fatalf("refusal answer = %s", answers[0])
	}
	if !strings.Contains(answers[1], `"error"`) || !strings.Contains(answers[1], "artifactType is required") {
		t.Fatalf("error answer = %s", answers[1])
	}
	long := tools.Answer(map[string]string{"x": strings.Repeat("a", tools.MaxAnswer*2)}, nil)
	if len(long) > tools.MaxAnswer+32 || !strings.HasSuffix(long, "[truncated]") {
		t.Fatalf("answer is not bounded: %d bytes", len(long))
	}
	if red := tools.Answer(nil, errString("bad token ghp_abcdefghijklmnopqrstuvwxyz0123456789")); strings.Contains(red, "ghp_abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Fatalf("answer is not redacted: %s", red)
	}
}

type errString string

func (e errString) Error() string { return string(e) }
