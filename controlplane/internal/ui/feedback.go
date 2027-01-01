package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
)

// The inline-feedback routes (ADR-0140): a human's draft notes on selected passages are edited or deleted while they
// are drafts, and submitted as one batch, which either rejects the gate the item waits at or restarts the earliest
// producing stage. All of them live on the UI listener only and write spec only (rule 8, SEC-15/16).

// FeedbackSubmitter plans and performs the submission of an item's draft notes as one batch (ISP: the handler needs
// only these two behaviours; the adapter composes the Decider and the Restarter).
type FeedbackSubmitter interface {
	// Plan says what submitting the item's drafts would do; nil when the item has no drafts.
	Plan(ctx context.Context, namespace, item string) (*FeedbackPlanSummary, error)
	// Submit marks the drafts submitted with one batch id and performs the plan; on failure the batch is unmarked. The
	// actor is the verified Principal (attributed by the server; a gate reject enforces the gate's approver roles).
	Submit(ctx context.Context, namespace, item string, actor auth.Principal) (*FeedbackPlanSummary, error)
}

// feedbackAction returns the note name and action in `/api/v1/feedback/{name}/{edit|delete}`.
func feedbackAction(path string) (name, action string) {
	for _, a := range []string{"edit", "delete"} {
		if n := resourceAction(path, "feedback", a); n != "" {
			return n, a
		}
	}
	return "", ""
}

// submitFeedbackItem returns the item in `/api/v1/workitems/{name}/feedback/submit`.
func submitFeedbackItem(path string) string {
	const suffix = "/feedback/submit"
	if !strings.HasPrefix(path, "/api/v1/workitems/") || !strings.HasSuffix(path, suffix) {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/workitems/"), suffix)
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// editFeedback changes a draft's comment; deleteFeedback removes a draft. A submitted note is a record: 409.
func (h *Handler) changeFeedback(w http.ResponseWriter, r *http.Request, name, action string) {
	ns := h.namespace(r)
	var fb factoryv1.Feedback
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &fb); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	if fb.Spec.Submitted {
		http.Error(w, "only a draft note can be changed", http.StatusConflict)
		return
	}
	if action == "delete" {
		if err := h.Client.Delete(r.Context(), &fb); err != nil && !apierrors.IsNotFound(err) {
			internalError(w, r, err)
			return
		}
		writeJSON(w, map[string]string{"deleted": name})
		return
	}
	var body struct {
		Comment string `json:"comment"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil || strings.TrimSpace(body.Comment) == "" {
		http.Error(w, "a comment is required", http.StatusBadRequest)
		return
	}
	fb.Spec.Comment = body.Comment
	if err := h.Client.Update(r.Context(), &fb); err != nil {
		if apierrors.IsConflict(err) {
			http.Error(w, "changed concurrently, reload and retry", http.StatusConflict)
			return
		}
		internalError(w, r, err)
		return
	}
	writeJSON(w, summariseFeedback(&fb))
}

// submitFeedback submits the item's drafts as one batch through the FeedbackSubmitter port.
func (h *Handler) submitFeedback(w http.ResponseWriter, r *http.Request, item string) {
	if h.Feedback == nil {
		http.Error(w, "the feedback submit route is unavailable", http.StatusServiceUnavailable)
		return
	}
	actor, _ := h.actorPrincipal(r)
	plan, err := h.Feedback.Submit(r.Context(), h.namespace(r), item, actor)
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case err != nil:
		internalError(w, r, err)
	default:
		writeJSON(w, plan)
	}
}
