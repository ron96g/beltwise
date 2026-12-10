// Unit tests for the pure units-of-work manifest parser (ADR-0114 §1). Registry: acceptance/criteria.yaml (ADR-0100).
package units

import (
	"fmt"
	"strings"
	"testing"
)

// valid is a minimal, well-formed manifest used as the base for the negative cases.
const valid = `{"units":[
  {"id":"u1","title":"First slice","dependsOn":[],"criteria":["AC-1"],"obligations":[{"id":"o1","description":"it works","checks":["repo-a/unit-tests"]}]},
  {"id":"u2","title":"Second slice","dependsOn":["u1"],"criteria":["AC-2"],"obligations":[{"id":"o2","description":"it still works","checks":["repo-a/unit-tests"]}]}
]}`

// AC-M15-1: a well-formed units-of-work manifest parses; the deterministic gaps (unstable/duplicate ids, a missing
// title, an empty obligation or check list, an unknown/self dependency, a cycle and an undelivered criterion) are
// rejected with a clear error.
func TestAC_M15_1_ParseUnitManifestValidatesTheManifest(t *testing.T) {
	m, err := ParseUnitManifest(valid, []string{"AC-1", "AC-2"}, Allowlist{})
	if err != nil {
		t.Fatalf("a well-formed manifest was rejected: %v", err)
	}
	if len(m.Units) != 2 || m.Units[0].ID != "u1" || m.Units[1].DependsOn[0] != "u1" {
		t.Fatalf("parsed manifest = %+v, want the two units", m)
	}

	cases := map[string]string{
		"not JSON":         `{`,
		"no units":         `{"units":[]}`,
		"unstable id":      `{"units":[{"id":"has space","title":"t","obligations":[{"id":"o1","description":"d","checks":["r/c"]}]}]}`,
		"duplicate id":     `{"units":[{"id":"u1","title":"a","obligations":[{"id":"o1","description":"d","checks":["r/c"]}]},{"id":"u1","title":"b","obligations":[{"id":"o2","description":"d","checks":["r/c"]}]}]}`,
		"empty title":      `{"units":[{"id":"u1","title":"  ","obligations":[{"id":"o1","description":"d","checks":["r/c"]}]}]}`,
		"no obligations":   `{"units":[{"id":"u1","title":"t","obligations":[]}]}`,
		"empty checks":     `{"units":[{"id":"u1","title":"t","obligations":[{"id":"o1","description":"d","checks":[]}]}]}`,
		"self dependency":  `{"units":[{"id":"u1","title":"t","dependsOn":["u1"],"obligations":[{"id":"o1","description":"d","checks":["r/c"]}]}]}`,
		"unknown dep":      `{"units":[{"id":"u1","title":"t","dependsOn":["ghost"],"obligations":[{"id":"o1","description":"d","checks":["r/c"]}]}]}`,
		"dependency cycle": `{"units":[{"id":"u1","title":"a","dependsOn":["u2"],"obligations":[{"id":"o1","description":"d","checks":["r/c"]}]},{"id":"u2","title":"b","dependsOn":["u1"],"obligations":[{"id":"o2","description":"d","checks":["r/c"]}]}]}`,
	}
	for name, content := range cases {
		if _, err := ParseUnitManifest(content, nil, Allowlist{}); err == nil {
			t.Errorf("%s: expected an error, got none", name)
		}
	}

	// Every acceptance criterion must be delivered by some Unit.
	if _, err := ParseUnitManifest(valid, []string{"AC-1", "AC-2", "AC-3"}, Allowlist{}); err == nil {
		t.Error("an undelivered acceptance criterion should be rejected")
	} else if !strings.Contains(err.Error(), "AC-3") {
		t.Errorf("error = %q, want it to name the undelivered criterion", err)
	}
}

// AC-M15-1: the manifest's readiness checks are deduplicated per Unit, and nextUnit returns the first Unit whose
// dependencies are all ready (ADR-0114 §2).
func TestAC_M15_1_NextUnitRespectsDependencies(t *testing.T) {
	m, err := ParseUnitManifest(valid, nil, Allowlist{})
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is ready: u1 has no dependencies, so it is next; u2 is not (u1 is not ready).
	next, ok := m.NextUnit(map[string]bool{})
	if !ok || next.ID != "u1" {
		t.Fatalf("next = %+v, %v; want u1", next, ok)
	}
	// u1 ready: u2 is next.
	if next, _ := m.NextUnit(map[string]bool{"u1": true}); next.ID != "u2" {
		t.Fatalf("next = %q, want u2", next.ID)
	}
	// Both ready: no next.
	if _, ok := m.NextUnit(map[string]bool{"u1": true, "u2": true}); ok {
		t.Fatal("expected no next unit when every unit is ready")
	}
	if checks := Checks(m.Units[0]); len(checks) != 1 || checks[0] != "repo-a/unit-tests" {
		t.Fatalf("checks = %v, want the unique readiness checks", checks)
	}
}

