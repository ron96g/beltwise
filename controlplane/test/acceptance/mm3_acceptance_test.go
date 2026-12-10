// Acceptance tests for the Responses API upstream (MM3, ADR-0189 §4).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/modelcatalog"
	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/modelselect"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// responsesFixture is a recorded real Copilot /responses answer (ids redacted).
func responsesFixture(name string) []byte {
	b, err := os.ReadFile(filepath.Join("..", "..", "internal", "proxy", "testdata", "responses", name))
	if err != nil {
		panic(err)
	}
	return b
}

// fixtureServer answers every /responses request with one fixture and records the requests.
type fixtureServer struct {
	*httptest.Server
	mu      sync.Mutex
	bodies  [][]byte
	headers []http.Header
	paths   []string
}

func newFixtureServer(t *testing.T, status int, fixture string) *fixtureServer {
	f := &fixtureServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.bodies, f.headers, f.paths = append(f.bodies, b), append(f.headers, r.Header.Clone()), append(f.paths, r.URL.Path)
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write(responsesFixture(fixture))
	}))
	t.Cleanup(f.Close)
	return f
}

func registry() proxy.Upstreams {
	secrets := secret.Memory{"github-copilot/token": copilotKey, "copilot/token": copilotKey}
	return proxy.Upstreams{
		proxy.APIChatCompletions: &proxy.HTTPUpstream{Secrets: secrets},
		proxy.APIResponses:       &proxy.ResponsesUpstream{Secrets: secrets},
	}
}

// runProxy is the proxy with one run "run-1" chosen onto model at api, served by the provider at baseURL.
func runProxy(t *testing.T, baseURL, model, api string) (*proxy.ModelProxy, string, *transcript.Memory) {
	t.Helper()
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec:   factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "review", Step: "check"},
		Status: factoryv1.AgentRunStatus{Model: &factoryv1.RunModel{Provider: "github-copilot", Model: model, Family: "openai", Tier: "coding", API: api}}}
	c := testClient(t, testScheme(t), copilotAt(baseURL, factoryv1.ModelCandidate{Model: model, Family: "openai"}), run)
	return proxyOver(c, "run-1")
}

func proxyOver(c client.Client, run string) (*proxy.ModelProxy, string, *transcript.Memory) {
	issuer := tokens.NewIssuer()
	rec := transcript.NewMemory()
	p := &proxy.ModelProxy{Tokens: issuer, Upstream: registry(), Recorder: rec,
		Runs: &proxy.AgentRunModels{Runs: c, Providers: &modelprovider.K8sResolver{Client: c, Namespace: "default"}, Namespace: "default"}}
	token, _ := issuer.Issue(run, tokens.Grant{})
	return p, token, rec
}

// sse parses a chat-completions SSE answer into its data chunks and whether it ended with [DONE].
func sse(t *testing.T, body string) ([]map[string]any, bool) {
	t.Helper()
	var out []map[string]any
	done := false
	for _, line := range strings.Split(body, "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		if data == "[DONE]" {
			done = true
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(data), &m); err != nil {
			t.Fatalf("chunk %q: %v", data, err)
		}
		out = append(out, m)
	}
	return out, done
}

// chatResult folds chat chunks into text, tool calls (by index) and the finish reason.
type chatResult struct {
	text   string
	calls  map[int]map[string]string
	finish string
	usage  map[string]any
	errs   []map[string]any
}

