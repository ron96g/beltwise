package diagram

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A helper that never answers times out, is stopped, and the next call starts a fresh process.
func TestNodeTimeoutRestarts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "hang.mjs")
	if err := os.WriteFile(script, []byte("setInterval(() => {}, 1000);\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := &Node{Node: node, Script: script, Timeout: 300 * time.Millisecond}
	defer n.Close()
	for i := 0; i < 2; i++ {
		if _, err := n.Validate(context.Background(), []string{"graph TD\n A-->B"}); err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("call %d: err = %v, want a timeout", i, err)
		}
		if n.cmd != nil {
			t.Fatalf("call %d: the helper was not stopped", i)
		}
	}
}

func TestOversized(t *testing.T) {
	if got := Oversized([]string{strings.Repeat("x", MaxDiagramBytes+1)}); len(got) != 1 || got[0].Diagram != 1 {
		t.Fatalf("Oversized = %+v", got)
	}
	if got := Oversized(make([]string, MaxDiagrams+1)); len(got) != 1 {
		t.Fatalf("Oversized = %+v", got)
	}
}
