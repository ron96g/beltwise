// Package mcp serves the factory's scoped tool surface (interface 3, ADR-0080 §5) as an MCP server over the
// control-plane listener (ADR-0119 §1). It is the official Model Context Protocol, not a bespoke HTTP shape: the
// factory's tools are registered once as MCP tool descriptors over the existing handlers, and a run reaches them
// through OpenCode's MCP client. MCP is transport, not authority: the run-scoped token identifies the run and the
// surface authorizes each call (ADR-0119 §5).
package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// ProtocolVersion is the MCP revision the server speaks.
const ProtocolVersion = "2025-06-18"

// Tool is one MCP tool descriptor: its name, a description and its JSON Schema input (ADR-0119 §1).
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Surface is the factory's tool surface: the tools it offers and how to call one. The handler is the same one the
// bespoke surface used — only the protocol changed (ADR-0119 §1).
type Surface interface {
	// List returns the MCP descriptors of the offered tools.
	List() []Tool
	// Call runs the named tool for the authorized run. The run comes from the verified token, never the arguments.
	Call(ctx context.Context, run, name string, args json.RawMessage) (any, error)
}

// Verifier checks a run-scoped token and returns the run it is bound to (ADR-0080 §4).
type Verifier interface {
	Verify(token string) (string, bool)
}

// Server is the MCP endpoint (the Streamable HTTP transport). It is stateless: every request is authorized on its own
// bearer token, so a run reaches the factory over the same socket as the model proxy (ADR-0119 §5/§6).
type Server struct {
	// Name and Version identify the server in `initialize`.
	Name    string
	Version string
	// Verifier authorizes the run-scoped token (rule 16). A nil verifier authorizes nothing.
	Verifier Verifier
	// Surface is the tool surface served over MCP.
	Surface Surface
}

// rpcRequest is one JSON-RPC 2.0 message. A message with no ID is a notification (no response).
type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// rpcResponse is one JSON-RPC 2.0 response.
type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// content is one MCP content block of a tool result.
type content struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// callResult is the MCP `tools/call` result: the text content the model sees plus the structured value.
type callResult struct {
	Content           []content `json:"content"`
	StructuredContent any       `json:"structuredContent,omitempty"`
	IsError           bool      `json:"isError,omitempty"`
}

// ServeHTTP handles one MCP Streamable HTTP request: a POST carrying a single JSON-RPC message, answered with a JSON
// body (the spec's `application/json` form). It verifies the run-scoped token, records the call as observed (through
// the surface) and dispatches the method.
//
// Scope: one message per request. A message with no `id` (or `id: null`) is a notification and is acknowledged with an
// empty 202; JSON-RPC **batching is not supported** (the array form is a parse error). A malformed body is answered
// with a 400 and a JSON-RPC error object, not a 200.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	run, ok := s.authorize(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil {
		writeResponse(w, http.StatusBadRequest, rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}})
		return
	}
	// A notification (no ID) is acknowledged with no body.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		writeResponse(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: s.initializeResult()})
	case "ping":
		writeResponse(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "tools/list":
		// MCP requires an array: a null list makes clients (OpenCode) mark the server failed.
		list := s.Surface.List()
		if list == nil {
			list = []Tool{}
		}
		writeResponse(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": list}})
	case "tools/call":
		writeResponse(w, http.StatusOK, s.call(r.Context(), run, req))
	default:
		writeResponse(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32601, Message: "method not found: " + req.Method}})
	}
}

// initializeResult is the MCP handshake result. The server exposes tools only.
func (s *Server) initializeResult() map[string]any {
	name := s.Name
	if name == "" {
		name = "software-factory"
	}
	version := s.Version
	if version == "" {
		version = "v2"
	}
	return map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		"serverInfo":      map[string]any{"name": name, "version": version},
	}
}

// call dispatches a `tools/call`. A tool error is returned as an MCP error result (`isError`), not a JSON-RPC error, so
// the agent sees the message and can repair (ADR-0113 §3).
func (s *Server) call(ctx context.Context, run string, req rpcRequest) rpcResponse {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params"}}
	}
	out, err := s.Surface.Call(ctx, run, p.Name, p.Arguments)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: callResult{
			Content: []content{{Type: "text", Text: err.Error()}},
			IsError: true,
		}}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: callResult{
			Content: []content{{Type: "text", Text: err.Error()}},
			IsError: true,
		}}
	}
	return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: callResult{
		Content:           []content{{Type: "text", Text: string(encoded)}},
		StructuredContent: out,
	}}
}

// authorize verifies the request's bearer token against the run-scoped issuer (ADR-0080 §4).
func (s *Server) authorize(r *http.Request) (string, bool) {
	if s.Verifier == nil {
		return "", false
	}
	return s.Verifier.Verify(tokens.Bearer(r))
}

func writeResponse(w http.ResponseWriter, status int, resp rpcResponse) {
	w.Header().Set("content-type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}
