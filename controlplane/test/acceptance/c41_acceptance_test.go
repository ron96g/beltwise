// Acceptance tests for C41 — GitHub App credentials (ADR-0222). A fake GitHub verifies the App JWT against the App's
// public key and serves installation tokens; envtest proves the CRD rules and the resolvers.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/credential"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

var (
	c41KeyOnce sync.Once
	c41Key     *rsa.PrivateKey
	c41PEM     string
)

func c41AppKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	c41KeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		c41Key = k
		c41PEM = string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
	})
	return c41Key, c41PEM
}

// fakeClock is shared by the provider and the fake GitHub so expiry is deterministic.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time      { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) Add(d time.Duration) { c.mu.Lock(); c.now = c.now.Add(d); c.mu.Unlock() }

// fakeGitHubApp is a GitHub that only accepts installation tokens it minted for a JWT signed by the App's key.
type fakeGitHubApp struct {
	t        *testing.T
	pub      *rsa.PublicKey
	issuers  map[string]bool
	clock    *fakeClock
	slug     string
	repoInst map[string]string // owner/name → installation
	orgInst  map[string]string // owner → installation
	mintFail string            // a GitHub message to refuse minting with (403)
	mintWait time.Duration

	mints      atomic.Int32
	userCalls  atomic.Int32
	discovered []string

	mu      sync.Mutex
	tokens  map[string]time.Time // token → expiry
	seen    []string             // every path served with a valid token
	reviews []string             // posted review events
	prs     int
}

