package credential

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// fakeApp serves discovery and minting; behaviour is switched per test.
type fakeApp struct {
	mints      atomic.Int32
	discovers  atomic.Int32
	installID  atomic.Value // string
	ttl        time.Duration
	mintGate   chan struct{}
	mintStatus atomic.Int32
	mintMsg    string
}

func (f *fakeApp) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/installation"):
		f.discovers.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": json.Number(f.installID.Load().(string))})
	case strings.HasSuffix(r.URL.Path, "/access_tokens"):
		if f.mintGate != nil {
			<-f.mintGate
		}
		if s := f.mintStatus.Load(); s != 0 {
			w.WriteHeader(int(s))
			_ = json.NewEncoder(w).Encode(map[string]string{"message": f.mintMsg})
			return
		}
		n := f.mints.Add(1)
		inst := strings.Split(r.URL.Path, "/")[3]
		_ = json.NewEncoder(w).Encode(map[string]any{"token": fmt.Sprintf("ghs_unit%s_%d", inst, n), "expires_at": time.Now().Add(f.ttl).UTC().Format(time.RFC3339)})
	default:
		w.WriteHeader(404)
	}
}

func newUnitApp(t *testing.T) (*fakeApp, *GitHubApp, Ref) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
	f := &fakeApp{ttl: time.Hour}
	f.installID.Store("1")
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	app := &GitHubApp{Secrets: secret.Memory{"k/pem": pemKey}, BaseURL: srv.URL}
	ref := Ref{Type: TypeGitHubApp, Repo: "o/r", GitHubApp: &GitHubAppRef{ClientID: "Iv1", PrivateKey: secret.Ref{Name: "k", Key: "pem"}}}
	return f, app, ref
}

// Cancelling the caller that started a shared mint does not fail the callers waiting on it.
func TestSharedMintSurvivesFirstCallerCancel(t *testing.T) {
	f, app, ref := newUnitApp(t)
	if _, err := app.Token(context.Background(), ref); err != nil { // discovery done, token cached
		t.Fatal(err)
	}
	app.tokens = nil
	f.mintGate = make(chan struct{})
	first, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	errs := make([]error, 5)
	wg.Add(1)
	go func() { defer wg.Done(); _, errs[0] = app.Token(first, ref) }()
	time.Sleep(50 * time.Millisecond)
	for i := 1; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, errs[i] = app.Token(context.Background(), ref) }()
	}
	time.Sleep(50 * time.Millisecond)
	cancel()
	time.Sleep(20 * time.Millisecond)
	close(f.mintGate)
	wg.Wait()
	for i := 1; i < 5; i++ {
		if errs[i] != nil {
			t.Fatalf("waiting caller %d failed after the first caller cancelled: %v", i, errs[i])
		}
	}
	if f.mints.Load() != 2 {
		t.Fatalf("mints = %d, want 2 (initial + one shared)", f.mints.Load())
	}
}

// A mint refused with 404 drops a discovered installation, so the next call rediscovers it; a configured one is kept.
func TestRediscoversAfterMintNotFound(t *testing.T) {
	f, app, ref := newUnitApp(t)
	if tok, err := app.Token(context.Background(), ref); err != nil || !strings.Contains(tok, "unit1_") {
		t.Fatalf("%q %v", tok, err)
	}
	app.tokens = nil
	f.mintStatus.Store(404)
	f.mintMsg = "Not Found"
	if _, err := app.Token(context.Background(), ref); err == nil {
		t.Fatal("want mint error")
	}
	f.mintStatus.Store(0)
	f.installID.Store("2")
	tok, err := app.Token(context.Background(), ref)
	if err != nil || !strings.Contains(tok, "unit2_") || f.discovers.Load() != 2 {
		t.Fatalf("not rediscovered: %q %v (discoveries %d)", tok, err, f.discovers.Load())
	}

	// A configured installationId is never dropped or rediscovered.
	configured := ref
	configured.GitHubApp = &GitHubAppRef{ClientID: "Iv1", InstallationID: "9", PrivateKey: ref.GitHubApp.PrivateKey}
	f.mintStatus.Store(401)
	_, _ = app.Token(context.Background(), configured)
	f.mintStatus.Store(0)
	if tok, _ := app.Token(context.Background(), configured); !strings.Contains(tok, "unit9_") || f.discovers.Load() != 2 {
		t.Fatalf("configured installation changed: %q", tok)
	}
}

// A token returned already inside the refresh window is handed out once, never reused.
func TestTokenInsideRefreshWindowIsNotReused(t *testing.T) {
	f, app, ref := newUnitApp(t)
	f.ttl = 3 * time.Minute
	a, err := app.Token(context.Background(), ref)
	if err != nil || a == "" {
		t.Fatal(err)
	}
	b, _ := app.Token(context.Background(), ref)
	if a == b || f.mints.Load() != 2 {
		t.Fatalf("short-lived token reused: %q %q", a, b)
	}
}

// GitHub's error text is redacted in mint errors.
func TestMintErrorIsRedacted(t *testing.T) {
	f, app, ref := newUnitApp(t)
	ref.GitHubApp.InstallationID = "1"
	f.mintStatus.Store(403)
	f.mintMsg = "suspended; token ghs_abcdefghijklmnopqrstuvwxyz leaked"
	_, err := app.Token(context.Background(), ref)
	if err == nil || !strings.Contains(err.Error(), "suspended") || strings.Contains(err.Error(), "ghs_abcdefghij") {
		t.Fatalf("error = %v", err)
	}
}

func TestAPIBaseFromURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/o/r.git":     "https://api.github.com",
		"git@github.com:o/r.git":         "https://api.github.com",
		"https://ghe.example/o/r.git":    "https://ghe.example/api/v3",
		"https://ghe.example:8443/o/r":   "https://ghe.example:8443/api/v3",
		"ssh://git@ghe.example:2222/o/r": "https://ghe.example/api/v3",
		"git@ghe.example:o/r.git":        "https://ghe.example/api/v3",
		"file:///tmp/o/r.git":            "",
		"/srv/o/r":                       "",
	} {
		if got := APIBaseFromURL(in); got != want {
			t.Errorf("APIBaseFromURL(%q) = %q, want %q", in, got, want)
		}
	}
}
