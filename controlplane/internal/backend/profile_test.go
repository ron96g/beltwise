package backend

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// AC-C14-1: a profile maps to the same sandbox settings for a check and a run: a writable home in tmpfs, the profile's
// env, one writable cache bind per cache (shared per profile under the cache root, its env var set), and the network
// — shared only for an allowlist/open profile that accepts weaker isolation and only where network is granted.
func TestApplyProfile(t *testing.T) {
	root := t.TempDir()
	p := Profile{Name: "go-build", Env: map[string]string{"GOPROXY": "off"}, NetworkMode: "allowlist", AcceptWeakerIsolation: true,
		Caches: []Cache{{Name: "gomod", Env: "GOMODCACHE"}, {Name: "gobuild", Env: "GOCACHE"}}}
	a, err := Apply(p, root, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Env["HOME"] != "/tmp" || a.Env["GOPROXY"] != "off" || a.Env["GOMODCACHE"] != "/cache/gomod" || a.Env["GOCACHE"] != "/cache/gobuild" {
		t.Fatalf("env = %v", a.Env)
	}
	want := Mount{Src: filepath.Join(root, "go-build", "gomod"), Dest: "/cache/gomod"}
	if !slices.Contains(a.Mounts, want) || a.Mounts[0].ReadOnly {
		t.Fatalf("mounts = %+v", a.Mounts)
	}
	if _, err := os.Stat(want.Src); err != nil {
		t.Fatalf("cache dir not created: %v", err)
	}
	if !a.ShareNet || !strings.Contains(a.Header(), "not enforced") || !strings.Contains(a.Header(), "gomod→GOMODCACHE") {
		t.Fatalf("network = %v %q", a.ShareNet, a.Header())
	}
	if run, _ := Apply(p, root, false); run.ShareNet {
		t.Fatal("a sandbox without network grant shared the network")
	}
	strict := p
	strict.AcceptWeakerIsolation = false
	if s, _ := Apply(strict, root, true); s.ShareNet {
		t.Fatal("an allowlist the runtime cannot enforce must not get a network without acceptWeakerIsolation")
	}
	if n, _ := Apply(Profile{NetworkMode: "none"}, root, true); n.ShareNet || n.Network != "none" || len(n.Mounts) != 0 {
		t.Fatalf("none = %+v", n)
	}
	if _, err := Apply(Profile{Name: "x", Caches: []Cache{{Name: "../etc", Env: "X"}}}, root, true); err == nil {
		t.Fatal("a path-escaping cache name was accepted")
	}
}

// AC-C14-4: a shared-network sandbox inherits the operator's proxy settings (the profile's own value wins), the evidence
// says a proxy is used without showing its URL, and a sandbox without network gets none of them.
func TestApplyProfileProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://user:secret@proxy.example:8080")
	t.Setenv("NO_PROXY", "localhost")
	t.Setenv("HTTP_PROXY", "http://proxy.example:8080")
	p := Profile{Name: "go-build", Env: map[string]string{"HTTP_PROXY": "http://profile:3128"}, NetworkMode: "allowlist", AcceptWeakerIsolation: true}
	a, err := Apply(p, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Env["HTTPS_PROXY"] != "http://user:secret@proxy.example:8080" || a.Env["NO_PROXY"] != "localhost" {
		t.Fatalf("proxy not inherited: %v", a.Env)
	}
	if a.Env["HTTP_PROXY"] != "http://profile:3128" {
		t.Fatalf("the profile's value must win: %v", a.Env["HTTP_PROXY"])
	}
	if h := a.Header(); !strings.Contains(h, "via the operator's proxy") || strings.Contains(h, "secret") || strings.Contains(h, "proxy.example") {
		t.Fatalf("header = %q", h)
	}
	none, err := Apply(Profile{Name: "x", NetworkMode: "none"}, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := none.Env["HTTPS_PROXY"]; ok {
		t.Fatalf("a sandbox without network got the proxy: %v", none.Env)
	}
}
