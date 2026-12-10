package checkfail

import (
	"strings"
	"testing"
)

// AC-C18-1 (extractor): Go test failures, compiler errors (file:line) and failed packages are extracted from a log,
// deduplicated and bounded; the tail keeps the end of a long log from a line start.
func TestExtractGoFailures(t *testing.T) {
	log := "=== RUN TestA\n--- FAIL: TestA (0.00s)\n    a_test.go:12: want 1, got 2\nFAIL\nFAIL\texample.com/x/admin\t0.01s\n" +
		"./cache.go:40:2: undefined: Cachee\n--- FAIL: TestA (0.00s)\n"
	f := Extract(log)
	var got []string
	for _, x := range f {
		got = append(got, x.Test+"|"+x.File+"|"+x.Message)
	}
	want := []string{"TestA||test failed", "|a_test.go|want 1, got 2", "|cache.go|undefined: Cachee", "||package example.com/x/admin failed"}
	if strings.Join(got, ";") != strings.Join(want, ";") {
		t.Fatalf("failures = %v", got)
	}
	if f[2].Line != 40 {
		t.Fatalf("line = %d", f[2].Line)
	}
	long := strings.Repeat("noise line\n", 2000) + "the end\n"
	if tail := Tail(long); len(tail) > MaxTail+2 || !strings.HasSuffix(tail, "the end\n") || !strings.HasPrefix(tail, "…\nnoise") {
		t.Fatalf("tail = %d bytes %.20q", len(tail), tail)
	}
}
