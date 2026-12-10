package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/findings"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// Discuss (ADR-0191): a human discusses an item with a live, read-only agent and confirms the findings it proposes.
// Every route here is on the UI listener only (rule 8, SEC-15/16).

// DiscussionSessions opens a Discussion's warm session and sends it turns (ISP: the routes need nothing else).
type DiscussionSessions interface {
	Open(ctx context.Context, d *factoryv1.Discussion) (discussion.State, error)
	Send(ctx context.Context, key discussion.Key, msg discussion.Message) (<-chan discussion.Event, error)
	Reset(ctx context.Context, key discussion.Key) (int, error)
	State(key discussion.Key) discussion.State
}

// FindingAmender appends a confirmed finding to the item's live review report as a new version.
type FindingAmender interface {
	Amend(ctx context.Context, am findings.Amendment) (string, []string, error)
}

// DefaultDiscussionAgent is the agent a discussion opens with when the handler names none.
const DefaultDiscussionAgent = "discussion"

const (
	maxTurnText = 8000
	maxQuotes   = 10
)

// DiscussionSummary is a Discussion as the console shows it.
type DiscussionSummary struct {
	Name       string `json:"name"`
	WorkItem   string `json:"workItem"`
	Agent      string `json:"agent"`
	Commit     string `json:"commit,omitempty"`
	OpenedBy   string `json:"openedBy,omitempty"`
	Phase      string `json:"phase"`
	Message    string `json:"message,omitempty"`
	LastTurnAt string `json:"lastTurnAt,omitempty"`
	// Conversation is the current conversation's number; Turns are its turns only (ADR-0191 §9).
	Conversation int `json:"conversation"`
	// EarlierTurns counts the recorded entries of earlier conversations (kept, not shown).
	EarlierTurns int                      `json:"earlierTurns"`
	Turns        []DiscussionTurn         `json:"turns"`
	Proposals    []DiscussionProposal     `json:"proposals"`
	Decisions    []DiscussionDecisionView `json:"decisions"`
}

// DiscussionTurn is one recorded entry of the conversation: a turn reported by the runtime (untrusted), or a factory
// marker it observed itself (a resume, history unavailable; ADR-0213).
type DiscussionTurn struct {
	Seq     int    `json:"seq"`
	Role    string `json:"role"`
	Content string `json:"content"`
	// Source is reported or observed.
	Source string `json:"source"`
}

// DiscussionProposal is a finding the agent proposed (the tool surface's observed answer) with the human's decision.
type DiscussionProposal struct {
	ID           string           `json:"id"`
	ArtifactType string           `json:"artifactType"`
	Artifact     string           `json:"artifact"`
	Finding      findings.Finding `json:"finding"`
	// State is proposed, confirmed or discarded.
	State string `json:"state"`
	// AddedTo is the report version a confirmed finding was appended to.
	AddedTo string `json:"addedTo,omitempty"`
	// Conversation is the conversation the proposal was made in. A proposal belongs to the discussion: one still
	// proposed stays listed and confirmable after a reset (ADR-0191 §9).
	Conversation int `json:"conversation"`
	at           time.Time
}

// DiscussionDecisionView is one decision as recorded in the Discussion's spec.
type DiscussionDecisionView struct {
	Proposal string `json:"proposal"`
	Action   string `json:"action"`
	By       string `json:"by,omitempty"`
	Artifact string `json:"artifact,omitempty"`
}

// discussionName is the item's one discussion (`<item>-discussion`, hashed when long).
func discussionName(item string) string {
	name := item + "-discussion"
	if len(name) <= 253 {
		return name
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(item))
	return fmt.Sprintf("%s-%x-discussion", item[:200], h.Sum32())
}

// discussionRoute splits `/api/v1/discussions/{name}[/rest…]`.
func discussionRoute(path string) (string, []string, bool) {
	rest, ok := strings.CutPrefix(path, "/api/v1/discussions/")
	if !ok || rest == "" {
		return "", nil, false
	}
	parts := strings.Split(rest, "/")
	if parts[0] == "" {
		return "", nil, false
	}
	return parts[0], parts[1:], true
}

// serveDiscussion routes the discussion paths; it reports whether the path was one.
func (h *Handler) serveDiscussion(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if name := itemAction(path, "discussion"); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.openDiscussion(w, r, name) })
		return true
	}
	name, rest, ok := discussionRoute(path)
	if !ok {
		return false
	}
	switch {
	case len(rest) == 0:
		routeMethod(w, r, http.MethodGet, func(w http.ResponseWriter, r *http.Request) { h.getDiscussion(w, r, name) })
	case len(rest) == 1 && rest[0] == "reset":
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.resetDiscussion(w, r, name) })
	case len(rest) == 1 && rest[0] == "turns":
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.discussionTurn(w, r, name) })
	case len(rest) == 3 && rest[0] == "proposals" && rest[1] != "" && (rest[2] == "confirm" || rest[2] == "discard"):
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.decideProposal(w, r, name, rest[1], rest[2]) })
	default:
		http.NotFound(w, r)
	}
	return true
}