func fold(chunks []map[string]any) chatResult {
	r := chatResult{calls: map[int]map[string]string{}}
	for _, c := range chunks {
		if e, ok := c["error"].(map[string]any); ok {
			r.errs = append(r.errs, e)
		}
		if u, ok := c["usage"].(map[string]any); ok {
			r.usage = u
		}
		choices, _ := c["choices"].([]any)
		for _, ch := range choices {
			ch := ch.(map[string]any)
			if f, ok := ch["finish_reason"].(string); ok {
				r.finish = f
			}
			d, _ := ch["delta"].(map[string]any)
			if s, ok := d["content"].(string); ok {
				r.text += s
			}
			tcs, _ := d["tool_calls"].([]any)
			for _, tc := range tcs {
				tc := tc.(map[string]any)
				i := int(tc["index"].(float64))
				if r.calls[i] == nil {
					r.calls[i] = map[string]string{}
				}
				if id, ok := tc["id"].(string); ok {
					r.calls[i]["id"] = id
				}
				fn, _ := tc["function"].(map[string]any)
				if n, ok := fn["name"].(string); ok && n != "" {
					r.calls[i]["name"] = n
				}
				if a, ok := fn["arguments"].(string); ok {
					r.calls[i]["arguments"] += a
				}
			}
		}
	}
	return r
}

const weatherTool = `{"type":"function","function":{"name":"get_weather","description":"weather for a city","parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}`

// AC-MM3-1: the upstream is chosen by the run's recorded API; unknown APIs fail; the transcript records the API.
func TestAC_MM3_1_UpstreamRegistryByAPI(t *testing.T) {
	f := newFakeCopilot(t)
	for _, tc := range []struct{ api, model, hit, recorded string }{
		{"", "claude-opus-5.5", "claude-opus-5.5", "chat-completions"},
		{"chat-completions", "claude-opus-5.5", "claude-opus-5.5", "chat-completions"},
		{"responses", "gpt-6.2-sol", "gpt-6.2-sol@responses", "responses"},
	} {
		p, token, rec := runProxy(t, f.URL, tc.model, tc.api)
		before := f.probes[tc.hit]
		w := postModel(t, p, token, `{"model":"tier:coding","messages":[{"role":"user","content":"Say ok"}]}`)
		if w.Code != 200 || f.probes[tc.hit] != before+1 {
			t.Fatalf("api %q: %d %s (calls %v)", tc.api, w.Code, w.Body.String(), f.probes)
		}
		if e := rec.Snapshot("run-1")[0].Content; !strings.Contains(e, `"api":"`+tc.recorded+`"`) {
			t.Fatalf("api %q: observed record = %s", tc.api, e)
		}
	}
	p, token, _ := runProxy(t, f.URL, "gpt-6.2-sol", "websocket")
	if w := postModel(t, p, token, `{"model":"tier:coding","messages":[]}`); w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), `no model upstream is registered for API "websocket"`) {
		t.Fatalf("unknown API = %d %s", w.Code, w.Body.String())
	}
}

