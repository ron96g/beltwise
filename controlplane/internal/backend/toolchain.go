package backend

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The toolchain cache (ADR-0088, reshaped for v2 by ADR-0154): a profile's declared tools are provisioned once into
// `<cacheRoot>/<profile>/tools` by running their installer **inside a sandbox of that profile** (rule 18), then mounted
// read-only at /factory-tools in every check and run of the profile, with /factory-tools/bin on PATH.

// ToolsMount is where a profile's toolchain cache is mounted in a sandbox.
const ToolsMount = "/factory-tools"

// Tool is one declared tool of a profile.
type Tool struct {
	Name     string
	Provides string
	Type     string
	// With is the installer's payload (JSON object of strings).
	With json.RawMessage
}

// Installer turns a tool into the shell command that installs it in the provisioning sandbox (rule 4: a registry).
type Installer interface {
	Type() string
	Command(t Tool) (string, error)
}

var (
	installersMu sync.RWMutex
	installers   = map[string]Installer{}
)

// RegisterInstaller adds an installer by its type.
func RegisterInstaller(i Installer) {
	installersMu.Lock()
	defer installersMu.Unlock()
	installers[i.Type()] = i
}

func installer(typ string) (Installer, bool) {
	installersMu.RLock()
	defer installersMu.RUnlock()
	i, ok := installers[typ]
	return i, ok
}

func init() {
	RegisterInstaller(goInstall{})
	RegisterInstaller(commandInstaller{})
}

func withField(t Tool, key string) string {
	var with map[string]string
	_ = json.Unmarshal(t.With, &with)
	return with[key]
}

