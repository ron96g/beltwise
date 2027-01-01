package ui

import (
	"net/http"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// The read-only resource browser (ADR-0130 §2): a registry of the CRDs the console can browse (rule 4 — a registry,
// not a switch), plus the routes that list a kind and read one resource. It reads resources through the
// controller-runtime client (typed lists, converted to unstructured for the payload) and never reads a Secret; the
// only secret-shaped field it could return is a `secretRef: { name }` (rule 16).

const (
	scopeRuntime     = "runtime"
	scopeDefinition  = "definition"
	scopeIntegration = "integration"
)

// browsableKind declares one CRD the console can browse: its kind, its plural, its scope and the constructors the
// generic list/get routes use.
type browsableKind struct {
	Kind   string
	Plural string
	Scope  string
	// Resource is the Kubernetes RBAC resource plural the route authorizes against; defaults to Plural when empty
	// (e.g. the `feedback` UI plural maps to the CRD resource `feedbacks`).
	Resource string
	NewList  func() client.ObjectList
	New      func() client.Object
}

// browsableKinds is the registry: one entry per v2 CRD (ADR-0130 §2). Adding a kind is adding an entry here — no route
// or nav change (rule 4).
func browsableKinds() []browsableKind {
	return []browsableKind{
		// Runtime resources: the work the factory is doing.
		{Kind: "WorkItem", Plural: "workitems", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.WorkItemList{} }, New: func() client.Object { return &factoryv1.WorkItem{} }},
		{Kind: "AgentRun", Plural: "agentruns", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.AgentRunList{} }, New: func() client.Object { return &factoryv1.AgentRun{} }},
		{Kind: "Workspace", Plural: "workspaces", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.WorkspaceList{} }, New: func() client.Object { return &factoryv1.Workspace{} }},
		{Kind: "CheckRun", Plural: "checkruns", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.CheckRunList{} }, New: func() client.Object { return &factoryv1.CheckRun{} }},
		{Kind: "Artifact", Plural: "artifacts", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.ArtifactList{} }, New: func() client.Object { return &factoryv1.Artifact{} }},
		{Kind: "Approval", Plural: "approvals", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.ApprovalList{} }, New: func() client.Object { return &factoryv1.Approval{} }},
		{Kind: "Clarification", Plural: "clarifications", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.ClarificationList{} }, New: func() client.Object { return &factoryv1.Clarification{} }},
		{Kind: "Feedback", Plural: "feedback", Resource: "feedbacks", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.FeedbackList{} }, New: func() client.Object { return &factoryv1.Feedback{} }},
		{Kind: "OutboxMessage", Plural: "outboxmessages", Scope: scopeRuntime,
			NewList: func() client.ObjectList { return &factoryv1.OutboxMessageList{} }, New: func() client.Object { return &factoryv1.OutboxMessage{} }},
		// Definitions: the authored configuration (rule 22).
		{Kind: "Workflow", Plural: "workflows", Scope: scopeDefinition,
			NewList: func() client.ObjectList { return &factoryv1.WorkflowList{} }, New: func() client.Object { return &factoryv1.Workflow{} }},
		{Kind: "Agent", Plural: "agents", Scope: scopeDefinition,
			NewList: func() client.ObjectList { return &factoryv1.AgentList{} }, New: func() client.Object { return &factoryv1.Agent{} }},
		{Kind: "Skill", Plural: "skills", Scope: scopeDefinition,
			NewList: func() client.ObjectList { return &factoryv1.SkillList{} }, New: func() client.Object { return &factoryv1.Skill{} }},
		{Kind: "ArtifactType", Plural: "artifacttypes", Scope: scopeDefinition,
			NewList: func() client.ObjectList { return &factoryv1.ArtifactTypeList{} }, New: func() client.Object { return &factoryv1.ArtifactType{} }},
		{Kind: "ApprovalPolicy", Plural: "approvalpolicies", Scope: scopeDefinition,
			NewList: func() client.ObjectList { return &factoryv1.ApprovalPolicyList{} }, New: func() client.Object { return &factoryv1.ApprovalPolicy{} }},
		{Kind: "RoleMapping", Plural: "rolemappings", Scope: scopeDefinition,
			NewList: func() client.ObjectList { return &factoryv1.RoleMappingList{} }, New: func() client.Object { return &factoryv1.RoleMapping{} }},
		// Integrations: the external systems the factory reaches.
		{Kind: "Repository", Plural: "repositories", Scope: scopeIntegration,
			NewList: func() client.ObjectList { return &factoryv1.RepositoryList{} }, New: func() client.Object { return &factoryv1.Repository{} }},
		{Kind: "Source", Plural: "sources", Scope: scopeIntegration,
			NewList: func() client.ObjectList { return &factoryv1.SourceList{} }, New: func() client.Object { return &factoryv1.Source{} }},
		{Kind: "ModelProvider", Plural: "modelproviders", Scope: scopeIntegration,
			NewList: func() client.ObjectList { return &factoryv1.ModelProviderList{} }, New: func() client.Object { return &factoryv1.ModelProvider{} }},
		{Kind: "SandboxProfile", Plural: "sandboxprofiles", Scope: scopeIntegration,
			NewList: func() client.ObjectList { return &factoryv1.SandboxProfileList{} }, New: func() client.Object { return &factoryv1.SandboxProfile{} }},
	}
}

