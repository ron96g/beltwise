package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrUnauthenticated is returned for a missing, malformed, expired or unverifiable token.
var ErrUnauthenticated = errors.New("unauthenticated")

// Authenticator turns a bearer token into a Principal (ADR-0220 §1). It is the UI listener's narrow identity port.
type Authenticator interface {
	Authenticate(ctx context.Context, token string) (Principal, error)
}

// OIDC verifies an OIDC ID/access token against the issuer's JWKS (signature, issuer, audience, expiry) and builds the
// Principal from its claims (ADR-0220 §1). It is a concrete Authenticator; no JWT library is needed because the token
// shape is fixed and the algorithms are restricted to asymmetric signatures.
type OIDC struct {
	// Issuer is the expected `iss` claim and the base of the discovery document.
	Issuer string
	// Audience is the expected `aud` (the console's client id).
	Audience string
	// HTTPClient fetches discovery and JWKS; nil uses a bounded default.
	HTTPClient *http.Client
	// Now is the clock; nil uses time.Now.
	Now func() time.Time
	// Leeway tolerates small clock skew between the issuer and this process.
	Leeway time.Duration

	mu        sync.Mutex
	jwksURL   string
	keys      map[string]crypto.PublicKey
	fetchedAt time.Time
}

const (
	// jwksTTL bounds how long a signing key is trusted before the JWKS is fetched again (key rotation).
	jwksTTL = 5 * time.Minute
	// maxJWKSKeys bounds the keys kept from one issuer's JWKS (an oversized document is refused).
	maxJWKSKeys = 32
)

// NewOIDC returns an OIDC verifier with bounded HTTP and a small clock-skew leeway.
func NewOIDC(issuer, audience string) *OIDC {
	return &OIDC{Issuer: strings.TrimRight(issuer, "/"), Audience: audience, Leeway: 30 * time.Second}
}

func (o *OIDC) client() *http.Client {
	if o.HTTPClient != nil {
		return o.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (o *OIDC) now() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// Authenticate verifies the token and returns the Principal it asserts.
func (o *OIDC) Authenticate(ctx context.Context, token string) (Principal, error) {
	if strings.TrimSpace(token) == "" || o.Issuer == "" || o.Audience == "" {
		return Principal{}, ErrUnauthenticated
	}
	header, payload, signingInput, sig, err := splitJWT(token)
	if err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	if header.Alg != "RS256" && header.Alg != "ES256" && header.Alg != "EdDSA" {
		return Principal{}, fmt.Errorf("%w: unsupported token algorithm %q", ErrUnauthenticated, header.Alg)
	}
	key, err := o.key(ctx, header.Kid)
	if err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	if err := verifySignature(header.Alg, key, signingInput, sig); err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrUnauthenticated, err)
	}
	var claims claims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return Principal{}, fmt.Errorf("%w: malformed claims", ErrUnauthenticated)
	}
	now := o.now().Add(-o.Leeway)
	if strings.TrimRight(claims.Iss, "/") != strings.TrimRight(o.Issuer, "/") {
		return Principal{}, fmt.Errorf("%w: issuer mismatch", ErrUnauthenticated)
	}
	if !claims.hasAudience(o.Audience) {
		return Principal{}, fmt.Errorf("%w: audience mismatch", ErrUnauthenticated)
	}
	if claims.Exp == 0 || time.Unix(int64(claims.Exp), 0).Before(now) {
		return Principal{}, fmt.Errorf("%w: token expired", ErrUnauthenticated)
	}
	if claims.Nbf != 0 && time.Unix(int64(claims.Nbf), 0).After(o.now().Add(o.Leeway)) {
		return Principal{}, fmt.Errorf("%w: token not yet valid", ErrUnauthenticated)
	}
	if strings.TrimSpace(claims.Sub) == "" {
		return Principal{}, fmt.Errorf("%w: token has no subject", ErrUnauthenticated)
	}
	name := claims.Name
	if name == "" {
		name = claims.PreferredUsername
	}
	return Principal{
		Issuer:      claims.Iss,
		Subject:     claims.Sub,
		Email:       claims.Email,
		DisplayName: name,
		Groups:      claims.Groups,
	}, nil
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type claims struct {
	Iss               string   `json:"iss"`
	Sub               string   `json:"sub"`
	Aud               audience `json:"aud"`
	Exp               float64  `json:"exp"`
	Nbf               float64  `json:"nbf"`
	Iat               float64  `json:"iat"`
	Email             string   `json:"email"`
	Name              string   `json:"name"`
	PreferredUsername string   `json:"preferred_username"`
	Groups            []string `json:"groups"`
}

// audience accepts either a string or a JSON array (both are valid `aud` encodings).
type audience []string

