package workspace

import (
	"context"
	"fmt"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// BranchPusher pushes a commit from the factory-owned mirror that holds it to a branch of the repository's git remote
// (ADR-0161). The push is never forced: a branch someone else moved is a visible failure, not an overwrite. The token
// comes from `git.secretRef` through the credential helper, never an argument or a log (rule 16). Only the remote url
// is pushed to — never a local source checkout.
type BranchPusher struct {
	// MirrorRoot is the factory-owned mirror root (the ingest root).
	MirrorRoot   string
	Repositories repository.Resolver
	Secrets      SecretResolver
}

// PushBranch pushes commit to refs/heads/<branch> of repositoryName's git url.
func (b *BranchPusher) PushBranch(ctx context.Context, repositoryName, commit, branch string) error {
	if !gitx.IsObjectID(commit) {
		return fmt.Errorf("push: %q is not a commit id", commit)
	}
	if err := ValidateRef(branch); err != nil {
		return err
	}
	repo, err := b.Repositories.Resolve(ctx, repositoryName)
	if err != nil {
		return err
	}
	if repo.GitURL == "" {
		return fmt.Errorf("repository %q has no git url to push to", repo.Name)
	}
	if err := ValidateURL(repo.GitURL); err != nil {
		return fmt.Errorf("repository %q: %w", repo.Name, err)
	}
	mirror, err := ingest.Locate(ctx, b.MirrorRoot, commit)
	if err != nil {
		return err
	}
	env, err := CredentialEnv(ctx, b.Secrets, repo)
	if err != nil {
		return err
	}
	// The rejection is recognised from git's output, so pin its messages to English.
	env = append(env, "LC_ALL=C", "LANGUAGE=C")
	if out, err := gitx.RunWithEnv(ctx, mirror, env, "push", "--quiet", "--end-of-options", repo.GitURL, commit+":refs/heads/"+branch); err != nil {
		msg := strings.ToLower(out + " " + err.Error())
		if strings.Contains(msg, "non-fast-forward") || strings.Contains(msg, "fetch first") || strings.Contains(msg, "[rejected]") {
			// Someone else moved the branch: retrying cannot help, a human decides (ADR-0161 §4, §7).
			return outbox.Permanent(fmt.Errorf("the PR branch %s has diverged from the factory's candidate (someone else pushed to it); the factory never force-pushes", branch))
		}
		return fmt.Errorf("push %s to %s: %w", branch, repo.GitURL, err)
	}
	return nil
}
