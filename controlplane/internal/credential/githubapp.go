package credential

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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// refreshBefore is how long before expires_at a cached installation token is replaced (ADR-0222 §2).
const refreshBefore = 5 * time.Minute

// sharedCallTimeout bounds a mint or a discovery shared by several callers: it runs detached from the first caller's
// context, so one caller's cancellation never fails the others.
const sharedCallTimeout = 30 * time.Second

// maxGitHubResponse bounds a GitHub App API response (untrusted input).
const maxGitHubResponse = 1 << 20

// GitHubApp mints GitHub App installation tokens: an RS256 JWT signed with the App's private key is exchanged through
// `POST /app/installations/{id}/access_tokens`. Tokens are cached per (API base, issuer, installation) until 5 minutes
// before they expire; concurrent callers share one mint. The installation, when not configured, is discovered from the
// repository or its owner and cached.
type GitHubApp struct {
	// Secrets reads the private key (rule 16).
	Secrets secret.Resolver
	// BaseURL is the default GitHub API (`--github-api`); a Ref's APIBase overrides it.
	BaseURL string
	// Client is the HTTP client; nil means http.DefaultClient.
	Client *http.Client
	// Now is the clock; nil means time.Now.
	Now func() time.Time

	mu            sync.Mutex
	tokens        map[string]cachedToken
	installations map[string]string
	identities    map[string]string
	group         singleflight.Group
}

type cachedToken struct {
	token     string
	expiresAt time.Time
}

func (g *GitHubApp) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *GitHubApp) client() *http.Client {
	if g.Client != nil {
		return g.Client
	}
	return http.DefaultClient
}

func (g *GitHubApp) base(ref Ref) string {
	if ref.APIBase != "" {
		return strings.TrimRight(ref.APIBase, "/")
	}
	if g.BaseURL != "" {
		return strings.TrimRight(g.BaseURL, "/")
	}
	return "https://api.github.com"
}

func appOf(ref Ref) (GitHubAppRef, error) {
	if ref.GitHubApp == nil {
		return GitHubAppRef{}, errors.New("githubApp credential has no githubApp settings")
	}
	a := *ref.GitHubApp
	if a.Issuer() == "" {
		return GitHubAppRef{}, errors.New("githubApp credential needs a clientId or an appId")
	}
	return a, nil
}

