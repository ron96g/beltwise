// Acceptance test for M45-13: IdP OIDC groups are mapped to internal roles through RoleMapping definition CRs and only
// the mapped roles carry authority (ADR-0223). Runs against a real envtest API server with the shipped CRDs, the
// shipped RBAC YAML and the real SubjectAccessReview authorizer.
// Registry: acceptance/criteria.yaml (AC-M45-13).
package acceptance

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// AC-M45-13: OIDC raw groups are mapped via RoleMapping (issuer-matched) to internal roles; only mapped roles authorize
// SAR and gate approval; unmapped groups grant nothing; mapping changes are resolved from the API server; a client
// cannot supply roles.
func TestAC_M45_13_RoleMappingControlsAuthority(t *testing.T) {
	e := startM45Env(t)
	ctx := context.Background()

	// Remove the default tech-lead grant so the mapping's issuer matching and live resolution are exercised below;
	// add a mapping for a DIFFERENT issuer that would grant tech-lead — it must never apply to this issuer's tokens.
	var base factoryv1.RoleMapping
	if err := e.client.Get(ctx, client.ObjectKey{Namespace: "default", Name: "m45-role-mapping"}, &base); err != nil {
		t.Fatalf("get default RoleMapping: %v", err)
	}
	base.Spec.Roles = []factoryv1.RoleMappingEntry{
		{Name: "viewer", Groups: []string{"sso-viewers"}},
		{Name: "operator", Groups: []string{"sso-operators"}},
		{Name: "developer", Groups: []string{"sso-developers"}},
	}
	if err := e.client.Update(ctx, &base); err != nil {
		t.Fatalf("update RoleMapping: %v", err)
	}
	otherIssuer := &factoryv1.RoleMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "m45-other-issuer", Namespace: "default"},
		Spec: factoryv1.RoleMappingSpec{
			Issuer: "https://other-idp.example/",
			Roles:  []factoryv1.RoleMappingEntry{{Name: "tech-lead", Groups: []string{"sso-tech-leads"}}},
		},
	}
	if err := e.client.Create(ctx, otherIssuer); err != nil {
		t.Fatalf("create other-issuer RoleMapping: %v", err)
	}

	// A workflow with a tech-lead human-approval gate.
	wf := multiStepWorkflow("gate-role-mapping")
	if err := e.client.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "role-mapping-item", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "Role mapping item", SourceRef: factoryv1.LocalRef{Name: "manual"},
			WorkflowRef: &factoryv1.LocalRef{Name: wf.Name}, Revision: "rev-1"},
	}
	if err := e.client.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	e.waitItem("role-mapping-item", 20*time.Second, func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "review" && i.Status.Phase == factoryv1.WorkItemPhase("AwaitingApproval")
	})
	approvals := listApprovals(t, e.client)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	approval := approvals[0]

	// A mapped operator role authorizes SAR (Group binding on the internal role `operator`) but is not tech-lead.
	operator := e.token("dana", "sso-operators")
	if code, out := e.post("/api/v1/approvals/"+approval.Name+"/decision", operator, map[string]any{"decision": "approve"}); code != 403 {
		t.Fatalf("operator-only decision = %d: %s, want 403", code, out)
	}
	// A raw IdP group named exactly like an internal role grants nothing unless mapped, and a client cannot supply
	// roles/groups in the body to escalate.
	rawLikeRole := e.token("dana", "sso-operators", "tech-lead")
	if code, out := e.post("/api/v1/approvals/"+approval.Name+"/decision", rawLikeRole, map[string]any{
		"decision": "approve", "roles": []string{"tech-lead"}, "groups": []string{"tech-lead"},
	}); code != 403 {
		t.Fatalf("client-supplied roles/raw group decision = %d: %s, want 403", code, out)
	}
	// An unmapped raw group (even one named like an internal role that HAS a Kubernetes Group RoleBinding) does not
	// authorize SAR: only mapped internal roles are sent to the SubjectAccessReview.
	rawOperator := e.token("eve", "operator")
	if code, out := e.get("/api/v1/workitems", rawOperator); code != 403 {
		t.Fatalf("raw group named like the operator role = %d: %s, want 403", code, out)
	}
	// A mapped viewer role authorizes reading through the shipped viewer ClusterRole bound to Group viewer.
	viewer := e.token("frank", "sso-viewers")
	if code, out := e.get("/api/v1/workitems", viewer); code != 200 {
		t.Fatalf("mapped viewer role read = %d: %s, want 200", code, out)
	}
	// /api/v1/auth/me exposes the raw IdP groups (display/audit) beside the mapped internal roles, deterministically
	// sorted.
	meTok := e.token("dana", "sso-operators", "sso-developers")
	code, meBody := e.get("/api/v1/auth/me", meTok)
	if code != 200 {
		t.Fatalf("/api/v1/auth/me = %d: %s", code, meBody)
	}
	var me struct {
		Groups []string `json:"groups"`
		Roles  []string `json:"roles"`
	}
	if err := json.Unmarshal(meBody, &me); err != nil {
		t.Fatal(err)
	}
	if len(me.Groups) != 2 || me.Groups[0] != "sso-operators" || len(me.Roles) != 2 || me.Roles[0] != "developer" || me.Roles[1] != "operator" {
		t.Fatalf("/api/v1/auth/me = %+v, want raw groups beside mapped roles [developer operator]", me)
	}

	// Issuer matching: the other-issuer mapping granting tech-lead to sso-tech-leads must NOT apply to this token.
	techLeadGroup := e.token("dana", "sso-operators", "sso-tech-leads")
	if code, out := e.post("/api/v1/approvals/"+approval.Name+"/decision", techLeadGroup, map[string]any{"decision": "approve"}); code != 403 {
		t.Fatalf("decision matched a foreign issuer's mapping = %d: %s, want 403", code, out)
	}

	// Mapping changes are resolved from the API server without a restart: add an issuer-matched RoleMapping object
	// (trailing slash normalized; multiple objects union). The same token can now approve the gate.
	matched := &factoryv1.RoleMapping{
		ObjectMeta: metav1.ObjectMeta{Name: "m45-tech-leads", Namespace: "default"},
		Spec: factoryv1.RoleMappingSpec{
			Issuer: e.issuer.URL() + "/",
			Roles:  []factoryv1.RoleMappingEntry{{Name: "tech-lead", Groups: []string{"sso-tech-leads"}}},
		},
	}
	if err := e.client.Create(ctx, matched); err != nil {
		t.Fatalf("create matching RoleMapping: %v", err)
	}
	if code, out := e.post("/api/v1/approvals/"+approval.Name+"/decision", techLeadGroup, map[string]any{"decision": "approve"}); code != 200 {
		t.Fatalf("decision after mapping change = %d: %s, want 200", code, out)
	}
	var decided factoryv1.Approval
	if err := e.client.Get(ctx, client.ObjectKey{Namespace: "default", Name: approval.Name}, &decided); err != nil {
		t.Fatal(err)
	}
	if decided.Spec.Decision != "approve" || decided.Spec.DecidedBy != e.issuer.URL()+"#dana" {
		t.Fatalf("decision = %+v, want approve by the real principal", decided.Spec)
	}

	// The shipped CRD schema rejects invalid declarations at admission: empty/blank names and groups, system:-prefixed
	// role names and groups (case-insensitively), and a blank issuer — matching the mapper's fail-closed rule.
	invalid := []struct {
		name string
		spec factoryv1.RoleMappingSpec
	}{
		{"invalid-empty-name", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "", Groups: []string{"g"}}}}},
		{"invalid-blank-name", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "   ", Groups: []string{"g"}}}}},
		{"invalid-empty-groups", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "r", Groups: []string{}}}}},
		{"invalid-blank-group", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "r", Groups: []string{"   "}}}}},
		{"invalid-system-role", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "system:masters", Groups: []string{"g"}}}}},
		{"invalid-system-role-case", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "System:masters", Groups: []string{"g"}}}}},
		{"invalid-system-group", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "r", Groups: []string{"system:admins"}}}}},
		{"invalid-system-group-case", factoryv1.RoleMappingSpec{Issuer: "https://idp.example", Roles: []factoryv1.RoleMappingEntry{{Name: "r", Groups: []string{"System:Admins"}}}}},
		{"invalid-blank-issuer", factoryv1.RoleMappingSpec{Issuer: "   ", Roles: []factoryv1.RoleMappingEntry{{Name: "r", Groups: []string{"g"}}}}},
	}
	for _, tc := range invalid {
		obj := &factoryv1.RoleMapping{
			ObjectMeta: metav1.ObjectMeta{Name: tc.name, Namespace: "default"},
			Spec:       tc.spec,
		}
		if err := e.client.Create(ctx, obj); err == nil {
			t.Errorf("RoleMapping %s was accepted, want the CRD schema to reject it", tc.name)
		}
	}
}
