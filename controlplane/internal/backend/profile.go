package backend

import (
	"fmt"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Profile is the part of a resolved SandboxProfile the local bwrap sandbox applies (ADR-0151). The check sandbox and
// the agent run sandbox both map it through Apply, so the two never diverge.
type Profile struct {
	Name string
	// Image is the profile's container image: a check pod's image (ADR-0187 §6); bwrap runs on the host toolchain.
	Image       string
	Env         map[string]string
	NetworkMode string
	// NetworkAllow are the hosts an allowlist mode permits (enforced by the egress proxy on kubernetes, ADR-0202).
	NetworkAllow          []string
	AcceptWeakerIsolation bool
	Caches                []Cache
	// Tools are the profile's declared tools (ADR-0088/0154), provided from the toolchain cache.
	Tools []Tool
	// IsolationClass and RuntimeClassName are the profile's isolation (ADR-0198); empty class means the default.
	IsolationClass   string
	RuntimeClassName string
}

// Cache is one persistent cache: its directory name and the env var set to its path.
type Cache struct {
	Name string
	Env  string
}

// Applied is what a profile becomes in a bwrap sandbox.
type Applied struct {
	// Mounts are the writable cache binds.
	Mounts []Mount
	// Env is the profile's env, the cache env vars and the writable home.
	Env map[string]string
	// ShareNet shares the host network namespace (an allowlist the local runtime cannot enforce).
	ShareNet bool
	// Network says what the sandbox effectively gets, for the evidence.
	Network string
	// CacheNotes are the caches as `name→ENV`, for the evidence.
	CacheNotes []string
	// ToolsBin is prepended to PATH when the profile has a toolchain cache (ADR-0154).
	ToolsBin string
}

// Path is the sandbox PATH: the toolchain cache's bin first, then the backend's base PATH.
func (a Applied) Path(base string) string {
	if a.ToolsBin == "" {
		return base
	}
	return a.ToolsBin + ":" + base
}

var (
	cacheName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	envName   = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
)

// cacheMount is where a cache is bound inside the sandbox.
func cacheMount(name string) string { return "/cache/" + name }

// Apply maps a profile to sandbox mounts, env and network. Caches live under cacheRoot/<profile>/<name>, created on
// demand and shared by every sandbox of the profile; with no cacheRoot they are skipped. HOME and TMPDIR point at the
// sandbox's tmpfs. allowNetwork gates whether the profile may get a network at all (the agent run sandbox passes false).
func Apply(p Profile, cacheRoot string, allowNetwork bool) (Applied, error) {
	a := Applied{Env: map[string]string{"HOME": "/tmp", "TMPDIR": "/tmp"}}
	keys := make([]string, 0, len(p.Env))
	for k := range p.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a.Env[k] = p.Env[k]
	}
	if cacheRoot != "" && len(p.Caches) > 0 {
		profile := p.Name
		if profile == "" {
			profile = "default"
		}
		if !cacheName.MatchString(strings.ToLower(profile)) {
			return Applied{}, fmt.Errorf("sandbox profile name %q cannot name a cache directory", profile)
		}
		for _, c := range p.Caches {
			if !cacheName.MatchString(c.Name) || !envName.MatchString(c.Env) {
				return Applied{}, fmt.Errorf("sandbox profile %q: invalid cache %q (%s)", p.Name, c.Name, c.Env)
			}
			dir := filepath.Join(cacheRoot, strings.ToLower(profile), c.Name)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return Applied{}, fmt.Errorf("create cache %s: %w", dir, err)
			}
			a.Mounts = append(a.Mounts, Mount{Src: dir, Dest: cacheMount(c.Name)})
			a.Env[c.Env] = cacheMount(c.Name)
			a.CacheNotes = append(a.CacheNotes, c.Name+"→"+c.Env)
		}
	}
	// The toolchain cache: read-only in checks and runs (provisioning makes it writable; ADR-0154).
	if cacheRoot != "" && len(p.Tools) > 0 {
		dir := ToolsDir(cacheRoot, p.Name)
		if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
			return Applied{}, fmt.Errorf("create toolchain cache %s: %w", dir, err)
		}
		a.Mounts = append(a.Mounts, Mount{Src: dir, Dest: ToolsMount, ReadOnly: true})
		a.ToolsBin = ToolsMount + "/bin"
	}
	switch mode := p.NetworkMode; {
	case mode == "" || mode == "none":
		a.Network = "none"
	case !allowNetwork:
		a.Network = "none (" + mode + " is not granted to this sandbox)"
	case !p.AcceptWeakerIsolation:
		a.Network = "none (" + mode + " needs acceptWeakerIsolation: the local runtime cannot enforce it)"
	default:
		a.ShareNet = true
		a.Network = "host network (" + mode + " is not enforced by the local bwrap runtime; a cluster backend enforces it)"
		// The host network may only reach the internet through the operator's proxy: pass its settings in (operator
		// configuration, not workload-controlled; the profile's own env wins). The URL is never shown: it may carry
		// credentials.
		if proxyEnv(a.Env) {
			a.Network += ", via the operator's proxy"
		}
	}
	return a, nil
}

// proxyVars are the operator's proxy settings a shared-network sandbox inherits from the factory's environment.
var proxyVars = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"}

// ProxyEnv is the proxy settings for a sandbox that reaches the internet only through proxyURL (ADR-0202): every
// proxyVars name, upper and lower case, from the one list above, so toolchains that read either spelling agree.
// ALL_PROXY is left unset (SOCKS is not served); NO_PROXY is noProxy.
func ProxyEnv(proxyURL, noProxy string) map[string]string {
	env := map[string]string{}
	for _, k := range proxyVars {
		switch strings.ToUpper(k) {
		case "HTTPS_PROXY", "HTTP_PROXY":
			env[k] = proxyURL
		case "NO_PROXY":
			env[k] = noProxy
		}
	}
	return env
}

// proxyEnv copies the factory's proxy settings into env where the profile did not set them, and reports whether a
// proxy is in effect.
func proxyEnv(env map[string]string) bool {
	any := false
	for _, k := range proxyVars {
		v, ok := os.LookupEnv(k)
		if !ok || v == "" {
			continue
		}
		if _, set := env[k]; !set {
			env[k] = v
		}
		if !strings.HasPrefix(strings.ToLower(k), "no_") {
			any = true
		}
	}
	return any
}

// Header is the effective sandbox settings as the first lines of a check's evidence.
func (a Applied) Header() string {
	caches := "none"
	if len(a.CacheNotes) > 0 {
		caches = strings.Join(a.CacheNotes, ", ")
	}
	return fmt.Sprintf("=== sandbox: network=%s; caches=%s ===", a.Network, caches)
}

// FromRuntime maps the run job's resolved profile to the sandbox profile settings.
func FromRuntime(p runtime.SandboxProfile) Profile {
	out := Profile{Name: p.Name, Env: p.Env, NetworkMode: p.Network.Mode, AcceptWeakerIsolation: p.AcceptWeakerIsolation}
	if p.Isolation != nil {
		out.IsolationClass, out.RuntimeClassName = p.Isolation.Class, p.Isolation.RuntimeClassName
	}
	for _, t := range p.Tools {
		out.Tools = append(out.Tools, Tool{Name: t.Name, Provides: t.Provides, Type: t.ViaType, With: t.With})
	}
	for _, c := range p.Caches {
		out.Caches = append(out.Caches, Cache{Name: c.Name, Env: c.Env})
	}
	return out
}
