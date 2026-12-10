package fanout

import (
	"strings"
	"testing"
)

// A family the model wrote never survives: absent an observed family the field is removed, else it is replaced.
func TestStampFamiliesKeepsOnlyObservedFamilies(t *testing.T) {
	in := `{"findings":[{"raisedBy":[{"branch":"security","findingId":"a","family":"google"},{"branch":"ghost","findingId":"b","family":"xai"},{"branch":"design","findingId":"c","family":"x"}]}]}`
	out, err := StampFamilies(in, map[string]string{"security": "openai", "design": ""})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"family":"openai"`) || strings.Contains(out, "google") || strings.Contains(out, "xai") || strings.Contains(out, `"family":"x"`) {
		t.Fatalf("stamped = %s", out)
	}
}
