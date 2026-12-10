package proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ResponsesUpstream reaches a model served only through the provider's Responses API (ADR-0189 §4). The run keeps
// speaking chat completions: the request is translated into a Responses request, and the Responses answer (SSE or
// JSON) back into chat completions, so the data plane and the boundary contract are unchanged.
type ResponsesUpstream struct {
	Secrets SecretResolver
	Client  *http.Client
}

// minResponsesOutputTokens is the Responses API's lower bound for max_output_tokens.
const minResponsesOutputTokens = 16

// Complete implements Upstream.
func (u *ResponsesUpstream) Complete(ctx context.Context, req UpstreamRequest) (Stream, error) {
	body, opts, _, err := chatToResponses(req.Body)
	if err != nil {
		return nil, err
	}
	resp, err := post(ctx, u.Secrets, u.Client, req, "/responses", body)
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	tr := &responsesTranslator{model: opts.model, created: time.Now().Unix(), usage: opts.includeUsage, calls: map[int]int{}, args: map[int]bool{}}
	go func() {
		defer resp.Close()
		var err error
		if opts.stream {
			err = tr.stream(resp, pw)
		} else {
			err = tr.json(resp, pw)
		}
		pw.CloseWithError(err)
	}()
	ct := "text/event-stream"
	if !opts.stream {
		ct = "application/json"
	}
	return &pipeStream{r: pr, contentType: ct}, nil
}

// Translate implements Translator: what the Responses request leaves out of or changes in the chat request.
func (u *ResponsesUpstream) Translate(req UpstreamRequest) (Translation, error) {
	_, _, tr, err := chatToResponses(req.Body)
	return tr, err
}

type pipeStream struct {
	r           *io.PipeReader
	contentType string
}

func (s *pipeStream) ContentType() string        { return s.contentType }
func (s *pipeStream) Read(p []byte) (int, error) { return s.r.Read(p) }
func (s *pipeStream) Close() error               { return s.r.Close() }

type chatOptions struct {
	model        string
	stream       bool
	includeUsage bool
}

// chatMessage is one chat-completions message as a run sends it.
type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []chatToolCall  `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
}

type chatToolCall struct {
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// droppedParams are chat parameters the Responses models refuse (Copilot's GPT models answer 400 "Unsupported
// parameter: 'temperature'"); they are dropped and the drop is recorded, never silent (rule 14).
var droppedParams = []string{"temperature", "top_p", "stop", "frequency_penalty", "presence_penalty", "seed", "logit_bias"}

// chatToResponses translates a chat-completions request into a Responses request and reports what it dropped or
// adjusted. A non-text response_format is refused (*RequestError) until it is translated.
func chatToResponses(body []byte) ([]byte, chatOptions, Translation, error) {
	var tr Translation
	var in struct {
		Model               string          `json:"model"`
		Messages            []chatMessage   `json:"messages"`
		Tools               []chatTool      `json:"tools"`
		ToolChoice          json.RawMessage `json:"tool_choice"`
		ParallelToolCalls   *bool           `json:"parallel_tool_calls"`
		MaxTokens           *int            `json:"max_tokens"`
		MaxCompletionTokens *int            `json:"max_completion_tokens"`
		ReasoningEffort     string          `json:"reasoning_effort"`
		ResponseFormat      *struct {
			Type string `json:"type"`
		} `json:"response_format"`
		Stream        bool `json:"stream"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, chatOptions{}, tr, &RequestError{Param: "", Message: "the request body is not a chat completion: " + err.Error()}
	}
	if in.ResponseFormat != nil && in.ResponseFormat.Type != "" && in.ResponseFormat.Type != "text" {
		return nil, chatOptions{}, tr, &RequestError{Param: "response_format",
			Message: fmt.Sprintf("response_format %q is not supported for a model reached through the Responses API", in.ResponseFormat.Type)}
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(body, &raw)
	for _, k := range droppedParams {
		if _, ok := raw[k]; ok {
			tr.Dropped = append(tr.Dropped, k)
		}
	}
	if _, ok := raw["response_format"]; ok {
		tr.Dropped = append(tr.Dropped, "response_format")
	}
	out := map[string]any{"model": in.Model, "stream": in.Stream}
	var input []any
	// Leading system/developer messages are the Responses instructions (verified on Copilot); later ones stay input.
	var instructions []string
	leading := true
	for _, m := range in.Messages {
		if leading && (m.Role == "system" || m.Role == "developer") {
			instructions = append(instructions, contentText(m.Content))
			continue
		}
		leading = false
		switch m.Role {
		case "tool":
			input = append(input, map[string]any{"type": "function_call_output", "call_id": m.ToolCallID, "output": contentText(m.Content)})
		case "assistant":
			if text := contentText(m.Content); text != "" {
				input = append(input, map[string]any{"role": "assistant", "content": text})
			}
			for _, tc := range m.ToolCalls {
				input = append(input, map[string]any{"type": "function_call", "call_id": tc.ID, "name": tc.Function.Name, "arguments": tc.Function.Arguments})
			}
		default:
			input = append(input, map[string]any{"role": m.Role, "content": userContent(m.Content)})
		}
	}
	if len(instructions) > 0 {
		out["instructions"] = strings.Join(instructions, "\n\n")
	}
	out["input"] = input
	if len(in.Tools) > 0 {
		var tools []any
		for _, t := range in.Tools {
			ft := map[string]any{"type": "function", "name": t.Function.Name}
			if t.Function.Description != "" {
				ft["description"] = t.Function.Description
			}
			if len(t.Function.Parameters) > 0 {
				ft["parameters"] = t.Function.Parameters
			}
			if t.Function.Strict != nil {
				ft["strict"] = *t.Function.Strict
			}
			tools = append(tools, ft)
		}
		out["tools"] = tools
	}
	if tc := toolChoice(in.ToolChoice); tc != nil {
		out["tool_choice"] = tc
	}
	if in.ParallelToolCalls != nil {
		out["parallel_tool_calls"] = *in.ParallelToolCalls
	}
	var max *int
	for _, n := range []*int{in.MaxTokens, in.MaxCompletionTokens} {
		if n != nil && (max == nil || *n < *max) {
			max = n
		}
	}
	if max != nil {
		out["max_output_tokens"] = maxInt(*max, minResponsesOutputTokens)
		if *max < minResponsesOutputTokens {
			tr.Adjusted = map[string]any{"max_output_tokens": map[string]int{"from": *max, "to": minResponsesOutputTokens}}
		}
	}
	if in.ReasoningEffort != "" {
		out["reasoning"] = map[string]any{"effort": in.ReasoningEffort}
	}
	b, err := json.Marshal(out)
	return b, chatOptions{model: in.Model, stream: in.Stream, includeUsage: in.StreamOptions.IncludeUsage}, tr, err
}

