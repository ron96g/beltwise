// Shared rig for the M45 acceptance tests (ADR-0220): a fake OIDC issuer, a fake SubjectAccessReview backend, the real
// K8sAuthorizer and the UI handler with collaboration wired, plus a fake event stream for the SSE namespace test.
package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	authorizationv1 "k8s.io/api/authorization/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/auth/fakeoidc"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
	"github.com/ron96g/beltwise/controlplane/internal/ownership"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

const m45ClientID = "console"

// fakeReviews answers Kubernetes SubjectAccessReviews from an explicit grant table and records every call.
type fakeReviews struct {
	mu    sync.Mutex
	allow map[string]bool
	calls []authorizationv1.SubjectAccessReviewSpec
}

func newFakeReviews() *fakeReviews { return &fakeReviews{allow: map[string]bool{}} }

func sarKey(user, group, ns, verb, resource string) string {
	return user + "|" + group + "|" + ns + "|" + verb + "|" + resource
}

// grant allows user to perform the verbs on the resource in namespace ns (group may be empty).
func (f *fakeReviews) grant(user, ns, group string, resource string, verbs ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range verbs {
		f.allow[sarKey(user, group, ns, v, resource)] = true
	}
}

// grantViewer grants the shipped viewer role's accesses for the resource list in ns.
func (f *fakeReviews) grantViewer(user, ns string) {
	f.grant(user, ns, "", "workitems", "get", "list", "watch")
	f.grant(user, ns, "", "agentruns", "get", "list", "watch")
	f.grant(user, ns, "", "checkruns", "get", "list", "watch")
	f.grant(user, ns, "", "artifacts", "get", "list", "watch")
	f.grant(user, ns, "", "approvals", "get", "list", "watch")
	f.grant(user, ns, "", "clarifications", "get", "list", "watch")
	f.grant(user, ns, "", "workflows", "get", "list", "watch")
	f.grant(user, ns, "", "explanations", "get", "list", "watch", "create", "update")
	f.grant(user, ns, "", "discussions", "get", "list", "watch", "create", "update")
	f.grant(user, ns, "", "feedbacks", "get", "list", "watch", "create", "update")
	f.grant(user, ns, "", "sources", "get", "list", "watch")
}

// grantOperator grants the shipped operator role's accesses in ns.
func (f *fakeReviews) grantOperator(user, ns string) {
	f.grantViewer(user, ns)
	f.grant(user, ns, "", "workitems", "create", "update", "patch")
	f.grant(user, ns, "", "approvals", "update", "patch")
	f.grant(user, ns, "", "clarifications", "update", "patch")
}

func (f *fakeReviews) callsCopy() []authorizationv1.SubjectAccessReviewSpec {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]authorizationv1.SubjectAccessReviewSpec(nil), f.calls...)
}

func (f *fakeReviews) Create(_ context.Context, sar *authorizationv1.SubjectAccessReview, _ metav1.CreateOptions) (*authorizationv1.SubjectAccessReview, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, *sar.Spec.DeepCopy())
	out := &authorizationv1.SubjectAccessReview{}
	ra := sar.Spec.ResourceAttributes
	if ra == nil {
		return out, nil
	}
	for _, g := range append([]string{""}, sar.Spec.Groups...) {
		if f.allow[sarKey(sar.Spec.User, g, ra.Namespace, ra.Verb, ra.Resource)] {
			out.Status.Allowed = true
			return out, nil
		}
	}
	return out, nil
}

// m45EventStream is a fake change feed the SSE test pushes notices into.
type m45EventStream struct {
	ch chan ui.ChangeEvent
}

func (s *m45EventStream) Subscribe() (<-chan ui.ChangeEvent, func()) { return s.ch, func() {} }

type m45Rig struct {
	c       client.Client
	issuer  *fakeoidc.Issuer
	oidc    auth.Authenticator
	reviews *fakeReviews
	handler *ui.Handler
	base    string
	owners  *ownership.Store
	events  *m45EventStream
	lock    *collab.Mutex
}