func newFakeGitHubApp(t *testing.T, clock *fakeClock) (*fakeGitHubApp, *httptest.Server) {
	key, _ := c41AppKey(t)
	f := &fakeGitHubApp{t: t, pub: &key.PublicKey, issuers: map[string]bool{"Iv23liC41": true, "6166786": true}, clock: clock,
		slug: "beltwise-app", repoInst: map[string]string{"o/r": "77"}, orgInst: map[string]string{}, tokens: map[string]time.Time{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	return f, srv
}

// verifyJWT checks the RS256 signature against the App's public key, the issuer and the ≤10 minute lifetime.
func (f *fakeGitHubApp) verifyJWT(r *http.Request) error {
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return fmt.Errorf("no bearer")
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return fmt.Errorf("not a JWT")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(f.pub, crypto.SHA256, sum[:], sig); err != nil {
		return fmt.Errorf("signature: %w", err)
	}
	var hdr struct{ Alg string }
	h, _ := base64.RawURLEncoding.DecodeString(parts[0])
	_ = json.Unmarshal(h, &hdr)
	var claims struct {
		Iat, Exp int64
		Iss      string
	}
	c, _ := base64.RawURLEncoding.DecodeString(parts[1])
	if err := json.Unmarshal(c, &claims); err != nil {
		return err
	}
	now := f.clock.Now().Unix()
	switch {
	case hdr.Alg != "RS256":
		return fmt.Errorf("alg %q", hdr.Alg)
	case !f.issuers[claims.Iss]:
		return fmt.Errorf("iss %q", claims.Iss)
	case claims.Exp-claims.Iat > 600, claims.Iat > now, claims.Exp <= now:
		return fmt.Errorf("bad lifetime iat=%d exp=%d now=%d", claims.Iat, claims.Exp, now)
	}
	return nil
}

func (f *fakeGitHubApp) serve(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	jsonOut := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	// App-authenticated endpoints (the JWT).
	if strings.HasPrefix(p, "/app") || strings.HasSuffix(p, "/installation") {
		if err := f.verifyJWT(r); err != nil {
			jsonOut(401, map[string]string{"message": "A JSON web token could not be decoded: " + err.Error()})
			return
		}
		switch {
		case p == "/app":
			jsonOut(200, map[string]string{"slug": f.slug})
		case strings.HasPrefix(p, "/repos/") && strings.HasSuffix(p, "/installation"):
			repo := strings.TrimSuffix(strings.TrimPrefix(p, "/repos/"), "/installation")
			f.mu.Lock()
			f.discovered = append(f.discovered, "repo:"+repo)
			f.mu.Unlock()
			if id, ok := f.repoInst[repo]; ok {
				jsonOut(200, map[string]any{"id": json.Number(id)})
				return
			}
			jsonOut(404, map[string]string{"message": "Not Found"})
		case strings.HasPrefix(p, "/orgs/"):
			org := strings.TrimSuffix(strings.TrimPrefix(p, "/orgs/"), "/installation")
			f.mu.Lock()
			f.discovered = append(f.discovered, "org:"+org)
			f.mu.Unlock()
			if id, ok := f.orgInst[org]; ok {
				jsonOut(200, map[string]any{"id": json.Number(id)})
				return
			}
			jsonOut(404, map[string]string{"message": "Not Found"})
		case strings.HasPrefix(p, "/app/installations/") && strings.HasSuffix(p, "/access_tokens") && r.Method == http.MethodPost:
			if f.mintFail != "" {
				jsonOut(403, map[string]string{"message": f.mintFail})
				return
			}
			time.Sleep(f.mintWait)
			n := f.mints.Add(1)
			inst := strings.TrimSuffix(strings.TrimPrefix(p, "/app/installations/"), "/access_tokens")
			token := fmt.Sprintf("ghs_c41minted%sx%04dxxxxxxxxxxxx", inst, n)
			exp := f.clock.Now().Add(time.Hour)
			f.mu.Lock()
			f.tokens[token] = exp
			f.mu.Unlock()
			jsonOut(201, map[string]any{"token": token, "expires_at": exp.UTC().Format(time.RFC3339)})
		default:
			jsonOut(404, map[string]string{"message": "Not Found"})
		}
		return
	}
	// Installation-token endpoints.
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	exp, ok := f.tokens[tok]
	f.mu.Unlock()
	if !ok || !f.clock.Now().Before(exp) {
		jsonOut(401, map[string]string{"message": "Bad credentials"})
		return
	}
	f.mu.Lock()
	f.seen = append(f.seen, r.Method+" "+p)
	f.mu.Unlock()
	switch {
	case p == "/user":
		f.userCalls.Add(1)
		jsonOut(403, map[string]string{"message": "Resource not accessible by integration"})
	case p == "/repos/o/r/issues" && r.Method == http.MethodGet:
		jsonOut(200, []map[string]any{{"number": 41, "title": "App-synced issue", "body": "b", "html_url": "https://github.com/o/r/issues/41", "updated_at": "2026-12-01T00:00:00Z"}})
	case p == "/repos/o/r/issues/41/comments":
		jsonOut(201, map[string]any{"id": 1})
	case p == "/repos/o/r/pulls" && r.Method == http.MethodPost:
		f.mu.Lock()
		f.prs++
		f.mu.Unlock()
		jsonOut(201, map[string]any{"number": 5, "html_url": "https://github.com/o/r/pull/5"})
	case p == "/repos/o/r/pulls/5":
		jsonOut(200, map[string]any{"number": 5, "user": map[string]string{"login": f.slug + "[bot]"}})
	case p == "/repos/o/r/pulls/5/reviews":
		var body struct{ Event string }
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.reviews = append(f.reviews, body.Event)
		f.mu.Unlock()
		jsonOut(200, map[string]any{"id": 9, "state": body.Event})
	default:
		jsonOut(404, map[string]string{"message": "Not Found"})
	}
}

func c41AppRef(issuer, installation string, keyRef secret.Ref) credential.Ref {
	app := &credential.GitHubAppRef{InstallationID: installation, PrivateKey: keyRef}
	if strings.HasPrefix(issuer, "Iv") {
		app.ClientID = issuer
	} else {
		app.AppID = issuer
	}
	return credential.Ref{Namespace: keyRef.Namespace, Type: credential.TypeGitHubApp, GitHubApp: app}
}

func c41Tokens(secrets secret.Resolver, base string, clock *fakeClock) (*credential.Registry, *credential.GitHubApp) {
	app := &credential.GitHubApp{Secrets: secrets, BaseURL: base, Now: clock.Now}
	reg := credential.NewRegistry()
	reg.Register(credential.TypeStatic, credential.Static{Secrets: secrets})
	reg.Register(credential.TypeGitHubApp, app)
	return reg, app
}

var c41KeyRef = secret.Ref{Namespace: "default", Name: "c41-app", Key: "private-key.pem"}

func c41Memory(t *testing.T) secret.Memory {
	_, pemKey := c41AppKey(t)
	return secret.Memory{"c41-app/private-key.pem": pemKey}
}

func c41EnsureSecret(t *testing.T, c client.Client, name string, data map[string]string) {
	t.Helper()
	_ = c.Delete(context.Background(), &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret",
		"metadata": map[string]any{"name": name, "namespace": "default"}}})
	createSecret(t, c, "default", name, data)
}

