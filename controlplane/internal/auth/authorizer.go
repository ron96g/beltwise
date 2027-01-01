package auth

import (
	"context"
	"fmt"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Request is one access question: may this principal perform verb on resource in namespace? (ADR-0220 §1)
type Request struct {
	Principal Principal
	Verb      string
	Resource  string
	Namespace string
}

// Authorizer scopes every UI route and stream to its principal's RBAC access in the target namespace.
type Authorizer interface {
	Allowed(ctx context.Context, req Request) (bool, error)
}

// SubjectAccessReviews is the narrow Kubernetes capability the authorizer needs (ISP): the clientset's
// AuthorizationV1().SubjectAccessReviews() satisfies it.
type SubjectAccessReviews interface {
	Create(ctx context.Context, sar *authorizationv1.SubjectAccessReview, opts metav1.CreateOptions) (*authorizationv1.SubjectAccessReview, error)
}

// K8sAuthorizer answers access questions with a Kubernetes SubjectAccessReview for the principal (user + mapped
// internal roles as the SAR groups) against the target namespace (ADR-0197 §4, ADR-0220 §1, ADR-0223). The raw IdP
// groups are never sent: only internal roles authorize.
type K8sAuthorizer struct {
	Reviews SubjectAccessReviews
	// Group is the resource API group the UI API serves; defaults to factory.ai-dlc.io.
	Group string
}

// Allowed creates a SubjectAccessReview and reports whether the principal is allowed.
func (a *K8sAuthorizer) Allowed(ctx context.Context, req Request) (bool, error) {
	group := a.Group
	if group == "" {
		group = "factory.ai-dlc.io"
	}
	sar := &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User:   req.Principal.Subject,
			Groups: req.Principal.Roles,
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: req.Namespace,
				Verb:      req.Verb,
				Group:     group,
				Resource:  req.Resource,
			},
		},
	}
	out, err := a.Reviews.Create(ctx, sar, metav1.CreateOptions{})
	if err != nil {
		return false, fmt.Errorf("SubjectAccessReview: %w", err)
	}
	return out.Status.Allowed, nil
}
