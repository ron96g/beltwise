// Package proxy is the factory's OpenAI-shaped model endpoint (ADR-0080 §4). It holds the provider key, accepts only
// model-shaped requests, and is the authoritative control point for a run's model access. A run calls it with a
// run-scoped token, never a provider key. The proxy is strictly model-shaped, so it cannot become an egress channel.
package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/ron96g/beltwise/controlplane/internal/secret"

	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// UpstreamRequest is one forwarding to a real provider: the (rewritten) model-shaped body the proxy will POST, plus
// the resolved provider (ADR-0116 §2, rule 17). The provider key is named, never held: the upstream resolves it from
// SecretRef (rule 16), so it never reaches a resource, a log or the runtime.
type UpstreamRequest struct {
	// Body is the OpenAI-shaped request body with its model already rewritten to the concrete model.
	Body []byte
	// BaseURL is the resolved provider's API base URL.
	BaseURL string
	// SecretRef selects the Secret key holding the provider key; zero when the provider needs none.
	SecretRef secret.Ref
	// Model is the resolved concrete model (the body already carries it; the upstream may add provider-specific headers).
	Model string
	// API is the upstream API the model is reached through (ADR-0189 §4); empty means chat completions.
	API string
}

// Upstream is the real model provider. The provider key lives in its configuration, never in the runtime. It is a
// streaming port (ADR-0110 §1): a provider's SSE passes straight through the proxy, so the proxy never buffers a
// response and never hardcodes a content type.
type Upstream interface {
	Complete(ctx context.Context, req UpstreamRequest) (Stream, error)
}

// Stream is an upstream model response in flight: its content type plus the body, which the proxy copies out as it
// arrives. Closing it releases the upstream connection.
type Stream interface {
	ContentType() string
	io.ReadCloser
}

// ModelProxy serves POST /v1/chat/completions.
type ModelProxy struct {
	Tokens   tokens.Issuer
	Upstream Upstream
	Recorder transcript.Writer
	// Resolver resolves the request's model (a tier or an agent name) to a concrete model through the ModelProviders
	// (ADR-0116 §2). Optional: when nil the request's model is forwarded as-is (tests and the fake upstream).
	Resolver ModelResolver
	// Runs returns the model the control plane chose for a run (ADR-0181 §2); when it has one, the request is routed
	// there whatever model it names, so a run token cannot switch models. Optional.
	Runs RunModelResolver
	// MaxOutputTokens caps the output tokens the upstream is asked for (ADR-0125). Zero means DefaultMaxOutputTokens.
	// The proxy is the authority on model access (ADR-0080 §4): an agent step never needs an unbounded completion, and
	// a bounded output keeps runs affordable and predictable. A client cannot raise it above the cap.
	MaxOutputTokens int
}

// DefaultMaxOutputTokens is the factory's default cap on a model call's output tokens (ADR-0125). A provider's own
// maximum is far larger (e.g. 65536), so without a cap a run can ask for — and be billed for — far more than it needs.
const DefaultMaxOutputTokens = 8192

// maxOutputTokens returns the effective cap: the configured value, or the factory default.
func (p *ModelProxy) maxOutputTokens() int {
	if p.MaxOutputTokens > 0 {
		return p.MaxOutputTokens
	}
	return DefaultMaxOutputTokens
}