func c41CreateSource(t *testing.T, c client.Client, name string, conn *factoryv1.SourceConnection) {
	t.Helper()
	src := &factoryv1.Source{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name},
		Spec: factoryv1.SourceSpec{Type: "github", Connection: conn}}
	if err := c.Create(context.Background(), src); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
}

// AC-C41-1: a Source with auth githubApp (clientId or appId) syncs, comments, opens a PR and reviews against a fake
// GitHub with a token minted from the private key; the JWT verifies against the App's public key with the issuer.
func TestAC_C41_1_AppSourceSyncsAndPublishes(t *testing.T) {
	c := definitionClient(t)
	_, pemKey := c41AppKey(t)
	c41EnsureSecret(t, c, "c41-app", map[string]string{"private-key.pem": pemKey})
	clock := &fakeClock{now: time.Now()}
	fake, srv := newFakeGitHubApp(t, clock)
	tokens, _ := c41Tokens(&secret.K8sResolver{Reader: c}, srv.URL, clock)
	gh := &source.GitHub{BaseURL: srv.URL, Tokens: tokens, Identities: tokens}
	reg := source.NewRegistry()
	reg.Register("github", gh, gh)

	for _, tc := range []struct {
		name string
		app  factoryv1.GitHubAppAuth
	}{
		{"c41-app-client", factoryv1.GitHubAppAuth{ClientID: "Iv23liC41", InstallationID: "77"}},
		{"c41-app-id", factoryv1.GitHubAppAuth{AppID: "6166786", InstallationID: "77"}},
	} {
		app := tc.app
		app.PrivateKeySecretRef = factoryv1.SecretKeySelector{Name: "c41-app", Key: "private-key.pem"}
		c41CreateSource(t, c, tc.name, &factoryv1.SourceConnection{Repo: "o/r", Auth: &factoryv1.ForgeAuth{Type: "githubApp", GitHubApp: &app}})
		resolver := &source.K8sResolver{Client: c, Namespace: "default"}
		src, err := resolver.Resolve(context.Background(), tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if src.Connection.Credential.Type != credential.TypeGitHubApp || src.Connection.Credential.GitHubApp.PrivateKey.Name != "c41-app" {
			t.Fatalf("%s: credential = %+v", tc.name, src.Connection.Credential)
		}
		syncer := &source.Syncer{Client: c, Sources: resolver, Connectors: reg, Namespace: "default"}
		created, updated, err := syncer.Sync(context.Background(), tc.name)
		if err != nil || created+updated != 1 {
			t.Fatalf("%s: sync = %d/%d, %v", tc.name, created, updated, err)
		}
		if _, err := gh.PostComment(context.Background(), src, "41", "hello"); err != nil {
			t.Fatalf("%s: comment: %v", tc.name, err)
		}
		if _, err := gh.OpenDraftPR(context.Background(), src, source.PRRequest{Head: "factory/x", Title: "t", Draft: true}); err != nil {
			t.Fatalf("%s: pr: %v", tc.name, err)
		}
		if _, err := gh.PostReview(context.Background(), src, "5", source.ReviewRequest{Event: forge.ReviewEventComment, Body: "ok"}); err != nil {
			t.Fatalf("%s: review: %v", tc.name, err)
		}
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	want := []string{"GET /repos/o/r/issues", "POST /repos/o/r/issues/41/comments", "POST /repos/o/r/pulls", "POST /repos/o/r/pulls/5/reviews"}
	for _, w := range want {
		found := false
		for _, s := range fake.seen {
			found = found || s == w
		}
		if !found {
			t.Fatalf("fake GitHub never served %q with a minted token: %v", w, fake.seen)
		}
	}
	// One token per issuer (the cache), each from a JWT the fake verified against the App's public key.
	if n := fake.mints.Load(); n != 2 {
		t.Fatalf("mints = %d, want 2 (one per issuer)", n)
	}
}

// AC-C41-2: cached until 5 minutes before expiry, then re-minted; concurrent callers share one mint; never served
// past expiry.
func TestAC_C41_2_CacheRefreshAndSingleFlight(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	fake, srv := newFakeGitHubApp(t, clock)
	tokens, _ := c41Tokens(c41Memory(t), srv.URL, clock)
	ref := c41AppRef("Iv23liC41", "77", c41KeyRef)
	ctx := context.Background()

	fake.mintWait = 150 * time.Millisecond
	var wg sync.WaitGroup
	got := make([]string, 20)
	for i := range got {
		wg.Add(1)
		go func() { defer wg.Done(); got[i], _ = tokens.Token(ctx, ref) }()
	}
	wg.Wait()
	fake.mintWait = 0
	if n := fake.mints.Load(); n != 1 {
		t.Fatalf("concurrent callers minted %d times, want 1", n)
	}
	for _, g := range got {
		if g != got[0] || g == "" {
			t.Fatalf("callers got different tokens: %v", got)
		}
	}
	first := got[0]
	clock.Add(54 * time.Minute) // 6 minutes left: cached
	if tok, _ := tokens.Token(ctx, ref); tok != first || fake.mints.Load() != 1 {
		t.Fatalf("token re-minted too early")
	}
	clock.Add(2 * time.Minute) // 4 minutes left: refreshed
	second, err := tokens.Token(ctx, ref)
	if err != nil || second == first || fake.mints.Load() != 2 {
		t.Fatalf("token not refreshed 5 minutes before expiry: %v (mints %d)", err, fake.mints.Load())
	}
	// Past every expiry, a caller still gets a token the fake accepts (never an expired one).
	clock.Add(3 * time.Hour)
	third, _ := tokens.Token(ctx, ref)
	fake.mu.Lock()
	exp := fake.tokens[third]
	fake.mu.Unlock()
	if third == second || !clock.Now().Before(exp) {
		t.Fatalf("an expired token was served")
	}
}

// AC-C41-3: without installationId the installation is discovered from the repository, else the owner's org; an App
// not installed fails naming the App and the owner.
func TestAC_C41_3_InstallationDiscovery(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	fake, srv := newFakeGitHubApp(t, clock)
	fake.orgInst["acme"] = "88"
	tokens, _ := c41Tokens(c41Memory(t), srv.URL, clock)
	ctx := context.Background()

	repoTok, err := tokens.Token(ctx, c41AppRef("Iv23liC41", "", c41KeyRef).For("", "o/r"))
	if err != nil || !strings.Contains(repoTok, "minted77") {
		t.Fatalf("repo discovery: %q, %v", repoTok, err)
	}
	orgTok, err := tokens.Token(ctx, c41AppRef("Iv23liC41", "", c41KeyRef).For("", "acme/svc"))
	if err != nil || !strings.Contains(orgTok, "minted88") {
		t.Fatalf("org discovery: %q, %v", orgTok, err)
	}
	// Cached: a second call does not discover again.
	before := len(fake.discovered)
	_, _ = tokens.Token(ctx, c41AppRef("Iv23liC41", "", c41KeyRef).For("", "o/r"))
	if len(fake.discovered) != before {
		t.Fatalf("installation discovered again: %v", fake.discovered)
	}
	_, err = tokens.Token(ctx, c41AppRef("Iv23liC41", "", c41KeyRef).For("", "stranger/repo"))
	if err == nil || !strings.Contains(err.Error(), "Iv23liC41") || !strings.Contains(err.Error(), "not installed") || !strings.Contains(err.Error(), "stranger") {
		t.Fatalf("not-installed error = %v", err)
	}
}

// AC-C41-4: a repository with git.auth githubApp is cloned and its branch pushed with the minted token through the
// credential helper; the token and the key never appear in an argument, the workspace, an error or a resource.
func TestAC_C41_4_CloneAndPushWithAppToken(t *testing.T) {
	c := definitionClient(t)
	_, pemKey := c41AppKey(t)
	c41EnsureSecret(t, c, "c41-app", map[string]string{"private-key.pem": pemKey})
	clock := &fakeClock{now: time.Now()}
	fake, srv := newFakeGitHubApp(t, clock)
	tokens, _ := c41Tokens(&secret.K8sResolver{Reader: c}, srv.URL, clock)
	ctx := context.Background()

	// A bare remote at …/o/r.git so the installation is discovered from the url's owner/name.
	root := t.TempDir()
	work := filepath.Join(root, "work")
	gitRun(t, "", "init", "-q", "-b", "main", work)
	gitRun(t, work, "-c", "user.email=a@b", "-c", "user.name=a", "commit", "-q", "--allow-empty", "-m", "init")
	remote := filepath.Join(root, "o", "r.git")
	gitRun(t, "", "clone", "-q", "--bare", work, remote)
	url := "file://" + remote

	repoCR := &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "c41-private"},
		Spec: factoryv1.RepositorySpec{Git: &factoryv1.RepositoryGit{URL: url, Auth: &factoryv1.ForgeAuth{Type: "githubApp",
			GitHubApp: &factoryv1.GitHubAppAuth{ClientID: "Iv23liC41", PrivateKeySecretRef: factoryv1.SecretKeySelector{Name: "c41-app", Key: "private-key.pem"}}}}}}
	if err := c.Create(ctx, repoCR); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
	repos := &repository.K8sResolver{Client: c, Namespace: "default"}
	repo, err := repos.Resolve(ctx, "c41-private")
	if err != nil {
		t.Fatal(err)
	}
	if repo.GitCredential.Repo != "o/r" {
		t.Fatalf("credential target = %q, want o/r", repo.GitCredential.Repo)
	}

	p := &workspace.GitPreparer{Root: t.TempDir(), Tokens: tokens}
	prepared, err := p.Prepare(ctx, workspace.Request{Namespace: "default", WorkItem: "c41-item", Repository: repo})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if fake.mints.Load() != 1 {
		t.Fatalf("mints = %d, want 1 (the clone minted)", fake.mints.Load())
	}
	fake.mu.Lock()
	var minted string
	for tok := range fake.tokens {
		minted = tok
	}
	fake.mu.Unlock()

	// The credential helper git uses for an https remote answers with the minted token as the x-access-token password.
	env, err := workspace.CredentialEnv(ctx, tokens, repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range env[1:] {
		if strings.Contains(e, minted) {
			t.Fatalf("the token reached git config, not only the helper's environment: %q", e)
		}
	}
	cmd := gitCredentialFill(t, prepared.Path, env)
	if !strings.Contains(cmd, "username=x-access-token") || !strings.Contains(cmd, "password="+minted) {
		t.Fatalf("credential helper did not answer with the minted token: %q", cmd)
	}

	// The factory branch is pushed with the same (cached) credential.
	mirrorRoot := t.TempDir()
	mirror := filepath.Join(mirrorRoot, "mirror.git")
	gitRun(t, "", "init", "--bare", "-q", mirror)
	head := strings.TrimSpace(gitRun(t, work, "rev-parse", "HEAD"))
	gitRun(t, work, "push", "-q", mirror, "HEAD:refs/heads/x")
	pusher := &workspace.BranchPusher{MirrorRoot: mirrorRoot, Repositories: repos, Tokens: tokens}
	if err := pusher.PushBranch(ctx, "c41-private", head, "factory/c41-item"); err != nil {
		t.Fatalf("push: %v", err)
	}
	if fake.mints.Load() != 1 {
		t.Fatalf("the push minted again instead of reusing the cached token")
	}
	if got := strings.TrimSpace(gitRun(t, "", "--git-dir", remote, "rev-parse", "refs/heads/factory/c41-item")); got != head {
		t.Fatalf("factory branch = %q, want %q", got, head)
	}

	// No token or key in the workspace, the resource or the credential's description.
	_ = filepath.Walk(prepared.Path, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), minted) || strings.Contains(string(b), "PRIVATE KEY") {
			t.Fatalf("secret material in workspace file %s", path)
		}
		return nil
	})
	var got factoryv1.Repository
	_ = c.Get(ctx, client.ObjectKey{Namespace: "default", Name: "c41-private"}, &got)
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), minted) || strings.Contains(string(raw), "PRIVATE KEY") || strings.Contains(repo.GitCredential.String(), minted) {
		t.Fatal("secret material in the Repository resource or the credential's name")
	}
}