// AC-MM3-2: the chat request is translated into a Responses request under the provider identity.
func TestAC_MM3_2_ChatRequestBecomesResponsesRequest(t *testing.T) {
	f := newFixtureServer(t, 200, "tools.sse")
	p, token, rec := runProxy(t, f.URL, "gpt-6.2-sol", "responses")
	req := `{"model":"tier:coding","stream":true,"response_format":{"type":"text"},"stream_options":{"include_usage":true},"temperature":0.3,"top_p":0.9,"stop":["x"],
"max_completion_tokens":4,"reasoning_effort":"low","parallel_tool_calls":true,
"tools":[` + weatherTool + `],"tool_choice":{"type":"function","function":{"name":"get_weather"}},
"messages":[{"role":"system","content":"Be terse."},{"role":"developer","content":"Dev."},
{"role":"user","content":[{"type":"text","text":"Look"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AA"}}]},
{"role":"assistant","content":"Checking.","tool_calls":[{"id":"call_a","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Paris\"}"}}]},
{"role":"tool","tool_call_id":"call_a","content":"sunny"}]}`
	if w := postModel(t, p, token, req); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if f.paths[0] != "/responses" || f.headers[0].Get("Authorization") != "Bearer "+copilotKey || f.headers[0].Get("Copilot-Integration-Id") != "" {
		t.Fatalf("request = %s %v", f.paths[0], f.headers[0])
	}
	var got map[string]any
	if err := json.Unmarshal(f.bodies[0], &got); err != nil {
		t.Fatal(err)
	}
	want := `{"input":[` +
		`{"content":[{"text":"Look","type":"input_text"},{"image_url":"data:image/png;base64,AA","type":"input_image"}],"role":"user"},` +
		`{"content":"Checking.","role":"assistant"},` +
		`{"arguments":"{\"city\":\"Paris\"}","call_id":"call_a","name":"get_weather","type":"function_call"},` +
		`{"call_id":"call_a","output":"sunny","type":"function_call_output"}],` +
		`"instructions":"Be terse.\n\nDev.","max_output_tokens":16,"model":"gpt-6.2-sol","parallel_tool_calls":true,"reasoning":{"effort":"low"},"stream":true,` +
		`"tool_choice":{"name":"get_weather","type":"function"},` +
		`"tools":[{"description":"weather for a city","name":"get_weather","parameters":{"properties":{"city":{"type":"string"}},"required":["city"],"type":"object"},"type":"function"}]}`
	norm, _ := json.Marshal(got)
	if string(norm) != want {
		t.Fatalf("responses request =\n%s\nwant\n%s", norm, want)
	}
	// What was dropped or adjusted is recorded with the observed call.
	if e := rec.Snapshot("run-1")[0].Content; !strings.Contains(e, `"dropped":["temperature","top_p","stop","response_format"]`) ||
		!strings.Contains(e, `"adjusted":{"max_output_tokens":{"from":4,"to":16}}`) {
		t.Fatalf("observed record = %s", e)
	}
	// A structured response_format is refused with an OpenAI-shaped 400 and never reaches the provider.
	w := postModel(t, p, token, `{"model":"x","response_format":{"type":"json_schema","json_schema":{"name":"x"}},"messages":[]}`)
	if w.Code != 400 || !strings.Contains(w.Body.String(), `"param":"response_format"`) || !strings.Contains(w.Body.String(), `"type":"invalid_request_error"`) || len(f.bodies) != 1 {
		t.Fatalf("response_format = %d %s", w.Code, w.Body.String())
	}
	// The proxy's cap still bounds the request: a client asking for more gets the cap as max_output_tokens.
	f2 := newFixtureServer(t, 200, "text.sse")
	p2, token2, _ := runProxy(t, f2.URL, "gpt-6.2-sol", "responses")
	p2.MaxOutputTokens = 300
	_ = postModel(t, p2, token2, `{"model":"x","stream":true,"max_tokens":100000,"tool_choice":"auto","messages":[{"role":"user","content":"hi"}]}`)
	if !strings.Contains(string(f2.bodies[0]), `"max_output_tokens":300`) || !strings.Contains(string(f2.bodies[0]), `"tool_choice":"auto"`) {
		t.Fatalf("capped request = %s", f2.bodies[0])
	}
}