func (h *Handler) discussionAgent() string { return DefaultDiscussionAgent }

func (h *Handler) openDiscussion(w http.ResponseWriter, r *http.Request, itemName string) {
	if h.Discussions == nil {
		http.Error(w, "discussions are not configured", http.StatusServiceUnavailable)
		return
	}
	ns := h.namespace(r)
	var item factoryv1.WorkItem
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: itemName}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	commit := item.Status.CandidateCommit
	if commit == "" {
		commit = item.Spec.Revision
	}
	repo := ""
	if len(item.Spec.RepositoryRefs) > 0 {
		repo = item.Spec.RepositoryRefs[0].Name
	}
	key := client.ObjectKey{Namespace: ns, Name: discussionName(item.Name)}
	var d factoryv1.Discussion
	err := h.Client.Get(r.Context(), key, &d)
	switch {
	case apierrors.IsNotFound(err):
		d = factoryv1.Discussion{
			ObjectMeta: metav1.ObjectMeta{Name: key.Name, Namespace: ns, OwnerReferences: []metav1.OwnerReference{workItemOwnerRef(&item)}},
			Spec: factoryv1.DiscussionSpec{
				WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: ns},
				AgentRef:    factoryv1.LocalRef{Name: h.discussionAgent(), Namespace: ns},
				Repository:  repo,
				Commit:      commit,
				OpenedBy:    h.principal(r),
			},
		}
		if err := h.Client.Create(r.Context(), &d); err != nil && !apierrors.IsAlreadyExists(err) {
			internalError(w, r, err)
			return
		}
	case err != nil:
		internalError(w, r, err)
		return
	default:
		// A discussion whose session is not running follows the item's code state on its next open.
		st := h.Discussions.State(discussion.Key{Namespace: ns, Name: d.Name})
		running := st.Known && (st.Phase == discussion.Warming || st.Phase == discussion.Ready)
		if !running && d.Spec.Commit != commit {
			d.Spec.Commit = commit
			if err := h.Client.Update(r.Context(), &d); err != nil {
				internalError(w, r, err)
				return
			}
		}
	}
	if _, err := h.Discussions.Open(r.Context(), &d); err != nil {
		if errors.Is(err, discussion.ErrBusy) {
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		}
		http.Error(w, "open the discussion: "+err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, h.discussionSummary(r, &d))
}

func (h *Handler) getDiscussion(w http.ResponseWriter, r *http.Request, name string) {
	var d factoryv1.Discussion
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: h.namespace(r), Name: name}, &d); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	writeJSON(w, h.discussionSummary(r, &d))
}

// discussionSummary projects the Discussion, its recorded turns and its proposals. The phase is the session's live
// state when this process runs it, else the recorded status.
func (h *Handler) discussionSummary(r *http.Request, d *factoryv1.Discussion) DiscussionSummary {
	out := DiscussionSummary{Name: d.Name, WorkItem: d.Spec.WorkItemRef.Name, Agent: d.Spec.AgentRef.Name, Commit: d.Spec.Commit,
		OpenedBy: d.Spec.OpenedBy, Phase: string(d.Status.Phase), Message: d.Status.Message,
		Turns: []DiscussionTurn{}, Proposals: []DiscussionProposal{}, Decisions: []DiscussionDecisionView{}}
	if h.Discussions != nil {
		if st := h.Discussions.State(discussion.Key{Namespace: d.Namespace, Name: d.Name}); st.Known {
			out.Phase, out.Message = string(st.Phase), st.Message
			if !st.LastTurnAt.IsZero() {
				out.LastTurnAt = st.LastTurnAt.UTC().Format(time.RFC3339)
			}
		}
	}
	if out.Phase == "" {
		out.Phase = string(factoryv1.DiscussionIdle)
	}
	decided := map[string]factoryv1.DiscussionDecision{}
	for _, dec := range d.Spec.Decisions {
		decided[dec.Proposal] = dec
		out.Decisions = append(out.Decisions, DiscussionDecisionView{Proposal: dec.Proposal, Action: dec.Action, By: dec.By, Artifact: dec.Artifact})
	}
	entries := h.discussionEntries(r.Context(), discussion.Subject(discussion.Key{Namespace: d.Namespace, Name: d.Name}))
	var reported []DiscussionTurn
	for _, e := range entries {
		if e.Source == transcript.Reported {
			reported = append(reported, DiscussionTurn{Seq: e.Seq, Role: e.Role, Content: e.Content, Source: string(e.Source)})
		}
	}
	sort.SliceStable(reported, func(i, j int) bool { return reported[i].Seq < reported[j].Seq })
	// Only the current conversation is shown: the entries after the last boundary.
	start := 0
	for i, t := range reported {
		if t.Role == discussion.RoleConversation {
			start = i + 1
			if n, err := strconv.Atoi(t.Content); err == nil {
				out.Conversation = n
			}
		}
	}
	for _, t := range reported[:start] {
		if t.Role != discussion.RoleConversation {
			out.EarlierTurns++
		}
	}
	out.Turns = append(out.Turns, reported[start:]...)
	out.Turns = withResumeMarkers(out.Turns, entries, conversationStart(entries))
	for _, p := range proposalsOf(entries) {
		for _, e := range entries {
			if e.Source == transcript.Reported && e.Role == discussion.RoleConversation && !e.At.After(p.at) {
				if n, err := strconv.Atoi(e.Content); err == nil && n > p.Conversation {
					p.Conversation = n
				}
			}
		}
		p.State = "proposed"
		if dec, ok := decided[p.ID]; ok {
			p.State, p.AddedTo = dec.Action, dec.Artifact
		}
		out.Proposals = append(out.Proposals, p)
	}
	return out
}

