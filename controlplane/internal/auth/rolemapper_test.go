package auth

import (
	"context"
	"errors"
	"reflect"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// AC-M45-13: IdP groups map to internal roles through RoleMapping definition CRs (issuer-matched, unioned,
// deterministic, malformed/system: declarations ignored); the mapper reads the API server and errors fail closed;
// Authentication keeps raw groups for display and sets only the mapped roles as authority.
func TestAC_M45_13_RoleMapping(t *testing.T) {
	mappings := []factoryv1.RoleMapping{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
			Spec: factoryv1.RoleMappingSpec{
				Issuer: "https://idp.example",
				Roles: []factoryv1.RoleMappingEntry{
					{Name: "tech-lead", Groups: []string{"sso-tech-leads"}},
					{Name: "developer", Groups: []string{"sso-developers", "dev"}},
					// A malformed declaration must never grant authority (defense in depth beside CEL).
					{Name: "system:masters", Groups: []string{"sso-tech-leads"}},
					{Name: "System:masters", Groups: []string{"sso-tech-leads"}},
					{Name: "", Groups: []string{"sso-tech-leads"}},
					{Name: "   ", Groups: []string{"sso-tech-leads"}},
					{Name: "operator", Groups: []string{"system:admins", "System:Admins", "", "   "}},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "b", Namespace: "default"},
			Spec: factoryv1.RoleMappingSpec{
				// The trailing slash is normalized on both sides.
				Issuer: "https://idp.example/",
				Roles:  []factoryv1.RoleMappingEntry{{Name: "reviewer", Groups: []string{"sso-reviewers"}}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "other-issuer", Namespace: "default"},
			Spec: factoryv1.RoleMappingSpec{
				Issuer: "https://other-idp.example",
				Roles:  []factoryv1.RoleMappingEntry{{Name: "admin", Groups: []string{"sso-tech-leads"}}},
			},
		},
	}
	if got := NormalizeIssuer(" https://idp.example/// "); got != "https://idp.example" {
		t.Fatalf("NormalizeIssuer = %q", got)
	}
	// Union across issuer-matched objects, deduplicated and sorted; unmapped groups and other issuers grant nothing.
	got := MapRoles(mappings, "https://idp.example", []string{"unmapped", "sso-reviewers", "sso-tech-leads", "sso-tech-leads"})
	if want := []string{"reviewer", "tech-lead"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("MapRoles = %v, want %v", got, want)
	}
	if got := MapRoles(mappings, "https://idp.example/", []string{"dev"}); !reflect.DeepEqual(got, []string{"developer"}) {
		t.Fatalf("MapRoles trailing slash / dev = %v", got)
	}
	// A raw IdP group named like an internal role grants nothing unless a RoleMapping says so.
	if got := MapRoles(mappings, "https://idp.example", []string{"tech-lead", "operator"}); got != nil {
		t.Fatalf("raw internal-role-shaped groups granted %v", got)
	}
	if got := MapRoles(mappings, "https://idp.example", nil); got != nil {
		t.Fatalf("no groups granted %v", got)
	}
	if got := MapRoles(mappings, "https://unknown.example", []string{"sso-tech-leads"}); got != nil {
		t.Fatalf("an unmatching issuer granted %v", got)
	}

	// The adapter resolves RoleMappings from the API server in its namespace, and mapping changes take effect.
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	mapping := &factoryv1.RoleMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "m", Namespace: "default"},
		Spec: factoryv1.RoleMappingSpec{
			Issuer: "https://idp.example",
			Roles:  []factoryv1.RoleMappingEntry{{Name: "tech-lead", Groups: []string{"sso-tech-leads"}}},
		},
	}
	otherNS := mapping.DeepCopy()
	otherNS.Name, otherNS.Namespace = "other", "other"
	otherNS.Spec.Issuer = "https://idp.example"
	otherNS.Spec.Roles = []factoryv1.RoleMappingEntry{{Name: "admin", Groups: []string{"sso-other-only"}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(mapping, otherNS).Build()
	mapper := &K8sRoleMapper{Client: c, Namespace: "default"}
	ctx := context.Background()
	if got, err := mapper.Roles(ctx, "https://idp.example", []string{"sso-tech-leads"}); err != nil || !reflect.DeepEqual(got, []string{"tech-lead"}) {
		t.Fatalf("K8sRoleMapper.Roles = %v, %v", got, err)
	}
	// Another namespace's mapping (which WOULD grant admin to sso-other-only for the same issuer) does not apply in
	// this namespace: the list is namespace-scoped. This fails if InNamespace is dropped.
	if got, err := mapper.Roles(ctx, "https://idp.example", []string{"sso-other-only"}); err != nil || got != nil {
		t.Fatalf("cross-namespace mapping applied: %v, %v", got, err)
	}
	// A mapping changed in the API server is observed on the next call (no restart).
	var live factoryv1.RoleMapping
	if err := c.Get(ctx, client.ObjectKey{Namespace: "default", Name: "m"}, &live); err != nil {
		t.Fatal(err)
	}
	live.Spec.Roles = append(live.Spec.Roles, factoryv1.RoleMappingEntry{Name: "reviewer", Groups: []string{"sso-reviewers"}})
	if err := c.Update(ctx, &live); err != nil {
		t.Fatal(err)
	}
	if got, err := mapper.Roles(ctx, "https://idp.example", []string{"sso-reviewers"}); err != nil || !reflect.DeepEqual(got, []string{"reviewer"}) {
		t.Fatalf("changed mapping = %v, %v", got, err)
	}
	// A list error fails closed: an error, never the raw groups.
	broken := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return errors.New("api server unavailable")
		},
	}).Build()
	if got, err := (&K8sRoleMapper{Client: broken, Namespace: "default"}).Roles(ctx, "https://idp.example", []string{"sso-tech-leads"}); err == nil || got != nil {
		t.Fatalf("a list error must fail closed, got %v, %v", got, err)
	}

	// MappingAuthenticator: verified groups stay for display, mapped roles are the only authority, and a mapping
	// error is ErrRoleMapping (fail closed).
	inner := stubAuthenticator{p: Principal{Issuer: "https://idp.example", Subject: "alice", Groups: []string{"sso-tech-leads"}}}
	authn := &MappingAuthenticator{Inner: inner, Mapper: mapper}
	p, err := authn.Authenticate(ctx, "token")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(p.Groups, []string{"sso-tech-leads"}) || !reflect.DeepEqual(p.Roles, []string{"tech-lead"}) {
		t.Fatalf("principal groups/roles = %+v", p)
	}
	failing := &MappingAuthenticator{Inner: inner, Mapper: &K8sRoleMapper{Client: broken, Namespace: "default"}}
	if _, err := failing.Authenticate(ctx, "token"); !errors.Is(err, ErrRoleMapping) {
		t.Fatalf("mapping failure = %v, want ErrRoleMapping", err)
	}
	if _, err := (&MappingAuthenticator{Inner: inner}).Authenticate(ctx, "token"); !errors.Is(err, ErrRoleMapping) {
		t.Fatalf("missing mapper = %v, want ErrRoleMapping", err)
	}

	// IsHumanPrincipal refuses system: mapped roles as well as raw groups.
	if (Principal{Issuer: "https://idp", Subject: "alice", Roles: []string{"system:masters"}}).IsHumanPrincipal() {
		t.Fatal("a system: mapped role must be refused before authorization")
	}
	if (Principal{Issuer: "https://idp", Subject: "alice", Roles: []string{"tech-lead"}}).IsHumanPrincipal() != true {
		t.Fatal("a normal mapped role must be allowed")
	}

	// K8sAuthorizer sends the mapped internal roles (never the raw groups) as the SubjectAccessReview groups.
	reviews := &captureReviews{}
	az := &K8sAuthorizer{Reviews: reviews}
	if _, err := az.Allowed(ctx, Request{
		Principal: Principal{Issuer: "https://idp", Subject: "alice", Groups: []string{"sso-tech-leads"}, Roles: []string{"tech-lead"}},
		Verb:      "get", Resource: "workitems", Namespace: "default",
	}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(reviews.spec.Groups, []string{"tech-lead"}) || reviews.spec.User != "alice" {
		t.Fatalf("SubjectAccessReview spec = %+v, want user alice and the mapped role only", reviews.spec)
	}
}

type stubAuthenticator struct{ p Principal }

func (s stubAuthenticator) Authenticate(context.Context, string) (Principal, error) { return s.p, nil }

type captureReviews struct {
	spec authorizationv1.SubjectAccessReviewSpec
}

func (c *captureReviews) Create(_ context.Context, sar *authorizationv1.SubjectAccessReview, _ metav1.CreateOptions) (*authorizationv1.SubjectAccessReview, error) {
	c.spec = *sar.Spec.DeepCopy()
	return &authorizationv1.SubjectAccessReview{}, nil
}