// kindByPlural resolves a browsable kind from the registry (no switch; rule 4).
func kindByPlural(plural string) (browsableKind, bool) {
	for _, k := range browsableKinds() {
		if k.Plural == plural {
			return k, true
		}
	}
	return browsableKind{}, false
}

// rbacResource is the resource name a browsable kind authorizes against (its CRD plural).
func (k browsableKind) rbacResource() string {
	if k.Resource != "" {
		return k.Resource
	}
	return k.Plural
}

// resourceRBACName maps a resource-browser plural to its Kubernetes RBAC resource name (unknown plurals map to
// themselves, so a SubjectAccessReview still denies them unless an admin granted that name).
func resourceRBACName(plural string) string {
	if k, ok := kindByPlural(plural); ok {
		return k.rbacResource()
	}
	return plural
}

// listKinds returns the browsable kinds with their counts in the request's namespace, so the console's navbar shows a
// live badge per kind (ADR-0130 §2).
func (h *Handler) listKinds(w http.ResponseWriter, r *http.Request) {
	ns := h.namespace(r)
	out := make([]BrowsableKind, 0)
	for _, k := range browsableKinds() {
		list := k.NewList()
		if err := h.Client.List(r.Context(), list, client.InNamespace(ns)); err != nil {
			internalError(w, r, err)
			return
		}
		items, err := meta.ExtractList(list)
		if err != nil {
			internalError(w, r, err)
			return
		}
		out = append(out, BrowsableKind{Kind: k.Kind, Plural: k.Plural, Scope: k.Scope, Count: len(items)})
	}
	writeJSON(w, out)
}

// listResources returns one kind's resources, sorted (runtime newest-first, definitions/integrations chronological) so
// the console's table is stable (ADR-0130 §1/§2).
func (h *Handler) listResources(w http.ResponseWriter, r *http.Request, plural string) {
	kind, ok := kindByPlural(plural)
	if !ok {
		http.NotFound(w, r)
		return
	}
	list := kind.NewList()
	if err := h.Client.List(r.Context(), list, client.InNamespace(h.namespace(r))); err != nil {
		internalError(w, r, err)
		return
	}
	items, err := meta.ExtractList(list)
	if err != nil {
		internalError(w, r, err)
		return
	}
	sortObjects(items, kind.Scope == scopeRuntime)
	out := make([]map[string]any, 0, len(items))
	for _, obj := range items {
		out = append(out, toResource(obj, kind.Kind))
	}
	writeJSON(w, out)
}

// resourceDetail returns one resource as an unstructured object, with metadata.managedFields stripped (ADR-0130 §2).
func (h *Handler) resourceDetail(w http.ResponseWriter, r *http.Request, plural, name string) {
	kind, ok := kindByPlural(plural)
	if !ok {
		http.NotFound(w, r)
		return
	}
	obj := kind.New()
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: h.namespace(r), Name: name}, obj); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	writeJSON(w, toResource(obj, kind.Kind))
}

// toResource converts a typed object to its unstructured form, sets its apiVersion/kind (typed objects carry an empty
// TypeMeta) and strips the fields the console should not render (metadata.managedFields — noise, never needed to read
// a resource).
func toResource(obj runtime.Object, kind string) map[string]any {
	out, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return map[string]any{}
	}
	out["apiVersion"] = factoryv1.GroupVersion.String()
	out["kind"] = kind
	unstructured.RemoveNestedField(out, "metadata", "managedFields")
	return out
}

// sortObjects orders a heterogeneous list by creation time then name; runtime kinds newest-first, others oldest-first.
func sortObjects(items []runtime.Object, newestFirst bool) {
	sort.SliceStable(items, func(i, j int) bool {
		ai, errI := meta.Accessor(items[i])
		aj, errJ := meta.Accessor(items[j])
		if errI != nil || errJ != nil {
			return false
		}
		ta, tb := ai.GetCreationTimestamp(), aj.GetCreationTimestamp()
		if !ta.Equal(&tb) {
			if newestFirst {
				return tb.Before(&ta)
			}
			return ta.Before(&tb)
		}
		return ai.GetName() < aj.GetName()
	})
}

// resourceRoutes handles the resource-browser routes (`/api/v1/resources...`). It returns true when it handled the
// path, so ServeHTTP can fall through to its other routes.
func (h *Handler) resourceRoutes(w http.ResponseWriter, r *http.Request, path string) bool {
	if path != "/api/v1/resources" && !strings.HasPrefix(path, "/api/v1/resources/") {
		return false
	}
	if path == "/api/v1/resources" {
		h.listKinds(w, r)
		return true
	}
	parts := strings.Split(strings.TrimPrefix(path, "/api/v1/resources/"), "/")
	switch {
	case len(parts) == 1 && parts[0] != "":
		h.listResources(w, r, parts[0])
	case len(parts) == 2 && parts[0] != "" && parts[1] != "":
		h.resourceDetail(w, r, parts[0], parts[1])
	default:
		http.NotFound(w, r)
	}
	return true
}

// isResourcePath reports whether a path is one of the read-only resource-browser routes (regardless of method), so a
// non-GET on it is a 405 (ADR-0130 §2).
func isResourcePath(path string) bool {
	return path == "/api/v1/resources" || strings.HasPrefix(path, "/api/v1/resources/")
}
