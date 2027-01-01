// Package fakeoidc is a local, testable OIDC issuer (ADR-0220 §1): discovery, a JWKS and a token endpoint supporting
// the authorization-code flow with PKCE (S256). Acceptance tests (and local development) sign in through it without a
// real identity provider.
package fakeoidc

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Claims are the identity the issuer asserts in a token.
type Claims struct {
	Subject      string   `json:"sub"`
	Email        string   `json:"email,omitempty"`
	Name         string   `json:"name,omitempty"`
	Groups       []string `json:"groups,omitempty"`
	Nonce        string   `json:"nonce,omitempty"`
	ExpiresIn    time.Duration
	Audience     string
	Issuer       string
	IssuedAt     *time.Time
	NotBefore    *time.Time
	BadSignature bool
}

// Issuer is a running fake OIDC provider.
type Issuer struct {
	// ClientID is the console's client id the issuer accepts.
	ClientID string
	srv      *httptest.Server
	key      *rsa.PrivateKey
	kid      string

	mu            sync.Mutex
	users         map[string]Claims // code → asserted identity
	codes         map[string]string // code → PKCE challenge
	defaultClaims Claims
}

// New starts a fake issuer for clientID.
func New(clientID string) *Issuer {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	i := &Issuer{ClientID: clientID, key: key, kid: "factory-test-key",
		users: map[string]Claims{}, codes: map[string]string{},
		defaultClaims: Claims{Subject: "user-1", Email: "user@example.com", Name: "Test User"}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", i.discovery)
	mux.HandleFunc("/jwks", i.jwks)
	mux.HandleFunc("/authorize", i.authorize)
	mux.HandleFunc("/token", i.token)
	i.srv = httptest.NewServer(mux)
	return i
}

// URL is the issuer URL (the `iss` claim).
func (i *Issuer) URL() string { return i.srv.URL }

// Close stops the issuer.
func (i *Issuer) Close() { i.srv.Close() }

// DefaultUser sets the identity an authorization-code flow asserts when no user was registered with the code.
func (i *Issuer) DefaultUser(c Claims) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.defaultClaims = c
}

// IssueToken signs a token with the issuer key, asserting claims (which may override issuer/audience/expiry to test
// verification refusals).
func (i *Issuer) IssueToken(c Claims) (string, error) {
	now := time.Now()
	if c.IssuedAt != nil {
		now = *c.IssuedAt
	}
	iss := c.Issuer
	if iss == "" {
		iss = i.URL()
	}
	aud := c.Audience
	if aud == "" {
		aud = i.ClientID
	}
	exp := c.ExpiresIn
	if exp == 0 {
		exp = time.Hour
	}
	payload := map[string]any{
		"iss": iss, "sub": c.Subject, "aud": aud,
		"exp": now.Add(exp).Unix(), "iat": now.Unix(),
	}
	if c.Email != "" {
		payload["email"] = c.Email
	}
	if c.Name != "" {
		payload["name"] = c.Name
	}
	if len(c.Groups) > 0 {
		payload["groups"] = c.Groups
	}
	if c.Nonce != "" {
		payload["nonce"] = c.Nonce
	}
	if c.NotBefore != nil {
		payload["nbf"] = c.NotBefore.Unix()
	}
	return i.sign(payload, c.BadSignature)
}

// AuthorizeURL is the authorization endpoint URL a client redirects a browser to, with PKCE.
func (i *Issuer) AuthorizeURL(redirectURI, state, codeChallenge string) string {
	q := url.Values{}
	q.Set("client_id", i.ClientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	return i.URL() + "/authorize?" + q.Encode()
}

// AuthorizeCode registers a code for an identity and PKCE challenge (test helper for driving the flow without a
// browser). The returned map is the redirect's query (code and state).
func (i *Issuer) AuthorizeCode(redirectURI, state, codeChallenge string, user Claims) map[string]string {
	code := randText(16)
	i.mu.Lock()
	i.codes[code] = codeChallenge
	i.users[code] = user
	i.mu.Unlock()
	return map[string]string{"code": code, "state": state}
}

func (i *Issuer) discovery(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"issuer":                                i.URL(),
		"authorization_endpoint":                i.URL() + "/authorize",
		"token_endpoint":                        i.URL() + "/token",
		"jwks_uri":                              i.URL() + "/jwks",
		"response_types_supported":              []string{"code"},
		"code_challenge_methods_supported":      []string{"S256"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
	})
}

func (i *Issuer) jwks(w http.ResponseWriter, _ *http.Request) {
	n := base64.RawURLEncoding.EncodeToString(i.key.PublicKey.N.Bytes())
	e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(i.key.PublicKey.E)).Bytes())
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{
		{"kty": "RSA", "kid": i.kid, "use": "sig", "alg": "RS256", "n": n, "e": e},
	}})
}

// authorize implements the browser authorization endpoint: it redirects back with a code and the state.
func (i *Issuer) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != i.ClientID || q.Get("response_type") != "code" || q.Get("redirect_uri") == "" {
		http.Error(w, "invalid authorization request", http.StatusBadRequest)
		return
	}
	if q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "PKCE with S256 is required", http.StatusBadRequest)
		return
	}
	code := randText(16)
	i.mu.Lock()
	i.codes[code] = q.Get("code_challenge")
	user := i.defaultClaims
	user.Nonce = q.Get("nonce")
	i.users[code] = user
	i.mu.Unlock()
	u, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "invalid redirect_uri", http.StatusBadRequest)
		return
	}
	rq := u.Query()
	rq.Set("code", code)
	if s := q.Get("state"); s != "" {
		rq.Set("state", s)
	}
	u.RawQuery = rq.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// token exchanges an authorization code (with PKCE verifier) for an id token.
func (i *Issuer) token(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	if r.Form.Get("grant_type") != "authorization_code" || r.Form.Get("client_id") != i.ClientID {
		http.Error(w, "unsupported grant", http.StatusBadRequest)
		return
	}
	code := r.Form.Get("code")
	i.mu.Lock()
	challenge, ok := i.codes[code]
	user := i.users[code]
	if ok {
		delete(i.codes, code)
		delete(i.users, code)
	}
	i.mu.Unlock()
	if !ok {
		http.Error(w, "unknown code", http.StatusBadRequest)
		return
	}
	verifier := r.Form.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
		http.Error(w, "PKCE verification failed", http.StatusBadRequest)
		return
	}
	token, err := i.IssueToken(user)
	if err != nil {
		http.Error(w, "signing failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id_token": token, "access_token": token, "token_type": "Bearer", "expires_in": 3600,
	})
}

func (i *Issuer) sign(payload map[string]any, badSignature bool) (string, error) {
	header := map[string]string{"alg": "RS256", "kid": i.kid, "typ": "JWT"}
	hb, _ := json.Marshal(header)
	pb, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	input := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(pb)
	sum := sha256.Sum256([]byte(input))
	sig, err := rsa.SignPKCS1v15(rand.Reader, i.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	if badSignature {
		sig[0] ^= 0xff
	}
	return input + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

func randText(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return strings.TrimRight(base64.RawURLEncoding.EncodeToString(b), "=")
}
