package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/auth"
)

// The decide routes (ADR-0135): the human acts at a gate from the console. They live on the UI listener only (never
// the runtime-facing services listener, SEC-15/16) and write only the human-written spec fields of an Approval
// (`decision`, `comment`, `decidedBy`, `checkedCriteria`) or a Clarification (`answers`, `answeredBy`); the engine
// routes on them. This supersedes ADR-0105's "the console never decides": AI proposes, and the human now decides here
// (rule 8) — the console is the human's hand, the data plane still has no route to it.

// Decision is a human's decision at a gate.
type Decision struct {
	// Decision is "approve" or "reject".
	Decision string
	// Reason is required for a reject; it reaches the next runs (ADR-0135 §3).
	Reason string
	// CheckedCriteria are the criteria the human ticked (recorded, not enforced).
	CheckedCriteria []string
	// By is the deciding principal (the authenticated principal; never a client-supplied name).
	By string
	// Roles are the principal's mapped internal roles, checked against the gate's approver roles when EnforceApprovers
	// is set (ADR-0220 §1, ADR-0223: a collaborator without the approver role cannot decide a gate).
	Roles []string
	// EnforceApprovers is set by the authenticated UI listener: role-based gate approvers are enforced.
	EnforceApprovers bool
}

// Decider records a human's decision on an Approval (ISP: the handler needs only this).
type Decider interface {
	Decide(ctx context.Context, namespace, approval string, d Decision) error
}

// Answerer records a human's answers to a Clarification.
type Answerer interface {
	Answer(ctx context.Context, namespace, clarification string, answers []string, by string) error
}

// DecisionAnswer is a human's answer to one decision of a plan's decision sheet (ADR-0139 §1).
type DecisionAnswer struct {
	DecisionID string `json:"decisionId"`
	Choice     string `json:"choice,omitempty"`
	Note       string `json:"note,omitempty"`
}

// DecisionAnswerer records a human's answers to a decisions Clarification (a plan's decision sheet).
type DecisionAnswerer interface {
	AnswerDecisions(ctx context.Context, namespace, clarification string, answers []DecisionAnswer, by string) error
}

// The decide/answer ports' client errors: 404, 409 (superseded, already decided/answered, not pending), 400 invalid.
var (
	ErrNotFound  = errors.New("not found")
	ErrConflict  = errors.New("conflict")
	ErrInvalid   = errors.New("invalid")
	ErrForbidden = errors.New("forbidden")
)

// ConsolePrincipal is the principal every console action is recorded under until auth exists (rule 9, ADR-0135 §4).
// It is deliberately not a person: role-based approvers are not enforced yet.
const ConsolePrincipal = "console (unauthenticated)"

// principal is the auth seam: the one place a request is bound to who acts. With a verified OIDC Principal it is the
// principal's audit name (server-attributed, never a client-supplied body field, ADR-0220 §1); in the loopback-only
// unauthenticated mode it stays the fixed console principal. An action the in-site assistant prepared and the human
// confirmed is recorded as the human's, with the assistant alongside (ADR-0142 §4).
func (h *Handler) principal(r *http.Request) string {
	p := ""
	if r != nil {
		if who, ok := auth.PrincipalFrom(r.Context()); ok {
			p = who.AuditName()
		}
	}
	if p == "" {
		p = ConsolePrincipal
		if h.Principal != "" {
			p = h.Principal
		}
	}
	if r != nil && r.Header.Get(ViaHeader) == AssistantAgent {
		p += " via " + AssistantAgent
	}
	return p
}

// principalRoles returns the authenticated principal's mapped internal roles when authenticated (ADR-0223).
func (h *Handler) principalRoles(r *http.Request) []string {
	if !h.authenticated() || r == nil {
		return nil
	}
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		return nil
	}
	return p.Roles
}

// ViaHeader marks a write the assistant prepared and the human confirmed (ADR-0142 §4).
const ViaHeader = "X-Factory-Via"

// resourceAction returns the name in `/api/v1/{collection}/{name}/{action}`, or "" when the path is not that shape.
func resourceAction(path, collection, action string) string {
	prefix := "/api/v1/" + collection + "/"
	if !strings.HasPrefix(path, prefix) || !strings.HasSuffix(path, "/"+action) {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, prefix), "/"+action)
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, name string) {
	if h.Decider == nil {
		http.Error(w, "the decide route is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Decision string   `json:"decision"`
		Reason   string   `json:"reason"`
		Criteria []string `json:"criteria"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	d := Decision{Decision: body.Decision, Reason: strings.TrimSpace(body.Reason), CheckedCriteria: body.Criteria,
		By: h.principal(r), Roles: h.principalRoles(r), EnforceApprovers: h.authenticated()}
	switch d.Decision {
	case "approve":
	case "reject":
		if d.Reason == "" {
			http.Error(w, "a reject requires a reason", http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, `decision must be "approve" or "reject"`, http.StatusBadRequest)
		return
	}
	h.writeActionResult(w, r, h.Decider.Decide(r.Context(), h.namespace(r), name, d), map[string]string{"approval": name, "decision": d.Decision, "decidedBy": d.By})
}

func (h *Handler) answer(w http.ResponseWriter, r *http.Request, name string) {
	if h.Answerer == nil {
		http.Error(w, "the answer route is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Answers json.RawMessage `json:"answers"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	by := h.principal(r)
	ok := map[string]string{"clarification": name, "answeredBy": by}
	// Plain answers are one string per question; a decision sheet is answered with {decisionId, choice?, note?} objects.
	var plain []string
	if err := json.Unmarshal(body.Answers, &plain); err == nil {
		h.writeActionResult(w, r, h.Answerer.Answer(r.Context(), h.namespace(r), name, plain, by), ok)
		return
	}
	var decisions []DecisionAnswer
	if err := json.Unmarshal(body.Answers, &decisions); err != nil {
		http.Error(w, "answers must be strings or {decisionId, choice, note} objects", http.StatusBadRequest)
		return
	}
	if h.DecisionAnswerer == nil {
		http.Error(w, "the decision answer route is unavailable", http.StatusServiceUnavailable)
		return
	}
	h.writeActionResult(w, r, h.DecisionAnswerer.AnswerDecisions(r.Context(), h.namespace(r), name, decisions, by), ok)
}

func (h *Handler) writeActionResult(w http.ResponseWriter, r *http.Request, err error, ok any) {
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
		writeJSON(w, ok)
	}
}
