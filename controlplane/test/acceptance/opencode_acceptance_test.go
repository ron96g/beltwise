// Acceptance test for M16's bwrap integration: an AgentRun executes through the **real OpenCode host** inside the
// sandbox — the agent's authored body is the system prompt, its skill loads just in time, it reads a stage input on
// demand, it publishes a schema-valid artifact over the factory's MCP tool surface, and the transcript keeps the
// factory's observed record apart from the runtime's reported events (ADR-0118 §8, ADR-0119 §6).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	"github.com/ron96g/beltwise/controlplane/internal/skill"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// scriptedCall is one tool call the scripted model emits, in order.
type scriptedCall struct {
	name string
	args string
}

// scriptedUpstream answers each model request with the next scripted tool call, mirroring the data-plane FakeModelServer:
// it inspects the conversation for the tool calls already made and emits the first scripted call not yet seen, then a
// plain assistant message once the script is exhausted. It records every request body so a test can assert the system
// prompt the model received. Never wired in a real deployment.
type scriptedUpstream struct {
	script []scriptedCall
	// childReply is the text a subagent's child session answers with (its report); the child is detected by OpenCode's
	// subagent prompt marker, so a subagent launch can be driven end to end (AC-M16-7).
	childReply string
	mu         sync.Mutex
	reqs       []string
}

func (s *scriptedUpstream) Complete(_ context.Context, req proxy.UpstreamRequest) (proxy.Stream, error) {
	s.mu.Lock()
	s.reqs = append(s.reqs, string(req.Body))
	s.mu.Unlock()
	return &sseStream{r: bytes.NewReader(s.sse(req.Body))}, nil
}

func (s *scriptedUpstream) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.reqs...)
}

// sse renders the OpenAI-shaped streaming completion for the next scripted call.
func (s *scriptedUpstream) sse(body []byte) []byte {
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			ToolCalls []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(body, &req)
	called := map[string]bool{}
	for _, m := range req.Messages {
		for _, tc := range m.ToolCalls {
			called[tc.Function.Name] = true
		}
	}
	var call *scriptedCall
	for i := range s.script {
		if !called[s.script[i].name] {
			call = &s.script[i]
			break
		}
	}
	model := req.Model
	if model == "" {
		model = "model"
	}
	var b bytes.Buffer
	chunk := func(delta map[string]any, finish any) {
		raw, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-fake", "object": "chat.completion.chunk", "created": 1, "model": model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		})
		fmt.Fprintf(&b, "data: %s\n\n", raw)
	}
	// A subagent's child session is fresh: it answers with its report, never a tool call (AC-M16-7).
	if strings.Contains(string(body), "You are a subagent spawned by another session") {
		chunk(map[string]any{"role": "assistant", "content": ""}, nil)
		chunk(map[string]any{"content": s.childReply}, nil)
		chunk(map[string]any{}, "stop")
		b.WriteString("data: [DONE]\n\n")
		return b.Bytes()
	}
	chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	if call != nil {
		chunk(map[string]any{"tool_calls": []any{map[string]any{
			"index": 0, "id": "call_" + call.name, "type": "function",
			"function": map[string]any{"name": call.name, "arguments": call.args},
		}}}, nil)
		chunk(map[string]any{}, "tool_calls")
	} else {
		chunk(map[string]any{"content": "done"}, nil)
		chunk(map[string]any{}, "stop")
	}
	b.WriteString("data: [DONE]\n\n")
	return b.Bytes()
}

type sseStream struct{ r *bytes.Reader }

func (s *sseStream) ContentType() string        { return "text/event-stream" }
func (s *sseStream) Read(p []byte) (int, error) { return s.r.Read(p) }
func (s *sseStream) Close() error               { return nil }