type chatTool struct {
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
		Strict      *bool           `json:"strict"`
	} `json:"function"`
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// toolChoice maps "auto"/"none"/"required" as is and {type:function,function:{name}} to {type:function,name}.
func toolChoice(raw json.RawMessage) any {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var o struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &o) == nil && o.Function.Name != "" {
		return map[string]any{"type": "function", "name": o.Function.Name}
	}
	return nil
}

// contentText flattens a chat content (a string or text parts) to text.
func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &parts)
	var b strings.Builder
	for _, p := range parts {
		b.WriteString(p.Text)
	}
	return b.String()
}

// userContent maps chat content parts to Responses input parts (text and image URLs); a string stays a string.
func userContent(raw json.RawMessage) any {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var out []any
	for _, p := range parts {
		switch p.Type {
		case "text":
			out = append(out, map[string]any{"type": "input_text", "text": p.Text})
		case "image_url":
			out = append(out, map[string]any{"type": "input_image", "image_url": p.ImageURL.URL})
		}
	}
	return out
}

// responsesTranslator turns one Responses answer into chat completions.
type responsesTranslator struct {
	model   string
	created int64
	usage   bool
	id      string
	// calls maps a function_call's output_index to its chat tool-call index.
	calls map[int]int
	// args marks the tool calls whose arguments were streamed as deltas.
	args map[int]bool
}

type responsesItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Content   []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

