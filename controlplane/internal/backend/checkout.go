package backend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// prepareCheckout materializes the run's **writable** working tree in dir — the run directory the sandbox mounts at
// `/session` and OpenCode's working directory (ADR-0121). It is a fresh, self-contained git checkout of the run's
// primary seed at its pinned commit, so the agent edits the repository directly and the run's export is that
// checkout's diff (ADR-0080 §13). It returns the primary repository's name and the pinned base commit (so the run's
// export is its change **relative to the base**, ADR-0122 §2), or "", "" when the run has no materialized code state
// (the run then starts with an empty working tree, as before).
//
// The seed the factory pinned is a `--shared` clone whose objects are borrowed from the source checkout, so a plain
// filesystem copy would leave the run's git unusable inside the sandbox (its `objects/info/alternates` points at a
// host path the sandbox cannot see). `git clone --no-local` runs the git-aware transport instead, producing a
// self-contained object store; the remote is then dropped, so the checkout holds no reference back to the factory's
// checkout and no credential. Per-run isolation holds: every run gets its own fresh clone (rule 6, ADR-0080 §13).
func prepareCheckout(ctx context.Context, dir string, seeds []runtime.Seed) (string, string, error) {
	seed, ok := primarySeed(seeds)
	if !ok {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", err
		}
		return "", "", nil
	}
	if _, err := gitx.Run(ctx, filepath.Dir(dir), "clone", "--no-local", "--no-checkout", "--end-of-options", seed.Path, dir); err != nil {
		return "", "", fmt.Errorf("prepare the run's checkout of %q: %w", seed.Repository, err)
	}
	// Detach at the pinned commit, so the working tree is exactly the item's code state and the export's diff is
	// well-defined (the commit's parent is the pinned commit).
	if err := gitx.Checkout(ctx, dir, seed.Commit); err != nil {
		return "", "", fmt.Errorf("check out %s for the run of %q: %w", seed.Commit, seed.Repository, err)
	}
	// The run's checkout is self-contained: dropping the remote leaves nothing pointing back at the factory's checkout
	// (and no remote URL for the sandbox to read).
	if _, err := gitx.Run(ctx, dir, "remote", "remove", "origin"); err != nil {
		return "", "", fmt.Errorf("drop the run checkout's remote: %w", err)
	}
	return seed.Repository, seed.Commit, nil
}

// primarySeed is the seed whose repository becomes the run's working tree: the first with a materialized path, in spec
// order, so the choice is deterministic. A run implements one repository today; the pinned code state of any other
// seeds is not materialized into the run (ADR-0121 §3).
func primarySeed(seeds []runtime.Seed) (runtime.Seed, bool) {
	for _, s := range seeds {
		if s.Path != "" {
			return s, true
		}
	}
	return runtime.Seed{}, false
}
