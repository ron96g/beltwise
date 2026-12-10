// Package ingest is the one place untrusted data enters the factory (ADR-0080 §13): a run's exported git bundle is
// fetched into a factory-owned bare mirror. Nothing is checked out, and the fetch runs with a scrubbed environment.
//
// The full export-contract hardening — `git index-pack --strict`, pack/object/ref limits, an explicit symlink and
// submodule policy, and a global config override — is deferred to the S1 increment (ADR-0080 §13/§14).
package ingest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// Ingestor turns a run's export into a commit in a factory-owned mirror and returns the commit id.
type Ingestor interface {
	Ingest(ctx context.Context, name string, exp runtime.Export) (string, error)
}

// Locator finds the factory-owned mirror that holds a commit (ADR-0080 §13), so a later run can be seeded from an
// earlier run's candidate commit rather than the pinned base (ADR-0127). It is a small, role-specific port (rule 2).
type Locator interface {
	Locate(ctx context.Context, commit string) (string, error)
}

// GitBundleIngest fetches bundles into bare mirrors under Root, one per run.
type GitBundleIngest struct {
	Root string
}

// mirrorBranch is the branch an ingested export lands on, so the mirror is a normal, clonable repository: a later run
// checks the candidate out from it (ADR-0127). A clone transfers only objects reachable from `refs/heads/*`, so the
// mirror needs a branch, not just `FETCH_HEAD`.
const mirrorBranch = "factory"

// Ingest ensures a bare mirror for the run and fetches the bundle into it. The fetched commit also lands on a branch
// (mirrorBranch), so the mirror can seed a later run's checkout (ADR-0127).
func (g *GitBundleIngest) Ingest(ctx context.Context, name string, exp runtime.Export) (string, error) {
	if exp.Path == "" {
		return "", fmt.Errorf("export has no bundle path")
	}
	dir := filepath.Join(g.Root, name)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if _, err := gitx.Run(ctx, "", "init", "--bare", "-q", dir); err != nil {
			return "", fmt.Errorf("init mirror: %w", err)
		}
	}
	ref := exp.Ref
	if ref == "" {
		ref = "HEAD"
	}
	// Fetch into both `FETCH_HEAD` (what rev-parse reads below) and a branch, so the mirror is clonable.
	if _, err := gitx.Run(ctx, dir, "fetch", "-q", "--no-tags", "--end-of-options", exp.Path, "+"+ref+":refs/heads/"+mirrorBranch); err != nil {
		return "", fmt.Errorf("fetch bundle: %w", err)
	}
	commit, err := gitx.Run(ctx, dir, "rev-parse", "FETCH_HEAD")
	if err != nil {
		return "", fmt.Errorf("resolve commit: %w", err)
	}
	return commit, nil
}

// Locate returns the factory-owned mirror under Root that holds commit, or a clear error when none does (ADR-0127). It
// scans the mirrors, so it is independent of the mirror's name and of which run produced the commit.
func (g *GitBundleIngest) Locate(ctx context.Context, commit string) (string, error) {
	return Locate(ctx, g.Root, commit)
}

// Locate returns the mirror under root that holds commit. The check executor and the run checkout share it (rule 20),
// so there is one definition of "which mirror holds this commit".
func Locate(ctx context.Context, root, commit string) (string, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("the factory mirror root %s does not exist (started with a different --data-root?)", root)
	}
	if err != nil {
		return "", fmt.Errorf("read the factory mirror root %s: %w", root, err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if _, err := gitx.Run(ctx, dir, "cat-file", "-e", commit+"^{commit}"); err == nil {
			return dir, nil
		}
	}
	return "", fmt.Errorf("candidate commit %s is not in any factory mirror under %s", commit, root)
}

// Change is a diff's shape without its content (ADR-0153).
type Change struct {
	Files, Added, Deleted int
	Paths                 []string
	Truncated             bool
}

// MaxChangePaths bounds the paths a change summary lists.
const MaxChangePaths = 200

// Summarize returns `git diff --numstat base..head` of the mirror that holds head: files, added and deleted lines and the
// changed paths — never a file's content. It runs the hardened git (no workload configuration; rule 18).
func (g *GitBundleIngest) Summarize(ctx context.Context, base, head string) (Change, error) {
	if base == "" || head == "" {
		return Change{}, fmt.Errorf("a change summary needs a base and a head")
	}
	mirror, err := Locate(ctx, g.Root, head)
	if err != nil {
		return Change{}, err
	}
	out, err := gitx.Run(ctx, mirror, "diff", "--numstat", "--no-renames", "-z", base, head)
	if err != nil {
		return Change{}, fmt.Errorf("summarize %s..%s: %w", base, head, err)
	}
	return parseNumstat(out), nil
}

// parseNumstat reads `--numstat -z` records: "added\tdeleted\tpath\x00"; a binary file reports "-" (counted 0).
func parseNumstat(out string) Change {
	var c Change
	for _, rec := range strings.Split(out, "\x00") {
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 || parts[2] == "" {
			continue
		}
		added, _ := strconv.Atoi(parts[0])
		deleted, _ := strconv.Atoi(parts[1])
		c.Files++
		c.Added += added
		c.Deleted += deleted
		if len(c.Paths) < MaxChangePaths {
			c.Paths = append(c.Paths, parts[2])
		} else {
			c.Truncated = true
		}
	}
	return c
}
