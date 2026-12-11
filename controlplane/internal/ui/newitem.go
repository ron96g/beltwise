package ui

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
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
	workflows, err := offeredWorkflows(r.Context(), h.Client, ns)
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
func offeredWorkflows(ctx context.Context, c client.Reader, ns string) ([]string, error) {
	var workflows factoryv1.WorkflowList
	if err := c.List(ctx, &workflows, client.InNamespace(ns)); err != nil {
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
// resolves an optional base to the commit it pins (ADR-0168), and answers 400 with a message on bad input. It never
// writes status and never moves an item (rules 5/8).
func (h *Handler) createWorkItem(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Title          string                  `json:"title"`
		Description    string                  `json:"description"`
		Context        string                  `json:"context"`
		WorkflowRef    string                  `json:"workflowRef"`
		RepositoryRefs []string                `json:"repositoryRefs"`
		Revision       string                  `json:"revision"`
		Base           *factoryv1.WorkItemBase `json:"base"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	item, err := h.items().create(r.Context(), h.namespace(r), newItem{
		Title: body.Title, Description: body.Description, Context: body.Context, Workflow: body.WorkflowRef,
		Repositories: body.RepositoryRefs, Revision: body.Revision, Base: body.Base,
	})
	writeCreated(w, r, item, err)
}

// writeCreated answers a create with 201 and the item's summary, or the error's status and message.
func writeCreated(w http.ResponseWriter, r *http.Request, item *factoryv1.WorkItem, err error) {
	var he *httpError
	switch {
	case errors.As(err, &he):
		http.Error(w, he.msg, he.status)
	case err != nil:
		internalError(w, r, err)
	default:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(summariseItem(item))
	}
}

// httpError is a create refused with a status and a readable message.
type httpError struct {
	status int
	msg    string
}

func (e *httpError) Error() string { return e.msg }

func badRequest(format string, args ...any) error {
	return &httpError{status: http.StatusBadRequest, msg: fmt.Sprintf(format, args...)}
}

// BaseResolver resolves a new item's base on one of its repositories to the commit to pin (ADR-0168 §1). It is the
// narrow behaviour the create routes need (ISP); source.Bases satisfies it. A *forge.BaseRefusal refuses the base.
type BaseResolver interface {
	Resolve(ctx context.Context, repo string, base factoryv1.WorkItemBase) (forge.ResolvedBase, error)
}

// newItem is what a human asks to create.
type newItem struct {
	Title, Description, Context, Workflow, Revision string
	Repositories                                    []string
	Base                                            *factoryv1.WorkItemBase
	// Origin is the item a follow-up is created from (ADR-0221): recorded in spec.origin and the origin-uid label.
	Origin *factoryv1.WorkItem
}

// itemFactory validates and creates a manual WorkItem, spec only. The New item and the follow-up routes share it.
type itemFactory struct {
	Client client.Client
	Bases  BaseResolver
}

func (h *Handler) items() itemFactory { return itemFactory{Client: h.Client, Bases: h.Bases} }

func (f itemFactory) create(ctx context.Context, ns string, in newItem) (*factoryv1.WorkItem, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, badRequest("a title is required")
	}
	offered, err := offeredWorkflows(ctx, f.Client, ns)
	if err != nil {
		return nil, err
	}
	if in.Workflow != "" && !containsString(offered, in.Workflow) {
		return nil, badRequest("workflow %q can't be used for a new item", in.Workflow)
	}
	for _, name := range in.Repositories {
		var repo factoryv1.Repository
		if err := f.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &repo); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, badRequest("repository %q not found", name)
			}
			return nil, err
		}
	}
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns},
		Spec: factoryv1.WorkItemSpec{
			Title:       strings.TrimSpace(in.Title),
			Description: strings.TrimSpace(in.Description),
			Context:     strings.TrimSpace(in.Context),
			SourceRef:   factoryv1.LocalRef{Name: "manual"},
			Revision:    strings.TrimSpace(in.Revision),
		},
	}
	if in.Workflow != "" {
		item.Spec.WorkflowRef = &factoryv1.LocalRef{Name: in.Workflow}
	}
	for _, name := range in.Repositories {
		item.Spec.RepositoryRefs = append(item.Spec.RepositoryRefs, factoryv1.LocalRef{Name: name})
	}
	if in.Base != nil && strings.TrimSpace(in.Revision) != "" {
		return nil, badRequest("send either a revision or a base, not both: a base is pinned at the commit it resolves to")
	}
	if in.Base != nil {
		// The base is resolved before anything is created: a refused base creates nothing (ADR-0168 §1).
		base := *in.Base
		base.Branch, base.Commit = strings.TrimSpace(base.Branch), strings.TrimSpace(base.Commit)
		resolved, err := f.resolveBase(ctx, in.Repositories, base)
		if err != nil {
			return nil, err
		}
		item.Spec.Base, item.Spec.Revision = &base, resolved.Commit
	}
	if o := in.Origin; o != nil {
		item.Spec.Origin = &factoryv1.WorkItemOrigin{WorkItemRef: factoryv1.LocalRef{Name: o.Name}}
		item.Labels = map[string]string{factoryv1.OriginUIDLabel: string(o.UID)}
	}
	name, err := newItemName(ctx, f.Client, ns, in.Title)
	if err != nil {
		return nil, err
	}
	item.Name = name
	if err := f.Client.Create(ctx, item); err != nil {
		if apierrors.IsInvalid(err) {
			return nil, badRequest("%s", err.Error())
		}
		return nil, err
	}
	return item, nil
}

// resolveBase resolves base on one of the item's repositories: a refused base is a 400 with the forge's reason, an
// unreachable forge a 502.
func (f itemFactory) resolveBase(ctx context.Context, repos []string, base factoryv1.WorkItemBase) (forge.ResolvedBase, error) {
	if !containsString(repos, base.Repository) {
		return forge.ResolvedBase{}, badRequest("the base's repository %q must be one of the item's repositories", base.Repository)
	}
	if f.Bases == nil {
		return forge.ResolvedBase{}, &httpError{status: http.StatusServiceUnavailable, msg: "resolving a base is not available"}
	}
	resolved, err := f.Bases.Resolve(ctx, base.Repository, base)
	switch {
	case forge.IsBaseRefusal(err):
		return resolved, badRequest("%s", err.Error())
	case err != nil:
		return resolved, &httpError{status: http.StatusBadGateway, msg: "could not read the base from the forge: " + redact.String(firstLine(err.Error()))}
	case resolved.Commit == "":
		return resolved, &httpError{status: http.StatusBadGateway, msg: "the forge returned no commit for the base"}
	}
	return resolved, nil
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return l
}

// basePreview resolves a base without creating anything, so the New item form validates it live (ADR-0168 §2):
// `GET /api/v1/base-preview?repository=&kind=&pullRequest=&branch=&commit=` answers the resolved base or 400/502.
func (h *Handler) basePreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	base := factoryv1.WorkItemBase{Repository: q.Get("repository"), Kind: q.Get("kind"), Branch: strings.TrimSpace(q.Get("branch")), Commit: strings.TrimSpace(q.Get("commit"))}
	if n := q.Get("pullRequest"); n != "" {
		v, err := strconv.ParseInt(n, 10, 64)
		if err != nil {
			http.Error(w, "pullRequest must be a number", http.StatusBadRequest)
			return
		}
		base.PullRequest = v
	}
	resolved, err := h.items().resolveBase(r.Context(), []string{base.Repository}, base)
	var he *httpError
	switch {
	case errors.As(err, &he):
		http.Error(w, he.msg, he.status)
	case err != nil:
		internalError(w, r, err)
	default:
		writeJSON(w, resolved)
	}
}

// newItemName generates a DNS-safe name from the title plus a short random suffix, retrying on collision, so two items
// with the same title never clash (ADR-0130 §3).
func newItemName(ctx context.Context, c client.Reader, ns, title string) (string, error) {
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
		err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &existing)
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
