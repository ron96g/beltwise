package scope

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/gitx"
)

// maxRead bounds one file read by a detector.
const maxRead = 1 << 20

// gitSource reads a commit of a factory mirror through the hardened git (no workload configuration; rule 18).
type gitSource struct {
	ctx    context.Context
	mirror string
	commit string
	files  []string
}

func (s *gitSource) Files() []string { return s.files }

func (s *gitSource) Read(p string) ([]byte, error) {
	size, err := gitx.Run(s.ctx, s.mirror, "cat-file", "-s", s.commit+":"+p)
	if err != nil {
		return nil, err
	}
	if n, _ := strconv.Atoi(strings.TrimSpace(size)); n > maxRead {
		return nil, fmt.Errorf("%s is larger than %d bytes", p, maxRead)
	}
	out, err := gitx.Run(s.ctx, s.mirror, "cat-file", "blob", s.commit+":"+p)
	return []byte(out), err
}

func splitZ(out string) []string {
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p = strings.TrimSpace(p); p != "" {
			paths = append(paths, p)
		}
	}
	return paths
}

// ForCommits resolves the scope of base..head in a mirror that holds both: the module graph is discovered from the
// **base** commit (never the candidate's copy), the changed paths are `git diff --name-only`. Any error is full (fail
// closed), with the error as the reason.
func ForCommits(ctx context.Context, mirror, base, head string, p Policy) Result {
	if p.Type == "none" {
		return Resolve(p, nil, nil)
	}
	if base == "" || head == "" {
		return Result{Mode: Full, Reason: "no base commit to compare against"}
	}
	list, err := gitx.Run(ctx, mirror, "ls-tree", "-r", "--name-only", "-z", base)
	if err != nil {
		return Result{Mode: Full, Reason: "could not list the base commit: " + err.Error()}
	}
	g, err := Discover(p, &gitSource{ctx: ctx, mirror: mirror, commit: base, files: splitZ(list)})
	if err != nil {
		return Result{Mode: Full, Reason: "could not discover the modules: " + err.Error()}
	}
	diff, err := gitx.Run(ctx, mirror, "diff", "--name-only", "--no-renames", "-z", base, head)
	if err != nil {
		return Result{Mode: Full, Reason: "could not diff the change: " + err.Error()}
	}
	return Resolve(p, g, splitZ(diff))
}

// MirrorResolver resolves a check's scope in the factory mirror that holds its candidate commit (ADR-0155).
type MirrorResolver struct {
	// Locate finds the mirror holding a commit (the factory's ingest.Locate over its mirror root).
	Locate func(ctx context.Context, commit string) (string, error)
}

// Resolve is the scope of base..head; a missing mirror is full (fail closed).
func (m MirrorResolver) Resolve(ctx context.Context, base, head string, p Policy) Result {
	if p.Type == "none" {
		return Resolve(p, nil, nil)
	}
	mirror, err := m.Locate(ctx, head)
	if err != nil {
		return Result{Mode: Full, Reason: "the candidate's mirror was not found: " + err.Error()}
	}
	return ForCommits(ctx, mirror, base, head, p)
}

// PolicyOf applies the defaults to a repository's configuration: auto discovery, the default non-build globs unless
// replaced, plus the extra ones.
func PolicyOf(typ string, shared, nonBuild, extra []string) Policy {
	p := Policy{Type: typ, SharedPaths: shared, NonBuildPaths: nonBuild}
	if p.Type == "" {
		p.Type = "auto"
	}
	if p.NonBuildPaths == nil {
		p.NonBuildPaths = append([]string(nil), DefaultNonBuildPaths...)
	}
	p.NonBuildPaths = append(p.NonBuildPaths, extra...)
	return p
}
