// Package diagram validates Mermaid diagrams with Mermaid's own parser (ADR-0160), so a published diagram renders in
// the console. The port is small (ISP); the Node adapter runs a long-lived factory-owned helper.
package diagram

import (
	"context"
	"fmt"
)

// Error is one diagram Mermaid refused: its 1-based position among the content's diagrams, Mermaid's message and the
// line within the diagram (0 when Mermaid named none).
type Error struct {
	Diagram int    `json:"diagram"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Validator parses diagrams. A returned error is an infrastructure fault (the parser is unavailable or timed out),
// never a verdict; the caller fails closed (ADR-0160 §3).
type Validator interface {
	Validate(ctx context.Context, diagrams []string) ([]Error, error)
}

// Bounds on the input a publish may send to the parser.
const (
	MaxDiagrams     = 50
	MaxDiagramBytes = 64 << 10
)

// Oversized returns the bound violations (a repair error, not sent to the parser) or nil.
func Oversized(diagrams []string) []Error {
	var out []Error
	if len(diagrams) > MaxDiagrams {
		out = append(out, Error{Diagram: MaxDiagrams + 1, Message: fmt.Sprintf("too many mermaid diagrams (%d, at most %d)", len(diagrams), MaxDiagrams)})
	}
	for i, d := range diagrams {
		if len(d) > MaxDiagramBytes {
			out = append(out, Error{Diagram: i + 1, Message: fmt.Sprintf("the diagram is too large (%d bytes, at most %d)", len(d), MaxDiagramBytes)})
		}
	}
	return out
}

// Func adapts a function (fakes in tests).
type Func func(ctx context.Context, diagrams []string) ([]Error, error)

func (f Func) Validate(ctx context.Context, diagrams []string) ([]Error, error) {
	return f(ctx, diagrams)
}
