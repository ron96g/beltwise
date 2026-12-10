// Acceptance tests for reachable models (MM2, ADR-0189 §1–§3).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/tools/record"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/modelcatalog"
	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/modelselect"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

const copilotKey = "sekrit-copilot-token"

// copilotModels is a trimmed copy of real Copilot `GET /models` answers for the proxy's identity (no integration id):
// Claude serves chat completions, legacy GPT lists null endpoints, current GPT/Grok only /responses, mai-code-2 lists
// chat completions but is refused at a call, and Gemini is not listed at all.
const copilotModels = `{"data":[
 {"id":"claude-opus-5.5","vendor":"Anthropic","capabilities":{"type":"chat"},"supported_endpoints":["/v1/messages","/chat/completions"]},
 {"id":"claude-haiku-5.5","vendor":"Anthropic","capabilities":{"type":"chat"},"supported_endpoints":["/v1/messages","/chat/completions"]},
 {"id":"gpt-4.1","vendor":"Azure OpenAI","capabilities":{"type":"chat"},"supported_endpoints":null},
 {"id":"gpt-6.2-sol","vendor":"OpenAI","capabilities":{"type":"chat"},"supported_endpoints":["/responses","ws:/responses"]},
 {"id":"grok-4.7","vendor":"xAI","capabilities":{"type":"chat"},"supported_endpoints":["/responses"]},
 {"id":"mai-code-2","vendor":"Microsoft","capabilities":{"type":"chat"},"supported_endpoints":["/chat/completions","/responses"]}
]}`

// fakeCopilot serves the fixtures and answers a probe like the real provider; it counts the calls and records the
// headers so a test proves the catalog uses the proxy's identity.
type fakeCopilot struct {
	*httptest.Server
	mu         sync.Mutex
	models     int
	probes     map[string]int
	failModels bool
	headers    []http.Header
	responses  [][]byte
}

