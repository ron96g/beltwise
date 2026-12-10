// Package tokens issues and verifies run-scoped tokens (ADR-0080 §4). A token is bound to one AgentRun, has a TTL and
// a model allowlist, and is revoked when the run ends. The runtime never receives a provider key.
package tokens

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Audience is what a token is for (ADR-0187 Resolved question 14): the runtime surface authorizes each route for a set
// of audiences, so a token minted for one purpose is refused everywhere else. New audiences are new constants added to
// the route matrix (services.RouteAudiences), never a switch.
type Audience string

const (
	// AudienceRun is an agent run's token.
	AudienceRun Audience = "run"
	// AudienceCheck is a check pod's token: it may only fetch the check's workspace bundle.
	AudienceCheck Audience = "check"
	// AudienceChat is the in-site assistant's chat session token: the model proxy only.
	AudienceChat Audience = "chat"
	// AudienceExplain is an explanation's token (ask an agent): the model proxy only.
	AudienceExplain Audience = "explain"
	// AudienceDiscussion is a discussion session's token: the model proxy, the tool surface, its workspace bundle
	// and its turn routes.
	AudienceDiscussion Audience = "discussion"
	// AudienceEgress is a sandbox's egress-proxy credential (ADR-0202): only the egress authorize route accepts it,
	// and the egress proxy presents it there on the sandbox's behalf.
	AudienceEgress Audience = "egress"
)

// Grant is what a token authorizes.
type Grant struct {
	// Audience is what the token is for. Empty admits no route: it fails closed.
	Audience Audience
	// Models is the model allowlist; empty means the run's resolved model only.
	Models []string
	// MaxCalls caps model calls; 0 means no cap.
	MaxCalls int
	// TTL is the token lifetime; 0 defaults to one hour.
	TTL time.Duration
}

// Issuer issues, verifies and revokes run-scoped tokens.
type Issuer interface {
	Issue(run string, grant Grant) (string, error)
	// Ensure returns the run's existing token, issuing one only when there is none, so a reconciler that runs often
	// does not accumulate tokens. It renews a live token's expiry by the grant's TTL: a run reconciled while it runs
	// keeps its token however long it takes; one no longer reconciled loses it after the TTL.
	Ensure(run string, grant Grant) (string, error)
	// Verify returns the run a token is bound to, or false when unknown or expired.
	Verify(token string) (string, bool)
	// Revoke removes every token bound to a run and returns how many were removed.
	Revoke(run string) int
}

// AudienceVerifier resolves a token to its subject and its audience (ISP: only the route guard needs the audience).
type AudienceVerifier interface {
	VerifyAudience(token string) (string, Audience, bool)
}

func audienceOf(grant Grant) Audience { return grant.Audience }

type entry struct {
	run      string
	audience Audience
	expiry   time.Time
}

type memoryIssuer struct {
	mu     sync.Mutex
	tokens map[string]*entry
	byRun  map[string][]string
}

func ttlOf(grant Grant) time.Duration {
	if grant.TTL <= 0 {
		return time.Hour
	}
	return grant.TTL
}

// Adopter re-registers a token the factory issued before a restart, read back from where it delivered it (a runner pod's
// token Secret, ADR-0187 §8), so a run that outlived the manager keeps its identity. It is its own port (ISP): only a
// backend that persists delivered tokens needs it.
type Adopter interface {
	Adopt(run, token string, grant Grant) error
}

// Adopt implements Adopter: the token becomes the run's current token (Ensure renews it from now on).
func (m *memoryIssuer) Adopt(run, token string, grant Grant) error {
	if run == "" || token == "" {
		return errors.New("adopt: empty run or token")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.tokens[token]; ok && e.run != run {
		return errors.New("adopt: the token belongs to another run")
	}
	m.tokens[token] = &entry{run: run, audience: audienceOf(grant), expiry: time.Now().Add(ttlOf(grant))}
	others := []string{token}
	for _, t := range m.byRun[run] {
		if t != token {
			others = append(others, t)
		}
	}
	m.byRun[run] = others
	return nil
}

// NewIssuer returns an in-memory issuer.
func NewIssuer() Issuer {
	return &memoryIssuer{tokens: map[string]*entry{}, byRun: map[string][]string{}}
}

func (m *memoryIssuer) Issue(run string, grant Grant) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tokens[token] = &entry{run: run, audience: audienceOf(grant), expiry: time.Now().Add(ttlOf(grant))}
	m.byRun[run] = append(m.byRun[run], token)
	return token, nil
}

// Ensure returns the run's existing token, issuing one only when there is none. A live token's expiry is renewed, so
// the TTL is an idle bound (the run stopped being reconciled), never a cap on a long run.
func (m *memoryIssuer) Ensure(run string, grant Grant) (string, error) {
	m.mu.Lock()
	now := time.Now()
	for _, token := range m.byRun[run] {
		if e, ok := m.tokens[token]; ok && now.Before(e.expiry) {
			e.expiry = now.Add(ttlOf(grant))
			m.mu.Unlock()
			return token, nil
		}
	}
	m.mu.Unlock()
	return m.Issue(run, grant)
}

func (m *memoryIssuer) Verify(token string) (string, bool) {
	if token == "" {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tokens[token]
	if !ok || time.Now().After(e.expiry) {
		return "", false
	}
	return e.run, true
}

// VerifyAudience implements AudienceVerifier.
func (m *memoryIssuer) VerifyAudience(token string) (string, Audience, bool) {
	if token == "" {
		return "", "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.tokens[token]
	if !ok || time.Now().After(e.expiry) {
		return "", "", false
	}
	return e.run, e.audience, true
}

func (m *memoryIssuer) Revoke(run string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	removed := 0
	for _, token := range m.byRun[run] {
		if _, ok := m.tokens[token]; ok {
			delete(m.tokens, token)
			removed++
		}
	}
	delete(m.byRun, run)
	return removed
}

// Bearer extracts a bearer token from a request.
func Bearer(r *http.Request) string {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, prefix) {
		return strings.TrimPrefix(h, prefix)
	}
	return ""
}
