package scope

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
)

// Source reads the base commit as data: its file list and a file's bytes (bounded). Never executes anything.
type Source interface {
	Files() []string
	Read(path string) ([]byte, error)
}

// Detector discovers a repository's module graph from the base commit (rule 4: a registry; first match wins).
type Detector interface {
	Name() string
	// Detect returns the graph, or nil when the repository is not of this kind.
	Detect(src Source) (*Graph, error)
}

var (
	detectorsMu sync.RWMutex
	detectors   []Detector
)

// RegisterDetector adds a detector; detectors are tried in registration order. npm/pnpm workspaces, nx, gradle, cargo
// and a repository-maintained graph file are seams (ADR-0155).
func RegisterDetector(d Detector) {
	detectorsMu.Lock()
	defer detectorsMu.Unlock()
	detectors = append(detectors, d)
}

func init() { RegisterDetector(GoModules{}) }

// Discover runs the detectors (or the one the policy forces); nil means a single module.
func Discover(p Policy, src Source) (*Graph, error) {
	detectorsMu.RLock()
	ds := append([]Detector(nil), detectors...)
	detectorsMu.RUnlock()
	for _, d := range ds {
		if p.Type != "" && p.Type != "auto" && p.Type != d.Name() {
			continue
		}
		g, err := d.Detect(src)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", d.Name(), err)
		}
		if g != nil {
			return g, nil
		}
	}
	if p.Type != "" && p.Type != "auto" && p.Type != "none" {
		known := false
		for _, d := range ds {
			known = known || d.Name() == p.Type
		}
		if !known {
			return nil, fmt.Errorf("unknown module scope type %q", p.Type)
		}
	}
	return nil, nil
}

// GoModules detects a Go multi-module repository: two or more go.mod files. A module is its own runnable unit only when
// its directory has a Makefile (presence from the file list, content never read); otherwise it folds into its nearest
// ancestor module. No go.mod is read: only the changed modules run (ADR-0206).
type GoModules struct{}

func (GoModules) Name() string { return "go-modules" }

func (GoModules) Detect(src Source) (*Graph, error) {
	files := src.Files()
	present := make(map[string]bool, len(files))
	var dirs []string
	for _, f := range files {
		present[f] = true
		if path.Base(f) == "go.mod" {
			dirs = append(dirs, dirOf(f))
		}
	}
	if len(dirs) < 2 {
		return nil, nil
	}
	sort.Strings(dirs)
	g := &Graph{Detector: "go-modules", Owners: map[string]string{}}
	runnable := map[string]bool{}
	for _, d := range dirs {
		if present[join(d, "Makefile")] {
			runnable[d] = true
		}
	}
	for _, d := range dirs {
		unit := d
		if !runnable[d] {
			for p := d; p != "" && p != "."; {
				p = dirOf(p)
				if runnable[p] {
					unit = p
					break
				}
				if p == "." {
					break
				}
			}
		}
		g.Owners[d] = unit
	}
	units := map[string]bool{}
	for _, u := range g.Owners {
		units[u] = true
	}
	for u := range units {
		g.Units = append(g.Units, Module{Name: nameOf(u), Path: u})
	}
	sort.Slice(g.Units, func(i, j int) bool { return g.Units[i].Name < g.Units[j].Name })
	// Owners use unit names.
	for d, u := range g.Owners {
		g.Owners[d] = nameOf(u)
	}
	return g, nil
}

func dirOf(p string) string {
	d := path.Dir(p)
	if d == "/" {
		return "."
	}
	return d
}

func join(dir, name string) string {
	if dir == "." || dir == "" {
		return name
	}
	return dir + "/" + name
}

// nameOf is a unit's name: its path ("." for the root module is named "root").
func nameOf(dir string) string {
	if dir == "." || dir == "" {
		return "root"
	}
	return strings.TrimSuffix(dir, "/")
}
