package ui

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/ownership"
)

// The console's New item write path (ADR-0130 §3): the options a human picks from and the spec-only create. It lives on
// the UI listener only (SEC-15/16) and creates a WorkItem **spec only** — it never writes status, never approves,
// decides or moves an item (rules 5/8). The `manual` Source is the origin of a human-created item, as in v1.

// internalWorkflowLabel marks a workflow that is a sub-workflow, not offered to a human (ADR-0117 §5).
const internalWorkflowLabel = "factory.ai-dlc.io/internal"

// NewItemChoice is one offered workflow or repository in the New item form.
type NewItemChoice struct {
	Name string `json:"name"`
}

// NewItemDefaults are the defaults a new item starts from (the `manual` Source's spec.defaults).
type NewItemDefaults struct {
	Workflow     string   `json:"workflow,omitempty"`
	Repositories []string `json:"repositories"`
}

// NewItemOptions is the New item form's data (ADR-0130 §3): the offered workflows (excluding internal ones), the
// repositories, and the `manual` Source's defaults.
type NewItemOptions struct {
	Workflows    []NewItemChoice `json:"workflows"`
	Repositories []NewItemChoice `json:"repositories"`
	Defaults     NewItemDefaults `json:"defaults"`
}

// newItemOptions returns what a human can pick when creating an item (ADR-0130 §3).
func (h *Handler) newItemOptions(w http.ResponseWriter, r *http.Request) {
	ns := h.namespace(r)
	workflows, err := h.offeredWorkflows(r.Context(), ns)
	if err != nil {
		internalError(w, r, err)
		return
	}
	var repos factoryv1.RepositoryList
	if err := h.Client.List(r.Context(), &repos, client.InNamespace(ns)); err != nil {
		internalError(w, r, err)
		return
	}
	out := NewItemOptions{Workflows: []NewItemChoice{}, Repositories: []NewItemChoice{}, Defaults: NewItemDefaults{Repositories: []string{}}}
	for _, name := range workflows {
		out.Workflows = append(out.Workflows, NewItemChoice{Name: name})
	}
	chronological(repos.Items)
	for i := range repos.Items {
		out.Repositories = append(out.Repositories, NewItemChoice{Name: repos.Items[i].Name})
	}
	// The `manual` Source's defaults seed the form; a missing source simply leaves the defaults empty.
	var manual factoryv1.Source
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: "manual"}, &manual); err == nil && manual.Spec.Defaults != nil {
		if manual.Spec.Defaults.WorkflowRef != nil {
			out.Defaults.Workflow = manual.Spec.Defaults.WorkflowRef.Name
		}
		for _, ref := range manual.Spec.Defaults.RepositoryRefs {
			out.Defaults.Repositories = append(out.Defaults.Repositories, ref.Name)
		}
	}
	writeJSON(w, out)
}

// offeredWorkflows lists the workflow names a human may start an item with: every Workflow except one labelled internal
// (a sub-workflow), sorted by name for a stable form (ADR-0130 §3).
func (h *Handler) offeredWorkflows(ctx context.Context, ns string) ([]string, error) {
	var workflows factoryv1.WorkflowList
	if err := h.Client.List(ctx, &workflows, client.InNamespace(ns)); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(workflows.Items))
	for i := range workflows.Items {
		wf := &workflows.Items[i]
		if wf.Labels[internalWorkflowLabel] == "true" {
			continue
		}
		out = append(out, wf.Name)
	}
	sort.Strings(out)
	return out, nil
}

