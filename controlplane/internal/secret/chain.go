package secret

import (
	"context"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// Chain resolves through Primary (the Kubernetes Secret) and falls back to Fallback (env/.env) only when the Secret
// does not exist. Any other primary error (a missing key, forbidden, an unreachable API server) is returned as is, so
// a misconfigured Secret is never silently masked by a stale local variable (ADR-0132 §4).
type Chain struct {
	Primary  Resolver
	Fallback Resolver
}

func (c Chain) Secret(ctx context.Context, ref Ref) (string, error) {
	v, err := c.Primary.Secret(ctx, ref)
	if err == nil || !apierrors.IsNotFound(err) || c.Fallback == nil {
		return v, err
	}
	v, ferr := c.Fallback.Secret(ctx, ref)
	if ferr != nil {
		return "", fmt.Errorf("%v; fallback: %w", err, ferr)
	}
	return v, nil
}

// Memory is an in-memory Resolver for tests, keyed by "name/key" (the namespace is ignored).
type Memory map[string]string

func (m Memory) Secret(_ context.Context, ref Ref) (string, error) {
	if err := ref.Validate(); err != nil {
		return "", err
	}
	v, ok := m[ref.Name+"/"+ref.Key]
	if !ok {
		return "", fmt.Errorf("unknown secret %q key %q", ref.Name, ref.Key)
	}
	return v, nil
}
