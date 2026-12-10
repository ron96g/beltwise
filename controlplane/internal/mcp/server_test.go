package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeVerifier struct{ run string }

func (f fakeVerifier) Verify(token string) (string, bool) {
	if token == "good" {
		return f.run, true
	}
	return "", false
}

type fakeSurface struct{ calls []string }

func (s *fakeSurface) List() []Tool {
	return []Tool{{Name: "echo", Description: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}}
}

func (s *fakeSurface) Call(_ context.Context, run, name string, args json.RawMessage) (any, error) {
	s.calls = append(s.calls, run+":"+name)
	return map[string]any{"run": run, "name": name}, nil
}

func do(t *testing.T, s *Server, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestServerRequiresAToken(t *testing.T) {
	s := &Server{Verifier: fakeVerifier{run: "run-1"}, Surface: &fakeSurface{}}
	if rec := do(t, s, "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401", rec.Code)
	}
}

func TestServerInitializeAndList(t *testing.T) {
	s := &Server{Verifier: fakeVerifier{run: "run-1"}, Surface: &fakeSurface{}}

	rec := do(t, s, "good", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize code = %d", rec.Code)
	}
	var init struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &init); err != nil {
		t.Fatal(err)
	}
	if init.Result.ProtocolVersion == "" || init.Result.ServerInfo.Name == "" {
		t.Fatalf("initialize result = %s", rec.Body.String())
	}

	rec = do(t, s, "good", `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if !strings.Contains(rec.Body.String(), `"echo"`) {
		t.Fatalf("tools/list = %s", rec.Body.String())
	}
}

func TestServerCallDispatchesWithTheTokenRun(t *testing.T) {
	surface := &fakeSurface{}
	s := &Server{Verifier: fakeVerifier{run: "run-42"}, Surface: surface}
	rec := do(t, s, "good", `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"x":1}}}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"run":"run-42"`) {
		t.Fatalf("tools/call = %d %s", rec.Code, rec.Body.String())
	}
	if len(surface.calls) != 1 || surface.calls[0] != "run-42:echo" {
		t.Fatalf("calls = %+v", surface.calls)
	}
}

func TestServerNotificationIsAcknowledgedWithNoBody(t *testing.T) {
	s := &Server{Verifier: fakeVerifier{run: "run-1"}, Surface: &fakeSurface{}}
	rec := do(t, s, "good", `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("notification = %d %q", rec.Code, rec.Body.String())
	}
}

func TestServerUnknownMethodIsAnError(t *testing.T) {
	s := &Server{Verifier: fakeVerifier{run: "run-1"}, Surface: &fakeSurface{}}
	rec := do(t, s, "good", `{"jsonrpc":"2.0","id":4,"method":"nope"}`)
	if !strings.Contains(rec.Body.String(), `"code":-32601`) {
		t.Fatalf("unknown method = %s", rec.Body.String())
	}
}

func TestServerParseErrorIsABadRequest(t *testing.T) {
	s := &Server{Verifier: fakeVerifier{run: "run-1"}, Surface: &fakeSurface{}}
	rec := do(t, s, "good", `{not json`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("parse error code = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"code":-32700`) {
		t.Fatalf("parse error body = %s", rec.Body.String())
	}
}

type emptySurface struct{ fakeSurface }

func (emptySurface) List() []Tool { return nil }

// An empty surface lists `[]`, never `null`: MCP clients reject a null tools list and mark the server failed.
func TestServerListsEmptySurfaceAsArray(t *testing.T) {
	s := &Server{Verifier: fakeVerifier{run: "run-1"}, Surface: &emptySurface{}}
	rec := do(t, s, "good", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if !strings.Contains(rec.Body.String(), `"tools":[]`) {
		t.Fatalf("tools/list = %s, want an empty array", rec.Body.String())
	}
}
