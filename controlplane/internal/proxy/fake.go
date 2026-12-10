package proxy

import (
	"bytes"
	"context"
	"io"
)

// FakeUpstream returns a canned, OpenAI-shaped SSE completion. Tests use it; never a real provider. It is a streaming
// upstream (ADR-0110 §1), so the proxy streams it exactly like a real provider's SSE.
type FakeUpstream struct {
	// Response is a deliberate test seam: a test injects a custom SSE body without a real provider. Unset in
	// production wiring, where the default completion is served.
	Response []byte
	// Calls counts the completions served.
	Calls int
}

// Complete returns the canned completion as a stream with an SSE content type.
func (f *FakeUpstream) Complete(context.Context, UpstreamRequest) (Stream, error) {
	f.Calls++
	body := f.Response
	if body == nil {
		body = defaultCompletion
	}
	return &fakeStream{r: bytes.NewReader(body), contentType: "text/event-stream"}, nil
}

// defaultCompletion is a minimal OpenAI-shaped streaming completion: a role chunk, a content chunk, a stop chunk and
// the `[DONE]` sentinel. A streaming client (the Vercel AI SDK) consumes it as a normal reply, so the demo answers
// without a provider key.
var defaultCompletion = []byte(
	`data: {"id":"chatcmpl-fake","object":"chat.completion.chunk","created":1,"model":"tier:fast","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}` + "\n\n" +
		`data: {"id":"chatcmpl-fake","object":"chat.completion.chunk","created":1,"model":"tier:fast","choices":[{"index":0,"delta":{"content":"Hello from the factory model proxy."},"finish_reason":null}]}` + "\n\n" +
		`data: {"id":"chatcmpl-fake","object":"chat.completion.chunk","created":1,"model":"tier:fast","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n" +
		`data: [DONE]` + "\n\n")

// fakeStream is an in-memory Stream over a byte reader.
type fakeStream struct {
	r           io.Reader
	contentType string
}

func (s *fakeStream) ContentType() string { return s.contentType }
func (s *fakeStream) Read(p []byte) (int, error) {
	return s.r.Read(p)
}
func (s *fakeStream) Close() error { return nil }
