package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/pathseg"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// GitPreparer materializes the pinned commit of a repository under Root using git, without touching the source
// checkout (ADR-0021, ADR-0102 §2).
//
// A repository has a local path (a checkout to fork from, `--shared`; cloned from the git url when missing or empty)
// or a git url (a remote to clone, ADR-0120). When
// both are set the local path wins: it is the faster, egress-free path and the current behaviour. A remote clone
// authenticates a private repository with the token named by `git.secretRef`, resolved at clone time and never stored
// or logged (rule 16). A local path that exists but is not a git work tree is refused, never deleted.
type GitPreparer struct {
	// Root is the directory materialized workspaces live under.
	Root string
	// Tokens resolves (or mints) a private remote's git token from `git.secretRef` or `git.auth` (rule 16, ADR-0222).
	// Required only to clone a private remote; a local path or a public remote needs none.
	Tokens Tokens
}

// Prepare materializes the pinned commit and returns the path and the pinned/base/head commits. It is idempotent: a
// directory already at the pinned commit is returned unchanged.
func (p *GitPreparer) Prepare(ctx context.Context, req Request) (Prepared, error) {
	if req.Repository.LocalPath != "" {
		return p.prepareLocal(ctx, req)
	}
	return p.prepareRemote(ctx, req)
}

// prepareLocal forks a materialized checkout from a local source with `--shared --no-checkout` and detaches at the
// pinned commit, so the source's working tree, index and branches are never mutated (ADR-0021, ADR-0102 §2).
func (p *GitPreparer) prepareLocal(ctx context.Context, req Request) (Prepared, error) {
	src, err := expandHome(req.Repository.LocalPath)
	if err != nil {
		return Prepared{}, err
	}
	if req.Repository.GitURL != "" {
		if err := ValidateURL(req.Repository.GitURL); err != nil {
			return Prepared{}, fmt.Errorf("repository %q: %w", req.Repository.Name, err)
		}
	}
	if err := p.ensureSource(ctx, req.Repository, src); err != nil {
		return Prepared{}, err
	}
	inside, err := gitx.Run(ctx, src, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return Prepared{}, fmt.Errorf("repository %q local path %s is not a usable git work tree: %w", req.Repository.Name, src, err)
	}
	if inside != "true" {
		return Prepared{}, fmt.Errorf("repository %q local path %s is not a git work tree", req.Repository.Name, src)
	}

	ref := firstNonEmpty(req.BaseRef, req.Repository.BaseRef, req.Repository.DefaultBranch, "HEAD")
	if err := ValidateRef(ref); err != nil {
		return Prepared{}, fmt.Errorf("repository %q: %w", req.Repository.Name, err)
	}
	baseCommit, err := gitx.Run(ctx, src, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if err != nil && req.Repository.GitURL != "" {
		baseCommit, err = p.fetchRef(ctx, req.Repository, src, ref)
	}
	if err != nil {
		return Prepared{}, fmt.Errorf("resolve base ref %q for repository %q: %w", ref, req.Repository.Name, err)
	}

	dir := p.dir(req)

	// Idempotent: a directory already at the pinned commit is returned as-is.
	if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
		if head, err := gitx.Run(ctx, dir, "rev-parse", "HEAD"); err == nil && head == baseCommit {
			return Prepared{Path: dir, BaseCommit: baseCommit, HeadCommit: head}, nil
		}
		// A stale or diverged checkout: replace it (our own materialized directory, never the source).
		if err := os.RemoveAll(dir); err != nil {
			return Prepared{}, fmt.Errorf("replace stale workspace %s: %w", dir, err)
		}
	}

	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return Prepared{}, err
	}
	if _, err := gitx.Run(ctx, "", "clone", "--shared", "--no-checkout", "--end-of-options", src, dir); err != nil {
		return Prepared{}, fmt.Errorf("clone repository %q into %s: %w", req.Repository.Name, dir, err)
	}
	if err := gitx.Checkout(ctx, dir, baseCommit); err != nil {
		return Prepared{}, fmt.Errorf("checkout %s in %s: %w", baseCommit, dir, err)
	}
	head, err := gitx.Run(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return Prepared{}, err
	}
	return Prepared{Path: dir, BaseCommit: baseCommit, HeadCommit: head}, nil
}

// ensureSource makes the local source checkout exist: a missing or empty directory is cloned from `git.url` (the
// factory owns its source clones, as v1 did); anything else is left alone, so a non-empty non-git directory is refused
// by the caller rather than overwritten.
func (p *GitPreparer) ensureSource(ctx context.Context, repo repository.Repository, src string) error {
	entries, err := os.ReadDir(src)
	switch {
	case err == nil && len(entries) > 0:
		return nil
	case err != nil && !os.IsNotExist(err):
		return fmt.Errorf("repository %q local path %s is not usable: %w", repo.Name, src, err)
	}
	if repo.GitURL == "" {
		return fmt.Errorf("repository %q local path %s does not exist and there is no git url to clone it from", repo.Name, src)
	}
	env, err := p.credentialEnv(ctx, repo)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		return err
	}
	if _, err := gitx.RunWithEnv(ctx, "", env, "clone", "--end-of-options", repo.GitURL, src); err != nil {
		return fmt.Errorf("clone repository %q from %s into %s: %w", repo.Name, repo.GitURL, src, err)
	}
	return nil
}