// conversationStart is when the current conversation began: the newest reported boundary's time (zero: the first).
func conversationStart(entries []transcript.Entry) time.Time {
	var since time.Time
	seq := 0
	for _, e := range entries {
		if e.Source == transcript.Reported && e.Role == discussion.RoleConversation && e.Seq > seq {
			seq, since = e.Seq, e.At
		}
	}
	return since
}

// withResumeMarkers places the factory's observed resume and history-unavailable markers (ADR-0213) of the current conversation among its
// turns, by time: after the last turn recorded at or before the marker.
func withResumeMarkers(turns []DiscussionTurn, entries []transcript.Entry, since time.Time) []DiscussionTurn {
	at := map[int]time.Time{}
	for _, e := range entries {
		if e.Source == transcript.Reported {
			at[e.Seq] = e.At
		}
	}
	for _, e := range entries {
		if e.Source != transcript.Observed || (e.Role != discussion.RoleResumed && e.Role != discussion.RoleHistoryUnavailable) || e.At.Before(since) {
			continue
		}
		i := 0
		for i < len(turns) && (turns[i].Source == string(transcript.Observed) || !at[turns[i].Seq].After(e.At)) {
			i++
		}
		marker := DiscussionTurn{Role: e.Role, Content: e.Content, Source: string(transcript.Observed)}
		turns = append(turns[:i], append([]DiscussionTurn{marker}, turns[i:]...)...)
	}
	return turns
}

// discussionEntries reads a discussion's record, keyed by its token subject (ADR-0191 §2).
func (h *Handler) discussionEntries(ctx context.Context, subject string) []transcript.Entry {
	if h.Recorder == nil {
		return nil
	}
	entries, err := h.Recorder.Entries(ctx, subject)
	if err != nil {
		return nil
	}
	return entries
}

// proposalsOf reads the accepted proposals from the tool surface's observed answers (ADR-0191 §4).
func proposalsOf(entries []transcript.Entry) []DiscussionProposal {
	var out []DiscussionProposal
	for _, e := range entries {
		if e.Source != transcript.Observed || e.Role != "tool-result:propose_review_finding" {
			continue
		}
		var answer struct {
			Accepted bool               `json:"accepted"`
			Proposal DiscussionProposal `json:"proposal"`
		}
		if json.Unmarshal([]byte(e.Content), &answer) != nil || !answer.Accepted || answer.Proposal.ID == "" {
			continue
		}
		answer.Proposal.at = e.At
		out = append(out, answer.Proposal)
	}
	return out
}