// ServeHTTP verifies the run-scoped token, records the observed call, and forwards to the provider. It accepts the
// OpenAI-shaped path (`/v1/chat/completions`) and its unversioned alias (`/chat/completions`), so a client configured
// with the proxy's host:port (as the in-site chat is, ADR-0107 §2) still reaches it. The upstream response is streamed
// to the client and flushed as it arrives, so a streaming client (the Vercel AI SDK) receives chunks incrementally.
func (p *ModelProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/chat/completions" && r.URL.Path != "/chat/completions" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	run, ok := p.Tokens.Verify(tokens.Bearer(r))
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	// Resolve the request's model (a tier or an agent name) to a concrete model through the ModelProviders, then
	// rewrite the body so the upstream receives the concrete model (ADR-0116 §2, rule 17).
	var requested string
	var resolved *Resolved
	if p.Runs != nil {
		chosen, ok, err := p.Runs.RunModel(r.Context(), run)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		if ok {
			var req struct {
				Model string `json:"model"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				http.Error(w, "bad request: the body is not JSON", http.StatusBadRequest)
				return
			}
			requested = req.Model
			resolved = &chosen
			body = rewriteModel(body, chosen.Model)
		}
	}
	if p.Resolver != nil && resolved == nil {
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		requested = req.Model
		if req.Model != "" {
			concrete, err := p.Resolver.Resolve(r.Context(), req.Model)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			resolved = &concrete
			body = rewriteModel(body, concrete.Model)
		}
	}
	// Cap the output tokens the upstream is asked for (ADR-0125): the proxy is the authority on model access, so a
	// client cannot raise the request above the cap, and a client that asked for nothing gets the cap. The applied
	// value is recorded as an observed fact below (rule 14).
	body, appliedMaxTokens := capOutputTokens(body, p.maxOutputTokens())
	// Forward the resolved provider to the upstream: a real upstream reaches it, the fake ignores it. The provider's
	// key is resolved inside the upstream from its secretRef, never carried here (rule 16).
	upReq := UpstreamRequest{Body: body}
	if resolved != nil {
		upReq.BaseURL = resolved.BaseURL
		upReq.SecretRef = resolved.SecretRef
		upReq.Model = resolved.Model
		upReq.API = resolved.API
	}
	// What a translating upstream drops or adjusts is recorded with the call, never silent (ADR-0189 §4).
	var translation Translation
	if t, ok := p.Upstream.(Translator); ok {
		var err error
		if translation, err = t.Translate(upReq); err != nil {
			writeUpstreamError(w, err)
			return
		}
	}
	// Observed: the factory saw this model call, whatever the runtime later reports. The record names the resolved
	// provider and model and the applied output cap (rule 14).
	if p.Recorder != nil {
		_ = p.Recorder.Observe(r.Context(), run, "model", summarize(body, requested, resolved, appliedMaxTokens, translation))
	}
	stream, err := p.Upstream.Complete(r.Context(), upReq)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	defer stream.Close()
	if ct := stream.ContentType(); ct != "" {
		w.Header().Set("content-type", ct)
	}
	w.WriteHeader(http.StatusOK)
	// Copy the upstream body out, flushing after every write, so the client sees each chunk as it arrives.
	_, _ = io.Copy(flushWriter{w}, stream)
}

// flushWriter flushes the response after each write when the writer supports it (both a real server and
// httptest.ResponseRecorder do), so a streamed response is not held back in a buffer.
type flushWriter struct {
	w http.ResponseWriter
}

func (f flushWriter) Write(p []byte) (int, error) {
	n, err := f.w.Write(p)
	if fl, ok := f.w.(http.Flusher); ok {
		fl.Flush()
	}
	return n, err
}

// rewriteModel returns the request body with its `model` field set to the resolved concrete model, so the upstream
// receives the concrete model rather than the requested tier (ADR-0116 §2).
func rewriteModel(body []byte, model string) []byte {
	var v map[string]any
	if err := json.Unmarshal(body, &v); err != nil {
		return body
	}
	v["model"] = model
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return out
}

// capOutputTokens bounds the request's output-token field to limit, setting it when the client omitted it (ADR-0125).
// An OpenAI-shaped client names it `max_tokens` or `max_completion_tokens` (OpenCode's OpenAI-compatible provider
// uses the latter for a generic base URL), so whichever the client sent is bounded and the client can never raise the
// request above the cap. It returns the rewritten body and the applied value.
func capOutputTokens(body []byte, limit int) ([]byte, int) {
	var v map[string]any
	if err := json.Unmarshal(body, &v); err != nil {
		return body, limit
	}
	applied := limit
	present := false
	for _, field := range []string{"max_tokens", "max_completion_tokens"} {
		if n, ok := numberField(v, field); ok {
			present = true
			if int(n) < applied {
				applied = int(n)
			}
		}
	}
	if !present {
		// The client asked for no bound: set the OpenAI default field so the upstream has one.
		v["max_tokens"] = applied
	} else {
		for _, field := range []string{"max_tokens", "max_completion_tokens"} {
			if _, ok := numberField(v, field); ok {
				v[field] = applied
			}
		}
	}
	out, err := json.Marshal(v)
	if err != nil {
		return body, applied
	}
	return out, applied
}

// numberField reads a JSON number field, if present.
func numberField(v map[string]any, key string) (float64, bool) {
	n, ok := v[key]
	if !ok {
		return 0, false
	}
	f, ok := n.(float64)
	return f, ok
}

// writeUpstreamError surfaces an upstream failure to the client (ADR-0125). A provider error (a non-2xx from the
// provider) is written as a JSON body carrying the provider's own status, so the runtime can tell a terminal error
// (401/402/403 — fail the run) from a transient one (429/5xx — pause the run). The HTTP status the client sees is the
// factory's 502 (the factory's model endpoint failed); the provider's status travels in the body, and the key never
// appears (rule 16).
func writeUpstreamError(w http.ResponseWriter, err error) {
	var re *RequestError
	if errors.As(err, &re) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"type": "invalid_request_error", "param": re.Param, "message": re.Message}})
		return
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		w.Header().Set("content-type", "application/json")
		if pe.RetryAfter != "" {
			// Pass the provider's requested wait on, so a transient error pauses for the time the provider asked.
			w.Header().Set("Retry-After", pe.RetryAfter)
		}
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"type":    "upstream_error",
				"status":  pe.Status,
				"message": err.Error(),
			},
		})
		return
	}
	http.Error(w, err.Error(), http.StatusBadGateway)
}

// summarize is the observed record of a model call: the concrete model the upstream received, the output cap applied,
// and (when a tier was resolved) the provider and the requested tier, plus the message count. It never includes
// message content.
func summarize(body []byte, requested string, resolved *Resolved, maxTokens int, tr Translation) string {
	var v struct {
		Model    string `json:"model"`
		Messages []any  `json:"messages"`
	}
	_ = json.Unmarshal(body, &v)
	out := map[string]any{"model": v.Model, "messages": len(v.Messages)}
	if maxTokens > 0 {
		out["max_tokens"] = maxTokens
	}
	if resolved != nil {
		out["provider"] = resolved.Provider
		if resolved.Family != "" {
			out["family"] = resolved.Family
		}
		api := resolved.API
		if api == "" {
			api = APIChatCompletions
		}
		out["api"] = api
		out["requested"] = requested
		// A run asked for something other than its chosen model: recorded, never honoured (ADR-0181 §2).
		if requested != "" && requested != "tier:"+resolved.Tier && requested != resolved.Model && resolved.Tier != "" {
			out["requestedDiffers"] = true
		}
	}
	if len(tr.Dropped) > 0 {
		out["dropped"] = tr.Dropped
	}
	if len(tr.Adjusted) > 0 {
		out["adjusted"] = tr.Adjusted
	}
	b, _ := json.Marshal(out)
	return string(b)
}