type responsesBody struct {
	ID                string          `json:"id"`
	Model             string          `json:"model"`
	Status            string          `json:"status"`
	Output            []responsesItem `json:"output"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Usage *struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

type responsesEvent struct {
	Type        string         `json:"type"`
	OutputIndex int            `json:"output_index"`
	Delta       string         `json:"delta"`
	Item        *responsesItem `json:"item"`
	Response    *responsesBody `json:"response"`
	Code        string         `json:"code"`
	Message     string         `json:"message"`
}

func (t *responsesTranslator) chunk(delta map[string]any, finish any) map[string]any {
	return map[string]any{"id": t.id, "object": "chat.completion.chunk", "created": t.created, "model": t.model,
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}}
}

func writeSSE(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", b)
	return err
}

func chatUsage(r *responsesBody) map[string]any {
	if r == nil || r.Usage == nil {
		return nil
	}
	return map[string]any{"prompt_tokens": r.Usage.InputTokens, "completion_tokens": r.Usage.OutputTokens, "total_tokens": r.Usage.TotalTokens}
}

// finishReason maps a finished response to a chat finish reason.
func finishReason(r *responsesBody, toolCalls bool) string {
	if r != nil && r.IncompleteDetails != nil {
		switch r.IncompleteDetails.Reason {
		case "max_output_tokens":
			return "length"
		case "content_filter":
			return "content_filter"
		}
	}
	if toolCalls {
		return "tool_calls"
	}
	return "stop"
}

// stream translates a Responses SSE stream into chat-completion chunks; unknown events are ignored.
func (t *responsesTranslator) stream(r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 32<<20)
	t.id = "chatcmpl-responses"
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if !ok {
			continue
		}
		data = strings.TrimSpace(data)
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev responsesEvent
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		var err error
		switch ev.Type {
		case "response.created":
			if ev.Response != nil && ev.Response.ID != "" {
				t.id = ev.Response.ID
			}
			err = writeSSE(w, t.chunk(map[string]any{"role": "assistant", "content": ""}, nil))
		case "response.output_text.delta":
			if ev.Delta != "" {
				err = writeSSE(w, t.chunk(map[string]any{"content": ev.Delta}, nil))
			}
		case "response.output_item.added":
			if ev.Item != nil && ev.Item.Type == "function_call" {
				idx := len(t.calls)
				t.calls[ev.OutputIndex] = idx
				err = writeSSE(w, t.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "id": ev.Item.CallID, "type": "function",
					"function": map[string]any{"name": ev.Item.Name, "arguments": ""}}}}, nil))
			}
		case "response.function_call_arguments.delta":
			if idx, ok := t.calls[ev.OutputIndex]; ok && ev.Delta != "" {
				t.args[idx] = true
				err = writeSSE(w, t.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "function": map[string]any{"arguments": ev.Delta}}}}, nil))
			}
		case "response.output_item.done":
			// A provider may send a call's arguments only with the finished item.
			if idx, ok := t.calls[ev.OutputIndex]; ok && !t.args[idx] && ev.Item != nil && ev.Item.Arguments != "" {
				t.args[idx] = true
				err = writeSSE(w, t.chunk(map[string]any{"tool_calls": []any{map[string]any{"index": idx, "function": map[string]any{"arguments": ev.Item.Arguments}}}}, nil))
			}
		case "response.completed", "response.incomplete":
			final := t.chunk(map[string]any{}, finishReason(ev.Response, len(t.calls) > 0))
			if r := ev.Response; r != nil && r.IncompleteDetails != nil && r.IncompleteDetails.Reason != "" {
				// An extra field clients ignore, so an incomplete answer's reason is never lost.
				final["incomplete_reason"] = r.IncompleteDetails.Reason
			}
			if err = writeSSE(w, final); err != nil {
				return err
			}
			if u := chatUsage(ev.Response); t.usage && u != nil {
				if err = writeSSE(w, map[string]any{"id": t.id, "object": "chat.completion.chunk", "created": t.created, "model": t.model, "choices": []any{}, "usage": u}); err != nil {
					return err
				}
			}
			_, err = io.WriteString(w, "data: [DONE]\n\n")
			return err
		case "response.failed", "error":
			msg, code := ev.Message, ev.Code
			if ev.Response != nil && ev.Response.Error != nil {
				msg, code = ev.Response.Error.Message, ev.Response.Error.Code
			}
			if msg == "" {
				msg = "the model provider failed the response"
			}
			return streamError(w, code, msg)
		}
		if err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return streamError(w, "stream_error", "the Responses stream broke: "+err.Error())
	}
	return streamError(w, "stream_truncated", "the Responses stream ended without a final event")
}

// streamError ends a chat stream with an error chunk and [DONE], so a client never waits on a broken stream.
func streamError(w io.Writer, code, msg string) error {
	if err := writeSSE(w, map[string]any{"error": map[string]any{"type": "upstream_error", "code": code, "message": msg}}); err != nil {
		return err
	}
	_, err := io.WriteString(w, "data: [DONE]\n\n")
	return err
}

// json translates a non-streaming Responses answer into a chat completion.
func (t *responsesTranslator) json(r io.Reader, w io.Writer) error {
	var rb responsesBody
	if err := json.NewDecoder(io.LimitReader(r, 32<<20)).Decode(&rb); err != nil {
		return fmt.Errorf("decode the Responses answer: %w", err)
	}
	var text strings.Builder
	var calls []any
	for _, it := range rb.Output {
		switch it.Type {
		case "message":
			for _, c := range it.Content {
				if c.Type == "output_text" {
					text.WriteString(c.Text)
				}
			}
		case "function_call":
			calls = append(calls, map[string]any{"id": it.CallID, "type": "function", "function": map[string]any{"name": it.Name, "arguments": it.Arguments}})
		}
	}
	msg := map[string]any{"role": "assistant", "content": text.String()}
	if len(calls) > 0 {
		msg["tool_calls"] = calls
	}
	out := map[string]any{"id": rb.ID, "object": "chat.completion", "created": t.created, "model": t.model,
		"choices": []any{map[string]any{"index": 0, "message": msg, "finish_reason": finishReason(&rb, len(calls) > 0)}}}
	if u := chatUsage(&rb); u != nil {
		out["usage"] = u
	}
	return json.NewEncoder(w).Encode(out)
}