// fetchRef fetches a ref the source clone does not have yet (a newer commit, or a pull request head that only exists
// on the remote) from `git.url` into the factory-owned source clone and resolves it. The url is fetched directly, so
// the clone's configured remotes are never consulted.
func (p *GitPreparer) fetchRef(ctx context.Context, repo repository.Repository, src, ref string) (string, error) {
	env, err := p.credentialEnv(ctx, repo)
	if err != nil {
		return "", err
	}
	if _, err := gitx.RunWithEnv(ctx, src, env, "fetch", "--quiet", "--end-of-options", repo.GitURL, ref); err != nil {
		return "", fmt.Errorf("fetch %q from %s: %w", ref, repo.GitURL, err)
	}
	return gitx.Run(ctx, src, "rev-parse", "--verify", "--quiet", "--end-of-options", "FETCH_HEAD^{commit}")
}

// expandHome expands a leading `~` to the user's home directory; a path written as `~/…` in a definition is otherwise
// taken literally by the OS.
func expandHome(path string) (string, error) {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expand %s: %w", path, err)
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~")), nil
}

// prepareRemote clones a remote repository into the workspace root and pins the base ref (ADR-0120). The base ref
// resolves in the fresh clone either as given (a commit, a tag or a branch) or as `origin/<ref>` for a bare branch
// name, so `main` and `origin/main` both work. A ref that resolves to nothing is a clear error.
func (p *GitPreparer) prepareRemote(ctx context.Context, req Request) (Prepared, error) {
	url := req.Repository.GitURL
	if url == "" {
		return Prepared{}, fmt.Errorf("repository %q has neither a local path nor a git url", req.Repository.Name)
	}
	if err := ValidateURL(url); err != nil {
		return Prepared{}, fmt.Errorf("repository %q: %w", req.Repository.Name, err)
	}
	ref := firstNonEmpty(req.BaseRef, req.Repository.BaseRef, req.Repository.DefaultBranch, "HEAD")
	if err := ValidateRef(ref); err != nil {
		return Prepared{}, fmt.Errorf("repository %q: %w", req.Repository.Name, err)
	}
	dir := p.dir(req)

	// Idempotent: a directory already at the pinned commit is returned as-is.
	if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
		if commit, err := resolveCloneRef(ctx, dir, ref); err == nil {
			if head, err := gitx.Run(ctx, dir, "rev-parse", "HEAD"); err == nil && head == commit {
				return Prepared{Path: dir, BaseCommit: commit, HeadCommit: head}, nil
			}
		}
		if err := os.RemoveAll(dir); err != nil {
			return Prepared{}, fmt.Errorf("replace stale workspace %s: %w", dir, err)
		}
	}

	env, err := p.credentialEnv(ctx, req.Repository)
	if err != nil {
		return Prepared{}, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return Prepared{}, err
	}
	if _, err := gitx.RunWithEnv(ctx, "", env, "clone", "--no-checkout", "--end-of-options", url, dir); err != nil {
		return Prepared{}, fmt.Errorf("clone repository %q from %s into %s: %w", req.Repository.Name, url, dir, err)
	}
	baseCommit, err := resolveCloneRef(ctx, dir, ref)
	if err != nil {
		return Prepared{}, fmt.Errorf("resolve base ref %q for repository %q: %w", ref, req.Repository.Name, err)
	}
	if err := gitx.Checkout(ctx, dir, baseCommit); err != nil {
		return Prepared{}, fmt.Errorf("checkout %s in %s: %w", baseCommit, dir, err)
	}
	head, err := gitx.Run(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return Prepared{}, err
	}
	return Prepared{Path: dir, BaseCommit: baseCommit, HeadCommit: head}, nil
}

// dir is the deterministic materialized directory for a request (namespace/item/repository).
func (p *GitPreparer) dir(req Request) string {
	return filepath.Join(p.Root, pathseg.Sanitize(req.Namespace), pathseg.Sanitize(req.WorkItem), pathseg.Sanitize(req.Repository.Name))
}

// credentialEnv is the extra environment a remote clone runs with: a git credential helper that echoes the token from
// the `FACTORY_GIT_TOKEN` environment variable. The token therefore never appears in an argument, a config value, a log
// or git's own output (rule 16). A public remote (no secretRef) needs none. Git invokes a `!`-prefixed helper through
// its own shell — that is git's documented credential mechanism, not the factory executing workload code.
func (p *GitPreparer) credentialEnv(ctx context.Context, repo repository.Repository) ([]string, error) {
	return CredentialEnv(ctx, p.Tokens, repo)
}

