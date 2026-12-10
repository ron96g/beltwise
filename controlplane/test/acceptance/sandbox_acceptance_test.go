// Acceptance tests for sandbox isolation: no provider key in the sandbox, and a `none`-network run reaches only the
// model proxy and the tool surface, with a run-scoped token.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// probeReport is what the sandbox probe prints.
type probeReport struct {
	Env           []string `json:"env"`
	WithToken     any      `json:"withToken"`
	WithoutToken  any      `json:"withoutToken"`
	ToolWithToken any      `json:"toolWithToken"`
	External      string   `json:"external"`
}

func asInt(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return -1
}

// buildProbe compiles the static sandbox probe under bin/ (outside /tmp, so it can be bound into the sandbox).
func buildProbe(t *testing.T) (probePath, binDir string) {
	t.Helper()
	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	probePath = filepath.Join(binDir, "acceptance-probe")
	cmd := exec.Command("go", "build", "-o", probePath, "./probe")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build probe: %v\n%s", err, out)
	}
	return probePath, binDir
}

// servicesOnSocket serves the model proxy and the tool surface on a unix socket and returns the issuer.
func servicesOnSocket(t *testing.T, socketPath string) tokens.Issuer {
	t.Helper()
	issuer := tokens.NewIssuer()
	recorder := transcript.NewMemory()
	mux := http.NewServeMux()
	mux.Handle("/v1/chat/completions", &proxy.ModelProxy{Tokens: issuer, Upstream: &proxy.FakeUpstream{}, Recorder: recorder})
	mux.Handle("/mcp", &mcp.Server{Verifier: issuer, Surface: tools.NewSurface(recorder)})
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = http.Serve(listener, mux) }()
	t.Cleanup(func() { _ = listener.Close() })
	return issuer
}

func runProbe(t *testing.T, probePath, binDir, socketPath, token string) probeReport {
	t.Helper()
	sandbox := backend.BwrapSandbox{
		Mounts: []backend.Mount{{Src: binDir, Dest: binDir, ReadOnly: true}},
		Socket: socketPath,
		Env: map[string]string{
			"PATH":           "/usr/bin:/bin",
			"FACTORY_SOCKET": "/run/control.sock",
			"FACTORY_TOKEN":  token,
		},
	}
	cmd := sandbox.Command(probePath)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("probe failed: %v\n%s", err, ee.Stderr)
		}
		t.Fatalf("probe failed: %v", err)
	}
	var report probeReport
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatalf("probe output: %v\n%s", err, out)
	}
	return report
}

// requireBwrap skips the test when bubblewrap is unavailable.
func requireBwrap(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not available; skipping the sandbox acceptance test")
	}
}

// AC-M1-3: no provider key is present in the sandbox environment; the run reaches the model proxy and the tool
// surface only with a run-scoped token.
func TestAC_M1_3_NoProviderKeyAndTokenRequired(t *testing.T) {
	requireBwrap(t)
	t.Setenv("OPENAI_API_KEY", "sk-secret-should-not-leak")

	probePath, binDir := buildProbe(t)
	socketPath := filepath.Join(binDir, "control.sock")
	_ = os.Remove(socketPath)
	issuer := servicesOnSocket(t, socketPath)
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}

	report := runProbe(t, probePath, binDir, socketPath, token)

	for _, name := range report.Env {
		if strings.Contains(strings.ToUpper(name), "API_KEY") || name == "FACTORY_PROVIDER_KEY" {
			t.Fatalf("a provider key leaked into the sandbox: %s (env=%v)", name, report.Env)
		}
	}
	if got := asInt(report.WithToken); got != 200 {
		t.Fatalf("proxy with token = %v, want 200", report.WithToken)
	}
	if got := asInt(report.ToolWithToken); got != 200 {
		t.Fatalf("tool surface with token = %v, want 200", report.ToolWithToken)
	}
	if got := asInt(report.WithoutToken); got != 401 {
		t.Fatalf("proxy without token = %v, want 401", report.WithoutToken)
	}
}

// AC-M1-6: an AgentRun with a `none`-network profile reaches nothing but the model proxy and the tool surface.
func TestAC_M1_6_NoneNetworkReachesNothingElse(t *testing.T) {
	requireBwrap(t)

	probePath, binDir := buildProbe(t)
	socketPath := filepath.Join(binDir, "control.sock")
	_ = os.Remove(socketPath)
	issuer := servicesOnSocket(t, socketPath)
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}

	report := runProbe(t, probePath, binDir, socketPath, token)

	if got := asInt(report.WithToken); got != 200 {
		t.Fatalf("the proxy must remain reachable, got %v", report.WithToken)
	}
	if !strings.HasPrefix(report.External, "unreachable") {
		t.Fatalf("a none-network sandbox reached the outside world: %q", report.External)
	}
}
