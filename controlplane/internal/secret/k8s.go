package secret

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// +kubebuilder:rbac:groups="",resources=secrets,verbs=get

// K8sResolver reads a key of a Kubernetes Secret in the referencing resource's namespace (ADR-0132 §2). Reader should
// be uncached (mgr.GetAPIReader()) so the control plane needs only `get` on secrets — no list/watch, no cache of every
// Secret in the namespace.
type K8sResolver struct {
	Reader client.Reader
}

// Secret returns data[key]. A missing Secret keeps the API NotFound error in its chain (so Chain can fall back); a
// missing key is a plain error. The value never appears in an error.
func (r *K8sResolver) Secret(ctx context.Context, ref Ref) (string, error) {
	if err := ref.Validate(); err != nil {
		return "", err
	}
	if ref.Namespace == "" {
		return "", fmt.Errorf("secretRef %q has no namespace: the referencing resource's namespace is required", ref.Name)
	}
	var s corev1.Secret
	if err := r.Reader.Get(ctx, client.ObjectKey{Namespace: ref.Namespace, Name: ref.Name}, &s); err != nil {
		return "", fmt.Errorf("secret %s/%s: %w", ref.Namespace, ref.Name, err)
	}
	v, ok := s.Data[ref.Key]
	if !ok {
		return "", fmt.Errorf("secret %s/%s has no key %q", ref.Namespace, ref.Name, ref.Key)
	}
	return string(v), nil
}
