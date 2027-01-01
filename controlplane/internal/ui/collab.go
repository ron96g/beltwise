package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
)

// The collaboration write route (ADR-0220 §2, amended by ADR-0221): ownership claim/assign/transfer. It lives on the
// UI listener only, sits behind the verified Principal and the route's SubjectAccessReview, writes spec only, and is
// disabled in the explicit loopback-only unauthenticated mode.

// OwnerCommands changes a WorkItem's owner (ADR-0220 §2). Implemented by the ownership store in the composition root.
type OwnerCommands interface {
	ChangeOwner(ctx context.Context, namespace, item, action string, target *factoryv1.PrincipalSnapshot, resourceVersion, requestID string, actor auth.Principal) (*factoryv1.WorkItem, error)
}

func writeCollabError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, collab.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, collab.ErrForbidden):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, collab.ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, collab.ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		internalError(w, r, err)
	}
}

// ownerItem returns the item name in `/api/v1/workitems/{name}/owner`.
func ownerItem(path string) string {
	const suffix = "/owner"
	if !strings.HasPrefix(path, "/api/v1/workitems/") || !strings.HasSuffix(path, suffix) {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/workitems/"), suffix)
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// changeOwner applies a claim, assign or transfer (ADR-0220 §2).
func (h *Handler) changeOwner(w http.ResponseWriter, r *http.Request, name string) {
	if !h.collaborationEnabled() {
		http.Error(w, "collaboration is disabled in the unauthenticated loopback mode", http.StatusForbidden)
		return
	}
	if h.Owners == nil {
		http.Error(w, "the ownership route is unavailable", http.StatusServiceUnavailable)
		return
	}
	actor, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	var body struct {
		Action          string `json:"action"`
		Issuer          string `json:"issuer"`
		Subject         string `json:"subject"`
		Email           string `json:"email"`
		DisplayName     string `json:"displayName"`
		ResourceVersion string `json:"resourceVersion"`
		RequestID       string `json:"requestId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	var target *factoryv1.PrincipalSnapshot
	if body.Action != "claim" {
		issuer := strings.TrimSpace(body.Issuer)
		if issuer == "" {
			issuer = actor.Issuer
		}
		if strings.TrimSpace(body.Subject) == "" {
			http.Error(w, "a target principal {subject, email?, displayName?} is required", http.StatusBadRequest)
			return
		}
		target = &factoryv1.PrincipalSnapshot{Issuer: issuer, Subject: strings.TrimSpace(body.Subject),
			Email: strings.TrimSpace(body.Email), DisplayName: strings.TrimSpace(body.DisplayName)}
	}
	item, err := h.Owners.ChangeOwner(r.Context(), h.namespace(r), name, strings.TrimSpace(body.Action), target,
		strings.TrimSpace(body.ResourceVersion), strings.TrimSpace(body.RequestID), actor)
	if err != nil {
		writeCollabError(w, r, err)
		return
	}
	writeJSON(w, summariseItem(item))
}
