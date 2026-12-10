package ui

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// Explain (ADR-0144): a human asks the agent that did a run a question about it. The console's chat loop produces the
// answer through the model proxy (no sandbox, no write tools); the control plane records the question and the answer as
// an Explanation. Both routes are on the UI listener only.

// ExplainRequest asks an agent about one of its runs.
type ExplainRequest struct {
	WorkItem string `json:"workItem"`
	Run      string `json:"run"`
	Question string `json:"question"`
	Quote    string `json:"quote,omitempty"`
	// Via is "popover" or "rivet".
	Via string `json:"via"`
	// Thread is the previous Explanation of the conversation (same run).
	Thread string `json:"thread,omitempty"`
}

// ThreadTurn is one earlier question and answer of an explain thread.
type ThreadTurn struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

// ExplainSession is what the chat loop needs to answer: the recorded Explanation, the agent's persona and tier, a scoped
// model token for that tier, and the thread so far (oldest first).
type ExplainSession struct {
	Name         string       `json:"name"`
	Run          string       `json:"run"`
	Agent        string       `json:"agent"`
	Prompt       string       `json:"prompt,omitempty"`
	Tier         string       `json:"tier"`
	Token        string       `json:"token"`
	Model        string       `json:"model"`
	ProxyBaseURL string       `json:"proxyBaseUrl"`
	Thread       []ThreadTurn `json:"thread,omitempty"`
}

// ExplainAnswer records the answer (or the failure) once.
type ExplainAnswer struct {
	Answer string `json:"answer"`
	Model  string `json:"model,omitempty"`
	Error  string `json:"error,omitempty"`
}

const (
	maxExplainText   = 4096
	maxExplainAnswer = 65536
	maxThreadTurns   = 5
	explainTokenTTL  = 10 * time.Minute
)

func (h *Handler) createExplanation(w http.ResponseWriter, r *http.Request) {
	var req ExplainRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	req.Question = strings.TrimSpace(req.Question)
	switch {
	case req.WorkItem == "" || req.Run == "" || req.Question == "":
		http.Error(w, "workItem, run and question are required", http.StatusBadRequest)
		return
	case len(req.Question) > maxExplainText || len(req.Quote) > maxExplainText:
		http.Error(w, "question or quote too long", http.StatusBadRequest)
		return
	case req.Via != "popover" && req.Via != "rivet":
		http.Error(w, `via must be "popover" or "rivet"`, http.StatusBadRequest)
		return
	}
	if h.Tokens == nil {
		http.Error(w, "explain is not configured", http.StatusServiceUnavailable)
		return
	}
	ns := h.namespace(r)
	var item factoryv1.WorkItem
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: req.WorkItem}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	var run factoryv1.AgentRun
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: req.Run}, &run); err != nil || run.Spec.WorkItemRef.Name != item.Name {
		http.Error(w, "the run is not one of the item's runs", http.StatusBadRequest)
		return
	}
	thread, ok := h.explainThread(r, ns, req)
	if !ok {
		http.Error(w, "the thread is not an explanation of this run", http.StatusBadRequest)
		return
	}

	agentName := run.Spec.AgentRef.Name
	prompt, tier := "", defaultChatTier
	if h.Agents != nil {
		if a, err := h.Agents.Resolve(r.Context(), agentName); err == nil {
			prompt = a.Prompt
			if a.ModelTier != "" {
				tier = a.ModelTier
			}
		}
	}
	via := req.Via
	askedBy := h.principal(r)
	if via == "rivet" && !strings.HasSuffix(askedBy, " via "+AssistantAgent) {
		askedBy += " via " + AssistantAgent
	}
	ex := &factoryv1.Explanation{
		ObjectMeta: metav1.ObjectMeta{
			Name:            explanationName(item.Name),
			Namespace:       ns,
			OwnerReferences: []metav1.OwnerReference{workItemOwnerRef(&item)},
		},
		Spec: factoryv1.ExplanationSpec{
			WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: ns},
			RunRef:      factoryv1.LocalRef{Name: run.Name, Namespace: ns},
			AgentRef:    factoryv1.LocalRef{Name: agentName, Namespace: ns},
			Quote:       req.Quote,
			Question:    req.Question,
			AskedBy:     askedBy,
			Via:         via,
			Thread:      req.Thread,
		},
	}
	if err := h.Client.Create(r.Context(), ex); err != nil {
		if apierrors.IsInvalid(err) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		internalError(w, r, err)
		return
	}
	ex.Status.Phase = factoryv1.ExplanationAnswering
	if err := h.Client.Status().Update(r.Context(), ex); err != nil {
		internalError(w, r, err)
		return
	}
	model := "tier:" + tier
	token, err := h.Tokens.Ensure(ex.Name, tokens.Grant{Models: []string{model}, TTL: explainTokenTTL, Audience: tokens.AudienceExplain})
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, ExplainSession{Name: ex.Name, Run: run.Name, Agent: agentName, Prompt: prompt, Tier: tier, Token: token,
		Model: model, ProxyBaseURL: h.proxyBaseURL(), Thread: thread})
}

