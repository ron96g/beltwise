package ui

import (
	"errors"
	"net/http"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
)

// The UI listener's authentication and authorization seam (ADR-0197 §4, ADR-0220 §1, ADR-0223). When an Authenticator
// is wired (OIDC mode), every request must carry a verified bearer token and every known route/stream is checked by a
// SubjectAccessReview against the target namespace for the principal's user and mapped internal roles (raw IdP groups
// never authorize). When no Authenticator is wired the handler runs in the explicit loopback-only unauthenticated mode:
// the current single-user behaviour is kept and collaboration (owner assignment) is disabled.

// permission is the access a route requires: verb on a resource in the target namespace.
type permission struct {
	verb     string
	resource string
}

// routePermission maps a request to the SubjectAccessReview it needs. ok=false means the path is not a known route,
// so routing answers 404 (after authentication).
func routePermission(method, path string) (permission, bool) {
	if method == http.MethodGet {
		switch {
		case path == "/api/v1/events":
			return permission{"list", "workitems"}, true
		case path == "/api/v1/workitems":
			return permission{"list", "workitems"}, true
		case strings.HasPrefix(path, "/api/v1/workitems/"):
			return permission{"get", "workitems"}, true
		case path == "/api/v1/status" || path == "/api/v1/new-item-options":
			return permission{"get", "workitems"}, true
		case strings.HasPrefix(path, "/api/v1/transcripts/"):
			return permission{"get", "agentruns"}, true
		case strings.HasPrefix(path, "/api/v1/checkruns/"):
			return permission{"get", "checkruns"}, true
		case path == "/api/v1/resources":
			return permission{"list", "workitems"}, true
		case strings.HasPrefix(path, "/api/v1/resources/"):
			parts := strings.Split(strings.TrimPrefix(path, "/api/v1/resources/"), "/")
			if len(parts) >= 1 && parts[0] != "" {
				resource := resourceRBACName(parts[0])
				if len(parts) >= 2 && parts[1] != "" {
					return permission{"get", resource}, true
				}
				return permission{"list", resource}, true
			}
		case strings.HasPrefix(path, "/api/v1/discussions/"):
			return permission{"get", "discussions"}, true
		}
		return permission{}, false
	}
	if method != http.MethodPost {
		return permission{}, false
	}
	switch {
	case path == "/api/v1/workitems":
		return permission{"create", "workitems"}, true
	case path == "/api/v1/workitems" || path == "":
		return permission{}, false
	}
	rest, ok := strings.CutPrefix(path, "/api/v1/workitems/")
	if ok {
		parts := strings.Split(rest, "/")
		if len(parts) == 2 {
			switch parts[1] {
			case "feedback":
				return permission{"create", "feedbacks"}, true
			case "discussion":
				return permission{"create", "discussions"}, true
			case "restart", "refresh", "rebase", "owner":
				return permission{"update", "workitems"}, true
			}
		}
		if len(parts) == 3 && parts[1] == "feedback" && parts[2] == "submit" {
			return permission{"update", "feedbacks"}, true
		}
		return permission{}, false
	}
	switch {
	case resourceAction(path, "feedback", "edit") != "":
		return permission{"update", "feedbacks"}, true
	case resourceAction(path, "feedback", "delete") != "":
		return permission{"delete", "feedbacks"}, true
	case resourceAction(path, "approvals", "decision") != "":
		return permission{"update", "approvals"}, true
	case resourceAction(path, "clarifications", "answers") != "":
		return permission{"update", "clarifications"}, true
	case resourceAction(path, "explanations", "answer") != "":
		return permission{"update", "explanations"}, true
	case path == "/api/v1/explanations":
		return permission{"create", "explanations"}, true
	case path == "/api/v1/chat/sessions":
		// Rivet acts as the caller: a chat session is the same read-and-ask authority as an explanation.
		return permission{"create", "explanations"}, true
	case strings.HasPrefix(path, "/api/v1/discussions/"):
		// Confirming/discarding a proposed finding changes the posted review report: operator work-items write. Turns,
		// reset and open are a collaborator's own Discussion (viewer update discussions).
		if isDiscussionProposalDecision(path) {
			return permission{"update", "workitems"}, true
		}
		return permission{"update", "discussions"}, true
	case syncSourceName(path) != "":
		return permission{"create", "workitems"}, true
	}
	return permission{}, false
}

