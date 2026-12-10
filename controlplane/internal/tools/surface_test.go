package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// TestSurfaceIsEmptyUntilRegistered: the surface carries nothing until a tool is registered, so the factory's MCP
// server exposes only the authoritative tools the composition root adds (`publish_artifact`) — never `finish`, which is
// the data plane's local contract, nor the removed read-only code tools (ADR-0119 §3).
func TestSurfaceIsEmptyUntilRegistered(t *testing.T) {
	if got := NewSurface(nil).List(); len(got) != 0 {
		t.Fatalf("a fresh surface must be empty, got %+v", got)
	}
}

// TestSurfaceCallRecordsObserved: every call is recorded as a factory-observed interaction (rule 14).
func TestSurfaceCallRecordsObserved(t *testing.T) {
	recorder := transcript.NewMemory()
	s := NewSurface(recorder)
	s.Register(mcp.Tool{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(_ context.Context, _ string, args json.RawMessage) (any, error) {
		return map[string]any{"got": string(args)}, nil
	})

	out, err := s.Call(context.Background(), "run-1", "echo", json.RawMessage(`{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := out.(map[string]any); !ok || m["got"] != `{"a":1}` {
		t.Fatalf("result = %#v", out)
	}
	entries := recorder.Snapshot("run-1")
	if len(entries) != 2 || entries[0].Source != transcript.Observed || entries[0].Role != "tool:echo" || entries[1].Role != "tool-result:echo" {
		t.Fatalf("entries = %+v", entries)
	}
}

// TestSurfaceCallUnknownTool: an unknown tool is a clear error, never a silent success.
func TestSurfaceCallUnknownTool(t *testing.T) {
	if _, err := NewSurface(nil).Call(context.Background(), "run-1", "nope", nil); err == nil {
		t.Fatal("an unknown tool must be an error")
	}
}