// Token returns a valid installation token for ref, minting one when the cache has none fresh enough.
func (g *GitHubApp) Token(ctx context.Context, ref Ref) (string, error) {
	app, err := appOf(ref)
	if err != nil {
		return "", err
	}
	base := g.base(ref)
	installation, discoveryKey, err := g.installation(ctx, base, app, ref.Repo)
	if err != nil {
		return "", err
	}
	key := base + "|" + app.Issuer() + "|" + installation
	if t, ok := g.cached(key); ok {
		return t, nil
	}
	v, err, _ := g.group.Do("token|"+key, func() (any, error) {
		if t, ok := g.cached(key); ok {
			return t, nil
		}
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedCallTimeout)
		defer cancel()
		t, status, err := g.mint(sctx, base, app, installation, key)
		if err != nil && discoveryKey != "" && (status == http.StatusNotFound || status == http.StatusUnauthorized) {
			// A discovered installation may have been removed or replaced: rediscover on the next call. A configured
			// installationId is the operator's and is kept.
			g.mu.Lock()
			delete(g.installations, discoveryKey)
			g.mu.Unlock()
		}
		return t, err
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func (g *GitHubApp) cached(key string) (string, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c, ok := g.tokens[key]
	if !ok || !g.now().Before(c.expiresAt.Add(-refreshBefore)) {
		return "", false
	}
	return c.token, true
}

func (g *GitHubApp) mint(ctx context.Context, base string, app GitHubAppRef, installation, key string) (string, int, error) {
	jwt, err := g.jwt(ctx, app)
	if err != nil {
		return "", 0, err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	path := "/app/installations/" + url.PathEscape(installation) + "/access_tokens"
	if status, err := g.call(ctx, http.MethodPost, base+path, jwt, &out); err != nil {
		return "", status, fmt.Errorf("github app %s: mint installation token for installation %s: %w", app.Issuer(), installation, err)
	}
	if out.Token == "" {
		return "", 0, fmt.Errorf("github app %s: installation %s returned no token", app.Issuer(), installation)
	}
	if out.ExpiresAt.IsZero() {
		out.ExpiresAt = g.now().Add(time.Hour)
	}
	g.mu.Lock()
	if g.tokens == nil {
		g.tokens = map[string]cachedToken{}
	}
	// A token returned already inside the refresh window is still handed to this caller (it is valid), but cached()
	// never serves it again: the next call mints a fresh one.
	g.tokens[key] = cachedToken{token: out.Token, expiresAt: out.ExpiresAt}
	g.mu.Unlock()
	return out.Token, 0, nil
}

// installation is the configured installation, else the one discovered for repo (`owner/name`) or its owner; the
// discovery cache key is returned for a discovered one ("" for a configured one).
func (g *GitHubApp) installation(ctx context.Context, base string, app GitHubAppRef, repo string) (string, string, error) {
	if app.InstallationID != "" {
		return app.InstallationID, "", nil
	}
	owner, _, _ := strings.Cut(repo, "/")
	if owner == "" {
		return "", "", fmt.Errorf("github app %s: no installationId and no repository to discover it from", app.Issuer())
	}
	key := base + "|" + app.Issuer() + "|" + repo
	g.mu.Lock()
	id, ok := g.installations[key]
	g.mu.Unlock()
	if ok {
		return id, key, nil
	}
	v, err, _ := g.group.Do("installation|"+key, func() (any, error) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedCallTimeout)
		defer cancel()
		jwt, err := g.jwt(ctx, app)
		if err != nil {
			return "", err
		}
		var out struct {
			ID json.Number `json:"id"`
		}
		paths := []string{"/orgs/" + url.PathEscape(owner) + "/installation"}
		if strings.Contains(repo, "/") {
			paths = append([]string{"/repos/" + repo + "/installation"}, paths...)
		}
		for _, p := range paths {
			status, err := g.call(ctx, http.MethodGet, base+p, jwt, &out)
			if err == nil && out.ID != "" {
				g.mu.Lock()
				if g.installations == nil {
					g.installations = map[string]string{}
				}
				g.installations[key] = out.ID.String()
				g.mu.Unlock()
				return out.ID.String(), nil
			}
			if status != http.StatusNotFound {
				return "", fmt.Errorf("github app %s: discover installation for %s: %w", app.Issuer(), repo, err)
			}
		}
		return "", fmt.Errorf("github app %s is not installed on %s (owner %s): install it or set installationId", app.Issuer(), repo, owner)
	})
	if err != nil {
		return "", "", err
	}
	return v.(string), key, nil
}

// Identity is the App's bot login `<slug>[bot]` from `GET /app`, cached per (API base, issuer).
func (g *GitHubApp) Identity(ctx context.Context, ref Ref) (string, error) {
	app, err := appOf(ref)
	if err != nil {
		return "", err
	}
	base := g.base(ref)
	key := base + "|" + app.Issuer()
	g.mu.Lock()
	login, ok := g.identities[key]
	g.mu.Unlock()
	if ok {
		return login, nil
	}
	jwt, err := g.jwt(ctx, app)
	if err != nil {
		return "", err
	}
	var out struct {
		Slug string `json:"slug"`
	}
	if _, err := g.call(ctx, http.MethodGet, base+"/app", jwt, &out); err != nil {
		return "", fmt.Errorf("github app %s: read app: %w", app.Issuer(), err)
	}
	if out.Slug == "" {
		return "", ErrUnknownIdentity
	}
	login = out.Slug + "[bot]"
	g.mu.Lock()
	if g.identities == nil {
		g.identities = map[string]string{}
	}
	g.identities[key] = login
	g.mu.Unlock()
	return login, nil
}

// call sends one App-authenticated request and decodes the bounded response; an error carries GitHub's message.
func (g *GitHubApp) call(ctx context.Context, method, rawURL, jwt string, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	res, err := g.client().Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, maxGitHubResponse))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		var msg struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &msg)
		if msg.Message == "" {
			msg.Message = strings.TrimSpace(string(body))
		}
		if len(msg.Message) > 300 {
			msg.Message = msg.Message[:300]
		}
		return res.StatusCode, fmt.Errorf("github %d: %s", res.StatusCode, redact.String(msg.Message))
	}
	return res.StatusCode, json.Unmarshal(body, out)
}

// jwt signs the App's RS256 JWT: iat backdated 60s against clock drift, exp 9 minutes ahead (GitHub allows at most 10).
func (g *GitHubApp) jwt(ctx context.Context, app GitHubAppRef) (string, error) {
	if g.Secrets == nil {
		return "", fmt.Errorf("github app %s: no secret resolver is configured", app.Issuer())
	}
	pemKey, err := g.Secrets.Secret(ctx, app.PrivateKey)
	if err != nil {
		return "", fmt.Errorf("github app %s: read private key %s: %w", app.Issuer(), app.PrivateKey, err)
	}
	key, err := ParsePrivateKey(pemKey)
	if err != nil {
		return "", fmt.Errorf("github app %s: private key %s: %w", app.Issuer(), app.PrivateKey, err)
	}
	now := g.now()
	return SignJWT(key, app.Issuer(), now.Add(-60*time.Second), now.Add(9*time.Minute))
}

// ParsePrivateKey reads a PEM RSA key (PKCS#1 as GitHub issues it, or PKCS#8).
func ParsePrivateKey(pemKey string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return nil, errors.New("not a PEM private key")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("not an RSA private key (PKCS#1 or PKCS#8)")
	}
	rk, ok := k.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an RSA private key")
	}
	return rk, nil
}

// SignJWT returns an RS256 JWT with the issuer and the issued-at/expiry times.
func SignJWT(key *rsa.PrivateKey, issuer string, iat, exp time.Time) (string, error) {
	enc := base64.RawURLEncoding
	header := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{"iat": iat.Unix(), "exp": exp.Unix(), "iss": issuer})
	if err != nil {
		return "", err
	}
	signing := header + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}
