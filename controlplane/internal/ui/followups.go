package ui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
)

// Follow-up items (ADR-0221): from an item that reviewed a change request, a human creates an independent manual item
// based on that change request (ADR-0168) with spec.origin pointing back. Provenance only: nothing of the origin's
// status, approvals, source identity or write-back is copied, and the origin does not own the follow-up.

// DefaultFollowUpWorkflow is the default of --follow-up-workflow: the workflow a follow-up uses when the human picks none
// and it is offered.
const DefaultFollowUpWorkflow = "factory-plan"

// ChangeRequestOrigins decides whether an origin item reviewed a change request, from its Source's type (a registered
// capability, never from its external id's shape), and on which of its repositories (ADR-0221 amendment).
// source.ChangeRequestOrigins satisfies it; a *forge.BaseRefusal refuses the origin.
type ChangeRequestOrigins interface {
	ChangeRequestRepository(ctx context.Context, sourceName string, repos []string) (string, error)
}

// FollowUpRequest is what a human may choose for a follow-up; everything else derives from the origin.
type FollowUpRequest struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	WorkflowRef string `json:"workflowRef"`
}

// FollowUpCreator creates a follow-up of an origin item (ADR-0221). It is the narrow behaviour the follow-up route
// needs (ISP); *FollowUps satisfies it. An *httpError carries a refusal's status and message.
type FollowUpCreator interface {
	CreateFollowUp(ctx context.Context, ns, origin string, req FollowUpRequest) (*factoryv1.WorkItem, error)
}

// FollowUps creates follow-up items through the same spec-only create path as New item.
type FollowUps struct {
	Client  client.Client
	Bases   BaseResolver
	Origins ChangeRequestOrigins
	// Workflow is the default workflow (--follow-up-workflow); empty means DefaultFollowUpWorkflow.
	Workflow string
}

// CreateFollowUp creates a manual item based on the origin's change request (its externalRef on its first repository).
func (f *FollowUps) CreateFollowUp(ctx context.Context, ns, origin string, req FollowUpRequest) (*factoryv1.WorkItem, error) {
	var o factoryv1.WorkItem
	if err := f.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: origin}, &o); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, &httpError{status: http.StatusNotFound, msg: "work item " + origin + " not found"}
		}
		return nil, err
	}
	var number int64
	if o.Spec.ExternalRef != nil {
		number, _ = strconv.ParseInt(o.Spec.ExternalRef.ID, 10, 64)
	}
	if number <= 0 || len(o.Spec.RepositoryRefs) == 0 || f.Origins == nil {
		return nil, badRequest("work item %s reviewed no change request on a repository, so it has nothing to follow up", origin)
	}
	repos := make([]string, 0, len(o.Spec.RepositoryRefs))
	for _, r := range o.Spec.RepositoryRefs {
		repos = append(repos, r.Name)
	}
	// Whether the item is a change request is the Source type's registered capability; a numeric issue id is not one.
	repo, err := f.Origins.ChangeRequestRepository(ctx, o.Spec.SourceRef.Name, repos)
	if forge.IsBaseRefusal(err) {
		return nil, badRequest("%s", err.Error())
	}
	if err != nil {
		return nil, err
	}
	workflow := strings.TrimSpace(req.WorkflowRef)
	if workflow == "" {
		offered, err := offeredWorkflows(ctx, f.Client, ns)
		if err != nil {
			return nil, err
		}
		def := f.Workflow
		if def == "" {
			def = DefaultFollowUpWorkflow
		}
		if containsString(offered, def) {
			workflow = def
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "Follow-up: " + o.Spec.Title
	}
	description := strings.TrimSpace(req.Description)
	if description == "" {
		description = "Follow-up of work item `" + o.Name + "`"
		if o.Spec.ExternalRef.URL != "" {
			description += " (" + o.Spec.ExternalRef.URL + ")"
		}
		description += ". The review's findings are delivered as the origin-review input."
	}
	return itemFactory{Client: f.Client, Bases: f.Bases}.create(ctx, ns, newItem{
		Title: title, Description: description, Workflow: workflow, Repositories: repos, Origin: &o,
		Base: &factoryv1.WorkItemBase{Repository: repo, Kind: factoryv1.BaseKindPullRequest, PullRequest: number},
	})
}

// createFollowUp is `POST /api/v1/workitems/{name}/follow-ups` (UI listener only, spec-only, ADR-0221).
func (h *Handler) createFollowUp(w http.ResponseWriter, r *http.Request, name string) {
	if h.FollowUps == nil {
		http.Error(w, "follow-ups are not available", http.StatusServiceUnavailable)
		return
	}
	var req FollowUpRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil && err != io.EOF {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	item, err := h.FollowUps.CreateFollowUp(r.Context(), h.namespace(r), name, req)
	writeCreated(w, r, item, err)
}

// followUpsOf lists the item's follow-ups by the origin-uid label, oldest first.
func (h *Handler) followUpsOf(ctx context.Context, item *factoryv1.WorkItem) ([]FollowUpSummary, error) {
	out := []FollowUpSummary{}
	if item.UID == "" {
		return out, nil
	}
	var list factoryv1.WorkItemList
	if err := h.Client.List(ctx, &list, client.InNamespace(item.Namespace), client.MatchingLabels{factoryv1.OriginUIDLabel: string(item.UID)}); err != nil {
		return nil, err
	}
	chronological(list.Items)
	for _, f := range list.Items {
		out = append(out, FollowUpSummary{Name: f.Name, Title: f.Spec.Title, Phase: f.Status.Phase})
	}
	return out, nil
}
