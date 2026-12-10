package workspace

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// The pusher pushes a mirror's commit to the remote's branch, and never force-pushes over a branch that moved.
func TestBranchPusherPushesFromTheMirrorWithoutForce(t *testing.T) {
	src, first := sourceWorkTree(t)
	root := t.TempDir()
	mirror := filepath.Join(root, "run-1")
	testGit(t, "", "clone", "-q", "--bare", src, mirror)
	remote := filepath.Join(t.TempDir(), "remote.git")
	testGit(t, "", "init", "-q", "--bare", remote)
	p := &BranchPusher{MirrorRoot: root, Repositories: &repository.MemoryResolver{Repos: map[string]repository.Repository{
		"r": {Name: "r", GitURL: remote}}}}
	if err := p.PushBranch(context.Background(), "r", first, "factory/item-1"); err != nil {
		t.Fatal(err)
	}
	if got := trim(testGit(t, remote, "rev-parse", "refs/heads/factory/item-1")); got != first {
		t.Fatalf("branch = %s, want %s", got, first)
	}
	// Someone else moves the branch to an unrelated commit: the factory's push is refused, not forced.
	other, _ := sourceWorkTree(t)
	testGit(t, other, "commit", "-q", "--allow-empty", "-m", "someone else")
	otherHead := trim(testGit(t, other, "rev-parse", "HEAD"))
	testGit(t, other, "push", "-q", "--force", remote, "HEAD:refs/heads/factory/item-1")
	if err := p.PushBranch(context.Background(), "r", first, "factory/item-1"); err == nil || !outbox.IsPermanent(err) || !strings.Contains(err.Error(), "has diverged") {
		t.Fatalf("a non-fast-forward push must fail permanently as a diverged branch: %v", err)
	}
	if got := trim(testGit(t, remote, "rev-parse", "refs/heads/factory/item-1")); got != otherHead {
		t.Fatalf("branch overwritten: %s", got)
	}
	if err := p.PushBranch(context.Background(), "r", "not-a-sha", "factory/item-1"); err == nil {
		t.Fatal("a non-commit must be refused")
	}
}

func TestValidateURLRefusesCredentials(t *testing.T) {
	for _, bad := range []string{"https://x:tok@github.com/a/b.git", "https://tok@github.com/a/b.git", "ssh://git:pw@host/a/b", "git:pw@host:a/b.git"} {
		if err := ValidateURL(bad); err == nil {
			t.Errorf("%s must be refused", bad)
		}
	}
	for _, ok := range []string{"https://github.com/a/b.git", "ssh://git@host/a/b", "git@github.com:a/b.git", "/srv/repo.git"} {
		if err := ValidateURL(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}
