// Package tools is the factory's scoped tool surface (ADR-0080 §5), served as an MCP server (ADR-0119 §1). It carries
// only the tools that need the factory's authority: `publish_artifact` (ADR-0119 §3). The run-end report contract
// (`finish`) is the data plane's **local** contract, not an MCP tool (ADR-0119 §3), and the read-only code tools are
// gone — OpenCode's native file tools on the read-only workspace mount replace them (ADR-0119 §3). No gate, approval or
// publication (PR/release) tool is ever exposed (ADR-0080 §5).
package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// Tool is a factory tool: it receives the authorized run and raw arguments and returns a JSON-serializable result.
type Tool func(ctx context.Context, run string, args json.RawMessage) (any, error)

// Surface is the factory's tool surface: the tools it offers, registered once as MCP descriptors over their handlers
// (ADR-0119 §1). It implements mcp.Surface; every call is recorded as observed (rule 14).
type Surface struct {
	// Recorder records each call as a factory-observed interaction. Optional.
	Recorder    transcript.Writer
	tools       map[string]Tool
	descriptors []mcp.Tool
}

// NewSurface returns an empty tool surface.
func NewSurface(recorder transcript.Writer) *Surface {
	return &Surface{Recorder: recorder, tools: map[string]Tool{}}
}

// Register adds a tool: its MCP descriptor and the handler that runs it. A later registration of the same name wins.
func (s *Surface) Register(descriptor mcp.Tool, tool Tool) {
	if s.tools == nil {
		s.tools = map[string]Tool{}
	}
	s.tools[descriptor.Name] = tool
	for i, d := range s.descriptors {
		if d.Name == descriptor.Name {
			s.descriptors[i] = descriptor
			return
		}
	}
	s.descriptors = append(s.descriptors, descriptor)
}

// List returns the MCP descriptors of the registered tools (mcp.Surface).
func (s *Surface) List() []mcp.Tool { return s.descriptors }

// Call records the call as observed, runs the named tool and records its answer (mcp.Surface). The run is the unit of
// authorization: it comes from the verified run-scoped token, never from the arguments.
func (s *Surface) Call(ctx context.Context, run, name string, args json.RawMessage) (any, error) {
	tool, ok := s.tools[name]
	if !ok {
		return nil, fmt.Errorf("unknown tool %q", name)
	}
	if s.Recorder != nil {
		_ = s.Recorder.Observe(ctx, run, "tool:"+name, string(args))
	}
	out, err := tool(ctx, run, args)
	if s.Recorder != nil {
		_ = s.Recorder.Observe(ctx, run, "tool-result:"+name, Answer(out, err))
	}
	return out, err
}

// MaxAnswer bounds a recorded tool answer; the transcript store clips its entries too, this keeps one answer small.
const MaxAnswer = 8 << 10

// Answer is the observed record of a tool's answer (ADR-0176 §4): the result as JSON (accepted, duplicate, violations,
// reason …) or `{"error": …}`, redacted and bounded. The data plane's `ok` is only that the transport worked.
func Answer(out any, err error) string {
	var text string
	if err != nil {
		b, _ := json.Marshal(map[string]string{"error": err.Error()})
		text = string(b)
	} else if b, merr := json.Marshal(out); merr != nil {
		text = fmt.Sprintf(`{"error":%q}`, "unencodable answer: "+merr.Error())
	} else {
		text = string(b)
	}
	text = redact.String(text)
	if len(text) > MaxAnswer {
		text = text[:MaxAnswer] + "…[truncated]"
	}
	return text
}
