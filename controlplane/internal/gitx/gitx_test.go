package gitx

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func requireGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available; skipping the gitx test")
	}
}

func TestRunReturnsTrimmedOutput(t *testing.T) {
	requireGit(t)
	out, err := Run(context.Background(), "", "--version")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if out == "" || strings.HasSuffix(out, "\n") {
		t.Fatalf("output = %q, want trimmed", out)
	}
}

func TestRunWrapsErrors(t *testing.T) {
	requireGit(t)
	_, err := Run(context.Background(), "", "definitely-not-a-git-subcommand")
	if err == nil {
		t.Fatal("expected an error for an unknown subcommand")
	}
	if !strings.Contains(err.Error(), "definitely-not-a-git-subcommand") {
		t.Fatalf("error = %v, want it to name the command", err)
	}
}