// authenticate binds the request to a verified Principal and authorizes the route. It returns false when it has
// already answered 401/403/500.
func (h *Handler) authenticate(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	if h.Authenticator == nil {
		// Explicit loopback-only unauthenticated mode (single user, collaboration disabled).
		return r, true
	}
	token := bearerToken(r)
	if token == "" {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return r, false
	}
	p, err := h.Authenticator.Authenticate(r.Context(), token)
	if err != nil {
		// A mapping failure fails closed (never falling back to raw IdP groups, ADR-0223): the caller is refused with
		// the server-side reason rather than a misleading unauthenticated response.
		if errors.Is(err, auth.ErrRoleMapping) {
			internalError(w, r, err)
			return r, false
		}
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return r, false
	}
	// A Kubernetes machine identity (system: subject or group) is refused before authorization: machine tokens can
	// never act as a human collaborator or owner (ADR-0220 §1/§2).
	if !p.IsHumanPrincipal() {
		http.Error(w, "forbidden", http.StatusForbidden)
		return r, false
	}
	ctx := auth.WithPrincipal(r.Context(), p)
	r = r.WithContext(ctx)
	if perm, ok := routePermission(r.Method, r.URL.Path); ok {
		// Deny-by-default: a known route is never authorized without an authorizer.
		if h.Authorizer == nil {
			http.Error(w, "forbidden", http.StatusForbidden)
			return r, false
		}
		allowed, err := h.Authorizer.Allowed(r.Context(), auth.Request{
			Principal: p, Verb: perm.verb, Resource: perm.resource, Namespace: h.namespace(r),
		})
		if err != nil {
			internalError(w, r, err)
			return r, false
		}
		if !allowed {
			http.Error(w, "forbidden", http.StatusForbidden)
			return r, false
		}
	}
	return r, true
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(h, "Bearer ")
	if !ok {
		token, ok = strings.CutPrefix(h, "bearer ")
	}
	if !ok {
		return ""
	}
	return strings.TrimSpace(token)
}

// authenticated reports whether the handler runs with a verified identity (collaboration is enabled).
func (h *Handler) authenticated() bool { return h.Authenticated && h.Authenticator != nil }

// collaborationEnabled reports whether owner assignment is available. In the loopback-only unauthenticated mode
// collaboration is disabled: no owner assignment, no claims about who someone is (ADR-0220 §1).
func (h *Handler) collaborationEnabled() bool { return h.authenticated() }

// principalSnapshot is the verified human principal as a typed snapshot, or nil when unauthenticated.
func (h *Handler) principalSnapshot(r *http.Request) *factoryv1.PrincipalSnapshot {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return nil
	}
	s := p.Snapshot()
	return &s
}

// canWrite reports whether the request's principal may write to the item's namespace (an operator): used to say which
// console controls are offered. In loopback mode it is true (the single user is the console).
func (h *Handler) canWrite(r *http.Request) bool {
	if !h.authenticated() {
		return true
	}
	if h.Authorizer == nil {
		return false
	}
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return false
	}
	allowed, err := h.Authorizer.Allowed(r.Context(), auth.Request{Principal: p, Verb: "update", Resource: "workitems", Namespace: h.namespace(r)})
	return err == nil && allowed
}

// isDiscussionProposalDecision reports whether a POST is a human's decision on a proposed review finding
// (`/api/v1/discussions/{name}/proposals/{id}/confirm|discard`): it changes the item's posted review report.
func isDiscussionProposalDecision(path string) bool {
	rest, ok := strings.CutPrefix(path, "/api/v1/discussions/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	return len(parts) == 4 && parts[1] == "proposals" && parts[2] != "" && (parts[3] == "confirm" || parts[3] == "discard")
}

// actorPrincipal returns the verified Principal bound to a request; ok=false in the loopback unauthenticated mode.
func (h *Handler) actorPrincipal(r *http.Request) (auth.Principal, bool) {
	if r == nil {
		return auth.Principal{}, false
	}
	return auth.PrincipalFrom(r.Context())
}