// AC-M19-6: the readiness-check allowlist rejects a manifest that names a repository the item does not have (naming the
// allowed repositories) or a check that repository does not declare, while a manifest that names a real repository and
// a check it declares passes (ADR-0114 §3).
func TestAC_M19_6_AllowlistRejectsUnknownCheckIdentity(t *testing.T) {
	allowed := Allowlist{
		Repositories: []string{"repo-a"},
		Checks:       map[string][]string{"repo-a": {"unit-tests"}},
	}

	// A real repository and a check it declares is accepted.
	if _, err := ParseUnitManifest(valid, nil, allowed); err != nil {
		t.Fatalf("a manifest naming the item's repository was rejected: %v", err)
	}

	// An unknown repository is rejected, and the error names the allowed repository.
	unknownRepo := `{"units":[{"id":"u1","title":"t","obligations":[{"id":"o1","description":"d","checks":["factory-demo-service/test"]}]}]}`
	if _, err := ParseUnitManifest(unknownRepo, nil, allowed); err == nil {
		t.Fatal("a manifest naming an unknown repository should be rejected")
	} else if !strings.Contains(err.Error(), "repo-a") || !strings.Contains(err.Error(), "factory-demo-service") {
		t.Fatalf("error = %q, want it to name the unknown repository and the allowed one", err)
	}

	// A check the repository does not declare is rejected too.
	unknownCheck := `{"units":[{"id":"u1","title":"t","obligations":[{"id":"o1","description":"d","checks":["repo-a/ghost"]}]}]}`
	if _, err := ParseUnitManifest(unknownCheck, nil, allowed); err == nil {
		t.Fatal("a manifest naming an undeclared check should be rejected")
	} else if !strings.Contains(err.Error(), "ghost") {
		t.Fatalf("error = %q, want it to name the undeclared check", err)
	}

	// The zero allowlist disables the rule, so the parser stays usable without the item's repositories.
	if _, err := ParseUnitManifest(unknownRepo, nil, Allowlist{}); err != nil {
		t.Fatalf("the zero allowlist should not constrain the manifest: %v", err)
	}
}

// AC-M28-4: obligation ids are unique within a Unit (not across the manifest), a criterion may be delivered by several
// Units (the live shape: U3 and U4 both deliver AC7, both with obligation O1), and the ledger stays per Unit.
func TestAC_M28_4_CriterionCoveredBySeveralUnits(t *testing.T) {
	live := `{"units":[
  {"id":"U3","title":"Cache only own objects","criteria":["AC7"],"obligations":[{"id":"O1","description":"scope the cache","checks":["repo/unit"]}]},
  {"id":"U4","title":"Watch only own objects","dependsOn":["U3"],"criteria":["AC7","AC8"],"obligations":[{"id":"O1","description":"scope the watch","checks":["repo/unit"]},{"id":"O2","description":"tests","checks":["repo/e2e"]}]}
]}`
	m, err := ParseUnitManifest(live, []string{"AC7", "AC8"}, Allowlist{})
	if err != nil {
		t.Fatalf("the live shape was rejected: %v", err)
	}
	ledger := m.Ledger(map[string]Attempt{
		"U3": {Run: "r3", Succeeded: true, HasResult: true, ResultUnit: "U3", ResultOutcome: "complete", CheckOutcomes: map[string]string{"repo/unit": "pass"}},
	})
	if !ledger["U3"].Ready || ledger["U4"].Ready {
		t.Fatalf("ledger = %+v, want U3 ready and U4 not", ledger)
	}
	if next, ok := m.NextUnit(map[string]bool{"U3": true}); !ok || next.ID != "U4" {
		t.Fatalf("next = %v %v, want U4", next.ID, ok)
	}
	dup := `{"units":[{"id":"U1","title":"t","obligations":[{"id":"O1","description":"d","checks":["r/c"]},{"id":"O1","description":"e","checks":["r/c"]}]}]}`
	if _, err := ParseUnitManifest(dup, nil, Allowlist{}); err == nil || !strings.Contains(err.Error(), `unit "U1": duplicate obligation id "O1"`) {
		t.Fatalf("a duplicate within a unit = %v", err)
	}
}

// AC-C11-5: an obligation is checks XOR manual with a review focus; a manual obligation never gates its Unit — the Unit
// is ready when its checks pass (ADR-0153: manual obligations are verified at code review and in the PR).
func TestManualObligations(t *testing.T) {
	base := `{"units":[{"id":"u1","title":"t","obligations":[%s]}]}`
	for name, o := range map[string]string{
		"both":     `{"id":"o1","description":"d","checks":["r/c"],"manual":{"reviewFocus":"f"}}`,
		"no focus": `{"id":"o1","description":"d","manual":{"reviewFocus":" "}}`,
		"neither":  `{"id":"o1","description":"d"}`,
	} {
		if _, err := ParseUnitManifest(fmt.Sprintf(base, o), nil, Allowlist{}); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	m, err := ParseUnitManifest(fmt.Sprintf(base, `{"id":"o1","description":"d","checks":["r/c"]},{"id":"o2","description":"d","manual":{"reviewFocus":"look"}}`), nil,
		Allowlist{Repositories: []string{"r"}, Checks: map[string][]string{"r": {"c"}}})
	if err != nil {
		t.Fatal(err)
	}
	u := m.Units[0]
	if got := Checks(u); len(got) != 1 || len(ManualObligations(u)) != 1 {
		t.Fatalf("checks %v manual %v", got, ManualObligations(u))
	}
	a := Attempt{Run: "r1", Succeeded: true, HasResult: true, ResultUnit: "u1", ResultOutcome: "complete", CheckOutcomes: map[string]string{"r/c": "pass"}}
	if !m.Ledger(map[string]Attempt{"u1": a})["u1"].Ready {
		t.Fatal("a Unit whose checks pass is ready; its manual obligation does not gate it")
	}
	a.CheckOutcomes["r/c"] = "fail"
	if m.Ledger(map[string]Attempt{"u1": a})["u1"].Ready {
		t.Fatal("a failed check is never ready")
	}
}
