// Acceptance tests for C18 — one generic loop: failed checks are retried with feedback (ADR-0156). envtest, the real
// engine and check controller, a fake data plane and a scripted check executor. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

const goFailLog = "=== RUN TestCache\n--- FAIL: TestCache (0.00s)\n    cache_test.go:12: want 1, got 2\nFAIL\nFAIL\texample.com/repo-a\t0.01s\n"

// retryRig is a Units item whose implement stage retries a Unit on a failed readiness check (maxAttempts redos).
func retryRig(t *testing.T, exec *checks.FakeExecutor, maxAttempts int32) *m4Rig {
	t.Helper()
	bundle, _ := m4Bundle(t)
	results := map[string]runtimepkg.RunResult{}
	for _, n := range []string{"item-1-implement-u1-r1", "item-1-implement-u1-r1-a2", "item-1-implement-u1-r1-a3", "item-1-implement-u2-r1"} {
		u := "u1"
		if strings.Contains(n, "u2") {
			u = "u2"
		}
		results[n] = unitRunResult(u, "o"+u[1:])
	}
	wf := unitsWorkflow("units")
	wf.Spec.Phases[0].Stages[0].Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: maxAttempts}
	rig := newM4Rig(t, exec, artifactTypeResource(t, "unit-result"), wf, itemWithRepos("item-1", "units", "repo-a"),
		unitsManifestArtifact("item-1", unitsManifest))
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Provider = unitsFake(bundle, results)
	return rig
}

func unitRuns(t *testing.T, rig *m4Rig, unit string) []factoryv1.AgentRun {
	var out []factoryv1.AgentRun
	for _, r := range listAgentRuns(t, rig.c) {
		if r.Spec.Unit == unit {
			out = append(out, r)
		}
	}
	return out
}

// AC-C18-3: a Unit whose readiness check fails is re-attempted — only that Unit — as a deterministic `-a2` run that
// reads a check-failures artifact (recorded by the control plane, owned by the item, with the extracted Go failures and
// the log tail) and starts from the failed attempt's exported commit; once its checks pass the next Unit starts.
func TestAC_C18_3_FailedCheckRetriesTheUnitWithFeedback(t *testing.T) {
	exec := &checks.FakeExecutor{Sequence: []checks.Result{{Passed: false, ExitCode: 1, Log: goFailLog}}}
	rig := retryRig(t, exec, 2)
	got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool { return len(unitRuns(t, rig, "u2")) > 0 })
	u1 := unitRuns(t, rig, "u1")
	if len(u1) != 2 || got.Status.Phase == "Blocked" {
		t.Fatalf("u1 attempts = %d phase %s %q, want 2", len(u1), got.Status.Phase, got.Status.Message)
	}
	var a1, a2 factoryv1.AgentRun
	for _, r := range u1 {
		if strings.HasSuffix(r.Name, "-a2") {
			a2 = r
		} else {
			a1 = r
		}
	}
	if a2.Name != "item-1-implement-u1-r1-a2" || a2.Labels[factoryv1.RunAttemptLabel] != "2" {
		t.Fatalf("retry run = %q %v", a2.Name, a2.Labels)
	}
	spec, ok := rig.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", a2.Name)
	var fb string
	for _, in := range spec.Inputs {
		if in.Type == "check-failures" {
			fb = in.Content
		}
	}
	var body struct {
		Attempt int
		Checks  []struct {
			Check, Repository, LogTail string
			ExitCode                   int
			Failures                   []struct{ Test, File, Message string }
		}
	}
	if !ok || json.Unmarshal([]byte(fb), &body) != nil || body.Attempt != 1 || len(body.Checks) != 1 || body.Checks[0].Check != "unit-tests" ||
		body.Checks[0].ExitCode != 1 || !strings.Contains(body.Checks[0].LogTail, "--- FAIL: TestCache") || len(body.Checks[0].Failures) == 0 ||
		body.Checks[0].Failures[0].Test != "TestCache" {
		t.Fatalf("check-failures input = %q", fb)
	}
	if a1.Status.ExportRef == "" || len(spec.Seeds) == 0 || spec.Seeds[0].Commit != a1.Status.ExportRef {
		t.Fatalf("a2 seeds = %+v, want a1's export %s", spec.Seeds, a1.Status.ExportRef)
	}
	if !strings.Contains(spec.Task.User, "attempt 2") {
		t.Fatalf("task = %q", spec.Task)
	}
	if n := len(unitRuns(t, rig, "u2")); n != 1 {
		t.Fatalf("u2 runs = %d, want 1 (untouched by u1's retry)", n)
	}
}

// AC-C18-4: when a Unit's retries are used up the item is Blocked (not Failed), naming the Unit, the signal and the
// last failure; a restart resets the counter and the Unit is attempted again from the first attempt.
func TestAC_C18_4_ExhaustionBlocksAndRestartResets(t *testing.T) {
	fail := checks.Result{Passed: false, ExitCode: 1, Log: goFailLog}
	rig := retryRig(t, &checks.FakeExecutor{Result: &fail}, 1)
	got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool { return wi.Status.Phase == "Blocked" })
	if got.Status.Phase != "Blocked" || !strings.Contains(got.Status.Message, "unit u1 of stage implement") ||
		!strings.Contains(got.Status.Message, "check failed") || !strings.Contains(got.Status.Message, "repo-a/unit-tests failed") {
		t.Fatalf("item = %s %q", got.Status.Phase, got.Status.Message)
	}
	if n := len(unitRuns(t, rig, "u1")); n != 2 {
		t.Fatalf("u1 attempts = %d, want 2 (one try + maxAttempts 1)", n)
	}
	// Restart the stage: the counter resets (superseded runs never count) and u1 starts again.
	var item factoryv1.WorkItem
	_ = rig.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "item-1"}, &item)
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "r1", Stage: "implement"}
	if err := rig.c.Update(context.Background(), &item); err != nil {
		t.Fatal(err)
	}
	got = driveM4(t, rig, "item-1", false, func(wi *factoryv1.WorkItem) bool {
		for _, r := range unitRuns(t, rig, "u1") {
			if !factoryv1.IsSuperseded(r.Labels) {
				return true
			}
		}
		return false
	})
	if got.Status.Phase == "Blocked" {
		t.Fatalf("restart did not resume: %q", got.Status.Message)
	}
}

// AC-C18-5: a check that could not run (infrastructure: a declared tool missing, the sandbox) blocks the item with the
// reason and consumes no attempt — the agent is not asked to fix what it cannot.
func TestAC_C18_5_InfrastructureFailureBlocksWithoutAnAttempt(t *testing.T) {
	infra := checks.Result{Passed: false, ExitCode: 127, Log: "gotestsum: not found", ToolFailure: "tool gotestsum could not be provisioned"}
	rig := retryRig(t, &checks.FakeExecutor{Result: &infra}, 3)
	got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool { return wi.Status.Phase == "Blocked" })
	if !strings.Contains(got.Status.Message, "infrastructure, no attempt used") || !strings.Contains(got.Status.Message, "gotestsum") {
		t.Fatalf("item = %s %q", got.Status.Phase, got.Status.Message)
	}
	if n := len(unitRuns(t, rig, "u1")); n != 1 {
		t.Fatalf("u1 attempts = %d, want 1", n)
	}
	crs := listCheckRuns(t, rig.c)
	if len(crs) != 1 || crs[0].Status.FailureClass != factoryv1.FailureClassInfrastructure {
		t.Fatalf("checkruns = %+v", crs)
	}
}
