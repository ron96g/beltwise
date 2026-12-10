package ui

import (
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/units"
)

// A failure a later loop attempt or round replaced is history, not a current failure (ADR-0156).
func TestDeriveFailuresIgnoresReplacedAttempts(t *testing.T) {
	failed, ok := factoryv1.CheckRunFailed, factoryv1.CheckRunSucceeded
	d := ItemDetail{Checks: []CheckSummary{
		{Name: "item-implement-u3-repo-tests-r43", Phase: failed},
		{Name: "item-implement-u3-repo-tests-r43-a2", Phase: ok},
		{Name: "item-implement-u2-repo-tests-r43", Phase: failed},
		{Name: "item-implement-u2-repo-tests-r44", Phase: ok},
		{Name: "item-implement-u1-repo-tests-r43-a2", Phase: failed},
		{Name: "item-implement-u1-repo-tests-r43", Phase: failed},
		{Name: "standalone", Phase: failed},
	}}
	got := map[string]bool{}
	for _, f := range deriveFailures(d) {
		got[f.Name] = true
	}
	want := map[string]bool{"item-implement-u1-repo-tests-r43-a2": true, "standalone": true}
	if len(got) != len(want) {
		t.Fatalf("failures = %v, want %v", got, want)
	}
	for n := range want {
		if !got[n] {
			t.Fatalf("failures = %v, want %v", got, want)
		}
	}
}

// A Unit attempt that changed nothing has no export; its readiness check ran against its base commit, and the console
// must read that check's outcome rather than report the Unit as still checking.
func TestUnitAttemptMatchesTheCheckOfANoOpRun(t *testing.T) {
	run := factoryv1.AgentRun{Status: factoryv1.AgentRunStatus{Phase: factoryv1.RunSucceeded, BaseCommit: "base"}}
	u := units.Unit{ID: "U1", Obligations: []units.Obligation{{ID: "O1", Checks: []string{"repo/build"}}}}
	cr := factoryv1.CheckRun{
		Spec:   factoryv1.CheckRunSpec{RepositoryRef: factoryv1.LocalRef{Name: "repo"}, Check: "build", Commit: "base"},
		Status: factoryv1.CheckRunStatus{Phase: factoryv1.CheckRunSucceeded, Result: factoryv1.CheckPass},
	}
	if got := unitAttempt(run, u, nil, []factoryv1.CheckRun{cr}).CheckOutcomes["repo/build"]; got != "pass" {
		t.Fatalf("outcome = %q, want pass", got)
	}
}
