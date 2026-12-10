package loop

import (
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// AC-C18-1 (signals): a loop fires on exactly one registered signal — outcome or check — and an invalid, missing or
// doubled signal is rejected.
func TestSignals(t *testing.T) {
	out := &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"}, MaxAttempts: 2}
	chk := &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 3}
	if !Fires(out, "outcome", "changes-requested") || Fires(out, "check", "failed") || !Fires(chk, "check", "failed") || Fires(nil, "check", "failed") {
		t.Fatal("Fires does not match its signal")
	}
	if Describe(chk) != "check failed" {
		t.Fatalf("describe = %q", Describe(chk))
	}
	for name, w := range map[string]*factoryv1.LoopWhenSpec{
		"none": nil, "empty": {}, "both": {Outcome: "x", Check: "failed"}, "bad check": {Check: "passed"},
	} {
		if _, _, err := Of(w); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
