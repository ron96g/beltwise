package proxy

import (
	"context"
	"fmt"
)

// Upstream APIs (ADR-0189 §4): the API the proxy uses to reach a provider's model. A run always speaks chat
// completions to the proxy; the upstream registered for the chosen model's API translates when needed.
const (
	APIChatCompletions = "chat-completions"
	APIResponses       = "responses"
)

// Upstreams is the upstream registry keyed by API (rule 4). An empty request API means chat completions.
type Upstreams map[string]Upstream

// Complete forwards to the upstream registered for the request's API.
func (u Upstreams) Complete(ctx context.Context, req UpstreamRequest) (Stream, error) {
	api := req.API
	if api == "" {
		api = APIChatCompletions
	}
	up, ok := u[api]
	if !ok {
		return nil, fmt.Errorf("no model upstream is registered for API %q", api)
	}
	return up.Complete(ctx, req)
}

// Translation is what an upstream leaves out of or changes in the run's chat request (ADR-0189 §4); the proxy records
// it with the observed call (rule 14).
type Translation struct {
	// Dropped are request parameters the upstream API does not take.
	Dropped []string
	// Adjusted are parameters changed to fit the upstream API, e.g. {"max_output_tokens": {"from": 4, "to": 16}}.
	Adjusted map[string]any
}

// Translator is implemented by an upstream that translates the request into another API.
type Translator interface {
	Translate(req UpstreamRequest) (Translation, error)
}

// RequestError is a run's request the upstream cannot serve; the proxy answers it as an OpenAI-shaped 400.
type RequestError struct {
	Param   string
	Message string
}

func (e *RequestError) Error() string { return e.Message }

// Translate implements Translator through the upstream registered for the request's API; an upstream that forwards
// the chat request as is translates nothing.
func (u Upstreams) Translate(req UpstreamRequest) (Translation, error) {
	api := req.API
	if api == "" {
		api = APIChatCompletions
	}
	if t, ok := u[api].(Translator); ok {
		return t.Translate(req)
	}
	return Translation{}, nil
}