// createWorkItem creates a WorkItem spec only (ADR-0130 §3). It validates the title, the workflow and the repositories,
// and answers 400 with a message on bad input. It never writes status and never moves an item (rules 5/8).
func (h *Handler) createWorkItem(w http.ResponseWriter, r *http.Request) {
	ns := h.namespace(r)
	var body struct {
		Title          string   `json:"title"`
		Description    string   `json:"description"`
		Context        string   `json:"context"`
		WorkflowRef    string   `json:"workflowRef"`
		RepositoryRefs []string `json:"repositoryRefs"`
		Revision       string   `json:"revision"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Title) == "" {
		http.Error(w, "a title is required", http.StatusBadRequest)
		return
	}
	offered, err := h.offeredWorkflows(r.Context(), ns)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if body.WorkflowRef != "" && !containsString(offered, body.WorkflowRef) {
		http.Error(w, fmt.Sprintf("workflow %q can't be used for a new item", body.WorkflowRef), http.StatusBadRequest)
		return
	}
	for _, name := range body.RepositoryRefs {
		var repo factoryv1.Repository
		if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &repo); err != nil {
			if apierrors.IsNotFound(err) {
				http.Error(w, fmt.Sprintf("repository %q not found", name), http.StatusBadRequest)
				return
			}
			internalError(w, r, err)
			return
		}
	}

	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns},
		Spec: factoryv1.WorkItemSpec{
			Title:       strings.TrimSpace(body.Title),
			Description: strings.TrimSpace(body.Description),
			Context:     strings.TrimSpace(body.Context),
			SourceRef:   factoryv1.LocalRef{Name: "manual"},
			Revision:    strings.TrimSpace(body.Revision),
		},
	}
	if body.WorkflowRef != "" {
		item.Spec.WorkflowRef = &factoryv1.LocalRef{Name: body.WorkflowRef}
	}
	for _, name := range body.RepositoryRefs {
		item.Spec.RepositoryRefs = append(item.Spec.RepositoryRefs, factoryv1.LocalRef{Name: name})
	}
	// A human-created item defaults to its authenticated creator as owner (ADR-0220 §2); synced items stay unassigned,
	// and the loopback unauthenticated mode assigns no owner (collaboration is disabled).
	if h.collaborationEnabled() {
		if p := h.principalSnapshot(r); p != nil && auth.IsHuman(*p) {
			item.Spec.Owner = p
			// A manual item defaults to its authenticated creator, audited with the creator's identity (ADR-0220 §2).
			if item.Annotations == nil {
				item.Annotations = map[string]string{}
			}
			if actor, ok := h.actorPrincipal(r); ok {
				name := actor.AuditName()
				item.Annotations[ownership.ChangedByAnnotation] = name
				item.Annotations[ownership.ActionAnnotation] = "assign"
				audit := []factoryv1.OwnershipChange{{
					Action: "assign", To: *p, Actor: name, At: metav1.NewTime(time.Now().UTC()),
				}}
				if b, err := json.Marshal(audit); err == nil {
					item.Annotations[ownership.AuditAnnotation] = string(b)
				}
			}
		}
	}
	name, err := h.newItemName(r.Context(), ns, body.Title)
	if err != nil {
		internalError(w, r, err)
		return
	}
	item.Name = name
	if err := h.Client.Create(r.Context(), item); err != nil {
		internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(summariseItem(item))
}

// newItemName generates a DNS-safe name from the title plus a short random suffix, retrying on collision, so two items
// with the same title never clash (ADR-0130 §3).
func (h *Handler) newItemName(ctx context.Context, ns, title string) (string, error) {
	base := slugify(title)
	if base == "" {
		base = "item"
	}
	if len(base) > 40 {
		base = strings.Trim(base[:40], "-")
	}
	for attempt := 0; attempt < 5; attempt++ {
		name := base + "-" + randSuffix(5)
		var existing factoryv1.WorkItem
		err := h.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &existing)
		if apierrors.IsNotFound(err) {
			return name, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("could not find a free name for %q", title)
}

// slugify lowercases a title and keeps only DNS-safe characters, collapsing runs of other characters to a single dash.
func slugify(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			dash = false
		default:
			if !dash && b.Len() > 0 {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// randSuffix returns a short random base36 suffix.
func randSuffix(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	for i, v := range buf {
		buf[i] = alphabet[int(v)%len(alphabet)]
	}
	return string(buf)
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
