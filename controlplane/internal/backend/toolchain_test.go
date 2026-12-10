package backend

import (
	"encoding/json"
	"strings"
	"testing"
)

// AC-C16-1: a profile with tools mounts its toolchain cache read-only at /factory-tools with /factory-tools/bin first on
// PATH; the installer registry builds the install commands (goInstall validates its module@version); a changed
// declaration has a new hash (so it reinstalls); the report names provided and failed tools.
func TestToolchainMappingAndInstallers(t *testing.T) {
	root := t.TempDir()
	gotestsum := Tool{Name: "gotestsum", Provides: "bin/gotestsum", Type: "goInstall", With: json.RawMessage(`{"module":"gotest.tools/gotestsum@v1.13.0"}`)}
	a, err := Apply(Profile{Name: "go-build", Tools: []Tool{gotestsum}}, root, true)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range a.Mounts {
		if m.Dest == ToolsMount && m.ReadOnly && strings.HasSuffix(m.Src, "go-build/tools") {
			found = true
		}
	}
	if !found || a.Path("/usr/bin:/bin") != "/factory-tools/bin:/usr/bin:/bin" {
		t.Fatalf("mounts %+v path %q", a.Mounts, a.Path("/usr/bin:/bin"))
	}
	if none, _ := Apply(Profile{Name: "x"}, root, true); none.Path("/usr/bin") != "/usr/bin" {
		t.Fatal("a profile without tools changed PATH")
	}
	inst, _ := installer("goInstall")
	if c, err := inst.Command(gotestsum); err != nil || c != "go install gotest.tools/gotestsum@v1.13.0" {
		t.Fatalf("goInstall = %q %v", c, err)
	}
	if _, err := inst.Command(Tool{Name: "x", With: json.RawMessage(`{"module":"no-version; rm -rf /"}`)}); err == nil {
		t.Fatal("a malformed module was accepted")
	}
	cmd, _ := installer("command")
	if c, _ := cmd.Command(Tool{With: json.RawMessage(`{"command":"uv tool install codespell"}`)}); c != "uv tool install codespell" {
		t.Fatalf("command = %q", c)
	}
	newer := gotestsum
	newer.With = json.RawMessage(`{"module":"gotest.tools/gotestsum@v1.14.0"}`)
	if toolHash(gotestsum) == toolHash(newer) {
		t.Fatal("a version change keeps the hash")
	}
	r := ToolsReport{Provided: []string{"gotestsum"}, Failed: map[string]string{"codespell": "uv: not found"}}
	if !strings.Contains(r.Header(), "tools=gotestsum; FAILED codespell: uv: not found") || r.Failure() != "tool codespell could not be provisioned: uv: not found" {
		t.Fatalf("report = %q / %q", r.Header(), r.Failure())
	}
}
