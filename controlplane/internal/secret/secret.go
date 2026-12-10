// Package secret resolves a typed secret reference (a Kubernetes SecretKeySelector plus the referencing resource's
// namespace) to its value (ADR-0132). Values are never stored in a resource, logged or put in a prompt (rule 16).
package secret

import (
	"context"
	"errors"
	"fmt"
)

// Ref is a resolved secretRef: the key `Key` of the Secret `Name` in `Namespace`, the namespace of the resource that
// references it. There are no cross-namespace references: the namespace is never taken from the authored ref.
type Ref struct {
	Namespace string
	Name      string
	Key       string
}

// IsZero reports whether no secret is referenced.
func (r Ref) IsZero() bool { return r.Name == "" && r.Key == "" }

// Validate rejects a ref with a missing name or key. The CRDs enforce both, but a ref may come from a preserved-open
// sub-object or a stale definition, so every adapter checks it before reading.
func (r Ref) Validate() error {
	switch {
	case r.Name == "" && r.Key == "":
		return errors.New("secretRef is empty: name and key are required")
	case r.Name == "":
		return fmt.Errorf("secretRef (key %q) has no name: name and key are required", r.Key)
	case r.Key == "":
		return fmt.Errorf("secretRef %q has no key: name and key are required", r.Name)
	}
	return nil
}

func (r Ref) String() string { return fmt.Sprintf("%s/%s[%s]", r.Namespace, r.Name, r.Key) }

// Resolver resolves a Ref to its value. Every consumer port declares the same one-method shape (ISP).
type Resolver interface {
	Secret(ctx context.Context, ref Ref) (string, error)
}
