package proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/upstreamauth"
)

// ProviderError is a non-2xx response from the real provider. It carries the provider's own status and a bounded
// snippet of its message, so the proxy can surface both to the client without ever leaking the key (rule 16). The
// proxy answers the client with its own 502 (the factory's model endpoint failed), and this status travels in the
// response body so a runtime can tell a terminal error (401/402/403) from a transient one (429/5xx) — ADR-0125.
type ProviderError struct {
	// BaseURL is the provider the request was sent to (never a key).
	BaseURL string
	// Status is the provider's HTTP status, e.g. 402.
	Status int
	// Detail is a bounded snippet of the provider's own message.
	Detail string
	// RetryAfter is the provider's `Retry-After` header, when it sent one, so the proxy can pass it on and a runtime
	// can pause for the time the provider asked (ADR-0125, ADR-0031).
	RetryAfter string
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("model provider %s returned %d: %s", e.BaseURL, e.Status, strings.TrimSpace(e.Detail))
}

// HTTPUpstream is the real model upstream: it POSTs the (rewritten) OpenAI-shaped body to the resolved provider's
// `<baseUrl>/chat/completions`, authenticates with the provider key named by the request's `secretRef` (rule 16), and
// streams the provider's response straight back (ADR-0080 §4, ADR-0110 §1). The key is resolved here, from the secret
// resolver, and never enters a resource, a log or the runtime; it appears only in the outbound Authorization header.
type HTTPUpstream struct {
	// Secrets resolves the provider's secretRef to its value. Required when a request names a secretRef.
	Secrets SecretResolver
	// Client is the HTTP client; nil means http.DefaultClient (streaming responses are governed by the request context,
	// so no overall client timeout is imposed).
	Client *http.Client
}

// Complete forwards the request to the resolved provider and returns its response as a stream. A non-2xx provider
// response is a clear error carrying the status and a bounded snippet of the provider's own message (never the key).
func (u *HTTPUpstream) Complete(ctx context.Context, req UpstreamRequest) (Stream, error) {
	return post(ctx, u.Secrets, u.Client, req, "/chat/completions", req.Body)
}

// post sends body to the provider's path under the provider identity and returns the response as a stream; a non-2xx
// answer is a *ProviderError. Shared by every API's upstream.
func post(ctx context.Context, secrets SecretResolver, client *http.Client, req UpstreamRequest, path string, body []byte) (*httpStream, error) {
	if req.BaseURL == "" {
		return nil, fmt.Errorf("no model provider base URL was resolved for the request")
	}
	endpoint := strings.TrimRight(req.BaseURL, "/") + path
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build upstream request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if !req.SecretRef.IsZero() {
		if secrets == nil {
			return nil, fmt.Errorf("provider %s needs secret %s but no secret resolver is configured", req.BaseURL, req.SecretRef)
		}
		secret, err := secrets.Secret(ctx, req.SecretRef)
		if err != nil {
			return nil, err
		}
		// The key is used only here; it is never logged, recorded or returned in an error (rule 16).
		upstreamauth.Apply(httpReq.Header, secret)
	}
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("call model provider %s: %w", req.BaseURL, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return nil, &ProviderError{BaseURL: req.BaseURL, Status: resp.StatusCode, Detail: string(detail), RetryAfter: resp.Header.Get("Retry-After")}
	}
	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "text/event-stream"
	}
	return &httpStream{body: resp.Body, contentType: contentType}, nil
}

// httpStream is a live upstream response: its content type plus the network body, which the proxy copies out as it
// arrives. Closing it releases the upstream connection.
type httpStream struct {
	body        io.ReadCloser
	contentType string
}

func (s *httpStream) ContentType() string        { return s.contentType }
func (s *httpStream) Read(p []byte) (int, error) { return s.body.Read(p) }
func (s *httpStream) Close() error               { return s.body.Close() }
