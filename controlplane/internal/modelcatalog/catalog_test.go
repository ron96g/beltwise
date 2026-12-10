package modelcatalog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
)

type countingCatalog struct {
	n   atomic.Int32
	err error
}

func (c *countingCatalog) APIs(context.Context, modelprovider.ModelProvider) (map[string][]API, error) {
	c.n.Add(1)
	time.Sleep(10 * time.Millisecond)
	return map[string][]API{"m": {ChatCompletions}}, c.err
}

func TestRegistryCachesAndExpires(t *testing.T) {
	cat := &countingCatalog{}
	now := time.Unix(0, 0)
	r := &Registry{Catalogs: map[string]Catalog{"c": cat}, Now: func() time.Time { return now }}
	p := modelprovider.ModelProvider{Name: "p", Catalog: "c", BaseURL: "u"}
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = r.APIs(context.Background(), p) }()
	}
	wg.Wait()
	if cat.n.Load() != 1 {
		t.Fatalf("single flight: %d calls", cat.n.Load())
	}
	now = now.Add(DefaultTTL - time.Second)
	_, _ = r.APIs(context.Background(), p)
	if cat.n.Load() != 1 {
		t.Fatal("asked again within the TTL")
	}
	p.BaseURL = "v"
	_, _ = r.APIs(context.Background(), p)
	if cat.n.Load() != 2 {
		t.Fatal("a changed provider was not asked again")
	}
	now = now.Add(DefaultTTL)
	_, _ = r.APIs(context.Background(), p)
	if cat.n.Load() != 3 {
		t.Fatal("not asked again after the TTL")
	}
}

func TestRegistryCachesErrorsBriefly(t *testing.T) {
	cat := &countingCatalog{err: errors.New("down")}
	now := time.Unix(0, 0)
	r := &Registry{Catalogs: map[string]Catalog{"c": cat}, Now: func() time.Time { return now }}
	p := modelprovider.ModelProvider{Name: "p", Catalog: "c"}
	for range 3 {
		if _, err := r.APIs(context.Background(), p); err == nil {
			t.Fatal("error lost")
		}
	}
	if cat.n.Load() != 1 {
		t.Fatalf("error not cached: %d", cat.n.Load())
	}
	now = now.Add(DefaultErrorTTL + time.Second)
	_, _ = r.APIs(context.Background(), p)
	if cat.n.Load() != 2 {
		t.Fatal("error cached past the error TTL")
	}
}

func TestRegistryNoAndUnregisteredCatalog(t *testing.T) {
	r := &Registry{}
	if _, err := r.APIs(context.Background(), modelprovider.ModelProvider{Name: "p"}); !errors.Is(err, ErrNoCatalog) {
		t.Fatalf("no catalog = %v", err)
	}
	_, err := r.APIs(context.Background(), modelprovider.ModelProvider{Name: "p", Catalog: "nope"})
	if !errors.Is(err, ErrUnregistered) || errors.Is(err, ErrNoCatalog) {
		t.Fatalf("unregistered = %v", err)
	}
	if err := r.Probe(context.Background(), modelprovider.ModelProvider{Name: "p", Catalog: "nope"}, "m", ChatCompletions); err != nil {
		t.Fatalf("probe without prober = %v", err)
	}
}

func TestCopilotNullEndpointsAreChatCompletions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1","supported_endpoints":null},{"id":"x","supported_endpoints":["/responses"]}]}`))
	}))
	defer srv.Close()
	apis, err := (&Copilot{}).APIs(context.Background(), modelprovider.ModelProvider{Name: "p", BaseURL: srv.URL})
	if err != nil || !slices.Equal(apis["gpt-4.1"], []API{ChatCompletions}) || !slices.Equal(apis["x"], []API{Responses}) {
		t.Fatalf("apis = %v, %v", apis, err)
	}
}

func TestCopilotProbeClassification(t *testing.T) {
	cases := []struct {
		status      int
		body        string
		unreachable bool
	}{
		{403, "forbidden", true},
		{404, "not found", true},
		{400, `{"error":{"code":"model_not_supported"}}`, true},
		{400, `{"error":{"code":"model_not_available_for_integrator"}}`, true},
		{400, `{"error":{"code":"unsupported_api_for_model"}}`, true},
		{400, "no model endpoints available given user constraints", true},
		{400, `{"error":{"code":"unsupported_parameter","message":"use max_completion_tokens"}}`, false},
		{422, `{"error":{"code":"model_not_supported"}}`, false},
		{401, "bad token", false},
		{429, "slow down", false},
		{503, "down", false},
	}
	for _, c := range cases {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		}))
		err := (&Copilot{}).Probe(context.Background(), modelprovider.ModelProvider{Name: "p", BaseURL: srv.URL}, "m", ChatCompletions)
		srv.Close()
		var u *Unreachable
		if err == nil || errors.As(err, &u) != c.unreachable {
			t.Errorf("%d %s: err = %v, want unreachable=%v", c.status, c.body, err, c.unreachable)
		}
	}
}
