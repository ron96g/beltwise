package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/dataroot"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// AC-C26-1
func TestAC_C26_1_EveryStatePathUnderTheDataRoot(t *testing.T) {
	root := t.TempDir()
	p := dataroot.Resolve(root, dataroot.Overrides{})
	want := map[string]string{
		p.Mirrors: "mirrors", p.Workspaces: "workspaces", p.Sessions: "sessions", p.Cache: "cache",
		p.TranscriptDB: "transcripts.db", p.Socket: "factory-services.sock",
	}
	if len(want) != 6 {
		t.Fatalf("paths are not distinct: %+v", p)
	}
	for path, name := range want {
		if path != filepath.Join(root, name) {
			t.Errorf("%s resolved to %s, want under %s", name, path, root)
		}
		if root != os.TempDir() && strings.HasPrefix(path, os.TempDir()+"/factory-") {
			t.Errorf("%s falls back to os.TempDir(): %s", name, path)
		}
	}
	if err := dataroot.Ensure(p); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{p.Mirrors, p.Workspaces, p.Sessions, p.Cache} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("%s not created: %v", d, err)
		}
	}
	if dataroot.Resolve("", dataroot.Overrides{}).Root != "/var/lib/factory" {
		t.Error("the default data root is not /var/lib/factory")
	}
}

// AC-C26-2
func TestAC_C26_2_PerPathFlagOverrides(t *testing.T) {
	root, other := t.TempDir(), t.TempDir()
	p := dataroot.Resolve(root, dataroot.Overrides{Mirrors: filepath.Join(other, "m"), TranscriptDB: filepath.Join(other, "t.db")})
	if p.Mirrors != filepath.Join(other, "m") || p.TranscriptDB != filepath.Join(other, "t.db") {
		t.Fatalf("override ignored: %+v", p)
	}
	if p.Workspaces != filepath.Join(root, "workspaces") {
		t.Fatalf("non-overridden path moved: %s", p.Workspaces)
	}
}

// AC-C26-3
func TestAC_C26_3_UnusableRootStopsStartup(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := dataroot.Ensure(dataroot.Resolve(filepath.Join(file, "root"), dataroot.Overrides{}))
	if err == nil || !strings.Contains(err.Error(), filepath.Join(file, "root")) {
		t.Fatalf("uncreatable root: want an error naming the path, got %v", err)
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	ro := filepath.Join(t.TempDir(), "ro")
	if err := os.Mkdir(ro, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o700) })
	err = dataroot.Ensure(dataroot.Paths{Root: ro, Mirrors: ro, Workspaces: ro, Sessions: ro, Cache: ro,
		TranscriptDB: filepath.Join(ro, "t.db"), Socket: filepath.Join(ro, "s.sock")})
	if err == nil || !strings.Contains(err.Error(), ro) || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("unwritable root: want a 'not writable' error naming %s, got %v", ro, err)
	}
}

// AC-C26-4
func TestAC_C26_4_LocateNamesTheRoot(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	_, err := ingest.Locate(context.Background(), missing, "abc")
	if err == nil || !strings.Contains(err.Error(), "does not exist") || !strings.Contains(err.Error(), missing) {
		t.Fatalf("missing root: %v", err)
	}
	empty := t.TempDir()
	_, err2 := ingest.Locate(context.Background(), empty, "abc")
	if err2 == nil || !strings.Contains(err2.Error(), "is not in any factory mirror under "+empty) {
		t.Fatalf("absent commit: %v", err2)
	}
	if err.Error() == err2.Error() || strings.Contains(err2.Error(), "does not exist") {
		t.Fatal("the two cases are not distinguished")
	}
}

// AC-C26-5
func TestAC_C26_5_SameDataRootAcrossWorkingDirectories(t *testing.T) {
	bundle, head := m4Bundle(t)
	root := t.TempDir()

	t.Chdir(t.TempDir())
	first := dataroot.Resolve(root, dataroot.Overrides{})
	if err := dataroot.Ensure(first); err != nil {
		t.Fatal(err)
	}
	commit, err := (&ingest.GitBundleIngest{Root: first.Mirrors}).Ingest(context.Background(), "run-1",
		runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"})
	if err != nil || commit != head {
		t.Fatalf("ingest: %v (%s)", err, commit)
	}

	t.Chdir(t.TempDir())
	second := dataroot.Resolve(root, dataroot.Overrides{})
	if _, err := ingest.Locate(context.Background(), second.Mirrors, head); err != nil {
		t.Fatalf("the second manager cannot locate the commit: %v", err)
	}
}

// AC-C26-6
func TestAC_C26_6_DeploymentPassesOnlyTheDataRoot(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "manager", "manager.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "- --data-root=/var/lib/factory") {
		t.Error("the deployment does not pass --data-root=/var/lib/factory")
	}
	for _, f := range []string{"--ingest-root", "--workspaces-root", "--sessions-root", "--cache-root", "--transcript-db", "--services-socket"} {
		if strings.Contains(s, f) {
			t.Errorf("the deployment sets the per-path flag %s", f)
		}
	}
	if !strings.Contains(s, "name: factory-data") || !strings.Contains(s, "mountPath: /var/lib/factory") ||
		!strings.Contains(s, "claimName: factory-data") {
		t.Error("factory-data is not mounted at /var/lib/factory")
	}
}

// AC-C26-7
func TestAC_C26_7_ServicesSocketOnlyWhenNeeded(t *testing.T) {
	root := t.TempDir()
	p, err := dataroot.Resolve(root, dataroot.Overrides{}).WithServicesSocket(false, false)
	if err != nil || p.Socket != "" {
		t.Fatalf("fake backend, no flag: socket %q err %v, want none", p.Socket, err)
	}
	for _, d := range p.Dirs() {
		if d == "" {
			t.Fatal("empty dir in layout")
		}
	}
	if p, _ = dataroot.Resolve(root, dataroot.Overrides{}).WithServicesSocket(false, true); p.Socket != filepath.Join(root, "factory-services.sock") {
		t.Fatalf("bwrap: socket %q, want the data-root default", p.Socket)
	}
	explicit := filepath.Join(root, "x.sock")
	if p, _ = dataroot.Resolve(root, dataroot.Overrides{Socket: explicit}).WithServicesSocket(true, false); p.Socket != explicit {
		t.Fatalf("explicit flag: socket %q, want %q", p.Socket, explicit)
	}
}

// AC-C26-8
func TestAC_C26_8_SocketPathOverUnixLimitFailsStartup(t *testing.T) {
	root := "/" + strings.Repeat("d", 100)
	_, err := dataroot.Resolve(root, dataroot.Overrides{}).WithServicesSocket(false, true)
	if err == nil || !strings.Contains(err.Error(), root) || !strings.Contains(err.Error(), "108") {
		t.Fatalf("want an error naming the path and the limit, got %v", err)
	}
	if _, err := dataroot.Resolve(root, dataroot.Overrides{}).WithServicesSocket(false, false); err != nil {
		t.Fatalf("an unused socket must not be checked: %v", err)
	}
}
