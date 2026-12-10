// Acceptance tests for M31 — Rivet, the in-site assistant (ADR-0142).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/decide"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// rivetAgent loads `Agent/rivet` from the generated Agent CRs in the definition fixture (a snapshot of the manifests
// repository's base/generated/agents.yaml, ADR-0195), so the test reads what is applied to the cluster.
func rivetAgent(t *testing.T) *factoryv1.Agent {
	t.Helper()
	f, err := os.Open(filepath.Join(definitionsRoot, "generated", "agents.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		var a factoryv1.Agent
		if err := dec.Decode(&a); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		if a.Name == "rivet" {
			a.Namespace = "default"
			return &a
		}
	}
	t.Fatal("Agent/rivet is not in the fixture's generated/agents.yaml")
	return nil
}

// AC-M31-1: `POST /api/v1/chat/sessions` resolves the assistant's persona from `Agent/rivet` (its prompt and its `fast`
// tier) and scopes the chat token to that tier; without the CR it still issues a session at the default tier.
func TestAC_M31_1_ChatSessionResolvesRivet(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, rivetAgent(t))
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Tokens: tokens.NewIssuer(),
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"}})
	code, out := uiPostJSON(t, base, "/api/v1/chat/sessions", `{"name":"chat-1"}`)
	if code != http.StatusOK {
		t.Fatalf("session = %d %s", code, out)
	}
	var s ui.ChatSession
	_ = json.Unmarshal(out, &s)
	if s.Agent != "rivet" || s.Tier != "fast" || s.Model != "tier:fast" || !strings.Contains(s.Prompt, "You are **Rivet**") ||
		!strings.Contains(s.Prompt, "Always start from the page") || s.Token == "" {
		t.Fatalf("session = %+v", s)
	}
	bare := uiServer(t, &ui.Handler{Client: testClient(t, scheme), Namespace: "default", Tokens: tokens.NewIssuer()})
	_, out = uiPostJSON(t, bare, "/api/v1/chat/sessions", `{}`)
	s = ui.ChatSession{}
	_ = json.Unmarshal(out, &s)
	if s.Agent != "" || s.Model != "tier:fast" {
		t.Fatalf("session without Rivet = %+v", s)
	}
}

// AC-M31-2: a write the assistant prepared and the human confirmed is recorded as the human's principal "via rivet"
// (the X-Factory-Via marker); any other marker value is ignored.
func TestAC_M31_2_ConfirmedActionsAreRecordedViaRivet(t *testing.T) {
	rig, drive := newGateRig(t)
	drive(atGate)
	a := openApproval(t, rig.c, "review-verdict")
	gates := &decide.Gates{Client: rig.c}
	base := uiServer(t, &ui.Handler{Client: rig.c, Namespace: "default", Decider: gates, Answerer: gates})
	post := func(via string) int {
		req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/approvals/"+a.Name+"/decision", strings.NewReader(`{"decision":"approve"}`))
		req.Header.Set("content-type", "application/json")
		req.Header.Set(ui.ViaHeader, via)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if code := post("rivet"); code != http.StatusOK {
		t.Fatalf("decide = %d", code)
	}
	var got factoryv1.Approval
	for _, x := range listApprovals(t, rig.c) {
		if x.Name == a.Name {
			got = x
		}
	}
	if got.Spec.DecidedBy != ui.ConsolePrincipal+" via rivet" {
		t.Fatalf("decidedBy = %q", got.Spec.DecidedBy)
	}
}