// CredentialEnv is the git credential environment for a repository's remote (see credentialEnv); shared by the clone and
// the branch push (ADR-0161).
func CredentialEnv(ctx context.Context, tokens Tokens, repo repository.Repository) ([]string, error) {
	if repo.GitCredential.IsZero() {
		return nil, nil
	}
	if tokens == nil {
		return nil, fmt.Errorf("repository %q needs credential %s for its git remote but no credential resolver is configured", repo.Name, repo.GitCredential)
	}
	token, err := tokens.Token(ctx, repo.GitCredential)
	if err != nil {
		return nil, fmt.Errorf("resolve git token for repository %q: %w", repo.Name, err)
	}
	const helper = `!f() { echo username=x-access-token; echo "password=$FACTORY_GIT_TOKEN"; }; f`
	return []string{
		"FACTORY_GIT_TOKEN=" + token,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=credential.helper",
		"GIT_CONFIG_VALUE_0=" + helper,
	}, nil
}

// resolveCloneRef resolves a base ref in a fresh clone: the ref as given (a commit, a tag or a local branch) or, when
// it has no slash, its remote-tracking form `origin/<ref>` (so a bare branch name works on a `--no-checkout` clone). A
// ref that resolves to nothing is a clear error.
func resolveCloneRef(ctx context.Context, dir, ref string) (string, error) {
	candidates := []string{ref}
	if !strings.Contains(ref, "/") {
		candidates = append(candidates, "origin/"+ref)
	}
	for _, c := range candidates {
		if commit, err := gitx.Run(ctx, dir, "rev-parse", "--verify", "--quiet", "--end-of-options", c+"^{commit}"); err == nil && commit != "" {
			return commit, nil
		}
	}
	return "", fmt.Errorf("base ref %q is not present in the clone", ref)
}

// Remove deletes the files at path. It refuses any path that is not strictly inside Root.
func (p *GitPreparer) Remove(_ context.Context, path string) error {
	if path == "" {
		return nil
	}
	root, err := filepath.Abs(p.Root)
	if err != nil {
		return err
	}
	target, err := filepath.Abs(filepath.Clean(path))
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return fmt.Errorf("refuse to remove %q: %w", path, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("refuse to remove %q: not strictly inside the workspace root %s", path, p.Root)
	}
	return os.RemoveAll(target)
}

// ValidateRef rejects a ref git could read as an option or that carries whitespace or control characters (rule 18). A
// ref is written by a human, a sync or the console (WorkItem.spec.revision, Workspace.spec.baseRef), so it is untrusted:
// every git call also passes it after `--end-of-options`, and this check makes the refusal explicit and early.
func ValidateRef(ref string) error {
	if ref == "" {
		return fmt.Errorf("empty git ref")
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("git ref %q must not start with '-'", ref)
	}
	for _, r := range ref {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("git ref %q must not contain whitespace or control characters", ref)
		}
	}
	return nil
}

// ValidateURL accepts only the transports the factory allows (https, ssh, scp-like ssh, file and a local absolute path)
// and rejects an option-looking or remote-helper (`ext::`, `fd::`) URL. git itself is also limited to those protocols
// (GIT_ALLOW_PROTOCOL in gitx), so this is the early, explicit refusal.
func ValidateURL(url string) error {
	switch {
	case url == "":
		return fmt.Errorf("empty git url")
	case strings.HasPrefix(url, "-"):
		return fmt.Errorf("git url %q must not start with '-'", url)
	case strings.Contains(url, "::"):
		return fmt.Errorf("git url %q uses a remote helper, which is not allowed", url)
	}
	for _, r := range url {
		if r <= ' ' || r == 0x7f {
			return fmt.Errorf("git url %q must not contain whitespace or control characters", url)
		}
	}
	for _, prefix := range []string{"https://", "ssh://", "file://", "/"} {
		if rest, ok := strings.CutPrefix(url, prefix); ok {
			// Credentials never live in a url (rule 16, ADR-0132): an https url has no userinfo, and an ssh url at most a
			// user name (git@), never a password.
			if host, _, _ := strings.Cut(rest, "/"); strings.Contains(host, "@") {
				user, _, _ := strings.Cut(host, "@")
				if prefix == "https://" || strings.Contains(user, ":") {
					return fmt.Errorf("git url must not carry credentials (userinfo); reference them with git.secretRef")
				}
			}
			return nil
		}
	}
	// scp-like ssh: user@host:path
	if at := strings.Index(url, "@"); at > 0 && strings.Contains(url[at:], ":") && !strings.Contains(url, "://") {
		if strings.Contains(url[:at], ":") {
			return fmt.Errorf("git url must not carry credentials (userinfo); reference them with git.secretRef")
		}
		return nil
	}
	return fmt.Errorf("git url %q uses a transport that is not allowed (https, ssh, file)", url)
}