// m45RoleMapping is the default RoleMapping the M45 rigs apply for their fake issuer: IdP groups are distinct from the
// internal roles they grant (ADR-0223), and no raw group name is an internal role.
func m45RoleMapping(issuer string) *factoryv1.RoleMapping {
	return &factoryv1.RoleMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "m45-role-mapping", Namespace: "default"},
		Spec: factoryv1.RoleMappingSpec{
			Issuer: issuer,
			Roles: []factoryv1.RoleMappingEntry{
				{Name: "viewer", Groups: []string{"sso-viewers"}},
				{Name: "operator", Groups: []string{"sso-operators"}},
				{Name: "developer", Groups: []string{"sso-developers"}},
				{Name: "tech-lead", Groups: []string{"sso-tech-leads"}},
			},
		},
	}
}

// applyM45RoleMapping creates the default RoleMapping for the fake issuer in the rig's client.
func applyM45RoleMapping(t *testing.T, c client.Client, issuer string) *factoryv1.RoleMapping {
	t.Helper()
	m := m45RoleMapping(issuer)
	if err := c.Create(context.Background(), m); err != nil {
		t.Fatalf("apply RoleMapping: %v", err)
	}
	return m
}

// mappedAuthenticator wraps OIDC verification with the RoleMapping resolver reading the rig's client (ADR-0223).
func mappedAuthenticator(issuerURL string, reader client.Reader) auth.Authenticator {
	return &auth.MappingAuthenticator{
		Inner:  auth.NewOIDC(issuerURL, m45ClientID),
		Mapper: &auth.K8sRoleMapper{Client: reader, Namespace: "default"},
	}
}

// newM45Rig builds an authenticated collaboration rig over objs (scheme: testScheme).
func newM45Rig(t *testing.T, objs ...client.Object) *m45Rig {
	t.Helper()
	issuer := fakeoidc.New(m45ClientID)
	t.Cleanup(issuer.Close)
	scheme := testScheme(t)
	c := testClient(t, scheme, objs...)
	applyM45RoleMapping(t, c, issuer.URL())
	reviews := newFakeReviews()
	lock := &collab.Mutex{}
	owners := &ownership.Store{Client: c, Lock: lock}
	events := &m45EventStream{ch: make(chan ui.ChangeEvent, 8)}
	authenticator := mappedAuthenticator(issuer.URL(), c)
	h := &ui.Handler{
		Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
		Authenticated: true, Authenticator: authenticator,
		Authorizer: &auth.K8sAuthorizer{Reviews: reviews},
		Owners:     owners, Events: events, Heartbeat: 50 * 1e6,
	}
	base := uiServer(t, h)
	return &m45Rig{c: c, issuer: issuer, oidc: authenticator, reviews: reviews, handler: h, base: base,
		owners: owners, events: events, lock: lock}
}

func (r *m45Rig) token(t *testing.T, sub, email string, groups ...string) string {
	t.Helper()
	tok, err := r.issuer.IssueToken(fakeoidc.Claims{Subject: sub, Email: email, Name: email, Groups: groups})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// do performs an authenticated (token may be empty) request against the rig's UI API.
func (r *m45Rig) do(t *testing.T, method, path, token, body string) (int, []byte, http.Header) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, r.base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out, resp.Header
}

func (r *m45Rig) post(t *testing.T, path, token string, body any) (int, []byte) {
	t.Helper()
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	code, out, _ := r.do(t, http.MethodPost, path, token, raw)
	return code, out
}

func (r *m45Rig) getItem(t *testing.T, name string) factoryv1.WorkItem {
	t.Helper()
	var wi factoryv1.WorkItem
	if err := r.c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: name}, &wi); err != nil {
		t.Fatal(err)
	}
	return wi
}

func planArtifactOf(item, name, stage, content string) *factoryv1.Artifact {
	return &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "default", UID: types.UID("uid-" + name),
			OwnerReferences: ownedByItem(item), CreationTimestamp: at(5),
		},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: item},
			Stage:           stage,
			ArtifactTypeRef: factoryv1.LocalRef{Name: "implementation-plan"},
			Content:         content,
			ProducedBy:      &factoryv1.LocalRef{Name: item + "-" + stage + "-r1"},
		},
	}
}