func gitCredentialFill(t *testing.T, dir string, env []string) string {
	t.Helper()
	// The same scrubbed environment gitx runs with, plus the credential environment.
	cmd := exec.Command("git", "credential", "fill")
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_TERMINAL_PROMPT=0"}, env...)
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=o/r.git\n\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git credential fill: %v", err)
	}
	return string(out)
}

// AC-C41-5: the CRDs refuse secretRef with auth, a githubApp with neither/both of clientId/appId or without
// privateKeySecretRef; a plain secretRef keeps working as a static token.
func TestAC_C41_5_CRDRulesAndStaticStillWorks(t *testing.T) {
	c := definitionClient(t)
	key := map[string]any{"name": "k", "key": "pem"}
	bad := map[string]map[string]any{
		"both-secretref-and-auth": {"secretRef": map[string]any{"name": "t", "key": "token"}, "auth": map[string]any{"type": "githubApp", "githubApp": map[string]any{"clientId": "Iv1", "privateKeySecretRef": key}}},
		"neither-id":              {"auth": map[string]any{"type": "githubApp", "githubApp": map[string]any{"privateKeySecretRef": key}}},
		"both-ids":                {"auth": map[string]any{"type": "githubApp", "githubApp": map[string]any{"clientId": "Iv1", "appId": "1", "privateKeySecretRef": key}}},
		"no-private-key":          {"auth": map[string]any{"type": "githubApp", "githubApp": map[string]any{"clientId": "Iv1"}}},
		"no-githubapp":            {"auth": map[string]any{"type": "githubApp"}},
	}
	for name, auth := range bad {
		for _, kind := range []string{"Source", "Repository"} {
			spec := map[string]any{"type": "github", "connection": withRepo(auth, "repo", "o/r")}
			if kind == "Repository" {
				spec = map[string]any{"git": withRepo(auth, "url", "https://github.com/o/r.git")}
			}
			u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "factory.ai-dlc.io/v1alpha1", "kind": kind,
				"metadata": map[string]any{"name": "c41-bad-" + name, "namespace": "default"}, "spec": spec}}
			if err := c.Create(context.Background(), u); !apierrors.IsInvalid(err) {
				t.Fatalf("%s %s: err = %v, want Invalid", kind, name, err)
			}
		}
	}

	// A static secretRef resolves and authenticates as before.
	c41EnsureSecret(t, c, "c41-static", map[string]string{"token": "s3cr3t-static"})
	c41CreateSource(t, c, "c41-static", &factoryv1.SourceConnection{Repo: "o/r", SecretRef: &factoryv1.SecretKeySelector{Name: "c41-static", Key: "token"}})
	src, err := (&source.K8sResolver{Client: c, Namespace: "default"}).Resolve(context.Background(), "c41-static")
	if err != nil || src.Connection.Credential.Type != "" || src.Connection.Credential.Static.Name != "c41-static" {
		t.Fatalf("static credential = %+v, %v", src.Connection.Credential, err)
	}
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		_, _ = io.WriteString(w, "[]")
	}))
	defer srv.Close()
	tokens, _ := c41Tokens(&secret.K8sResolver{Reader: c}, srv.URL, &fakeClock{now: time.Now()})
	if _, err := (&source.GitHub{BaseURL: srv.URL, Tokens: tokens}).Fetch(context.Background(), src); err != nil || auth != "Bearer s3cr3t-static" {
		t.Fatalf("static fetch: auth=%q err=%v", auth, err)
	}
}