// AC-MM3-3: recorded Responses streams become chat-completion chunks.
func TestAC_MM3_3_ResponsesStreamBecomesChatChunks(t *testing.T) {
	ask := func(fixture, body string) (chatResult, []map[string]any, bool, string) {
		f := newFixtureServer(t, 200, fixture)
		p, token, _ := runProxy(t, f.URL, "gpt-6.2-sol", "responses")
		w := postModel(t, p, token, body)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", fixture, w.Code, w.Body.String())
		}
		chunks, done := sse(t, w.Body.String())
		return fold(chunks), chunks, done, w.Header().Get("content-type")
	}
	// Text, with usage asked for.
	r, chunks, done, ct := ask("text.sse", `{"model":"x","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"Say ok"}]}`)
	first := chunks[0]["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
	if ct != "text/event-stream" || !done || first["role"] != "assistant" || r.text != "ok" || r.finish != "stop" || len(r.calls) != 0 {
		t.Fatalf("text = %+v done %v ct %s first %v", r, done, ct, first)
	}
	if r.usage == nil || r.usage["prompt_tokens"].(float64) != 15 || r.usage["completion_tokens"].(float64) != 5 || r.usage["total_tokens"].(float64) != 20 {
		t.Fatalf("usage = %v", r.usage)
	}
	if chunks[0]["object"] != "chat.completion.chunk" || chunks[0]["model"] != "gpt-6.2-sol" {
		t.Fatalf("chunk shape = %v", chunks[0])
	}
	// Two parallel tool calls: indices 0 and 1, ids and names, arguments assembled; no usage unless asked.
	r, _, done, _ = ask("tools.sse", `{"model":"x","stream":true,"tools":[`+weatherTool+`],"messages":[{"role":"user","content":"Paris and Berlin"}]}`)
	if !done || r.finish != "tool_calls" || len(r.calls) != 2 || r.usage != nil {
		t.Fatalf("tools = %+v", r)
	}
	for i, city := range []string{"Paris", "Berlin"} {
		c := r.calls[i]
		if !strings.HasPrefix(c["id"], "call_") || c["name"] != "get_weather" || c["arguments"] != `{"city": "`+city+`"}` {
			t.Fatalf("call %d = %v", i, c)
		}
	}
	// The follow-up turn answers text.
	r, _, _, _ = ask("follow.sse", `{"model":"x","stream":true,"messages":[{"role":"user","content":"weather"},{"role":"assistant","content":null,"tool_calls":[{"id":"call_a","type":"function","function":{"name":"get_weather","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_a","content":"sunny"}]}`)
	if !strings.Contains(r.text, "Paris") || !strings.Contains(r.text, "Berlin") || r.finish != "stop" {
		t.Fatalf("follow-up = %+v", r)
	}
	// Cut at max_output_tokens: length.
	if r, _, _, _ = ask("incomplete.sse", `{"model":"x","stream":true,"messages":[{"role":"user","content":"poem"}]}`); r.finish != "length" || r.text == "" {
		t.Fatalf("incomplete = %+v", r)
	}
	// Forced tool choice stream.
	if r, _, _, _ = ask("tc.sse", `{"model":"x","stream":true,"messages":[{"role":"user","content":"Paris?"}]}`); r.finish != "tool_calls" || r.calls[0]["name"] != "get_weather" {
		t.Fatalf("tool choice = %+v", r)
	}
	// Non-streaming: one chat.completion.
	f := newFixtureServer(t, 200, "nostream.json")
	p, token, _ := runProxy(t, f.URL, "gpt-6.2-sol", "responses")
	w := postModel(t, p, token, `{"model":"x","messages":[{"role":"user","content":"Say ok"}]}`)
	var cc struct {
		Object  string `json:"object"`
		Choices []struct {
			Message      struct{ Role, Content string } `json:"message"`
			FinishReason string                         `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			TotalTokens int `json:"total_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cc); err != nil || w.Header().Get("content-type") != "application/json" || cc.Object != "chat.completion" ||
		len(cc.Choices) != 1 || cc.Choices[0].Message.Role != "assistant" || cc.Choices[0].Message.Content == "" || cc.Choices[0].FinishReason != "stop" || cc.Usage.TotalTokens == 0 {
		t.Fatalf("non-streaming = %s (%v)", w.Body.String(), err)
	}
	// Arguments sent only with the finished item; an incomplete reason is carried on the final chunk.
	doneOnly := "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"get_weather\",\"arguments\":\"\"}}\n\n" +
		"data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"call_id\":\"call_1\",\"name\":\"get_weather\",\"arguments\":\"{\\\"city\\\":\\\"Rome\\\"}\"}}\n\n" +
		"data: {\"type\":\"response.incomplete\",\"response\":{\"incomplete_details\":{\"reason\":\"something_new\"}}}\n\n"
	srvDone := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, doneOnly) }))
	defer srvDone.Close()
	p, token, _ = runProxy(t, srvDone.URL, "gpt-6.2-sol", "responses")
	chunks, _ = sse(t, postModel(t, p, token, `{"model":"x","stream":true,"messages":[]}`).Body.String())
	if r := fold(chunks); r.calls[0]["arguments"] != `{"city":"Rome"}` || r.finish != "tool_calls" || chunks[len(chunks)-1]["incomplete_reason"] != "something_new" {
		t.Fatalf("done-only arguments = %+v %v", r, chunks[len(chunks)-1])
	}
	// Unknown events are ignored.
	odd := "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\"}}\n\nevent: x\ndata: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"think\"}\n\ndata: {\"type\":\"response.new_thing\"}\n\ndata: not json\n\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, odd) }))
	defer srv.Close()
	p, token, _ = runProxy(t, srv.URL, "gpt-6.2-sol", "responses")
	chunks, done = sse(t, postModel(t, p, token, `{"model":"x","stream":true,"messages":[]}`).Body.String())
	if r := fold(chunks); r.text != "hi" || r.finish != "stop" || !done || len(chunks) != 3 {
		t.Fatalf("unknown events = %+v (%d chunks)", r, len(chunks))
	}
}

