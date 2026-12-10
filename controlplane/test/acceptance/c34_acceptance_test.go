// Acceptance tests for C34 — scoped checks run only on the changed modules (ADR-0206), with real git mirrors and a
// real bwrap sandbox. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"strings"
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// AC-C34-2: a verification check (no scope tier) on a change to admin — which spectre depends on through a replace —
// runs only admin; a CheckRun still carrying the deprecated tier affected does the same.
func TestAC_C34_2_VerificationRunsOnlyTheChangedModules(t *testing.T) {
	root, base, head := monorepo(t, false, map[string]string{"admin/a.go": "package admin // changed\n"})
	for _, tier := range []string{"", "affected"} {
		got := scopedCheck(t, root, base, head, tier)
		log := got.Status.Evidence.Log
		if got.Status.Result != factoryv1.CheckPass || !strings.Contains(log, "scoped run scope=changed modules=admin paths=admin") ||
			!strings.Contains(log, "=== scope: changed [admin] —") || strings.Contains(log, "spectre") ||
			got.Status.Scope == nil || got.Status.Scope.Mode != "changed" || strings.Join(got.Status.Scope.Modules, ",") != "admin" {
			t.Fatalf("tier %q: scope %+v log %q", tier, got.Status.Scope, log)
		}
	}
}

// AC-C34-3: verification.minScope full widens a verification check to full, but never a Unit's readiness check.
func TestAC_C34_3_MinScopeFullWidensVerificationOnly(t *testing.T) {
	root, base, head := monorepo(t, false, map[string]string{"admin/a.go": "package admin // changed\n"})
	got := scopedCheck(t, root, base, head, "", "full")
	if !strings.Contains(got.Status.Evidence.Log, "full run scope=full") || got.Status.Scope == nil || got.Status.Scope.Mode != "full" ||
		!strings.Contains(got.Status.Scope.Reason, "minScope is full") {
		t.Fatalf("verification = %+v %q", got.Status.Scope, got.Status.Evidence.Log)
	}
	got = scopedCheck(t, root, base, head, "changed", "full")
	if !strings.Contains(got.Status.Evidence.Log, "scoped run scope=changed modules=admin") || got.Status.Scope.Mode != "changed" {
		t.Fatalf("readiness = %+v %q", got.Status.Scope, got.Status.Evidence.Log)
	}
}
