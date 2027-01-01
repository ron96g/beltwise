package backend

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// TestWriteRunPiecesDeliversAgentSkillsAndInputs proves the bwrap backend writes the resolved job pieces to the run
// directory, so the data plane can materialize them as OpenCode config and readable input files (ADR-0118 §8).
func TestWriteRunPiecesDeliversAgentSkillsAndInputs(t *testing.T) {
	runDir := t.TempDir()
	spec := runtime.RunSpec{
		Outputs:   []runtime.Output{{Type: "implementation-plan", Format: "json"}},
		Agent:     runtime.Agent{ID: "planner", System: "the body", Mode: "primary", Steps: 40, Tools: []string{"read_file"}},
		Subagents: []runtime.Agent{{ID: "code-researcher", System: "child body", Mode: "subagent", Steps: 40, Tools: []string{"read"}}},
		Skills:    []runtime.Skill{{ID: "implementation-planning", Description: "d", Instructions: "i"}},
		Inputs:    []runtime.Input{{Type: "spec", Description: "the spec", Content: "body"}},
	}
	if err := writeRunPieces(runDir, spec, runtime.SandboxProfile{}); err != nil {
		t.Fatalf("write run pieces: %v", err)
	}

	// A zero profile writes no profile.json (the data plane applies its default).
	if _, err := os.Stat(filepath.Join(runDir, "profile.json")); !os.IsNotExist(err) {
		t.Fatalf("a zero profile should not write profile.json (err=%v)", err)
	}

	var agent runtime.Agent
	readJSON(t, filepath.Join(runDir, "agent.json"), &agent)
	if agent.ID != "planner" || agent.System != "the body" || agent.Mode != "primary" || agent.Steps != 40 {
		t.Fatalf("agent.json = %+v", agent)
	}
	// The subagents the run may launch are written too, so the data plane materializes them (ADR-0118 §6).
	var subagents []runtime.Agent
	readJSON(t, filepath.Join(runDir, "subagents.json"), &subagents)
	if len(subagents) != 1 || subagents[0].ID != "code-researcher" || subagents[0].Mode != "subagent" || subagents[0].System != "child body" {
		t.Fatalf("subagents.json = %+v", subagents)
	}
	var skills []runtime.Skill
	readJSON(t, filepath.Join(runDir, "skills.json"), &skills)
	if len(skills) != 1 || skills[0].ID != "implementation-planning" || skills[0].Instructions != "i" {
		t.Fatalf("skills.json = %+v", skills)
	}
	var inputs []runtime.Input
	readJSON(t, filepath.Join(runDir, "inputs.json"), &inputs)
	if len(inputs) != 1 || inputs[0].Type != "spec" || inputs[0].Content != "body" {
		t.Fatalf("inputs.json = %+v", inputs)
	}
	var outputs []runtime.Output
	readJSON(t, filepath.Join(runDir, "outputs.json"), &outputs)
	if len(outputs) != 1 || outputs[0].Type != "implementation-plan" {
		t.Fatalf("outputs.json = %+v", outputs)
	}
}

// TestWriteRunPiecesSkipsAnAbsentAgent proves a run with no resolved agent (a hand-made run) writes no agent.json, so
// the data plane falls back to its default agent.
func TestWriteRunPiecesSkipsAnAbsentAgent(t *testing.T) {
	runDir := t.TempDir()
	if err := writeRunPieces(runDir, runtime.RunSpec{}, runtime.SandboxProfile{}); err != nil {
		t.Fatalf("write run pieces: %v", err)
	}
	for _, name := range []string{"agent.json", "subagents.json", "skills.json", "inputs.json", "outputs.json", "profile.json"} {
		if _, err := os.Stat(filepath.Join(runDir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s should not be written for an empty run (err=%v)", name, err)
		}
	}
}

// TestExportOnlyWhenABundleExists proves a run that produced no export bundle (a planner run changes no code) reports an
// empty export, so the controller ingests nothing and records no exportRef, while a run that wrote a bundle reports it.
func TestExportOnlyWhenABundleExists(t *testing.T) {
	runDir := t.TempDir()
	r := &bwrapRun{runDir: runDir}

	exp, err := r.Export(context.Background())
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if exp.Path != "" {
		t.Fatalf("export path = %q, want empty when no bundle exists", exp.Path)
	}

	bundle := filepath.Join(runDir, "export.bundle")
	if err := os.WriteFile(bundle, []byte("bundle"), 0o644); err != nil {
		t.Fatal(err)
	}
	exp, err = r.Export(context.Background())
	if err != nil {
		t.Fatalf("export: %v", err)
	}
	if exp.Path != bundle || exp.Ref != "HEAD" {
		t.Fatalf("export = %+v, want the bundle at HEAD", exp)
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

// AC-C29-14: the result parser shared by bwrap's result.json and the kubernetes runner's posted RunResult carries
// failureClass (ADR-0178): infrastructure when the data plane classified the stop, and infrastructure when the file
// cannot be parsed.
func TestAC_C29_14_ResultParserCarriesFailureClass(t *testing.T) {
	res := parseResult([]byte(`{"status":"failed","message":"provider 503","failureClass":"infrastructure"}`))
	if res.Status != runtime.RunFailed || res.FailureClass != runtime.FailureInfrastructure || res.Message != "provider 503" {
		t.Fatalf("parsed result = %+v, want failed infrastructure with the message", res)
	}
	bad := parseResult([]byte(`{not json`))
	if bad.Status != runtime.RunFailed || bad.FailureClass != runtime.FailureInfrastructure {
		t.Fatalf("bad result = %+v, want failed infrastructure", bad)
	}
}