// AC-MM3-4: provider errors become the proxy's OpenAI-shaped error; a failed stream ends with an error chunk.
func TestAC_MM3_4_ResponsesErrorsAreOpenAIShaped(t *testing.T) {
	for _, tc := range []struct {
		status        int
		fixture, want string
	}{
		{400, "err400.json", "invalid_request_body"},
		{400, "err2.json", "model_not_supported"},
	} {
		f := newFixtureServer(t, tc.status, tc.fixture)
		p, token, _ := runProxy(t, f.URL, "gpt-6.2-sol", "responses")
		w := postModel(t, p, token, `{"model":"x","stream":true,"messages":[{"role":"user","content":"x"}]}`)
		var body struct {
			Error struct {
				Type    string `json:"type"`
				Status  int    `json:"status"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusBadGateway || body.Error.Status != tc.status ||
			body.Error.Type != "upstream_error" || !strings.Contains(body.Error.Message, tc.want) || strings.Contains(w.Body.String(), copilotKey) {
			t.Fatalf("%s: %d %s", tc.fixture, w.Code, w.Body.String())
		}
	}
	for _, ev := range []string{
		`{"type":"response.failed","response":{"status":"failed","error":{"code":"server_error","message":"The model failed."}}}`,
		`{"type":"error","code":"server_error","message":"The model failed."}`,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"par\"}\n\ndata: "+ev+"\n\n")
		}))
		p, token, _ := runProxy(t, srv.URL, "gpt-6.2-sol", "responses")
		chunks, done := sse(t, postModel(t, p, token, `{"model":"x","stream":true,"messages":[]}`).Body.String())
		srv.Close()
		r := fold(chunks)
		if !done || len(r.errs) != 1 || r.errs[0]["message"] != "The model failed." || r.errs[0]["code"] != "server_error" || r.text != "par" {
			t.Fatalf("failed stream %s = %+v", ev, r)
		}
	}
}

// AC-MM3-4 (continued): a stream that ends without a final event ends with an error chunk.
func TestAC_MM3_4_TruncatedStreamEndsWithAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"par\"}\n\n")
	}))
	defer srv.Close()
	p, token, _ := runProxy(t, srv.URL, "gpt-6.2-sol", "responses")
	chunks, done := sse(t, postModel(t, p, token, `{"model":"x","stream":true,"messages":[]}`).Body.String())
	if r := fold(chunks); !done || len(r.errs) != 1 || r.errs[0]["code"] != "stream_truncated" {
		t.Fatalf("truncated = %+v", r)
	}
}

// servedPool is the catalog pool with both upstream APIs served, in the registry's preference order.
func servedPool(c client.Client) *modelselect.ProviderPool {
	cp := &modelcatalog.Copilot{Secrets: secret.Memory{"github-copilot/token": copilotKey, "copilot/token": copilotKey}}
	reg := &modelcatalog.Registry{Catalogs: map[string]modelcatalog.Catalog{"github-copilot": cp}, Probers: map[string]modelcatalog.Prober{"github-copilot": cp}}
	serves := []modelcatalog.API{modelcatalog.ChatCompletions, modelcatalog.Responses}
	return &modelselect.ProviderPool{Providers: &modelprovider.K8sResolver{Client: c, Namespace: "default"},
		Secrets: secret.Memory{"github-copilot/token": copilotKey, "copilot/token": copilotKey}, Catalog: reg, Probe: reg, Serves: serves}
}

// AC-MM3-5: the pool keeps responses-only models with their API, prefers chat completions, probes the chosen API.
func TestAC_MM3_5_PoolChoosesTheAPIAndProbesIt(t *testing.T) {
	f := newFakeCopilot(t)
	c := testClient(t, testScheme(t), copilotAt(f.URL, factoryv1.ModelCandidate{Model: "claude-opus-5.5", Family: "anthropic"},
		factoryv1.ModelCandidate{Model: "gpt-6.2-sol", Family: "openai"}, factoryv1.ModelCandidate{Model: "grok-4.7", Family: "xai"},
		factoryv1.ModelCandidate{Model: "mai-code-2", Family: "microsoft"}))
	res, err := servedPool(c).Candidates(context.Background(), "coding")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, cand := range res.Candidates {
		got = append(got, cand.Model+"="+cand.API)
	}
	if strings.Join(got, ",") != "claude-opus-5.5=chat-completions,gpt-6.2-sol=responses,grok-4.7=responses" {
		t.Fatalf("pool = %v (dropped %v)", got, dropNames(res))
	}
	// mai-code-2 supports both: chat completions is preferred, probed there, and refused (MM2's classification).
	if names := dropNames(res); len(names) != 1 || names[0] != "mai-code-2" || f.probes["mai-code-2"] != 1 || f.probes["mai-code-2@responses"] != 0 {
		t.Fatalf("dropped %v probes %v", names, f.probes)
	}
	if f.probes["gpt-6.2-sol@responses"] != 1 || f.probes["gpt-6.2-sol"] != 0 || f.probes["grok-4.7@responses"] != 1 || f.probes["claude-opus-5.5"] != 1 {
		t.Fatalf("probes = %v", f.probes)
	}
	// The Responses probe classifies a refusal as unreachable.
	cp := &modelcatalog.Copilot{Secrets: secret.Memory{"github-copilot/token": copilotKey}}
	p := modelprovider.ModelProvider{Name: "github-copilot", BaseURL: f.URL, SecretRef: secret.Ref{Name: "github-copilot", Key: "token"}}
	var u *modelcatalog.Unreachable
	if err := cp.Probe(context.Background(), p, "mai-code-2", modelcatalog.Responses); !errors.As(err, &u) || !strings.Contains(u.Detail, "model_not_supported") {
		t.Fatalf("responses refusal = %v", err)
	}
	if err := cp.Probe(context.Background(), p, "gpt-6.2-sol", modelcatalog.Responses); err != nil {
		t.Fatalf("responses probe = %v", err)
	}
	var probe struct {
		Input           string `json:"input"`
		MaxOutputTokens int    `json:"max_output_tokens"`
	}
	_ = json.Unmarshal(f.responses[len(f.responses)-1], &probe)
	if probe.MaxOutputTokens != 16 || probe.Input == "" {
		t.Fatalf("responses probe body = %s", f.responses[len(f.responses)-1])
	}
}

// authoredCopilot is the authored github-copilot provider pointed at the fake.
func authoredCopilot(t *testing.T, url string) *factoryv1.ModelProvider {
	data, err := os.ReadFile(filepath.Join(definitionsRoot, "model-providers", "providers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range strings.Split(string(data), "\n---") {
		var mp factoryv1.ModelProvider
		if err := utilyaml.Unmarshal([]byte(doc), &mp); err != nil {
			t.Fatal(err)
		}
		if mp.Name == "github-copilot" {
			mp.Namespace, mp.Spec.BaseURL = "default", url
			return &mp
		}
	}
	t.Fatal("no github-copilot provider")
	return nil
}

// AC-MM3-6: a pr-review spread puts a branch on the responses-only GPT model, and its run completes through the proxy.
func TestAC_MM3_6_SpreadBranchRunsOnAResponsesModel(t *testing.T) {
	f := newFakeCopilot(t)
	rig := newMM1(t, spreadWorkflow(false), authoredCopilot(t, f.URL))
	rig.ar.ModelPool = servedPool(rig.c)
	rig.ar.Events = record.NewFakeRecorder(500)
	rig.succeedAll(2)
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	if got := branchFamilies(t, rig.c); got != "security=anthropic,correctness=openai,design=anthropic,api-compat=openai" {
		t.Fatalf("spread = %s", got)
	}
	var gpt string
	for _, r := range branchRuns(t, rig.c) {
		m := r.Status.Model
		switch m.Family {
		case "openai":
			if m.Model != "gpt-6.2-sol" || m.API != "responses" || m.Diversity != factoryv1.DiversityMet {
				t.Fatalf("GPT branch %s = %+v", r.Name, m)
			}
			gpt = r.Name
		case "anthropic":
			if m.API != "chat-completions" {
				t.Fatalf("Claude branch %s = %+v", r.Name, m)
			}
		}
	}
	// The GPT branch's run speaks chat completions; the proxy reaches Copilot's /responses and translates back.
	p, token, rec := proxyOver(rig.c, gpt)
	before := len(f.responses)
	w := postModel(t, p, token, `{"model":"tier:coding","stream":true,"tools":[`+weatherTool+`],"messages":[{"role":"user","content":"Paris and Berlin"}]}`)
	chunks, done := sse(t, w.Body.String())
	r := fold(chunks)
	if w.Code != 200 || !done || r.finish != "tool_calls" || len(r.calls) != 2 {
		t.Fatalf("tool turn = %d %+v", w.Code, r)
	}
	follow, _ := json.Marshal(map[string]any{"model": "tier:coding", "stream": true, "messages": []any{
		map[string]any{"role": "user", "content": "Paris and Berlin"},
		map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{
			map[string]any{"id": r.calls[0]["id"], "type": "function", "function": map[string]any{"name": "get_weather", "arguments": r.calls[0]["arguments"]}},
			map[string]any{"id": r.calls[1]["id"], "type": "function", "function": map[string]any{"name": "get_weather", "arguments": r.calls[1]["arguments"]}}}},
		map[string]any{"role": "tool", "tool_call_id": r.calls[0]["id"], "content": "sunny 20C"},
		map[string]any{"role": "tool", "tool_call_id": r.calls[1]["id"], "content": "rain 12C"}}})
	w = postModel(t, p, token, string(follow))
	chunks, done = sse(t, w.Body.String())
	if r := fold(chunks); w.Code != 200 || !done || r.finish != "stop" || !strings.Contains(r.text, "Berlin") {
		t.Fatalf("follow-up = %d %+v", w.Code, r)
	}
	if len(f.responses) != before+2 || !strings.Contains(string(f.responses[before+1]), `"type":"function_call_output"`) {
		t.Fatalf("upstream requests = %d", len(f.responses)-before)
	}
	for _, e := range rec.Snapshot(gpt) {
		if !strings.Contains(e.Content, `"api":"responses"`) || !strings.Contains(e.Content, `"model":"gpt-6.2-sol"`) {
			t.Fatalf("observed = %s", e.Content)
		}
	}
}