func withRepo(m map[string]any, k, v string) map[string]any {
	out := deepCopyMap(m)
	out[k] = v
	return out
}

// AC-C41-6: a mint failure surfaces GitHub's message on the sync and the publication, and the publication error is
// transient for the outbox (retried, never recorded as delivered).
func TestAC_C41_6_MintFailureIsReadableAndTransient(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	fake, srv := newFakeGitHubApp(t, clock)
	fake.mintFail = "This installation has been suspended"
	tokens, _ := c41Tokens(c41Memory(t), srv.URL, clock)
	gh := &source.GitHub{BaseURL: srv.URL, Tokens: tokens}
	src := source.Source{Name: "app", Type: "github", Connection: source.Connection{Repo: "o/r", Credential: c41AppRef("Iv23liC41", "77", c41KeyRef)}}

	if _, err := gh.Fetch(context.Background(), src); err == nil || !strings.Contains(err.Error(), "This installation has been suspended") {
		t.Fatalf("fetch error = %v", err)
	}
	_, err := gh.PostComment(context.Background(), src, "41", "x")
	if err == nil || !strings.Contains(err.Error(), "This installation has been suspended") || outbox.IsPermanent(err) {
		t.Fatalf("publication error = %v (permanent %v)", err, outbox.IsPermanent(err))
	}
	// A bad key is named (never its content).
	badTokens, _ := c41Tokens(secret.Memory{"c41-app/private-key.pem": "not a key"}, srv.URL, clock)
	_, err = (&source.GitHub{BaseURL: srv.URL, Tokens: badTokens}).Fetch(context.Background(), src)
	if err == nil || !strings.Contains(err.Error(), "private key") || strings.Contains(err.Error(), "not a key") {
		t.Fatalf("bad key error = %v", err)
	}
}