// flattenMessages decodes one recorded model request and flattens every message's content into a single string, so a
// test can assert what the model saw (the JSON escapes newlines in the raw body).
func flattenMessages(t *testing.T, request string) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(request), &req); err != nil {
		t.Fatalf("decode model request: %v", err)
	}
	var b strings.Builder
	for _, m := range req.Messages {
		var s string
		if err := json.Unmarshal(m.Content, &s); err == nil {
			b.WriteString(s)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// AC-M16-6: an AgentRun executes through the real OpenCode host inside bwrap. The agent's authored body is the system
// prompt, its skill loads just in time, it reads a stage input on demand (never prefilled), it publishes a schema-valid
// artifact over the factory's MCP tool surface (recorded, owned by the item), and the transcript carries both the
// factory's observed and the runtime's reported events (rule 14, ADR-0118 §8, ADR-0119 §6).
func TestAC_M16_6_RealOpenCodeHostInBwrap(t *testing.T) {
	requireBwrap(t)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; skipping the OpenCode-host acceptance test")
	}
	nodePath, err = filepath.Abs(nodePath)
	if err != nil {
		t.Fatal(err)
	}

	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(binDir, "opencode.sock")
	_ = os.Remove(socketPath)

	scheme := testScheme(t)
	const specContent = `{"body":"the approved specification body"}`
	c := testClient(t, scheme,
		artifactTypeResource(t, "implementation-plan"),
		artifactTypeResource(t, "spec"),
		planItem("item-1"),
		&factoryv1.Artifact{
			ObjectMeta: metav1.ObjectMeta{Name: "item-1-spec", Namespace: "default"},
			Spec: factoryv1.ArtifactSpec{
				WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
				Stage:           "triage",
				ArtifactTypeRef: factoryv1.LocalRef{Name: "spec"},
				Content:         specContent,
			},
		},
		plannerAgentDefinition(),
		planningSkillDefinition(),
	)

	// The control plane's services on a Unix socket: the real model proxy (a scripted upstream) and the real MCP tool
	// surface (publish_artifact bound to the test client), exactly as the composition root serves them.
	recorder := transcript.NewMemory()
	issuer := tokens.NewIssuer()
	upstream := &scriptedUpstream{script: []scriptedCall{
		{name: "skill", args: `{"id":"implementation-planning"}`},
		{name: "read", args: `{"path":".factory/inputs/spec.json"}`},
		{name: "factory_publish_artifact", args: `{"artifactType":"implementation-plan","content":` + strconv.Quote(conformingPlan) + `}`},
		{name: "finish", args: `{"summary":"the plan is ready","artifacts":[{"type":"implementation-plan","content":` + strconv.Quote(conformingPlan) + `}]}`},
	}}
	mux := http.NewServeMux()
	mux.Handle("/v1/chat/completions", &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder})
	surface := tools.NewSurface(recorder)
	surface.Register(tools.PublishArtifactDescriptor(), (&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default"}).Tool())
	mux.Handle("/mcp", &mcp.Server{Verifier: issuer, Surface: surface})
	mux.Handle(tools.OutputsPath, &tools.OutputsHandler{Verifier: issuer, Outputs: &tools.RecordedOutputs{Client: c, Namespace: "default"}})
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = http.Serve(listener, mux) }()
	t.Cleanup(func() { _ = listener.Close() })

	// The sandbox entrypoint is the real OpenCode host (dataplane/runner.ts); the provider binds its package directory
	// read-only so the SDK resolves inside the sandbox (ADR-0080 §7).
	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "dataplane", "runner.ts"))
	if err != nil {
		t.Fatal(err)
	}
	provider := backend.NewBwrapProvider(t.TempDir(), runner, nodePath, socketPath,
		[]string{filepath.Dir(nodePath), filepath.Dir(filepath.Dir(nodePath))})

	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			AgentRef:    factoryv1.LocalRef{Name: "planner"},
			Stage:       "plan", Step: "plan",
			Inputs:   []string{"spec"},
			Outputs:  []string{"implementation-plan"},
			MaxSteps: 40, TTLSeconds: 900,
		},
	}
	if err := c.Create(context.Background(), run); err != nil {
		t.Fatal(err)
	}

	r := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider:      provider,
		Ingestor:      &ingest.GitBundleIngest{Root: t.TempDir()},
		Recorder:      recorder,
		Tokens:        issuer,
		ArtifactTypes: artifactResolver(c),
		Agents:        &agent.K8sResolver{Client: c, Namespace: "default"},
		Skills:        &skill.K8sResolver{Client: c, Namespace: "default"},
	}

	key := types.NamespacedName{Name: "run-1", Namespace: "default"}
	deadline := time.Now().Add(180 * time.Second)
	for {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := getRun(t, c, "run-1")
		if got.Status.Phase == factoryv1.RunSucceeded || got.Status.Phase == factoryv1.RunFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out; phase = %q, message = %q", got.Status.Phase, got.Status.Message)
		}
		time.Sleep(500 * time.Millisecond)
	}

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q (%s), want %q", got.Status.Phase, got.Status.Message, factoryv1.RunSucceeded)
	}

	// The run published a schema-valid artifact over the factory's MCP tool surface; the controller recorded it, owned
	// by the item and referencing its ArtifactType (ADR-0113 §2, ADR-0119 §2). The item's pre-existing spec artifact is
	// the stage input, so select by type.
	var published []factoryv1.Artifact
	for _, a := range listArtifacts(t, c) {
		if a.Spec.ArtifactTypeRef.Name == "implementation-plan" {
			published = append(published, a)
		}
	}
	if len(published) != 1 {
		t.Fatalf("implementation-plan artifacts = %+v, want one", published)
	}
	if len(published[0].OwnerReferences) != 1 || published[0].OwnerReferences[0].Kind != "WorkItem" || published[0].OwnerReferences[0].Name != "item-1" {
		t.Fatalf("artifact owners = %+v, want the item", published[0].OwnerReferences)
	}

	// The agent's body is the system prompt; the prompt carries the input index (path + description), never its content.
	requests := upstream.requests()
	if len(requests) == 0 {
		t.Fatal("the run did not reach the model proxy")
	}
	first := flattenMessages(t, requests[0])
	if !strings.Contains(first, plannerPrompt) {
		t.Fatalf("the model request does not carry the agent's body as the system prompt: %.400s", first)
	}
	if !strings.Contains(first, ".factory/inputs/spec.json") {
		t.Fatalf("the prompt does not carry the input index: %.400s", first)
	}
	if strings.Contains(first, "the approved specification body") {
		t.Fatalf("the input content was inlined into the prompt (no on-demand read)")
	}
	// The agent read the input on demand: its content appears only after the read tool call.
	read := false
	for _, req := range requests {
		if strings.Contains(flattenMessages(t, req), "the approved specification body") {
			read = true
		}
	}
	if !read {
		t.Fatal("the agent never read the stage input on demand")
	}

	// The transcript keeps the factory's observed record (model + tool calls) apart from the runtime's reported events.
	entries := recorder.Snapshot("run-1")
	observed, reported := false, false
	for _, e := range entries {
		switch e.Source {
		case transcript.Observed:
			observed = true
		case transcript.Reported:
			reported = true
		}
	}
	if !observed || !reported {
		t.Fatalf("transcript = %+v, want both observed and reported entries", entries)
	}
}

