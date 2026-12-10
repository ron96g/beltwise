package scope

import (
	"strings"
	"testing"
)

type memSource map[string]string

func (m memSource) Files() []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
func (m memSource) Read(p string) ([]byte, error) { return []byte(m[p]), nil }

// fixture: admin (Makefile) with admin/api (no Makefile → folds into admin); common (Makefile); spectre (Makefile)
// depends on admin and common; common and gw depend on each other (a cycle); tools/x has no Makefile and no ancestor.
var fixture = memSource{
	"Makefile":         "",
	"README.md":        "",
	"docs/a.md":        "",
	"hack/lint.sh":     "",
	"admin/go.mod":     "module x/admin\nreplace x/common => ../common\n",
	"admin/Makefile":   "",
	"admin/main.go":    "",
	"admin/api/go.mod": "module x/admin/api\n",
	"admin/api/a.go":   "",
	"common/go.mod":    "module x/common\nreplace x/gw => ../gw\n",
	"common/Makefile":  "",
	"common/c.go":      "",
	"gw/go.mod":        "module x/gw\nreplace x/common => ../common\n",
	"gw/Makefile":      "",
	"spectre/go.mod":   "module x/spectre\nreplace (\n x/admin => ../admin\n x/admin/api => ../admin/api\n)\n",
	"spectre/Makefile": "",
	"spectre/s.go":     "",
	"tools/x/go.mod":   "module x/tools\n",
	"tools/x/t.go":     "",
}

// AC-C17-2: the go-modules detector discovers units from the base commit file list, folds a module without a Makefile
// into its nearest ancestor, treats one go.mod as a single module, and fails closed on an unknown forced type.
func TestGoModulesDetectorFolds(t *testing.T) {
	g, err := Discover(Policy{}, fixture)
	if err != nil || g == nil || g.Detector != "go-modules" {
		t.Fatalf("graph = %+v %v", g, err)
	}
	var names []string
	for _, u := range g.Units {
		names = append(names, u.Name)
	}
	if strings.Join(names, ",") != "admin,common,gw,spectre,tools/x" {
		t.Fatalf("units = %v (admin/api folds into admin; tools/x has no ancestor)", names)
	}
	if g.Owners["admin/api"] != "admin" {
		t.Fatalf("owners = %v", g.Owners)
	}
	if single, _ := Discover(Policy{}, memSource{"go.mod": "module x\n", "main.go": ""}); single != nil {
		t.Fatal("one go.mod is a single module")
	}
	if _, err := Discover(Policy{Type: "gradle"}, fixture); err == nil {
		t.Fatal("an unknown forced type must fail (closed)")
	}
}

// AC-C17-1, AC-C34-1: the resolver's rules — none mode, single module, shared paths, unowned paths, non-build only,
// changed modules only (a module with dependents never widens to them), every module → full.
func TestResolveRules(t *testing.T) {
	g, _ := Discover(Policy{}, fixture)
	pol := Policy{SharedPaths: []string{"Makefile", "hack/**"}, NonBuildPaths: DefaultNonBuildPaths}
	for name, c := range map[string]struct {
		pol     Policy
		g       *Graph
		changed []string
		mode    Mode
		mods    string
		reason  string
	}{
		"none type":     {Policy{Type: "none"}, g, []string{"admin/main.go"}, Full, "", "none"},
		"single":        {pol, nil, []string{"main.go"}, Full, "", "single module"},
		"shared":        {pol, g, []string{"admin/main.go", "hack/lint.sh"}, Full, "", "shared path"},
		"no owner":      {pol, g, []string{"other/x.go"}, Full, "", "belongs to no module"},
		"non-build":     {pol, g, []string{"docs/a.md", "README.md"}, None, "", "only non-build"},
		"empty":         {pol, g, nil, None, "", "no changed paths"},
		"changed":       {pol, g, []string{"admin/api/a.go", "docs/a.md"}, Changed, "admin", "1 changed path"},
		"no dependents": {pol, g, []string{"common/c.go"}, Changed, "common", "1 changed path(s) in 1 module(s)"},
		"every module":  {pol, g, []string{"admin/a.go", "common/c.go", "gw/x.go", "spectre/s.go", "tools/x/t.go"}, Full, "", "every module"},
	} {
		r := Resolve(c.pol, c.g, c.changed)
		if r.Mode != c.mode || strings.Join(r.Names(), ",") != c.mods || !strings.Contains(r.Reason, c.reason) {
			t.Errorf("%s: %+v", name, r)
		}
	}
	r := Resolve(pol, g, []string{"admin/api/a.go"})
	if r.Header() != "=== scope: changed [admin] — 1 changed path(s) in 1 module(s) ===" || strings.Join(r.Paths(), " ") != "admin" {
		t.Fatalf("header %q paths %v", r.Header(), r.Paths())
	}
}