// AC-C41-7: with an App credential, a verdict review on a PR opened by <slug>[bot] is posted as a comment stating the
// verdict; the identity comes from GET /app, never GET /user.
func TestAC_C41_7_OwnPullRequestIdentityFromApp(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	fake, srv := newFakeGitHubApp(t, clock)
	tokens, _ := c41Tokens(c41Memory(t), srv.URL, clock)
	ref := c41AppRef("Iv23liC41", "77", c41KeyRef)
	if id, err := tokens.Identity(context.Background(), ref); err != nil || id != "beltwise-app[bot]" {
		t.Fatalf("identity = %q, %v", id, err)
	}
	gh := &source.GitHub{BaseURL: srv.URL, Tokens: tokens, Identities: tokens}
	src := source.Source{Name: "app", Type: "github-pr", Connection: source.Connection{Repo: "o/r", Credential: ref}}
	res, err := gh.PostReview(context.Background(), src, "5", source.ReviewRequest{Event: forge.ReviewEventApprove, Body: "Looks good."})
	if err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	reviews := append([]string(nil), fake.reviews...)
	fake.mu.Unlock()
	if len(reviews) != 1 || reviews[0] != "COMMENT" || !strings.Contains(string(res), "own-pull-request") {
		t.Fatalf("reviews = %v, result = %s", reviews, res)
	}
	if fake.userCalls.Load() != 0 {
		t.Fatalf("GET /user called %d times", fake.userCalls.Load())
	}
}