// AC-M16-7: an exploratory step runs as a real OpenCode **subagent** inside bwrap. The primary agent launches a
// materialized `mode: subagent` child; the child runs in a **fresh session** and returns only its report, so the
// child's context never enters the parent's prompt, and the parent's transcript records the delegation (rule 14,
// ADR-0118 §6).
func TestAC_M16_7_SubagentIsolationInBwrap(t *testing.T) {
	requireBwrap(t)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; skipping the subagent acceptance test")
	}
	nodePath, err = filepath.Abs(nodePath)
	if err != nil {
		t.Fatal(err)
	}

	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(binDir, "subagent.sock")
	_ = os.Remove(socketPath)

	scheme := testScheme(t)
	c := testClient(t, scheme, planItem("item-1"), plannerAgentDefinition(), codeResearcherAgentDefinition())

	recorder := transcript.NewMemory()
	issuer := tokens.NewIssuer()
	// The scripted upstream: the parent calls `subagent`, the child answers with its report, the parent then finishes.
	upstream := &scriptedUpstream{
		script: []scriptedCall{
			{name: "subagent", args: `{"agent":"code-researcher","description":"research the code","prompt":"Find the answer."}`},
			{name: "finish", args: `{"summary":"the research is done"}`},
		},
		childReply: "SUBAGENT-REPORT: the answer is 42 (file.ts:12).",
	}
	mux := http.NewServeMux()
	mux.Handle("/v1/chat/completions", &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder})
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = http.Serve(listener, mux) }()
	t.Cleanup(func() { _ = listener.Close() })

	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "dataplane", "runner.ts"))
	if err != nil {
		t.Fatal(err)
	}
	provider := backend.NewBwrapProvider(t.TempDir(), runner, nodePath, socketPath,
		[]string{filepath.Dir(nodePath), filepath.Dir(filepath.Dir(nodePath))})

	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			AgentRef:    factoryv1.LocalRef{Name: "planner"},
			Stage:       "plan", Step: "plan",
			MaxSteps: 40, TTLSeconds: 900,
		},
	}
	if err := c.Create(context.Background(), run); err != nil {
		t.Fatal(err)
	}

	r := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider: provider,
		Ingestor: &ingest.GitBundleIngest{Root: t.TempDir()},
		Recorder: recorder,
		Tokens:   issuer,
		Agents:   &agent.K8sResolver{Client: c, Namespace: "default"},
	}

	key := types.NamespacedName{Name: "run-1", Namespace: "default"}
	deadline := time.Now().Add(180 * time.Second)
	for {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := getRun(t, c, "run-1")
		if got.Status.Phase == factoryv1.RunSucceeded || got.Status.Phase == factoryv1.RunFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out; phase = %q, message = %q", got.Status.Phase, got.Status.Message)
		}
		time.Sleep(500 * time.Millisecond)
	}

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q (%s), want %q", got.Status.Phase, got.Status.Message, factoryv1.RunSucceeded)
	}

	// The child ran in a **fresh session**: a model request carried OpenCode's subagent marker and the child's body.
	requests := upstream.requests()
	var childReq string
	var parentReqs []string
	for _, req := range requests {
		if strings.Contains(req, "spawned by another session") {
			childReq = req
		} else {
			parentReqs = append(parentReqs, req)
		}
	}
	if childReq == "" {
		t.Fatal("the subagent never ran in a child session")
	}
	child := flattenMessages(t, childReq)
	if !strings.Contains(child, codeResearcherPrompt) {
		t.Fatalf("the child session did not run the subagent's body: %.300s", child)
	}
	if strings.Contains(child, plannerPrompt) {
		t.Fatal("the child session carried the parent's body, so it was not fresh context")
	}

	// Only the child's report returned to the parent; the child's body never entered the parent's prompt.
	if len(parentReqs) == 0 {
		t.Fatal("the parent never reached the model proxy")
	}
	last := flattenMessages(t, parentReqs[len(parentReqs)-1])
	if !strings.Contains(last, "SUBAGENT-REPORT: the answer is 42") {
		t.Fatalf("the child's report did not return to the parent: %.300s", last)
	}
	for _, req := range parentReqs {
		if strings.Contains(flattenMessages(t, req), codeResearcherPrompt) {
			t.Fatal("the child's context entered the parent's prompt")
		}
	}

	// The parent's transcript records the delegation (rule 14).
	recorded := false
	for _, e := range recorder.Snapshot("run-1") {
		if strings.Contains(e.Content, `"subagent"`) {
			recorded = true
		}
	}
	if !recorded {
		t.Fatalf("the subagent delegation was not recorded: %+v", recorder.Snapshot("run-1"))
	}
}

