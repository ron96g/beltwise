package modelcatalog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/upstreamauth"
)

// SecretResolver resolves the provider's secretRef at the point of use (rule 16).
type SecretResolver interface {
	Secret(ctx context.Context, ref secret.Ref) (string, error)
}

// Copilot reads GitHub Copilot's `GET <baseUrl>/models` and maps each model's `supported_endpoints` to APIs. A model
// listing no endpoints (null: Copilot's legacy models) is taken as chat-completions only, the API those models have
// always been served through.
type Copilot struct {
	Secrets SecretResolver
	// Client is the HTTP client; nil means http.DefaultClient.
	Client *http.Client
}

// copilotPaths are the HTTP paths of the APIs; the endpoints `GET /models` lists map onto them, and the probe calls
// the candidate's.
var copilotPaths = map[API]string{
	ChatCompletions: "/chat/completions",
	Responses:       "/responses",
	Messages:        "/v1/messages",
}

var copilotEndpoints = func() map[string]API {
	m := map[string]API{"ws:/responses": Responses}
	for api, path := range copilotPaths {
		m[path] = api
	}
	return m
}()

// probePayloads are the smallest calls of each probed API (Responses' max_output_tokens minimum is 16).
var probePayloads = map[API]func(model string) map[string]any{
	ChatCompletions: func(model string) map[string]any {
		return map[string]any{"model": model, "max_tokens": 1, "stream": false, "messages": []map[string]string{{"role": "user", "content": "ping"}}}
	},
	Responses: func(model string) map[string]any {
		return map[string]any{"model": model, "max_output_tokens": 16, "stream": false, "input": "ping"}
	},
}

// APIs implements Catalog.
func (c *Copilot) APIs(ctx context.Context, p modelprovider.ModelProvider) (map[string][]API, error) {
	status, body, key, err := c.do(ctx, p, http.MethodGet, "/models", nil)
	if err != nil {
		return nil, err
	}
	if status/100 != 2 {
		return nil, fmt.Errorf("model catalog %s: GET /models returned %d: %s", p.Name, status, firstLine(body, key))
	}
	var doc struct {
		Data []struct {
			ID                 string   `json:"id"`
			SupportedEndpoints []string `json:"supported_endpoints"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("model catalog %s: decode /models: %w", p.Name, err)
	}
	out := map[string][]API{}
	for _, m := range doc.Data {
		if m.ID == "" {
			continue
		}
		var apis []API
		if m.SupportedEndpoints == nil {
			apis = []API{ChatCompletions}
		}
		for _, e := range m.SupportedEndpoints {
			if a, ok := copilotEndpoints[e]; ok && !slices.Contains(apis, a) {
				apis = append(apis, a)
			}
		}
		out[m.ID] = apis
	}
	return out, nil
}

// Probe implements Prober: a minimal call of the API the proxy will use for the model (a one-token chat completion, or
// a Responses call at its 16-token minimum), under the proxy's identity. Copilot lists some models it then
// refuses to this caller; only such a refusal (403/404, or a 400 with an unavailable-model code) is Unreachable. Any
// other answer is a plain error, and the candidate is kept.
func (c *Copilot) Probe(ctx context.Context, p modelprovider.ModelProvider, model string, api API) error {
	if api == "" {
		api = ChatCompletions
	}
	build, ok := probePayloads[api]
	if !ok {
		return fmt.Errorf("probe %s/%s: the %s API cannot be probed", p.Name, model, api)
	}
	payload, _ := json.Marshal(build(model))
	path := copilotPaths[api]
	status, body, key, err := c.do(ctx, p, http.MethodPost, path, payload)
	if err != nil {
		return err
	}
	if status/100 == 2 {
		return nil
	}
	if refused(status, body) {
		return &Unreachable{Detail: fmt.Sprintf("%d: %s", status, firstLine(body, key))}
	}
	return fmt.Errorf("probe %s/%s returned %d: %s", p.Name, model, status, firstLine(body, key))
}

// unavailableCodes are Copilot's error codes meaning the model is not served to this caller.
var unavailableCodes = []string{"model_not_supported", "model_not_available_for_integrator", "unsupported_api_for_model"}

// refused tells a refusal of the model from any other client error (e.g. a parameter the model does not accept),
// which must not drop a model that works.
func refused(status int, body []byte) bool {
	switch status {
	case http.StatusForbidden, http.StatusNotFound:
		return true
	case http.StatusBadRequest:
	default:
		return false
	}
	if strings.Contains(string(body), "no model endpoints available") {
		return true
	}
	var doc struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	return json.Unmarshal(body, &doc) == nil && slices.Contains(unavailableCodes, doc.Error.Code)
}

// do sends one request under the shared upstream identity and returns the status, a bounded body and the key (only
// for redaction).
func (c *Copilot) do(ctx context.Context, p modelprovider.ModelProvider, method, path string, payload []byte) (int, []byte, string, error) {
	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(p.BaseURL, "/")+path, rd)
	if err != nil {
		return 0, nil, "", fmt.Errorf("model catalog %s: %w", p.Name, err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	var key string
	if !p.SecretRef.IsZero() {
		if c.Secrets == nil {
			return 0, nil, "", fmt.Errorf("model catalog %s: no secret resolver for %s", p.Name, p.SecretRef)
		}
		if key, err = c.Secrets.Secret(ctx, p.SecretRef); err != nil {
			return 0, nil, "", fmt.Errorf("model catalog %s: resolve %s: %w", p.Name, p.SecretRef, err)
		}
		upstreamauth.Apply(req.Header, key)
	}
	client := c.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, "", fmt.Errorf("model catalog %s: %s %s: %w", p.Name, method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, "", fmt.Errorf("model catalog %s: read: %w", p.Name, err)
	}
	return resp.StatusCode, body, key, nil
}

// firstLine is the first line of a provider answer, bounded, with the key redacted.
func firstLine(body []byte, key string) string {
	s := strings.TrimSpace(string(body))
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if key != "" {
		s = strings.ReplaceAll(s, key, "[redacted]")
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