// AC-C41-8: the resource browser shows auth.type and the App identifiers, never the key, and cannot browse Secrets.
func TestAC_C41_8_ResourceBrowserShowsAuthNeverKey(t *testing.T) {
	c := definitionClient(t)
	_, pemKey := c41AppKey(t)
	c41EnsureSecret(t, c, "c41-app", map[string]string{"private-key.pem": pemKey})
	app := factoryv1.GitHubAppAuth{ClientID: "Iv23liC41", InstallationID: "77", PrivateKeySecretRef: factoryv1.SecretKeySelector{Name: "c41-app", Key: "private-key.pem"}}
	c41CreateSource(t, c, "c41-browse", &factoryv1.SourceConnection{Repo: "o/r", Auth: &factoryv1.ForgeAuth{Type: "githubApp", GitHubApp: &app}})
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	code, body := uiGet(t, base, "/api/v1/resources/sources/c41-browse")
	if code != http.StatusOK {
		t.Fatalf("GET source = %d", code)
	}
	s := string(body)
	for _, want := range []string{"githubApp", "Iv23liC41", "77", "c41-app"} {
		if !strings.Contains(s, want) {
			t.Fatalf("browser omits %q: %s", want, s)
		}
	}
	if strings.Contains(s, "PRIVATE KEY") || strings.Contains(s, strings.Split(pemKey, "\n")[1]) {
		t.Fatal("the private key reached the resource browser")
	}
	if code, _ := uiGet(t, base, "/api/v1/resources/secrets"); code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/resources/secrets = %d, want 404", code)
	}
}

