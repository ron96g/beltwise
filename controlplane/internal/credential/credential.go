// Package credential resolves a forge credential reference to the bearer token it stands for (ADR-0222): a static
// token read from a referenced secret, or a token minted by a registered provider (a GitHub App installation). Tokens
// are resolved at the point of use and never stored in a resource, a workspace, a log or the data plane (rule 16,
// ADR-0120).
package credential

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// TypeStatic is the provider of a static token (Ref.Type == "").
const TypeStatic = "static"

// TypeGitHubApp is the provider minting GitHub App installation tokens.
const TypeGitHubApp = "githubApp"

// Ref is a resolved credential reference: a static secret, or a typed provider with its config.
type Ref struct {
	// Namespace is the referencing resource's namespace (every secret is read from it).
	Namespace string
	// Static selects the Secret key holding a static token; zero when a provider is set.
	Static secret.Ref
	// Type is "" for a static token, else the registered provider type.
	Type string
	// GitHubApp is set for Type == TypeGitHubApp.
	GitHubApp *GitHubAppRef
	// APIBase is the forge API the credential is used against ("" = the provider's default). A consumer sets it.
	APIBase string
	// Repo is the `owner/name` the credential is used for: a provider may discover its installation from it.
	Repo string
}

// GitHubAppRef identifies a GitHub App and its installation. The identifiers are not secrets; the key is referenced.
type GitHubAppRef struct {
	ClientID       string
	AppID          string
	InstallationID string
	PrivateKey     secret.Ref
}

// Issuer is the JWT issuer: the client ID, else the App ID.
func (a GitHubAppRef) Issuer() string {
	if a.ClientID != "" {
		return a.ClientID
	}
	return a.AppID
}

// FromSecret is a static credential.
func FromSecret(ref secret.Ref) Ref { return Ref{Namespace: ref.Namespace, Static: ref} }

// IsZero reports whether no credential is referenced (an unauthenticated connection).
func (r Ref) IsZero() bool { return r.Type == "" && r.Static.IsZero() }

// String names the credential without any secret material.
func (r Ref) String() string {
	if r.Type == TypeGitHubApp && r.GitHubApp != nil {
		target := r.GitHubApp.InstallationID
		if target == "" {
			target = r.Repo
		}
		return fmt.Sprintf("githubApp %s (installation %s)", r.GitHubApp.Issuer(), target)
	}
	if r.Type != "" {
		return r.Type
	}
	return r.Static.String()
}

// For returns the ref with the forge API base and repository it is used against, keeping values already set.
func (r Ref) For(apiBase, repo string) Ref {
	if r.APIBase == "" {
		r.APIBase = strings.TrimRight(apiBase, "/")
	}
	if r.Repo == "" {
		r.Repo = repo
	}
	return r
}

// Tokens returns the bearer token a Ref stands for, minted when needed.
type Tokens interface {
	Token(ctx context.Context, ref Ref) (string, error)
}

// Identities returns the forge login a credential acts as (the own-pull-request check, ADR-0165, ADR-0222 §5).
// ErrUnknownIdentity means the provider cannot tell; the caller keeps its fallback.
type Identities interface {
	Identity(ctx context.Context, ref Ref) (string, error)
}

// ErrUnknownIdentity is returned when a provider cannot name the credential's login.
var ErrUnknownIdentity = errors.New("credential identity unknown")

// Provider mints or reads the token of one credential type.
type Provider interface {
	Token(ctx context.Context, ref Ref) (string, error)
}

// Registry dispatches a Ref to the provider registered for its type (rule 4). It implements Tokens and Identities.
type Registry struct {
	providers map[string]Provider
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{providers: map[string]Provider{}} }

// Register adds the provider of a credential type (TypeStatic for a static token).
func (r *Registry) Register(typ string, p Provider) { r.providers[typ] = p }

func (r *Registry) provider(ref Ref) (Provider, error) {
	typ := ref.Type
	if typ == "" {
		typ = TypeStatic
	}
	p, ok := r.providers[typ]
	if !ok {
		return nil, fmt.Errorf("no credential provider registered for type %q", typ)
	}
	return p, nil
}

// Token resolves ref; a zero ref is an empty token (unauthenticated).
func (r *Registry) Token(ctx context.Context, ref Ref) (string, error) {
	if ref.IsZero() {
		return "", nil
	}
	p, err := r.provider(ref)
	if err != nil {
		return "", err
	}
	return p.Token(ctx, ref)
}

// Identity asks the ref's provider for its login; ErrUnknownIdentity when it cannot tell.
func (r *Registry) Identity(ctx context.Context, ref Ref) (string, error) {
	if ref.IsZero() {
		return "", ErrUnknownIdentity
	}
	p, err := r.provider(ref)
	if err != nil {
		return "", err
	}
	if id, ok := p.(Identities); ok {
		return id.Identity(ctx, ref)
	}
	return "", ErrUnknownIdentity
}

// Static reads a static token from the referenced secret (C8's chain, env fallback included).
type Static struct {
	Secrets secret.Resolver
}

// Token reads ref.Static.
func (s Static) Token(ctx context.Context, ref Ref) (string, error) {
	if s.Secrets == nil {
		return "", fmt.Errorf("credential %s: no secret resolver is configured", ref.Static)
	}
	return s.Secrets.Secret(ctx, ref.Static)
}

// NewStatic is a registry serving only static tokens over secrets (tests and forges without a minted credential).
func NewStatic(secrets secret.Resolver) *Registry {
	r := NewRegistry()
	r.Register(TypeStatic, Static{Secrets: secrets})
	return r
}
