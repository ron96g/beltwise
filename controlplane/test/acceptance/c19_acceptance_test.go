// Acceptance tests for C19 — the verifier evaluates delivered check evidence (ADR-0157). envtest, the real engine, run
// and check controllers, a fake data plane. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"encoding/json"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// AC-C19-2: a step declaring check-evidence gets it as an input: the passed readiness checks of the item's candidate
// commit (both Units), recorded as an artifact owned by the item.
func TestAC_C19_2_VerifyStepGetsTheCandidatesCheckEvidence(t *testing.T) {
	bundle, _ := m4Bundle(t)
	wf := unitsWorkflow("units")
	wf.Spec.Phases[0].Stages[1].Inputs = []string{"check-evidence"}
	rig := newM4Rig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: true, Log: "ok  \texample.com/repo-a\t0.1s\n"}},
		artifactTypeResource(t, "unit-result"), wf, itemWithRepos("item-1", "units", "repo-a"), unitsManifestArtifact("item-1", unitsManifest))
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	fake := unitsFake(bundle, map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"), "item-1-implement-u2-r1": unitRunResult("u2", "o2")})
	rig.ar.Provider = fake
	got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool {
		for _, r := range listAgentRuns(t, rig.c) {
			if r.Spec.Stage == "review" && r.Status.Phase != "" {
				return true
			}
		}
		return false
	})
	var review factoryv1.AgentRun
	for _, r := range listAgentRuns(t, rig.c) {
		if r.Spec.Stage == "review" {
			review = r
		}
	}
	spec, _ := fake.Spec("default", "item-1", review.Name)
	var content string
	for _, in := range spec.Inputs {
		if in.Type == "check-evidence" {
			content = in.Content
		}
	}
	var ev struct {
		Commit string
		Checks []struct{ Repository, Check, Result, CheckRun string }
	}
	if err := json.Unmarshal([]byte(content), &ev); err != nil || ev.Commit != got.Status.CandidateCommit || len(ev.Checks) != 2 {
		t.Fatalf("check-evidence = %q (candidate %s)", content, got.Status.CandidateCommit)
	}
	for _, c := range ev.Checks {
		if c.Repository != "repo-a" || c.Check != "unit-tests" || c.Result != "pass" {
			t.Fatalf("check = %+v", c)
		}
	}
	found := false
	for _, a := range listArtifacts(t, rig.c) {
		found = found || (a.Spec.ArtifactTypeRef.Name == "check-evidence" && len(a.OwnerReferences) == 1 && a.OwnerReferences[0].Name == "item-1")
	}
	if !found {
		t.Fatal("the check-evidence artifact is not recorded under the item")
	}
}

// AC-C19-3: with no checks for the candidate, check-evidence is not fabricated: it is recorded as a missing input.
func TestAC_C19_3_NoEvidenceIsAMissingInput(t *testing.T) {
	rig := newM4Rig(t, &checks.FakeExecutor{},
		workflowOf("verify-only", stage("verify", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "verifier"}
			s.Inputs = []string{"check-evidence"}
		})),
		itemWithRepos("item-1", "verify-only", "repo-a"))
	fake := runtimepkg.NewFake()
	rig.ar.Provider = fake
	driveM4(t, rig, "item-1", false, func(*factoryv1.WorkItem) bool {
		runs := listAgentRuns(t, rig.c)
		return len(runs) == 1 && meta.FindStatusCondition(runs[0].Status.Conditions, "Inputs") != nil
	})
	run := listAgentRuns(t, rig.c)[0]
	cond := meta.FindStatusCondition(run.Status.Conditions, "Inputs")
	if cond == nil || !strings.Contains(cond.Message, "check-evidence") {
		t.Fatalf("conditions = %+v", run.Status.Conditions)
	}
	for _, a := range listArtifacts(t, rig.c) {
		if a.Spec.ArtifactTypeRef.Name == "check-evidence" {
			t.Fatal("check-evidence was fabricated")
		}
	}
}