// AC-C41-9: a Repository's App credential uses the API of its git host — a GitHub Enterprise Server remote mints at
// https://<host>/api/v3, github.com at api.github.com — never the default --github-api.
func TestAC_C41_9_RepositoryAppUsesItsHostsAPI(t *testing.T) {
	c := definitionClient(t)
	_, pemKey := c41AppKey(t)
	c41EnsureSecret(t, c, "c41-app", map[string]string{"private-key.pem": pemKey})
	clock := &fakeClock{now: time.Now()}
	fake, _ := newFakeGitHubApp(t, clock)
	ghes := httptest.NewTLSServer(http.StripPrefix("/api/v3", http.HandlerFunc(fake.serve)))
	t.Cleanup(ghes.Close)
	host := strings.TrimPrefix(ghes.URL, "https://")
	ctx := context.Background()

	app := &factoryv1.GitHubAppAuth{ClientID: "Iv23liC41", PrivateKeySecretRef: factoryv1.SecretKeySelector{Name: "c41-app", Key: "private-key.pem"}}
	for name, url := range map[string]string{"c41-ghes": "https://" + host + "/o/r.git", "c41-dotcom": "https://github.com/o/r.git"} {
		cr := &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name},
			Spec: factoryv1.RepositorySpec{Git: &factoryv1.RepositoryGit{URL: url, Auth: &factoryv1.ForgeAuth{Type: "githubApp", GitHubApp: app}}}}
		if err := c.Create(ctx, cr); err != nil && !apierrors.IsAlreadyExists(err) {
			t.Fatal(err)
		}
	}
	repos := &repository.K8sResolver{Client: c, Namespace: "default"}
	dotcom, _ := repos.Resolve(ctx, "c41-dotcom")
	if dotcom.GitCredential.APIBase != "https://api.github.com" {
		t.Fatalf("github.com api base = %q", dotcom.GitCredential.APIBase)
	}
	repo, err := repos.Resolve(ctx, "c41-ghes")
	if err != nil || repo.GitCredential.APIBase != "https://"+host+"/api/v3" {
		t.Fatalf("GHES api base = %q, %v", repo.GitCredential.APIBase, err)
	}
	// The provider's default points elsewhere; the mint must reach the GHES host.
	provider := &credential.GitHubApp{Secrets: &secret.K8sResolver{Reader: c}, BaseURL: "http://default.invalid", Client: ghes.Client(), Now: clock.Now}
	tokens := credential.NewRegistry()
	tokens.Register(credential.TypeGitHubApp, provider)
	env, err := workspace.CredentialEnv(ctx, tokens, repo)
	if err != nil || fake.mints.Load() != 1 || !strings.HasPrefix(env[0], "FACTORY_GIT_TOKEN=ghs_c41minted77") {
		t.Fatalf("GHES mint: mints=%d err=%v", fake.mints.Load(), err)
	}
}

// AC-C41-10: the GitLab connector and the GitLab repository host refuse a non-static credential with a readable,
// permanent error and never mint (GitLab has no App credential).
func TestAC_C41_10_GitLabRefusesAppCredential(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) }))
	defer srv.Close()
	clock := &fakeClock{now: time.Now()}
	tokens, _ := c41Tokens(c41Memory(t), srv.URL, clock)
	gl := &source.GitLab{BaseURL: srv.URL + "/api/v4", Tokens: tokens}
	appRef := c41AppRef("Iv23liC41", "77", c41KeyRef)

	src := source.Source{Name: "gl-app", Type: "gitlab", Connection: source.Connection{Repo: "grp/app", Credential: appRef}}
	_, err := source.GitLabIssues{GitLab: gl}.Fetch(context.Background(), src)
	if err == nil || !strings.Contains(err.Error(), `credential type "githubApp" is not supported for GitLab`) {
		t.Fatalf("fetch error = %v", err)
	}
	// Through the repository host: an issue item's merge request on a GitLab repository with an App credential.
	host := source.GitLabHost{APIBase: srv.URL + "/api/v4"}
	tgt, ok := host.Target(repository.Repository{Name: "app", GitURL: srv.URL + "/grp/app.git", GitCredential: appRef})
	if !ok {
		t.Fatal("GitLab host did not recognize its remote")
	}
	_, err = source.GitLabMergeRequests{GitLab: gl}.OpenDraftPR(context.Background(), tgt, source.PRRequest{Head: "factory/x", Title: "t"})
	if err == nil || !strings.Contains(err.Error(), "not supported for GitLab") || !outbox.IsPermanent(err) {
		t.Fatalf("open MR error = %v (permanent %v)", err, outbox.IsPermanent(err))
	}
	if calls.Load() != 0 {
		t.Fatalf("GitLab/GitHub contacted %d times", calls.Load())
	}
}
