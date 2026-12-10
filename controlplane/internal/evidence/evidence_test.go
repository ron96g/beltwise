package evidence

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

func cr(name, commit string, pass, superseded bool) factoryv1.CheckRun {
	c := factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{factoryv1.CheckRunStageLabel: "implement"}},
		Spec: factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item"}, RepositoryRef: factoryv1.LocalRef{Name: "repo"}, Check: "unit-tests", Commit: commit}}
	c.Status.Phase, c.Status.Result = factoryv1.CheckRunSucceeded, factoryv1.CheckPass
	c.Status.Evidence = &factoryv1.CheckEvidence{ExitCode: 0}
	if !pass {
		c.Status.Phase, c.Status.Result = factoryv1.CheckRunFailed, factoryv1.CheckFail
		c.Status.Evidence.ExitCode = 1
	}
	if superseded {
		c.Labels[factoryv1.RestartSupersededLabel] = "true"
	}
	return c
}

// AC-C19-1: the evidence is the newest attempt of each check of the candidate commit — superseded and other commits are
// excluded, failures are extracted, passed tails are short, and no evidence is "none" (never fabricated).
func TestBuild(t *testing.T) {
	long := strings.Repeat("ok line\n", 1000)
	checks := []factoryv1.CheckRun{
		cr("item-impl-u1-repo-unit-tests-r1", "c1", false, false),
		cr("item-impl-u1-repo-unit-tests-r1-a2", "c1", true, false),
		cr("item-impl-u2-repo-unit-tests-r1", "c1", false, false),
		cr("item-impl-u3-repo-unit-tests-r1", "c1", true, true),
		cr("item-impl-u4-repo-unit-tests-r1", "c0", true, false),
	}
	got, ok := Build("item", "c1", checks, func(c *factoryv1.CheckRun) string {
		if c.Status.Result == factoryv1.CheckFail {
			return "--- FAIL: TestX (0.00s)\n"
		}
		return long
	})
	if !ok || len(got.Checks) != 2 || got.Checks[0].CheckRun != "item-impl-u1-repo-unit-tests-r1-a2" || got.Checks[1].CheckRun != "item-impl-u2-repo-unit-tests-r1" {
		t.Fatalf("checks = %+v", got.Checks)
	}
	if len(got.Checks[0].LogTail) > PassedTail+4 || got.Checks[1].Failures[0].Test != "TestX" || got.Checks[0].Stage != "implement" {
		t.Fatalf("evidence = %+v", got.Checks)
	}
	if _, ok := Build("item", "c9", checks, func(*factoryv1.CheckRun) string { return "" }); ok {
		t.Fatal("no checks of the commit must give no evidence")
	}
}
