// Package scope decides which modules of a repository a change touches, so a scoped check runs only on them
// (ADR-0155, reshaping v1's ADR-0061/0089 for v2). It is ecosystem-agnostic: a registry of detectors discovers the
// modules from the base commit's file list (data only, never executed); the resolver applies the rules and fails
// closed — anything unclear runs everything.
package scope

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Mode is how much a scoped check runs.
type Mode string

const (
	Full    Mode = "full"
	Changed Mode = "changed"
	None    Mode = "none"
)

// Module is a runnable unit: its name and its repository path.
type Module struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// Result is the scope of one check.
type Result struct {
	Mode    Mode     `json:"mode"`
	Modules []Module `json:"modules,omitempty"`
	Reason  string   `json:"reason"`
}

// Names are the modules' names, in order.
func (r Result) Names() []string {
	out := make([]string, 0, len(r.Modules))
	for _, m := range r.Modules {
		out = append(out, m.Name)
	}
	return out
}

// Paths are the modules' paths, in order.
func (r Result) Paths() []string {
	out := make([]string, 0, len(r.Modules))
	for _, m := range r.Modules {
		out = append(out, m.Path)
	}
	return out
}

// Header is the evidence line for the scope.
func (r Result) Header() string {
	return fmt.Sprintf("=== scope: %s [%s] — %s ===", r.Mode, strings.Join(r.Names(), " "), r.Reason)
}

// Graph is a repository's runnable units. Dependencies between them are not tracked: a scoped check runs only the
// changed modules and leaves dependents to the change request's CI (ADR-0206).
type Graph struct {
	// Detector names how the graph was discovered.
	Detector string
	// Units are the runnable units.
	Units []Module
	// Owners maps every discovered module directory (folded ones included) to the unit that owns it.
	Owners map[string]string
}

// Policy is the repository's scope configuration (Repository.spec.moduleScope, defaults applied).
type Policy struct {
	// Type is auto (default), a detector name, or none (always full).
	Type          string
	SharedPaths   []string
	NonBuildPaths []string
}

// DefaultNonBuildPaths are metadata, not build inputs, unless a repository replaces them.
var DefaultNonBuildPaths = []string{"docs/**", "*.md", "LICENSES/**"}

// Resolve applies the rules to the changed paths: the modules owning them, or full/none. A nil graph or a single unit
// is always full.
func Resolve(p Policy, g *Graph, changed []string) Result {
	switch {
	case p.Type == "none":
		return Result{Mode: Full, Reason: "the repository's module scope is none"}
	case g == nil:
		return Result{Mode: Full, Reason: "no module structure detected (a single module)"}
	case len(g.Units) <= 1:
		return Result{Mode: Full, Reason: "a single module"}
	}
	owned := map[string]bool{}
	build := 0
	for _, path := range changed {
		if matchAny(p.NonBuildPaths, path) {
			continue
		}
		build++
		if matchAny(p.SharedPaths, path) {
			return Result{Mode: Full, Reason: fmt.Sprintf("%s is a shared path", path)}
		}
		unit := owner(g, path)
		if unit == "" {
			return Result{Mode: Full, Reason: fmt.Sprintf("%s belongs to no module", path)}
		}
		owned[unit] = true
	}
	if len(changed) == 0 {
		return Result{Mode: None, Reason: "no changed paths"}
	}
	if build == 0 {
		return Result{Mode: None, Reason: "only non-build paths changed"}
	}
	reason := fmt.Sprintf("%d changed path(s) in %d module(s)", build, len(owned))
	if len(owned) == len(g.Units) {
		return Result{Mode: Full, Reason: reason + " — every module"}
	}
	return Result{Mode: Changed, Modules: modules(g, owned), Reason: reason}
}

// owner is the unit owning a path: the deepest discovered module directory containing it.
func owner(g *Graph, path string) string {
	best, unit := -1, ""
	for dir, u := range g.Owners {
		if dir == "" || dir == "." {
			if best < 0 {
				best, unit = 0, u
			}
			continue
		}
		if strings.HasPrefix(path, dir+"/") && len(dir) > best {
			best, unit = len(dir), u
		}
	}
	return unit
}

func modules(g *Graph, set map[string]bool) []Module {
	var out []Module
	for _, m := range g.Units {
		if set[m.Name] {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

var (
	globMu    sync.Mutex
	globCache = map[string]*regexp.Regexp{}
)

// matchAny reports whether a path matches one of the globs (`**` any depth, `*` within a segment, `?` one char; a
// glob without `/` matches at the root only, as in the repository's own policy).
func matchAny(globs []string, path string) bool { return MatchAny(globs, path) }

// MatchAny is matchAny for other packages (the approval policies' changed-paths signal, ADR-0180).
func MatchAny(globs []string, path string) bool {
	for _, g := range globs {
		globMu.Lock()
		re, ok := globCache[g]
		if !ok {
			re = regexp.MustCompile("^" + globToRegex(g) + "$")
			globCache[g] = re
		}
		globMu.Unlock()
		if re.MatchString(path) {
			return true
		}
	}
	return false
}

func globToRegex(g string) string {
	var b strings.Builder
	for i := 0; i < len(g); i++ {
		switch c := g[i]; c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				i++
				if i+1 < len(g) && g[i+1] == '/' {
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}