// explainThread walks the previous explanations of the thread (newest first, bounded) and returns them oldest first.
// A thread must be explanations of the same run.
func (h *Handler) explainThread(r *http.Request, ns string, req ExplainRequest) ([]ThreadTurn, bool) {
	var turns []ThreadTurn
	next := req.Thread
	for i := 0; next != "" && i < maxThreadTurns; i++ {
		var prev factoryv1.Explanation
		if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: next}, &prev); err != nil ||
			prev.Spec.RunRef.Name != req.Run || prev.Spec.WorkItemRef.Name != req.WorkItem {
			return nil, false
		}
		turns = append([]ThreadTurn{{Question: prev.Spec.Question, Answer: prev.Status.Answer}}, turns...)
		next = prev.Spec.Thread
	}
	return turns, true
}

// answerExplanation records the answer of an Answering explanation, exactly once.
func (h *Handler) answerExplanation(w http.ResponseWriter, r *http.Request, name string) {
	var req ExplainAnswer
	if err := json.NewDecoder(io.LimitReader(r.Body, maxExplainAnswer+4096)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if req.Answer == "" && req.Error == "" {
		http.Error(w, "answer or error is required", http.StatusBadRequest)
		return
	}
	if len(req.Answer) > maxExplainAnswer {
		req.Answer = req.Answer[:maxExplainAnswer]
	}
	var ex factoryv1.Explanation
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: h.namespace(r), Name: name}, &ex); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	if ex.Status.Phase != factoryv1.ExplanationAnswering {
		http.Error(w, "the explanation is already answered", http.StatusConflict)
		return
	}
	now := metav1.Now()
	ex.Status.AnsweredAt = &now
	ex.Status.Model = req.Model
	if req.Error != "" {
		ex.Status.Phase = factoryv1.ExplanationFailed
		ex.Status.Message = req.Error
		ex.Status.Answer = req.Answer
	} else {
		ex.Status.Phase = factoryv1.ExplanationAnswered
		ex.Status.Answer = req.Answer
	}
	// Optimistic concurrency: a second answer racing this one gets a conflict, so the answer is written once.
	if err := h.Client.Status().Update(r.Context(), &ex); err != nil {
		if apierrors.IsConflict(err) {
			http.Error(w, "the explanation is already answered", http.StatusConflict)
			return
		}
		internalError(w, r, err)
		return
	}
	writeJSON(w, summariseExplanation(&ex))
}

func explanationName(item string) string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	if len(item) > 200 {
		item = item[:200]
	}
	return item + "-explain-" + hex.EncodeToString(b)
}

// ExplanationSummary is an Explanation as the console lists it under its run (ADR-0144 §3).
type ExplanationSummary struct {
	Name       string `json:"name"`
	Run        string `json:"run"`
	Agent      string `json:"agent"`
	Question   string `json:"question"`
	Quote      string `json:"quote,omitempty"`
	Answer     string `json:"answer,omitempty"`
	Phase      string `json:"phase,omitempty"`
	Message    string `json:"message,omitempty"`
	AskedBy    string `json:"askedBy,omitempty"`
	Via        string `json:"via"`
	Thread     string `json:"thread,omitempty"`
	CreatedAt  string `json:"createdAt,omitempty"`
	AnsweredAt string `json:"answeredAt,omitempty"`
}

func summariseExplanation(ex *factoryv1.Explanation) ExplanationSummary {
	s := ExplanationSummary{Name: ex.Name, Run: ex.Spec.RunRef.Name, Agent: ex.Spec.AgentRef.Name, Question: ex.Spec.Question,
		Quote: ex.Spec.Quote, Answer: ex.Status.Answer, Phase: string(ex.Status.Phase), Message: ex.Status.Message,
		AskedBy: ex.Spec.AskedBy, Via: ex.Spec.Via, Thread: ex.Spec.Thread}
	if !ex.CreationTimestamp.IsZero() {
		s.CreatedAt = ex.CreationTimestamp.UTC().Format(time.RFC3339)
	}
	if ex.Status.AnsweredAt != nil {
		s.AnsweredAt = ex.Status.AnsweredAt.UTC().Format(time.RFC3339)
	}
	return s
}

// workItemOwnerRef builds the WorkItem owner reference for a child the console creates (cascade delete, rule 5).
func workItemOwnerRef(item *factoryv1.WorkItem) metav1.OwnerReference {
	controller := true
	return metav1.OwnerReference{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: item.Name, UID: item.UID, Controller: &controller}
}
