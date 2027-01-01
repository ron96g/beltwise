// Acceptance tests for M45 — collaboration on work items (ADR-0220, amended by ADR-0221): OIDC identity,
// SubjectAccessReview scoping, role-based gate approvers, one accountable owner, and the console's read/write surface.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/auth/fakeoidc"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
	"github.com/ron96g/beltwise/controlplane/internal/decide"
	"github.com/ron96g/beltwise/controlplane/internal/ownership"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

func pkcePair(verifier string) (string, string) {
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

// AC-M45-1: /login's OIDC sign-in (authorization code + PKCE) yields a verified Principal; unauthenticated requests
// are refused; the explicit loopback unauthenticated mode serves the console without identity but disables
// collaboration. (The console's scene/timeline, session, redirect and logout are proven by the UI acceptance test.)
func TestAC_M45_1_OIDCAndLoopbackMode(t *testing.T) {
	// Authorization code + PKCE against the local OIDC issuer.
	issuer := fakeoidc.New(m45ClientID)
	defer issuer.Close()
	issuer.DefaultUser(fakeoidc.Claims{Subject: "alice", Email: "alice@example.com", Name: "Alice", Groups: []string{"dev"}})
	redirect := "http://console.test/api/auth/callback"
	verifier, challenge := pkcePair(strings.Repeat("a", 43))
	authURL := issuer.AuthorizeURL(redirect, "state-1", challenge)
	if !strings.Contains(authURL, "code_challenge_method=S256") || !strings.Contains(authURL, "code_challenge="+challenge) {
		t.Fatalf("authorize URL lacks PKCE S256: %s", authURL)
	}
	q := issuer.AuthorizeCode(redirect, "state-1", challenge, fakeoidc.Claims{Subject: "alice", Email: "alice@example.com", Name: "Alice", Groups: []string{"dev"}})
	form := url.Values{"grant_type": {"authorization_code"}, "client_id": {m45ClientID}, "code": {q["code"]},
		"redirect_uri": {redirect}, "code_verifier": {verifier}}
	resp, err := http.PostForm(issuer.URL()+"/token", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("token endpoint = %d", resp.StatusCode)
	}
	var tokResp struct {
		IDToken string `json:"id_token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&tokResp); err != nil || tokResp.IDToken == "" {
		t.Fatalf("token response: %v %+v", err, tokResp)
	}
	oidc := auth.NewOIDC(issuer.URL(), m45ClientID)
	p, err := oidc.Authenticate(context.Background(), tokResp.IDToken)
	if err != nil {
		t.Fatalf("verify id_token: %v", err)
	}
	if p.Subject != "alice" || p.Email != "alice@example.com" || len(p.Groups) != 1 || p.Groups[0] != "dev" {
		t.Fatalf("principal = %+v", p)
	}
	// A wrong PKCE verifier is refused by the issuer.
	bad := url.Values{"grant_type": {"authorization_code"}, "client_id": {m45ClientID}, "code": {q["code"]},
		"redirect_uri": {redirect}, "code_verifier": {strings.Repeat("b", 43)}}
	if r, err := http.PostForm(issuer.URL()+"/token", bad); err != nil || r.StatusCode == http.StatusOK {
		t.Fatalf("a wrong verifier was not refused: %v %v", err, r)
	}

	// The authenticated UI listener refuses a request without a token and serves one with a verified token.
	scheme := testScheme(t)
	wf := workflowOf("walk", stage("a"), stage("b"))
	c := testClient(t, scheme, wf, itemOf("item-1", "walk"))
	rig := newM45RigFrom(t, issuer, c, scheme)
	tok := rig.token(t, "alice", "alice@example.com", "dev")
	rig.reviews.grantViewer("alice", "default")
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/workitems", "", ""); code != http.StatusUnauthorized {
		t.Fatalf("no token = %d, want 401", code)
	}
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/workitems", "garbage", ""); code != http.StatusUnauthorized {
		t.Fatalf("bad token = %d, want 401", code)
	}
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/workitems", tok, ""); code != http.StatusOK {
		t.Fatalf("valid token = %d, want 200", code)
	}

	// The explicit loopback unauthenticated mode: serves the console without identity, collaboration disabled.
	loop := &ui.Handler{Client: c, Namespace: "default", Recorder: transcript.NewMemory(),
		Owners: &ownership.Store{Client: c}}
	loopBase := uiServer(t, loop)
	if code, _ := uiGet(t, loopBase, "/api/v1/workitems"); code != http.StatusOK {
		t.Fatalf("loopback read = %d, want 200", code)
	}
	if code, _ := uiPostJSON(t, loopBase, "/api/v1/workitems/item-1/owner", `{"action":"claim"}`); code != http.StatusForbidden {
		t.Fatalf("loopback owner route = %d, want 403 (collaboration disabled)", code)
	}
	// A manual item created in loopback mode has no owner (collaboration is disabled).
	var created ui.ItemSummary
	code, body := uiPostJSON(t, loopBase, "/api/v1/workitems", `{"title":"Local","workflowRef":"walk"}`)
	if code != http.StatusCreated {
		t.Fatalf("loopback create = %d: %s", code, body)
	}
	_ = json.Unmarshal(body, &created)
	if created.Owner != nil {
		t.Fatalf("loopback created item has an owner: %+v", created.Owner)
	}
	_, detailBody := uiGet(t, loopBase, "/api/v1/workitems/"+created.Name)
	var detail ui.ItemDetail
	_ = json.Unmarshal(detailBody, &detail)
	if detail.Collaboration {
		t.Fatalf("collaboration should be disabled in loopback mode")
	}
}

// newM45RigFrom builds the rig reusing an existing fake issuer so the OIDC verification tests share one issuer.
func newM45RigFrom(t *testing.T, issuer *fakeoidc.Issuer, c client.Client, scheme interface{}) *m45Rig {
	t.Helper()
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
	return &m45Rig{c: c, issuer: issuer, oidc: authenticator, reviews: reviews, handler: h, base: uiServer(t, h),
		owners: owners, events: events, lock: lock}
}

// AC-M45-2: the token is verified (JWKS, issuer, audience, expiry); every route/stream checks SubjectAccessReview
// against the target namespace; actor and timestamp are server-attributed, so a client-supplied actor or namespace
// cannot be used.
func TestAC_M45_2_TokenVerificationAndScopedAccess(t *testing.T) {
	issuer := fakeoidc.New(m45ClientID)
	defer issuer.Close()
	oidc := auth.NewOIDC(issuer.URL(), m45ClientID)
	now := time.Now()
	cases := []struct {
		name string
		c    fakeoidc.Claims
	}{
		{"wrong issuer", fakeoidc.Claims{Subject: "alice", Issuer: "http://evil.test"}},
		{"wrong audience", fakeoidc.Claims{Subject: "alice", Audience: "other-client"}},
		{"expired", fakeoidc.Claims{Subject: "alice", IssuedAt: &[]time.Time{now.Add(-2 * time.Hour)}[0], ExpiresIn: time.Hour}},
		{"bad signature", fakeoidc.Claims{Subject: "alice", BadSignature: true}},
		{"no subject", fakeoidc.Claims{Subject: ""}},
	}
	for _, tc := range cases {
		tok, err := issuer.IssueToken(tc.c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := oidc.Authenticate(context.Background(), tok); err == nil {
			t.Fatalf("%s: token was accepted", tc.name)
		}
	}

	art := planArtifactOf("item-s", "item-s-plan-r1-implementation-plan", "plan", `{"v":1}`)
	c := testClient(t, testScheme(t), workflowOf("walk", stage("a")), itemOf("item-s", "walk"), art)
	rig := newM45RigFrom(t, issuer, c, nil)
	// Alice can read and write only in "default".
	rig.reviews.grantViewer("alice", "default")
	rig.reviews.grantOperator("alice", "default")
	alice := rig.token(t, "alice", "alice@example.com", "dev")

	// A list in her namespace is allowed and checked by SAR for the target namespace.
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/workitems", alice, ""); code != http.StatusOK {
		t.Fatalf("in-namespace list = %d", code)
	}
	// A cross-namespace read is refused (the client-supplied namespace is SAR-checked, never trusted).
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/workitems?namespace=other", alice, ""); code != http.StatusForbidden {
		t.Fatalf("cross-namespace read = %d, want 403", code)
	}
	// A cross-namespace write is refused too.
	if code, _ := rig.post(t, "/api/v1/workitems?namespace=other", alice, map[string]any{"title": "x", "workflowRef": "walk"}); code != http.StatusForbidden {
		t.Fatalf("cross-namespace write = %d, want 403", code)
	}
	calls := rig.reviews.callsCopy()
	foundOther := false
	for _, call := range calls {
		if call.User != "alice" || call.ResourceAttributes == nil {
			continue
		}
		if call.ResourceAttributes.Namespace == "other" && call.ResourceAttributes.Verb == "list" && call.ResourceAttributes.Resource == "workitems" {
			foundOther = true
		}
	}
	if !foundOther {
		t.Fatalf("no SubjectAccessReview for the other namespace was made: %+v", calls)
	}

	// A write's actor is the verified principal, never a client-supplied author.
	code, out := rig.post(t, "/api/v1/workitems/item-s/feedback", alice, map[string]any{
		"artifact": art.Name, "comment": "Please clarify", "author": "forged user",
	})
	if code != http.StatusCreated {
		t.Fatalf("feedback = %d: %s", code, out)
	}
	var fbs factoryv1.FeedbackList
	if err := c.List(context.Background(), &fbs, client.InNamespace("default")); err != nil || len(fbs.Items) != 1 {
		t.Fatalf("feedback list: %v %d", err, len(fbs.Items))
	}
	if fbs.Items[0].Spec.Author != issuer.URL()+"#alice" {
		t.Fatalf("feedback author = %q, want the verified principal", fbs.Items[0].Spec.Author)
	}
}

// gateWorkflow is a plan → human-approval gate (tech-lead) → build workflow.
func gateWorkflow(name, role string) *factoryv1.Workflow {
	return workflowOf(name,
		stage("plan", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
		}),
		stage("design", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "architect"}
		}),
		stage("review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:      "human-approval",
				Approvers: []factoryv1.ApproverSpec{{Role: role}},
				Routes:    map[string]factoryv1.GateRoute{"approve": {Next: "build"}},
			}
		}),
		stage("build", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
		}),
	)
}

// AC-M45-3: role-based gate approvers are enforced; the decision records the real Principal; ownership alone grants no
// gate authority.
func TestAC_M45_3_ApproverRolesEnforced(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, gateWorkflow("wf-gate", "tech-lead"), itemOf("item-g", "wf-gate"))
	dp := doneFake()
	wi, ar := reconcilers(scheme, c, dp)
	drive(t, wi, ar, c, "item-g", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	approvals := listApprovals(t, c)
	if len(approvals) != 1 || len(approvals[0].Spec.Approvers) != 1 || approvals[0].Spec.Approvers[0] != "tech-lead" {
		t.Fatalf("approval = %+v", approvals)
	}
	a := approvals[0]

	issuer := fakeoidc.New(m45ClientID)
	defer issuer.Close()
	rig := newM45RigFrom(t, issuer, c, nil)
	rig.handler.Decider = &decide.Gates{Client: c}
	for _, u := range []string{"alice", "bob", "carol"} {
		rig.reviews.grantOperator(u, "default")
	}
	// Bob owns the item but has no approver role; ownership grants no gate authority.
	bob := rig.token(t, "bob", "bob@example.com", "sso-developers")
	var item factoryv1.WorkItem
	_ = c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "item-g"}, &item)
	item.Spec.Owner = &factoryv1.PrincipalSnapshot{Issuer: issuer.URL(), Subject: "bob", Email: "bob@example.com"}
	if err := c.Update(context.Background(), &item); err != nil {
		t.Fatal(err)
	}
	if code, out := rig.post(t, "/api/v1/approvals/"+a.Name+"/decision", bob, map[string]any{"decision": "approve"}); code != http.StatusForbidden {
		t.Fatalf("owner without the role decided: %d %s", code, out)
	}
	carol := rig.token(t, "carol", "carol@example.com")
	if code, _ := rig.post(t, "/api/v1/approvals/"+a.Name+"/decision", carol, map[string]any{"decision": "approve"}); code != http.StatusForbidden {
		t.Fatalf("a collaborator without the role decided: %d", code)
	}
	alice := rig.token(t, "alice", "alice@example.com", "sso-tech-leads")
	if code, out := rig.post(t, "/api/v1/approvals/"+a.Name+"/decision", alice, map[string]any{"decision": "approve"}); code != http.StatusOK {
		t.Fatalf("a collaborator with the role was refused: %d %s", code, out)
	}
	var decided factoryv1.Approval
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: a.Name}, &decided); err != nil {
		t.Fatal(err)
	}
	if decided.Spec.Decision != "approve" || decided.Spec.DecidedBy != issuer.URL()+"#alice" {
		t.Fatalf("decision = %+v", decided.Spec)
	}
}

// AC-M45-4: one accountable owner as a typed principal snapshot; manual items default to their creator; synced and
// existing items stay unassigned until claimed; transfer is optimistic-locked and audited; no ownerReference; ownership
// grants neither access nor approver roles.
func TestAC_M45_4_Owner(t *testing.T) {
	issuer := fakeoidc.New(m45ClientID)
	defer issuer.Close()
	scheme := testScheme(t)
	synced := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "synced-item", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "From the tracker", SourceRef: factoryv1.LocalRef{Name: "github"},
			ExternalRef: &factoryv1.ExternalRef{ID: "42"}, WorkflowRef: &factoryv1.LocalRef{Name: "walk"}},
	}
	existing := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "existing-item", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "Existing", SourceRef: factoryv1.LocalRef{Name: "manual"}},
	}
	c := testClient(t, scheme, workflowOf("walk", stage("a"), stage("b")), synced, existing)
	rig := newM45RigFrom(t, issuer, c, nil)
	rig.reviews.grantOperator("alice", "default")
	rig.reviews.grantOperator("bob", "default")
	rig.reviews.grantViewer("carol", "default") // viewer: no workitems update
	alice := rig.token(t, "alice", "alice@example.com", "dev")
	bob := rig.token(t, "bob", "bob@example.com", "dev")
	carol := rig.token(t, "carol", "carol@example.com", "dev")

	// A manual item defaults to its authenticated creator.
	code, out := rig.post(t, "/api/v1/workitems", alice, map[string]any{"title": "Created by Alice", "workflowRef": "walk"})
	if code != http.StatusCreated {
		t.Fatalf("create = %d: %s", code, out)
	}
	var created ui.ItemSummary
	_ = json.Unmarshal(out, &created)
	if created.Owner == nil || created.Owner.Subject != "alice" || created.Owner.Issuer != issuer.URL() || created.Owner.Email != "alice@example.com" {
		t.Fatalf("creator default owner = %+v", created.Owner)
	}
	// Synced / existing items stay unassigned (never inferred from a source username or agent).
	for _, name := range []string{"synced-item", "existing-item"} {
		if wi := rig.getItem(t, name); wi.Spec.Owner != nil {
			t.Fatalf("%s has an inferred owner: %+v", name, wi.Spec.Owner)
		}
	}

	// A viewer cannot claim or transfer.
	if code, _ := rig.post(t, "/api/v1/workitems/synced-item/owner", carol, map[string]any{"action": "claim"}); code != http.StatusForbidden {
		t.Fatalf("viewer claim = %d, want 403", code)
	}
	// Claim by an operator sets the caller as owner and is audited by the controller (spec annotation → status history).
	if code, out := rig.post(t, "/api/v1/workitems/synced-item/owner", bob, map[string]any{"action": "claim"}); code != http.StatusOK {
		t.Fatalf("claim = %d: %s", code, out)
	}
	claimed := rig.getItem(t, "synced-item")
	if claimed.Spec.Owner == nil || claimed.Spec.Owner.Subject != "bob" {
		t.Fatalf("claimed owner = %+v", claimed.Spec.Owner)
	}
	// Ownership is not a Kubernetes ownerReference.
	for _, ref := range claimed.OwnerReferences {
		if ref.Kind == "Principal" || ref.Kind == "User" {
			t.Fatalf("ownership became an ownerReference: %+v", ref)
		}
	}
	// A second claim conflicts; assign on an owned item conflicts.
	if code, _ := rig.post(t, "/api/v1/workitems/synced-item/owner", alice, map[string]any{"action": "claim"}); code != http.StatusConflict {
		t.Fatalf("second claim = %d, want 409", code)
	}
	if code, _ := rig.post(t, "/api/v1/workitems/synced-item/owner", alice, map[string]any{"action": "assign", "subject": "alice", "email": "alice@example.com"}); code != http.StatusConflict {
		t.Fatalf("assign on owned item = %d, want 409", code)
	}
	// Transfer is optimistic-locked: a stale resourceVersion is a conflict.
	rv := claimed.ResourceVersion
	if code, _ := rig.post(t, "/api/v1/workitems/synced-item/owner", bob, map[string]any{
		"action": "transfer", "subject": "alice", "email": "alice@example.com", "resourceVersion": "999999"}); code != http.StatusConflict {
		t.Fatalf("stale transfer = %d, want 409", code)
	}
	if code, out := rig.post(t, "/api/v1/workitems/synced-item/owner", bob, map[string]any{
		"action": "transfer", "subject": "alice", "email": "alice@example.com", "resourceVersion": rv}); code != http.StatusOK {
		t.Fatalf("transfer = %d: %s", code, out)
	}
	// Assign on an unassigned item names the target.
	if code, out := rig.post(t, "/api/v1/workitems/existing-item/owner", alice, map[string]any{
		"action": "assign", "subject": "bob", "email": "bob@example.com"}); code != http.StatusOK {
		t.Fatalf("assign = %d: %s", code, out)
	}
	// The controller records the audited history (actor + action + from/to).
	wi, _ := reconcilers(scheme, c, runtimepkg.NewFake())
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "synced-item"}}); err != nil {
		t.Fatal(err)
	}
	after := rig.getItem(t, "synced-item")
	if len(after.Status.OwnerHistory) != 2 {
		t.Fatalf("owner history = %+v, want 2 changes", after.Status.OwnerHistory)
	}
	first, second := after.Status.OwnerHistory[0], after.Status.OwnerHistory[1]
	if first.Action != "claim" || first.Actor != issuer.URL()+"#bob" || first.To.Subject != "bob" || first.From != nil {
		t.Fatalf("first change = %+v", first)
	}
	if second.Action != "transfer" || second.Actor != issuer.URL()+"#bob" || second.From == nil || second.From.Subject != "bob" ||
		second.To.Subject != "alice" {
		t.Fatalf("second change = %+v", second)
	}

	// An operator who is not the owner may transfer ownership (authorized by workitems update; ADR-0220 §2), while an
	// ownership grant gives no namespace access or approver role: Carol (viewer) owning an item still cannot write it.
	if code, out := rig.post(t, "/api/v1/workitems/existing-item/owner", alice, map[string]any{
		"action": "transfer", "subject": "carol", "email": "carol@example.com"}); code != http.StatusOK {
		t.Fatalf("non-owner operator transfer = %d: %s", code, out)
	}
	carolOwned := rig.getItem(t, "existing-item")
	if carolOwned.Spec.Owner == nil || carolOwned.Spec.Owner.Subject != "carol" {
		t.Fatalf("carol should own existing-item: %+v", carolOwned.Spec.Owner)
	}
	if code, _ := rig.post(t, "/api/v1/workitems/existing-item/restart", carol, map[string]any{}); code != http.StatusForbidden {
		t.Fatalf("owner without update access restarted: %d, want 403", code)
	}
}

// AC-M45-7: collaborators with namespace access read the item's phases, artifacts, evidence, runs and transcripts and
// use Rivet explanations as themselves; a viewer's Discussion/Rivet RBAC is proven by AC-M45-9; agents, source sync,
// run-scoped tokens and machine (system:) identities cannot act as a human owner or collaborator; generic writes are
// scoped by the caller's shared authorization.
func TestAC_M45_7_CollaboratorAccessAndMachineRefusal(t *testing.T) {
	issuer := fakeoidc.New(m45ClientID)
	defer issuer.Close()
	scheme := testScheme(t)
	art := planArtifactOf("collab-item", "collab-item-plan-r1-implementation-plan", "plan", `{"plan":1}`)
	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "collab-item-plan-r1", Namespace: "default", OwnerReferences: ownedByItem("collab-item")},
		Spec:       factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "collab-item"}, AgentRef: factoryv1.LocalRef{Name: "planner"}, Stage: "plan", Step: "plan"},
	}
	run.Status.Phase = factoryv1.RunSucceeded
	item := itemOf("collab-item", "walk")
	c := testClient(t, scheme, workflowOf("walk", stage("plan"), stage("next")), item, art, run)
	recorder := transcript.NewMemory()
	_ = recorder.Observe(context.Background(), "collab-item-plan-r1", "assistant", "observed")
	rig := newM45RigFrom(t, issuer, c, nil)
	rig.handler.Recorder = recorder
	rig.handler.Tokens = tokens.NewIssuer()
	rig.reviews.grantViewer("viewer", "default")
	viewer := rig.token(t, "viewer", "viewer@example.com")

	// Reads: item detail (with artifacts, phases, evidence), run transcript.
	for _, path := range []string{"/api/v1/workitems", "/api/v1/workitems/collab-item", "/api/v1/transcripts/collab-item-plan-r1",
		"/api/v1/resources", "/api/v1/resources/workitems", "/api/v1/resources/workitems/collab-item"} {
		if code, body, _ := rig.do(t, http.MethodGet, path, viewer, ""); code != http.StatusOK {
			t.Fatalf("GET %s = %d: %s", path, code, body)
		}
	}
	// Viewers cannot write work items, claim ownership or restart (shared authorization).
	for _, req := range []struct {
		path string
		body any
	}{
		{"/api/v1/workitems", map[string]any{"title": "nope", "workflowRef": "walk"}},
		{"/api/v1/workitems/collab-item/owner", map[string]any{"action": "claim"}},
		{"/api/v1/workitems/collab-item/restart", map[string]any{}},
	} {
		if code, _ := rig.post(t, req.path, viewer, req.body); code != http.StatusForbidden {
			t.Fatalf("viewer %s = %d, want 403", req.path, code)
		}
	}
	// Rivet / an explanation acts as the caller (server-attributed askedBy) and is SAR-scoped.
	code, out := rig.post(t, "/api/v1/explanations", viewer, map[string]any{
		"workItem": "collab-item", "run": "collab-item-plan-r1", "question": "Why this plan?", "via": "rivet"})
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("viewer explanation = %d: %s", code, out)
	}
	var exs factoryv1.ExplanationList
	_ = c.List(context.Background(), &exs, client.InNamespace("default"))
	if len(exs.Items) != 1 || !strings.HasPrefix(exs.Items[0].Spec.AskedBy, issuer.URL()+"#viewer") {
		t.Fatalf("explanation askedBy = %+v", exs.Items)
	}

	// A run-scoped machine token is never accepted by the UI listener (OIDC only).
	runToken, err := rig.handler.Tokens.Ensure("some-run", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/workitems", runToken, ""); code != http.StatusUnauthorized {
		t.Fatalf("a run-scoped token reached the UI API: %d", code)
	}
	// A machine (service-account) identity cannot act as a human collaborator or claim ownership.
	rig.reviews.grantOperator("system:serviceaccount:factory:manager", "default")
	machine := rig.token(t, "system:serviceaccount:factory:manager", "", "system:masters")
	if code, _ := rig.post(t, "/api/v1/workitems/collab-item/owner", machine, map[string]any{"action": "claim"}); code != http.StatusForbidden {
		t.Fatalf("machine claim = %d, want 403", code)
	}
	// A synced item never gets an owner inferred from its source or an agent.
	synced := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "synced-2", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "x", SourceRef: factoryv1.LocalRef{Name: "github"}, ExternalRef: &factoryv1.ExternalRef{ID: "7"}}}
	if err := c.Create(context.Background(), synced); err != nil {
		t.Fatal(err)
	}
	if got := rig.getItem(t, "synced-2"); got.Spec.Owner != nil {
		t.Fatalf("synced item got an inferred owner: %+v", got.Spec.Owner)
	}
}

// AC-M45-8: the UI API exposes the owner, the collaboration flag, the verified principal and the caller's permissions;
// the ownership write route is on the UI listener only behind Principal and authorization, and SSE only carries the
// caller's namespace. (The console rendering is proven by the UI acceptance test.)
func TestAC_M45_8_UISurfaceAndScopedSSE(t *testing.T) {
	issuer := fakeoidc.New(m45ClientID)
	defer issuer.Close()
	scheme := testScheme(t)
	uiItem := itemOf("ui-item", "walk")
	uiItem.Spec.Revision = "abc123"
	c := testClient(t, scheme, workflowOf("walk", stage("plan")), uiItem)
	rig := newM45RigFrom(t, issuer, c, nil)
	rig.reviews.grantOperator("alice", "default")
	rig.reviews.grantViewer("bob", "default")
	alice := rig.token(t, "alice", "alice@example.com", "owner")
	bob := rig.token(t, "bob", "bob@example.com")

	// Alice claims the item (so the detail shows owner + canWrite for her, not for Bob).
	if code, out := rig.post(t, "/api/v1/workitems/ui-item/owner", alice, map[string]any{"action": "claim"}); code != http.StatusOK {
		t.Fatalf("claim = %d: %s", code, out)
	}
	code, detailBody, _ := rig.do(t, http.MethodGet, "/api/v1/workitems/ui-item", alice, "")
	if code != http.StatusOK {
		t.Fatalf("detail = %d", code)
	}
	var detail ui.ItemDetail
	if err := json.Unmarshal(detailBody, &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.Collaboration || detail.Item.Owner == nil || detail.Item.Owner.Subject != "alice" {
		t.Fatalf("detail collaboration/owner = %v %+v", detail.Collaboration, detail.Item.Owner)
	}
	if !detail.Permissions.CanWrite {
		t.Fatalf("alice permissions = %+v", detail.Permissions)
	}
	if detail.Principal == nil || detail.Principal.Subject != "alice" {
		t.Fatalf("detail principal = %+v", detail.Principal)
	}
	// Bob sees the item but cannot write.
	_, bobBody, _ := rig.do(t, http.MethodGet, "/api/v1/workitems/ui-item", bob, "")
	var bobDetail ui.ItemDetail
	_ = json.Unmarshal(bobBody, &bobDetail)
	if bobDetail.Permissions.CanWrite {
		t.Fatalf("bob permissions = %+v", bobDetail.Permissions)
	}

	// The write route is POST-only (405), refuses an unauthenticated call (401) and unknown names (404).
	if code, _ := uiPostJSON(t, rig.base, "/api/v1/workitems/ui-item/owner", `{"action":"claim"}`); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated owner route = %d, want 401", code)
	}
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/workitems/ui-item/owner", alice, ""); code != http.StatusMethodNotAllowed &&
		code != http.StatusNotFound {
		t.Fatalf("GET owner route = %d", code)
	}
	if code, _ := rig.post(t, "/api/v1/workitems/nope/owner", alice, map[string]any{"action": "claim"}); code != http.StatusNotFound {
		t.Fatalf("unknown item owner route = %d, want 404", code)
	}
	// A services listener (the runtime mux) never serves these routes.
	if code, _ := uiPostJSON(t, uiServer(t, http.NewServeMux()), "/api/v1/workitems/ui-item/owner", `{"action":"claim"}`); code != http.StatusNotFound {
		t.Fatalf("services listener served the owner route: %d", code)
	}

	// SSE: the caller's namespace is SAR-checked; only its namespace's events are streamed.
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, rig.base+"/api/v1/events", nil)
	req.Header.Set("Authorization", "Bearer "+alice)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rig.events.ch <- ui.ChangeEvent{Type: "change", Kind: "WorkItem", Name: "secret-other", Namespace: "other"}
	rig.events.ch <- ui.ChangeEvent{Type: "change", Kind: "WorkItem", Name: "mine", Namespace: "default"}
	time.Sleep(150 * time.Millisecond)
	cancel()
	stream, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(stream), "secret-other") {
		t.Fatalf("the SSE stream carried another namespace's event: %s", stream)
	}
	if !strings.Contains(string(stream), `"mine"`) {
		t.Fatalf("the SSE stream did not carry the caller's namespace: %s", stream)
	}
	// A request for another namespace is refused by SAR.
	if code, _, _ := rig.do(t, http.MethodGet, "/api/v1/events?namespace=other", alice, ""); code != http.StatusForbidden {
		t.Fatalf("cross-namespace SSE = %d, want 403", code)
	}
}