// discussionTurn sends one turn and streams its events as Server-Sent Events. A discussion whose session is not running
// is opened first (a "warming" status event says so).
func (h *Handler) discussionTurn(w http.ResponseWriter, r *http.Request, name string) {
	if h.Discussions == nil {
		http.Error(w, "discussions are not configured", http.StatusServiceUnavailable)
		return
	}
	var req struct {
		Text   string             `json:"text"`
		Quotes []discussion.Quote `json:"quotes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" || len(req.Text) > maxTurnText {
		http.Error(w, fmt.Sprintf("text is required (at most %d characters)", maxTurnText), http.StatusBadRequest)
		return
	}
	if len(req.Quotes) > maxQuotes {
		http.Error(w, fmt.Sprintf("at most %d quotes", maxQuotes), http.StatusBadRequest)
		return
	}
	for _, q := range req.Quotes {
		if strings.TrimSpace(q.Text) == "" || len(q.Text) > maxTurnText || len(q.Source) > 300 {
			http.Error(w, "a quote needs text (bounded) and a short source", http.StatusBadRequest)
			return
		}
	}
	ns := h.namespace(r)
	var d factoryv1.Discussion
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &d); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	key := discussion.Key{Namespace: ns, Name: name}
	msg := discussion.Message{Text: req.Text, Quotes: req.Quotes}
	events, err := h.Discussions.Send(r.Context(), key, msg)
	if errors.Is(err, discussion.ErrNotOpen) {
		if _, err = h.Discussions.Open(r.Context(), &d); err == nil {
			events, err = h.Discussions.Send(r.Context(), key, msg)
		}
	}
	if err != nil {
		if errors.Is(err, discussion.ErrBusy) {
			http.Error(w, err.Error(), http.StatusTooManyRequests)
			return
		}
		http.Error(w, "send the turn: "+err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for e := range events {
		data, _ := json.Marshal(e)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

// decideProposal confirms or discards a proposal, once (rule 8: the human's hand, UI listener only).
func (h *Handler) decideProposal(w http.ResponseWriter, r *http.Request, name, id, action string) {
	ns := h.namespace(r)
	var d factoryv1.Discussion
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &d); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	var proposal *DiscussionProposal
	for _, p := range proposalsOf(h.discussionEntries(r.Context(), discussion.Subject(discussion.Key{Namespace: ns, Name: name}))) {
		if p.ID == id {
			proposal = &p
			break
		}
	}
	if proposal == nil {
		http.Error(w, "no such proposal in this discussion", http.StatusNotFound)
		return
	}
	for _, dec := range d.Spec.Decisions {
		if dec.Proposal == id {
			http.Error(w, "the proposal was already "+dec.Action, http.StatusConflict)
			return
		}
	}
	decision := factoryv1.DiscussionDecision{Proposal: id, By: h.principal(r)}
	if action == "discard" {
		decision.Action = "discarded"
	} else {
		if h.Findings == nil {
			http.Error(w, "adding findings is not configured", http.StatusServiceUnavailable)
			return
		}
		// The human may edit the severity and the message before adding it.
		var edit struct {
			Severity string `json:"severity"`
			Message  string `json:"message"`
		}
		if r.ContentLength != 0 {
			if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&edit); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, "bad request", http.StatusBadRequest)
				return
			}
		}
		f := proposal.Finding
		if edit.Severity != "" {
			f.Severity = edit.Severity
		}
		if strings.TrimSpace(edit.Message) != "" {
			f.Message = edit.Message
		}
		added, violations, err := h.Findings.Amend(r.Context(), findings.Amendment{Namespace: ns, WorkItem: d.Spec.WorkItemRef.Name,
			Discussion: d.Name, Proposal: id, Finding: f, By: decision.By})
		switch {
		case errors.Is(err, findings.ErrDecided), errors.Is(err, findings.ErrNoReport):
			http.Error(w, err.Error(), http.StatusConflict)
			return
		case err != nil:
			internalError(w, r, err)
			return
		case len(violations) > 0:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]any{"violations": violations})
			return
		}
		decision.Action, decision.Artifact = "confirmed", added
	}
	now := metav1.Now()
	decision.At = &now
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		var cur factoryv1.Discussion
		if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &cur); err != nil {
			return err
		}
		for _, dec := range cur.Spec.Decisions {
			if dec.Proposal == id {
				return nil
			}
		}
		cur.Spec.Decisions = append(cur.Spec.Decisions, decision)
		return h.Client.Update(r.Context(), &cur)
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, DiscussionDecisionView{Proposal: id, Action: decision.Action, By: decision.By, Artifact: decision.Artifact})
}

// resetDiscussion starts a new conversation in the running host (ADR-0191 §9): nothing is relaunched or deleted.
func (h *Handler) resetDiscussion(w http.ResponseWriter, r *http.Request, name string) {
	if h.Discussions == nil {
		http.Error(w, "discussions are not configured", http.StatusServiceUnavailable)
		return
	}
	ns := h.namespace(r)
	var d factoryv1.Discussion
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &d); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	if _, err := h.Discussions.Reset(r.Context(), discussion.Key{Namespace: ns, Name: name}); err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, h.discussionSummary(r, &d))
}