func (a *audience) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*a = audience{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(b, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

func (c claims) hasAudience(want string) bool {
	for _, a := range c.Aud {
		if a == want {
			return true
		}
	}
	return false
}

func splitJWT(token string) (jwtHeader, []byte, []byte, []byte, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return jwtHeader{}, nil, nil, nil, errors.New("not a JWT")
	}
	rawHeader, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return jwtHeader{}, nil, nil, nil, errors.New("malformed header")
	}
	var h jwtHeader
	if err := json.Unmarshal(rawHeader, &h); err != nil {
		return jwtHeader{}, nil, nil, nil, errors.New("malformed header")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return jwtHeader{}, nil, nil, nil, errors.New("malformed payload")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return jwtHeader{}, nil, nil, nil, errors.New("malformed signature")
	}
	return h, payload, []byte(parts[0] + "." + parts[1]), sig, nil
}

func verifySignature(alg string, key crypto.PublicKey, signingInput, sig []byte) error {
	switch alg {
	case "RS256":
		k, ok := key.(*rsa.PublicKey)
		if !ok {
			return errors.New("key does not match RS256")
		}
		sum := sha256.Sum256(signingInput)
		return rsa.VerifyPKCS1v15(k, crypto.SHA256, sum[:], sig)
	case "ES256":
		k, ok := key.(*ecdsa.PublicKey)
		if !ok || k.Curve != elliptic.P256() {
			return errors.New("key does not match ES256")
		}
		if len(sig) != 64 {
			return errors.New("malformed ES256 signature")
		}
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		sum := sha256.Sum256(signingInput)
		if !ecdsa.Verify(k, sum[:], r, s) {
			return errors.New("invalid signature")
		}
		return nil
	case "EdDSA":
		k, ok := key.(ed25519.PublicKey)
		if !ok {
			return errors.New("key does not match EdDSA")
		}
		if !ed25519.Verify(k, signingInput, sig) {
			return errors.New("invalid signature")
		}
		return nil
	default:
		return errors.New("unsupported algorithm")
	}
}

// key returns the public key for a token's `kid`, fetching the issuer's JWKS when it is unknown or stale.
func (o *OIDC) key(ctx context.Context, kid string) (crypto.PublicKey, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if k, ok := o.keys[kid]; ok && time.Since(o.fetchedAt) < jwksTTL {
		return k, nil
	}
	if err := o.refreshLocked(ctx); err != nil {
		return nil, err
	}
	if k, ok := o.keys[kid]; ok {
		return k, nil
	}
	if len(o.keys) == 1 && kid == "" {
		for _, k := range o.keys {
			return k, nil
		}
	}
	return nil, fmt.Errorf("no signing key for kid %q", kid)
}

func (o *OIDC) refreshLocked(ctx context.Context) error {
	if o.jwksURL == "" {
		u, err := o.discover(ctx)
		if err != nil {
			return err
		}
		o.jwksURL = u
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.jwksURL, nil)
	if err != nil {
		return err
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return fmt.Errorf("fetch JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch JWKS: status %d", resp.StatusCode)
	}
	var set jwks
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&set); err != nil {
		return fmt.Errorf("decode JWKS: %w", err)
	}
	keys := map[string]crypto.PublicKey{}
	for _, k := range set.Keys {
		pub, err := k.publicKey()
		if err != nil {
			continue
		}
		keys[k.Kid] = pub
	}
	if len(keys) == 0 {
		return errors.New("the issuer's JWKS has no usable key")
	}
	if len(keys) > maxJWKSKeys {
		return fmt.Errorf("the issuer's JWKS has %d keys, more than the %d allowed", len(keys), maxJWKSKeys)
	}
	o.keys = keys
	o.fetchedAt = time.Now()
	return nil
}

func (o *OIDC) discover(ctx context.Context) (string, error) {
	url := strings.TrimRight(o.Issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("OIDC discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return strings.TrimRight(o.Issuer, "/") + "/jwks", nil
	}
	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&doc); err != nil {
		return "", fmt.Errorf("OIDC discovery: %w", err)
	}
	if doc.Issuer != "" && strings.TrimRight(doc.Issuer, "/") != strings.TrimRight(o.Issuer, "/") {
		return "", errors.New("OIDC discovery issuer mismatch")
	}
	if doc.JWKSURI == "" {
		return "", errors.New("OIDC discovery has no jwks_uri")
	}
	return doc.JWKSURI, nil
}

type jwks struct {
	Keys []jwk `json:"keys"`
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (k jwk) publicKey() (crypto.PublicKey, error) {
	if k.Use != "" && k.Use != "sig" {
		return nil, errors.New("not a signing key")
	}
	switch k.Kty {
	case "RSA":
		n, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			return nil, err
		}
		eBytes, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			return nil, err
		}
		e := new(big.Int).SetBytes(eBytes)
		if !e.IsInt64() || e.Int64() <= 1 || e.Int64() > 1<<31-1 {
			return nil, errors.New("invalid RSA exponent")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(e.Int64())}, nil
	case "EC":
		if k.Crv != "P-256" {
			return nil, errors.New("unsupported curve")
		}
		x, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil {
			return nil, err
		}
		y, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil {
			return nil, err
		}
		return &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}, nil
	case "OKP":
		if k.Crv != "Ed25519" {
			return nil, errors.New("unsupported curve")
		}
		x, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			return nil, errors.New("invalid Ed25519 key")
		}
		return ed25519.PublicKey(x), nil
	default:
		return nil, errors.New("unsupported key type")
	}
}