func newFakeCopilot(t *testing.T) *fakeCopilot {
	f := &fakeCopilot{probes: map[string]int{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.headers = append(f.headers, r.Header.Clone())
		if r.Header.Get("Authorization") != "Bearer "+copilotKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("bad token " + r.Header.Get("Authorization")))
			return
		}
		switch r.URL.Path {
		case "/models":
			f.models++
			if f.failModels {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = w.Write([]byte(copilotModels))
		case "/chat/completions":
			var body struct {
				Model string `json:"model"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.probes[body.Model]++
			switch {
			case body.Model == "mai-code-2":
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte("no model endpoints available given user constraints\nmore"))
			case strings.HasPrefix(body.Model, "gemini"):
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"model_not_available_for_integrator"}}`))
			case strings.HasPrefix(body.Model, "gpt-6") || strings.HasPrefix(body.Model, "grok"):
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"code":"unsupported_api_for_model"}}`))
			default:
				_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"p"}}]}`))
			}
		case "/responses":
			// MM3: serve the recorded Copilot Responses fixtures; refuse what the real provider refuses.
			raw, _ := io.ReadAll(r.Body)
			f.responses = append(f.responses, raw)
			var body struct {
				Model  string `json:"model"`
				Stream bool   `json:"stream"`
			}
			_ = json.Unmarshal(raw, &body)
			f.probes[body.Model+"@responses"]++
			fixture := "nostream.json"
			switch {
			case body.Model == "mai-code-2" || strings.HasPrefix(body.Model, "gemini"):
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"The requested model is not supported.","code":"model_not_supported"}}`))
				return
			case !body.Stream:
			case strings.Contains(string(raw), "function_call_output"):
				fixture = "follow.sse"
			case strings.Contains(string(raw), `"tools"`):
				fixture = "tools.sse"
			default:
				fixture = "text.sse"
			}
			_, _ = w.Write(responsesFixture(fixture))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// copilotAt is the github-copilot provider pointing at the fake, with the given coding candidates and its catalog.
func copilotAt(url string, coding ...factoryv1.ModelCandidate) *factoryv1.ModelProvider {
	p := mm1Provider("github-copilot", false, map[string][]factoryv1.ModelCandidate{"coding": coding})
	p.Spec.BaseURL = url
	p.Spec.Catalog = "github-copilot"
	return p
}

func catalogRegistry(now func() time.Time) *modelcatalog.Registry {
	cp := &modelcatalog.Copilot{Secrets: secret.Memory{"github-copilot/token": copilotKey}}
	return &modelcatalog.Registry{Now: now,
		Catalogs: map[string]modelcatalog.Catalog{"github-copilot": cp},
		Probers:  map[string]modelcatalog.Prober{"github-copilot": cp}}
}

func catalogPool(p *modelselect.ProviderPool, reg *modelcatalog.Registry) *modelselect.ProviderPool {
	p.Secrets = secret.Memory{"github-copilot/token": copilotKey, "solo/token": copilotKey}
	p.Catalog, p.Probe = reg, reg
	return p
}

func dropNames(res modelselect.PoolResult) []string {
	var out []string
	for _, d := range res.Dropped {
		out = append(out, d.Candidate.Model)
	}
	return out
}

// AC-MM2-1: spec.catalog is typed and projected; the authored Copilot provider sets it; no catalog keeps everything.
func TestAC_MM2_1_ProviderNamesItsCatalog(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(definitionsRoot, "model-providers", "providers.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, doc := range strings.Split(string(data), "\n---") {
		var mp factoryv1.ModelProvider
		if err := utilyaml.Unmarshal([]byte(doc), &mp); err != nil {
			t.Fatal(err)
		}
		if mp.Name == "github-copilot" {
			found = mp.Spec.Catalog == "github-copilot"
		} else if mp.Name != "" && mp.Spec.Catalog != "" {
			t.Fatalf("%s names a catalog %q", mp.Name, mp.Spec.Catalog)
		}
	}
	if !found {
		t.Fatal("github-copilot does not set catalog: github-copilot")
	}
	f := newFakeCopilot(t)
	c := testClient(t, testScheme(t), copilotAt(f.URL, factoryv1.ModelCandidate{Model: "gpt-6.2-sol", Family: "openai"}))
	got, err := (&modelprovider.K8sResolver{Client: c, Namespace: "default"}).Resolve(context.Background(), "github-copilot")
	if err != nil || got.Catalog != "github-copilot" {
		t.Fatalf("projected catalog = %q, %v", got.Catalog, err)
	}
	// Without spec.catalog nothing is asked and the responses-only candidate stays.
	plain := copilotAt(f.URL, factoryv1.ModelCandidate{Model: "gpt-6.2-sol", Family: "openai"})
	plain.Spec.Catalog = ""
	c = testClient(t, testScheme(t), plain)
	res, err := catalogPool(&modelselect.ProviderPool{Providers: &modelprovider.K8sResolver{Client: c, Namespace: "default"}}, catalogRegistry(nil)).Candidates(context.Background(), "coding")
	if err != nil || len(res.Candidates) != 1 || len(res.Dropped) != 0 || f.models+len(f.probes) != 0 {
		t.Fatalf("no-catalog pool = %+v, %v (calls %d)", res, err, f.models)
	}
}

// AC-MM2-2: the Copilot catalog maps supported_endpoints under the proxy's identity; errors never carry the secret.
func TestAC_MM2_2_CopilotCatalogReadsModels(t *testing.T) {
	f := newFakeCopilot(t)
	cp := &modelcatalog.Copilot{Secrets: secret.Memory{"github-copilot/token": copilotKey}}
	p := modelprovider.ModelProvider{Name: "github-copilot", BaseURL: f.URL, Catalog: "github-copilot",
		SecretRef: secret.Ref{Name: "github-copilot", Key: "token"}}
	apis, err := cp.APIs(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]modelcatalog.API{
		"claude-opus-5.5": {modelcatalog.Messages, modelcatalog.ChatCompletions},
		"gpt-4.1":         {modelcatalog.ChatCompletions},
		"gpt-6.2-sol":     {modelcatalog.Responses},
		"grok-4.7":        {modelcatalog.Responses},
		"mai-code-2":      {modelcatalog.ChatCompletions, modelcatalog.Responses},
	}
	for m, w := range want {
		if !slices.Equal(apis[m], w) {
			t.Fatalf("%s = %v, want %v", m, apis[m], w)
		}
	}
	if _, listed := apis["gemini-4-neon"]; listed {
		t.Fatal("gemini listed")
	}
	h := f.headers[0]
	if h.Get("Authorization") != "Bearer "+copilotKey || h.Get("Copilot-Integration-Id") != "" {
		t.Fatalf("catalog identity differs from the proxy's: %v", h)
	}
	// A refusal names the status and never echoes the key.
	bad := &modelcatalog.Copilot{Secrets: secret.Memory{"github-copilot/token": "other-" + copilotKey}}
	_, err = bad.APIs(context.Background(), p)
	if err == nil || !strings.Contains(err.Error(), "401") || strings.Contains(err.Error(), copilotKey) {
		t.Fatalf("error = %v", err)
	}
}

// AC-MM2-3: the pool drops unservable and unlisted models, reports them, frees their family, and caches per provider.
func TestAC_MM2_3_PoolDropsUnreachableAndCaches(t *testing.T) {
	f := newFakeCopilot(t)
	c := testClient(t, testScheme(t), copilotAt(f.URL,
		factoryv1.ModelCandidate{Model: "claude-opus-5.5", Family: "anthropic"},
		factoryv1.ModelCandidate{Model: "gpt-6.2-sol", Family: "openai"},
		factoryv1.ModelCandidate{Model: "gemini-4-neon", Family: "google"},
		factoryv1.ModelCandidate{Model: "gpt-4.1", Family: "openai"}))
	now := time.Unix(1000, 0)
	pool := catalogPool(&modelselect.ProviderPool{Providers: &modelprovider.K8sResolver{Client: c, Namespace: "default"}}, catalogRegistry(func() time.Time { return now }))
	res, err := pool.Candidates(context.Background(), "coding")
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for _, k := range res.Candidates {
		kept = append(kept, k.Model+"/"+k.Family)
	}
	if strings.Join(kept, ",") != "claude-opus-5.5/anthropic,gpt-4.1/openai" {
		t.Fatalf("kept = %v", kept)
	}
	if !slices.Equal(dropNames(res), []string{"gpt-6.2-sol", "gemini-4-neon"}) {
		t.Fatalf("dropped = %+v", res.Dropped)
	}
	if d := res.Dropped[0]; !d.Listed || !slices.Equal(d.APIs, []string{"responses"}) || d.Candidate.Provider != "github-copilot" {
		t.Fatalf("responses-only drop = %+v", d)
	}
	if res.Dropped[1].Listed {
		t.Fatal("gemini reported as listed")
	}
	for range 3 {
		if _, err := pool.Candidates(context.Background(), "coding"); err != nil {
			t.Fatal(err)
		}
	}
	if f.models != 1 || f.probes["claude-opus-5.5"] != 1 {
		t.Fatalf("within the TTL: /models %d, probes %v", f.models, f.probes)
	}
	now = now.Add(modelcatalog.DefaultTTL + time.Second)
	if _, err := pool.Candidates(context.Background(), "coding"); err != nil {
		t.Fatal(err)
	}
	if f.models != 2 || f.probes["claude-opus-5.5"] != 2 {
		t.Fatalf("after the TTL: /models %d, probes %v", f.models, f.probes)
	}
}

// AC-MM2-4: a catalog error keeps the candidates and warns on the run, which still runs.
func TestAC_MM2_4_CatalogErrorFailsOpen(t *testing.T) {
	f := newFakeCopilot(t)
	f.failModels = true
	rig := newMM1(t, implementThenReview(), copilotAt(f.URL,
		factoryv1.ModelCandidate{Model: "claude-opus-5.5", Family: "anthropic"},
		factoryv1.ModelCandidate{Model: "gpt-6.2-sol", Family: "openai"}))
	rig.ar.ModelPool = catalogPool(rig.ar.ModelPool.(*modelselect.ProviderPool), catalogRegistry(nil))
	events := record.NewFakeRecorder(500)
	rig.ar.Events = events
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	if m := runNamed(t, rig.c, "item-1-review-check-r").Status.Model; m == nil || m.Model != "gpt-6.2-sol" {
		t.Fatalf("fail-open review model = %+v", m)
	}
	if !hasEvent(events, controller.ModelCatalogUnavailableReason, "502") {
		t.Fatal("no ModelCatalogUnavailable warning")
	}
}

func hasEvent(events *record.FakeRecorder, reason, contains string) bool {
	found := false
	for len(events.Events) > 0 {
		e := <-events.Events
		found = found || (strings.HasPrefix(e, "Warning "+reason) && strings.Contains(e, contains))
	}
	return found
}

// AC-MM2-5: a spread that would have used a responses-only (or refused) model uses reachable families; drops warn;
// a drop that leaves one family is unmet with the reason.
func TestAC_MM2_5_SpreadSkipsUnreachableModels(t *testing.T) {
	f := newFakeCopilot(t)
	four := []factoryv1.ModelCandidate{{Model: "claude-opus-5.5", Family: "anthropic"}, {Model: "gpt-6.2-sol", Family: "openai"},
		{Model: "mai-code-2", Family: "microsoft"}, {Model: "gemini-4-neon", Family: "google"}}
	// Without the catalog the spread puts branches on the unreachable models (the MM1 failure).
	before := newMM1(t, spreadWorkflow(false), copilotAt(f.URL, four...))
	before.ar.Events = record.NewFakeRecorder(500)
	before.succeedAll(2)
	drive(t, before.wi, before.ar, before.c, "item-1", reached("Done"))
	if got := branchFamilies(t, before.c); got != "security=anthropic,correctness=openai,design=microsoft,api-compat=google" {
		t.Fatalf("spread without catalog = %s", got)
	}

	rig := newMM1(t, spreadWorkflow(false), copilotAt(f.URL, append(four, factoryv1.ModelCandidate{Model: "gpt-4.1", Family: "openai"})...))
	rig.ar.ModelPool = catalogPool(rig.ar.ModelPool.(*modelselect.ProviderPool), catalogRegistry(nil))
	events := record.NewFakeRecorder(500)
	rig.ar.Events = events
	rig.succeedAll(2)
	drive(t, rig.wi, rig.ar, rig.c, "item-1", reached("Done"))
	if got := branchFamilies(t, rig.c); got != "security=anthropic,correctness=openai,design=anthropic,api-compat=openai" {
		t.Fatalf("spread with catalog = %s", got)
	}
	for _, r := range branchRuns(t, rig.c) {
		if m := r.Status.Model; m == nil || (m.Model != "claude-opus-5.5" && m.Model != "gpt-4.1") {
			t.Fatalf("branch %s on %+v", r.Name, m)
		}
	}
	var all []string
	for len(events.Events) > 0 {
		all = append(all, <-events.Events)
	}
	joined := strings.Join(all, "\n")
	for _, want := range []string{"gpt-6.2-sol only through [responses]", "does not list model gemini-4-neon",
		"mai-code-2 but refused it to the factory (400: no model endpoints available given user constraints)"} {
		if !strings.Contains(joined, "Warning "+controller.ModelUnreachableReason) || !strings.Contains(joined, want) {
			t.Fatalf("missing ModelUnreachable %q in\n%s", want, joined)
		}
	}
	if strings.Contains(joined, copilotKey) {
		t.Fatal("an event carries the provider key")
	}

	// Dropping leaves one family: unmet, with the unreachable models named, and the item still finishes.
	one := newMM1(t, spreadWorkflow(false), copilotAt(f.URL, four[:2]...))
	one.ar.ModelPool = catalogPool(one.ar.ModelPool.(*modelselect.ProviderPool), catalogRegistry(nil))
	one.ar.Events = record.NewFakeRecorder(500)
	one.succeedAll(2)
	if got := drive(t, one.wi, one.ar, one.c, "item-1", reached("Done")); got.Status.Phase != "Done" {
		t.Fatalf("phase = %s", got.Status.Phase)
	}
	for _, r := range branchRuns(t, one.c) {
		m := r.Status.Model
		if m == nil || m.Family != "anthropic" || m.Diversity != factoryv1.DiversityUnmet || !strings.Contains(m.Reason, "unreachable through the proxy: github-copilot/gpt-6.2-sol (openai)") {
			t.Fatalf("one-family branch %s = %+v", r.Name, m)
		}
	}
}