// plannerAgentDefinition is the Agent CR the run selects: its body is the system prompt, its skill is delivered, and its
// tools are the factory's authority tool plus OpenCode's native `read` (ADR-0118 §8).
func plannerAgentDefinition() *factoryv1.Agent {
	return &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "planner", Namespace: "default"},
		Spec: factoryv1.AgentSpec{
			Role:      "Planning Agent",
			Model:     &factoryv1.AgentModel{Tier: "reasoning"},
			SkillRefs: []factoryv1.LocalRef{{Name: "implementation-planning"}},
			Tools:     []string{"read", "publish_artifact"},
			Prompt:    plannerPrompt,
		},
	}
}

// planningSkillDefinition is the Skill CR the agent may load; only its description is advertised, its body loads just in
// time via the skill tool (ADR-0118 §3).
func planningSkillDefinition() *factoryv1.Skill {
	return &factoryv1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: "implementation-planning", Namespace: "default"},
		Spec:       factoryv1.SkillSpec{Description: planningSkillDoc, Instructions: planningSkill},
	}
}

// codeResearcherPrompt is the body of the `mode: subagent` agent the run delivers as a launchable subagent (AC-M16-7).
const codeResearcherPrompt = "# Code Researcher Agent\n\nYou research the codebase and report findings concisely."

// codeResearcherAgentDefinition is a `mode: subagent` Agent CR: it is not a stage agent, so the run delivers it as a
// launchable subagent (ADR-0118 §6).
func codeResearcherAgentDefinition() *factoryv1.Agent {
	return &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "code-researcher", Namespace: "default"},
		Spec: factoryv1.AgentSpec{
			Role:   "Codebase Researcher",
			Mode:   "subagent",
			Tools:  []string{"read", "grep"},
			Prompt: codeResearcherPrompt,
		},
	}
}