var goModule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*@[A-Za-z0-9][A-Za-z0-9._+-]*$`)

// goInstall installs a Go tool with `go install <module>@<version>`; GOBIN is the cache's bin.
type goInstall struct{}

func (goInstall) Type() string { return "goInstall" }
func (goInstall) Command(t Tool) (string, error) {
	m := withField(t, "module")
	if !goModule.MatchString(m) {
		return "", fmt.Errorf("goInstall needs with.module \"<module>@<version>\", got %q", m)
	}
	return "go install " + m, nil
}

// commandInstaller runs a repository-authored command (the escape hatch, still declared and observable).
type commandInstaller struct{}

func (commandInstaller) Type() string { return "command" }
func (commandInstaller) Command(t Tool) (string, error) {
	c := strings.TrimSpace(withField(t, "command"))
	if c == "" {
		return "", fmt.Errorf("command needs with.command")
	}
	return c, nil
}

// ToolEnv is the host side of provisioning: the cache root and the base PATH/binds a sandbox of this backend gets.
type ToolEnv struct {
	CacheRoot string
	Path      string
	Binds     []string
}

// ToolsReport is what provisioning yields: the tools provided and the ones that failed (with why).
type ToolsReport struct {
	Provided []string
	Failed   map[string]string
}

// Header is the report for the evidence header.
func (r ToolsReport) Header() string {
	if len(r.Provided) == 0 && len(r.Failed) == 0 {
		return ""
	}
	parts := []string{"tools=" + strings.Join(r.Provided, ",")}
	for _, n := range sortedKeys(r.Failed) {
		parts = append(parts, fmt.Sprintf("FAILED %s: %s", n, r.Failed[n]))
	}
	return "=== toolchain: " + strings.Join(parts, "; ") + " ==="
}

// Failure is the failed tools as one message ("" when none).
func (r ToolsReport) Failure() string {
	var out []string
	for _, n := range sortedKeys(r.Failed) {
		out = append(out, fmt.Sprintf("tool %s could not be provisioned: %s", n, r.Failed[n]))
	}
	return strings.Join(out, "; ")
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ToolsDir is a profile's toolchain cache on the host.
func ToolsDir(cacheRoot, profile string) string {
	if profile == "" {
		profile = "default"
	}
	return filepath.Join(cacheRoot, strings.ToLower(profile), "tools")
}

var (
	profileLocksMu sync.Mutex
	profileLocks   = map[string]*sync.Mutex{}
)

func profileLock(dir string) *sync.Mutex {
	profileLocksMu.Lock()
	defer profileLocksMu.Unlock()
	if profileLocks[dir] == nil {
		profileLocks[dir] = &sync.Mutex{}
	}
	return profileLocks[dir]
}

// toolHash identifies a tool's declaration, so a changed version reinstalls.
func toolHash(t Tool) string {
	h := sha256.Sum256([]byte(t.Type + "\x00" + t.Provides + "\x00" + string(t.With)))
	return hex.EncodeToString(h[:8])
}

const markerFile = ".factory-tools.json"

// EnsureTools provisions the profile's declared tools that are missing (or whose declaration changed), one profile at a
// time (a lock), each by its installer inside a provisioning sandbox of the profile — network, caches and env as the
// profile declares — with the cache mounted writable. It is on demand: the first check or run of a profile that needs
// a tool pays for it; later ones find it. A tool that fails is reported, never faked.
func EnsureTools(ctx context.Context, env ToolEnv, p Profile) ToolsReport {
	report := ToolsReport{Failed: map[string]string{}}
	if env.CacheRoot == "" || len(p.Tools) == 0 {
		return report
	}
	dir := ToolsDir(env.CacheRoot, p.Name)
	lock := profileLock(dir)
	lock.Lock()
	defer lock.Unlock()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		for _, t := range p.Tools {
			report.Failed[t.Name] = err.Error()
		}
		return report
	}
	marker := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(dir, markerFile)); err == nil {
		_ = json.Unmarshal(b, &marker)
	}
	for _, t := range p.Tools {
		provides := filepath.Join(dir, filepath.Clean("/"+t.Provides))
		if _, err := os.Stat(provides); err == nil && marker[t.Name] == toolHash(t) {
			report.Provided = append(report.Provided, t.Name)
			continue
		}
		if err := provision(ctx, env, p, dir, t); err != nil {
			report.Failed[t.Name] = err.Error()
			continue
		}
		if _, err := os.Stat(provides); err != nil {
			report.Failed[t.Name] = fmt.Sprintf("the installer succeeded but %s does not exist", t.Provides)
			continue
		}
		marker[t.Name] = toolHash(t)
		report.Provided = append(report.Provided, t.Name)
	}
	if b, err := json.Marshal(marker); err == nil {
		_ = os.WriteFile(filepath.Join(dir, markerFile), b, 0o644)
	}
	return report
}

func provision(ctx context.Context, env ToolEnv, p Profile, dir string, t Tool) error {
	inst, ok := installer(t.Type)
	if !ok {
		return fmt.Errorf("no installer for type %q", t.Type)
	}
	command, err := inst.Command(t)
	if err != nil {
		return err
	}
	applied, err := Apply(p, env.CacheRoot, true)
	if err != nil {
		return err
	}
	mounts := applied.Mounts
	for i := range mounts {
		if mounts[i].Dest == ToolsMount {
			mounts[i].ReadOnly = false // writable only while provisioning
		}
	}
	for _, b := range env.Binds {
		mounts = append(mounts, Mount{Src: b, Dest: b, ReadOnly: true})
	}
	sandboxEnv := map[string]string{}
	for k, v := range applied.Env {
		sandboxEnv[k] = v
	}
	sandboxEnv["PATH"] = applied.Path(env.Path)
	sandboxEnv["GOBIN"] = ToolsMount + "/bin"
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := BwrapSandbox{Mounts: mounts, Env: sandboxEnv, ShareNet: applied.ShareNet}.CommandContext(runCtx, "sh", "-c", "cd /tmp && "+command)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	_ = os.MkdirAll(filepath.Join(dir, ".logs"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, ".logs", t.Name+".log"), out.Bytes(), 0o644)
	if runErr != nil {
		return fmt.Errorf("%q failed (%v): %s", command, runErr, tail(out.String(), 6))
	}
	return nil
}

func tail(s string, lines int) string {
	parts := strings.Split(strings.TrimSpace(s), "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, " | ")
}
