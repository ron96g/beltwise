// Package ui serves the control plane's UI API (ADR-0105, ADR-0107, ADR-0135). The console's read routes are item
// summaries, an item's detail with its children and workflow stages, and a run's transcript. Its write routes are the
// human's hand: a feedback note, a new item, a source sync, a restart, and — since ADR-0135 — a decision on an Approval
// and the answers to a Clarification. Every write route writes spec only (the human-written fields) and exists only on
// the UI listener, never the runtime-facing one (AGENTS.md rule 8, SEC-15/16). The chat surface (ADR-0107) may create a
// chat session and an ask, and can never decide or publish.
//
// It is backed by two ports it is given: the controller-runtime client (reads the resources) and the transcript
// Recorder (reads the observed/reported record). It never writes status and never decides anything (rule 19).
package ui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/export"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// SyncTrigger triggers an on-demand sync of a Source into WorkItems (ADR-0131). It is the narrow behaviour the UI
// handler needs (ISP, AGENTS.md rule 1): the handler never sees the syncer's fields, the resolver or the connector
// registry. `*source.Syncer` satisfies it as-is.
type SyncTrigger interface {
	Sync(ctx context.Context, name string) (created, updated int, err error)
}

// Handler is the UI API (ADR-0105 §1, ADR-0107). Namespace scopes every query; it defaults to "default" and can be
// narrowed per request with a `?namespace=` query, so a later auth layer has one place to bind a Principal (rule 9).
//
// It serves the read-only console routes (GET) plus the chat surface: a chat session and (later) an ask. There is still
// no route that could move an item, approve, decide, answer a gate or publish (rule 8, SEC-15/16).
type Handler struct {
	Client   client.Client
	Recorder transcript.Reader
	// StaleAfter is how long a running run or check may be silent before the console warns (ADR-0152).
	StaleAfter time.Duration
	Namespace  string
	// Tokens issues the scoped token a chat session uses to reach the model proxy. Optional; when nil the chat surface
	// is unavailable (the console keeps working).
	Tokens tokens.Issuer
	// ProxyBaseURL is where the model proxy is reachable from the chat route. Defaults to the loopback services URL.
	ProxyBaseURL string
	// ArtifactTypes resolves an ArtifactType so the artifact projection can expose its format (ADR-0113 §1). Optional;
	// when nil an artifact's format is empty (the console degrades gracefully).
	ArtifactTypes artifacttype.Resolver
	// Sync triggers an on-demand source sync (ADR-0131). Optional; when nil the sync route is unavailable (503).
	Sync SyncTrigger
	// Restart writes a work item's restart request (ADR-0133). Optional; when nil the restart route is 503.
	Restart Restarter
	// Retry writes a work item's retry request for one Unit or one failed step (ADR-0178 §2). Optional; nil → 503.
	Retry Retrier
	// Events streams change notices for live updates (ADR-0133 §4). Optional; when nil the events route is 503.
	Events EventStream
	// DataPlane is the data-plane backend name (`fake`/`bwrap`) the console shows (ADR-0133 §7); empty reads "unknown".
	DataPlane string
	// Decider and Answerer record a human's decision/answers at a gate (ADR-0135). Optional; nil → 503.
	Decider          Decider
	Answerer         Answerer
	DecisionAnswerer DecisionAnswerer
	// Feedback submits an item's draft notes as one batch and previews what that will do (ADR-0140). Optional; nil → the
	// submit route is 503 and the detail carries no plan.
	Feedback FeedbackSubmitter
	// Agents resolves the assistant's Agent definition (`Agent/rivet`, ADR-0142 §1). Optional; nil → no persona.
	Agents agent.Resolver
	// Refresher and Rebaser serve the source-freshness routes (ADR-0141). Optional; nil → 503.
	Refresher ItemRefresher
	Rebaser   Rebaser
	// Principal overrides the recorded principal (tests); empty means ConsolePrincipal (no auth yet, rule 9).
	Principal string
	// Heartbeat is the events stream's keep-alive interval; zero means 15s.
	Heartbeat time.Duration
	// Now stamps the design export (ADR-0177); nil means time.Now. ExportLimits bound it; zero means the defaults.
	Now          func() time.Time
	ExportLimits export.Limits
	// Discussions open an item's warm discussion session and send it turns (ADR-0191). Optional; nil → 503.
	Discussions DiscussionSessions
	// Findings appends a confirmed proposal to the item's live review report (ADR-0191 §5). Optional; nil → 503.
	Findings FindingAmender
	// Authenticated binds requests to an OIDC Principal and enables collaboration (ADR-0220 §1). When nil the handler
	// runs in the explicit loopback-only unauthenticated mode and collaboration is disabled.
	Authenticated bool
	// Authenticator verifies a bearer token into a Principal. Required when Authenticated.
	Authenticator auth.Authenticator
	// Authorizer scopes every route and stream to the principal by SubjectAccessReview. Required when Authenticated.
	Authorizer auth.Authorizer
	// Owners changes a WorkItem's owner (claim/assign/transfer; ADR-0220 §2). Optional; nil → 503.
	Owners OwnerCommands
}

// ServeHTTP routes the UI API. The console routes are GET-only (a non-GET on one is 405, and every other path —
// including a decide/approve-shaped one — is 404). The chat surface adds its own explicit routes; it can never approve,
// decide or publish.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var ok bool
	if r, ok = h.authenticate(w, r); !ok {
		return
	}
	path := r.URL.Path
	// The console's write routes (ADR-0123 §3, ADR-0130 §3) live on the UI listener only, behind the read-only console's
	// seam: a human's inline note, and creating a WorkItem spec. They never move the item, approve, decide or publish
	// (rule 8, SEC-15/16).
	if path == "/api/v1/auth/me" {
		routeMethod(w, r, http.MethodGet, h.me)
		return
	}
	if r.Method == http.MethodPost && path == "/api/v1/workitems" {
		h.createWorkItem(w, r)
		return
	}
	if r.Method == http.MethodPost && strings.HasPrefix(path, "/api/v1/workitems/") && strings.HasSuffix(path, "/feedback") {
		if name := feedbackItem(path); name != "" {
			h.createFeedback(w, r, name)
			return
		}
	}
	// The source-sync route (ADR-0131): the console's third write route, on the UI listener only. It pulls a source's
	// items into new WorkItems; it never approves, decides, answers a gate or moves an existing item (rule 8). It is
	// POST-only, so any other method on the path is 405.
	if name := syncSourceName(path); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.syncSource(w, r, name) })
		return
	}
	// The restart route (ADR-0133): the console's fourth write route, POST-only, UI listener only. It writes the item's
	// restart request (spec) and never approves, decides or answers a gate (rule 8).
	if name := restartItem(path); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.restart(w, r, name) })
		return
	}
	// The retry route (ADR-0178 §2): a human's retry of one Unit or one failed step, POST-only, UI listener only.
	if name := retryItem(path); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.retry(w, r, name) })
		return
	}
	// The source-freshness routes (ADR-0141): refresh one item from its source; re-review at the latest revision.
	if name := itemAction(path, "refresh"); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.refreshItem(w, r, name) })
		return
	}
	if name := itemAction(path, "rebase"); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.rebaseItem(w, r, name) })
		return
	}
	// The ownership route (ADR-0220 §2): claim, assign or transfer the item's owner.
	if name := ownerItem(path); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.changeOwner(w, r, name) })
		return
	}
	if name := submitFeedbackItem(path); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.submitFeedback(w, r, name) })
		return
	}
	if name, action := feedbackAction(path); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.changeFeedback(w, r, name, action) })
		return
	}
	// The decide routes (ADR-0135): a human decides an Approval or answers a Clarification. POST-only, UI listener only.
	if name := resourceAction(path, "approvals", "decision"); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.decide(w, r, name) })
		return
	}
	if name := resourceAction(path, "explanations", "answer"); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.answerExplanation(w, r, name) })
		return
	}
	if name := resourceAction(path, "clarifications", "answers"); name != "" {
		routeMethod(w, r, http.MethodPost, func(w http.ResponseWriter, r *http.Request) { h.answer(w, r, name) })
		return
	}
	// The discussion routes (ADR-0191): open, read, a streamed turn, and a human's decision on a proposed finding.
	if h.serveDiscussion(w, r) {
		return
	}
	switch {
	case path == "/api/v1/events":
		routeMethod(w, r, http.MethodGet, h.events)
		return
	case path == "/api/v1/chat/sessions":
		routeMethod(w, r, http.MethodPost, h.createChatSession)
		return
	case path == "/api/v1/explanations":
		// ADR-0144: record a question to an agent about its run (UI listener only).
		routeMethod(w, r, http.MethodPost, h.createExplanation)
		return
	}

	// The design export (ADR-0177): a read, GET-only.
	if name := exportItem(path); name != "" {
		routeMethod(w, r, http.MethodGet, func(w http.ResponseWriter, r *http.Request) { h.exportDesign(w, r, name) })
		return
	}
	if r.Method != http.MethodGet {
		if knownPath(path) {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		http.NotFound(w, r)
		return
	}
	switch {
	case path == "/api/v1/workitems":
		h.listItems(w, r)
	case path == "/api/v1/status":
		backend := h.DataPlane
		if backend == "" {
			backend = "unknown"
		}
		writeJSON(w, StatusSummary{DataPlane: DataPlaneSummary{Backend: backend}})
	case path == "/api/v1/new-item-options":
		h.newItemOptions(w, r)
	case strings.HasPrefix(path, "/api/v1/workitems/"):
		h.itemDetail(w, r, segment(path, "/api/v1/workitems/"))
	case strings.HasPrefix(path, "/api/v1/checkruns/") && strings.HasSuffix(path, "/log"):
		h.checkLog(w, r, segment(strings.TrimSuffix(path, "/log"), "/api/v1/checkruns/"))
	case strings.HasPrefix(path, "/api/v1/transcripts/"):
		h.transcript(w, r, segment(path, "/api/v1/transcripts/"))
	default:
		if h.resourceRoutes(w, r, path) {
			return
		}
		http.NotFound(w, r)
	}
}

// routeMethod runs fn only when the request uses the route's method; otherwise it answers 405 with the allowed method.
func routeMethod(w http.ResponseWriter, r *http.Request, method string, fn http.HandlerFunc) {
	if r.Method != method {
		w.Header().Set("Allow", method)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	fn(w, r)
}

// knownPath reports whether the path is one of the read-only routes (regardless of method), so a non-GET is a 405 on it.
func knownPath(path string) bool {
	return path == "/api/v1/workitems" ||
		strings.HasPrefix(path, "/api/v1/feedback/") ||
		path == "/api/v1/status" ||
		path == "/api/v1/new-item-options" ||
		strings.HasPrefix(path, "/api/v1/workitems/") ||
		strings.HasPrefix(path, "/api/v1/transcripts/") ||
		strings.HasPrefix(path, "/api/v1/checkruns/") ||
		isResourcePath(path)
}

// feedbackItem returns the item name in `/api/v1/workitems/{name}/feedback`, or "" when the path is not that shape.
func feedbackItem(path string) string {
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/workitems/"), "/feedback")
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// segment returns the single path segment after prefix, or "" when there is none or it is not a lone segment (so
// `/api/v1/workitems/a/b` never resolves).
func segment(path, prefix string) string {
	rest := strings.TrimPrefix(path, prefix)
	if rest == "" || strings.Contains(rest, "/") {
		return ""
	}
	return rest
}

// namespace resolves the namespace a request is scoped to (rule 9).
func (h *Handler) namespace(r *http.Request) string {
	if ns := r.URL.Query().Get("namespace"); ns != "" {
		return ns
	}
	if h.Namespace != "" {
		return h.Namespace
	}
	return "default"
}

// artifactType resolves the read-only view of an artifact's type (ADR-0137): its format, description and JSON Schema.
// An unresolved type is empty, so the console falls back to a generic rendering.
func (h *Handler) artifactType(r *http.Request, name string) ArtifactTypeSummary {
	if h.ArtifactTypes == nil || name == "" {
		return ArtifactTypeSummary{}
	}
	typ, err := h.ArtifactTypes.Resolve(r.Context(), name)
	if err != nil {
		return ArtifactTypeSummary{}
	}
	return ArtifactTypeSummary{Format: typ.Format, Description: typ.Description, Schema: typ.RawSchema, ExportDesign: typ.ExportDesign}
}

// listItems returns every item in the namespace as a summary.
func (h *Handler) listItems(w http.ResponseWriter, r *http.Request) {
	var list factoryv1.WorkItemList
	if err := h.Client.List(r.Context(), &list, client.InNamespace(h.namespace(r))); err != nil {
		internalError(w, r, err)
		return
	}
	newestFirst(list.Items)
	// The workflow phase is a decoration: a failed Workflow read omits it rather than failing the list.
	phases, err := h.stagePhases(r)
	if err != nil {
		logf.FromContext(r.Context()).Error(err, "listing workflows for the item summaries' workflowPhase", "path", r.URL.Path)
	}
	out := make([]ItemSummary, 0, len(list.Items))
	for i := range list.Items {
		s := summariseItem(&list.Items[i])
		if ref := list.Items[i].Spec.WorkflowRef; ref != nil {
			s.WorkflowPhase = phases[ref.Name][s.Stage]
		}
		out = append(out, s)
	}
	writeJSON(w, out)
}

// stagePhases maps each Workflow in the namespace to its stage → phase names, read once per list (ADR-0194 §3).
func (h *Handler) stagePhases(r *http.Request) (map[string]map[string]string, error) {
	var wfs factoryv1.WorkflowList
	if err := h.Client.List(r.Context(), &wfs, client.InNamespace(h.namespace(r))); err != nil {
		return nil, err
	}
	out := make(map[string]map[string]string, len(wfs.Items))
	for i := range wfs.Items {
		m := map[string]string{}
		for _, phase := range wfs.Items[i].Spec.Phases {
			for _, stage := range phase.Stages {
				m[stage.Name] = phase.Name
			}
		}
		out[wfs.Items[i].Name] = m
	}
	return out, nil
}

// itemDetail returns one item's summary plus its children and the run names the UI can view transcripts for.
func (h *Handler) itemDetail(w http.ResponseWriter, r *http.Request, name string) {
	detail, _, err := h.buildDetail(r, name)
	switch {
	case errors.Is(err, errItemNotFound):
		http.NotFound(w, r)
	case err != nil:
		internalError(w, r, err)
	default:
		writeJSON(w, detail)
	}
}

// errItemNotFound is buildDetail's answer for an unknown item.
var errItemNotFound = errors.New("work item not found")

// buildDetail assembles one item's detail and returns the item it read; the JSON route and the design export
// (ADR-0177) share it.
func (h *Handler) buildDetail(r *http.Request, name string) (*ItemDetail, *factoryv1.WorkItem, error) {
	if name == "" {
		return nil, nil, errItemNotFound
	}
	ns := h.namespace(r)
	var item factoryv1.WorkItem
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: name}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil, errItemNotFound
		}
		return nil, nil, err
	}

	detail := ItemDetail{
		Item:           summariseItem(&item),
		Runs:           []RunSummary{},
		Checks:         []CheckSummary{},
		Workspaces:     []WorkspaceSummary{},
		Approvals:      []ApprovalSummary{},
		Clarifications: []ClarificationSummary{},
		Outbox:         []OutboxSummary{},
		Artifacts:      []ArtifactSummary{},
		Feedback:       []FeedbackSummary{},
		Units:          UnitProgress{Units: []UnitSummary{}},
		Stages:         []StageState{},
		Failures:       []FailureSummary{},
		ArtifactTypes:  map[string]ArtifactTypeSummary{},
	}
	var workflowSpec *factoryv1.Workflow
	if detail.Item.Outdated {
		detail.Item.AutoRebase = h.autoRebase(r.Context(), &item)
	}

	// The item's workflow (its ordered stages), so the console renders the steps without reading the cluster itself
	// (ADR-0108 §4). A missing workflow is not an error: the console simply shows no steps.
	if ref := item.Spec.WorkflowRef; ref != nil && ref.Name != "" {
		wfNS := ref.Namespace
		if wfNS == "" {
			wfNS = ns
		}
		var workflow factoryv1.Workflow
		if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: wfNS, Name: ref.Name}, &workflow); err == nil {
			detail.Workflow = summariseWorkflow(&workflow)
			workflowSpec = &workflow
		} else if !apierrors.IsNotFound(err) {
			return nil, nil, err
		}
	}

	var runs factoryv1.AgentRunList
	if err := h.Client.List(r.Context(), &runs, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(runs.Items)
	for i := range runs.Items {
		run := &runs.Items[i]
		if !belongsTo(item.Name, run.Spec.WorkItemRef, run.OwnerReferences) {
			continue
		}
		detail.Runs = append(detail.Runs, summariseRun(run))
	}

	var checks factoryv1.CheckRunList
	if err := h.Client.List(r.Context(), &checks, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(checks.Items)
	for i := range checks.Items {
		cr := &checks.Items[i]
		if !belongsTo(item.Name, cr.Spec.WorkItemRef, cr.OwnerReferences) {
			continue
		}
		detail.Checks = append(detail.Checks, summariseCheckRun(cr))
	}

	var workspaces factoryv1.WorkspaceList
	if err := h.Client.List(r.Context(), &workspaces, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(workspaces.Items)
	for i := range workspaces.Items {
		ws := &workspaces.Items[i]
		if !belongsTo(item.Name, ws.Spec.WorkItemRef, ws.OwnerReferences) {
			continue
		}
		detail.Workspaces = append(detail.Workspaces, summariseWorkspace(ws))
	}

	var approvals factoryv1.ApprovalList
	if err := h.Client.List(r.Context(), &approvals, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(approvals.Items)
	for i := range approvals.Items {
		a := &approvals.Items[i]
		if !belongsTo(item.Name, a.Spec.WorkItemRef, a.OwnerReferences) {
			continue
		}
		detail.Approvals = append(detail.Approvals, summariseApproval(a))
	}

	var clarifications factoryv1.ClarificationList
	if err := h.Client.List(r.Context(), &clarifications, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(clarifications.Items)
	for i := range clarifications.Items {
		c := &clarifications.Items[i]
		if !belongsTo(item.Name, c.Spec.WorkItemRef, c.OwnerReferences) {
			continue
		}
		detail.Clarifications = append(detail.Clarifications, summariseClarification(c))
	}
	// The decided decisions (ADR-0149 §1), read-only: the same derivation the engine and publish use.
	ledger := decisions.Build(item.Name, clarifications.Items)
	for _, id := range ledger.IDs() {
		detail.DecisionLedger = append(detail.DecisionLedger, ledger[id])
	}

	var outbox factoryv1.OutboxMessageList
	if err := h.Client.List(r.Context(), &outbox, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(outbox.Items)
	for i := range outbox.Items {
		m := &outbox.Items[i]
		// OutboxMessage carries no workItemRef; ownership is its ownerReference (ADR-0104).
		if !belongsTo(item.Name, factoryv1.LocalRef{}, m.OwnerReferences) {
			continue
		}
		detail.Outbox = append(detail.Outbox, summariseOutbox(m))
	}

	var artifacts factoryv1.ArtifactList
	if err := h.Client.List(r.Context(), &artifacts, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(artifacts.Items)
	for i := range artifacts.Items {
		a := &artifacts.Items[i]
		if !belongsTo(item.Name, a.Spec.WorkItemRef, a.OwnerReferences) {
			continue
		}
		// Every version of the item's intent is listed, live and history alike (ADR-0175 §2).
		if a.Spec.ArtifactTypeRef.Name == "signal" {
			detail.SignalVersions = append(detail.SignalVersions, a.Name)
		}
		// A superseded artifact is not the phase's main artifact; the phase view shows the latest non-superseded one.
		if factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		// The format is the referenced ArtifactType's (ADR-0113 §1), resolved read-only; an unresolved type leaves it
		// empty (the console degrades gracefully) rather than failing the whole detail.
		typ := h.artifactType(r, a.Spec.ArtifactTypeRef.Name)
		if a.Spec.ArtifactTypeRef.Name != "" {
			detail.ArtifactTypes[a.Spec.ArtifactTypeRef.Name] = typ
		}
		detail.Artifacts = append(detail.Artifacts, summariseArtifact(a, typ.Format))
	}

	var feedback factoryv1.FeedbackList
	if err := h.Client.List(r.Context(), &feedback, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(feedback.Items)
	for i := range feedback.Items {
		fb := &feedback.Items[i]
		if !belongsTo(item.Name, fb.Spec.WorkItemRef, fb.OwnerReferences) {
			continue
		}
		detail.Feedback = append(detail.Feedback, summariseFeedback(fb))
	}

	var explanations factoryv1.ExplanationList
	if err := h.Client.List(r.Context(), &explanations, client.InNamespace(ns)); err != nil {
		return nil, nil, err
	}
	chronological(explanations.Items)
	for i := range explanations.Items {
		ex := &explanations.Items[i]
		if belongsTo(item.Name, ex.Spec.WorkItemRef, ex.OwnerReferences) {
			detail.Explanations = append(detail.Explanations, summariseExplanation(ex))
		}
	}

	// The checks' stage is derived from the run whose exported commit each verifies, so the stage drawer can show the
	// stage's own evidence without a second schema field (ADR-0103).
	for i := range detail.Checks {
		if detail.Checks[i].Stage == "" {
			detail.Checks[i].Stage = stageForCommit(detail.Runs, detail.Checks[i].Commit)
		}
	}

	// The Units ledger (ADR-0114) and the compact metrics (ADR-0082) are derived from the resources just listed.
	detail.Units = deriveUnits(&item, artifacts.Items, runs.Items, checks.Items)
	// What is happening now (ADR-0152): the item's running runs and checks with their latest activity.
	detail.Activity = h.activity(r, &item, runs.Items, checks.Items)
	detail.StaleAfterSeconds = int(h.staleAfter().Seconds())
	detail.Recovery = summariseRecovery(item.Status.Recovery)
	detail.Metrics = deriveMetrics(detail)
	detail.Stages = deriveStages(&item, workflowSpec, detail)
	// A Unit's attempt bound is its stage's `check: failed` loop (ADR-0156).
	for _, st := range detail.Stages {
		if st.Loop == nil || st.Loop.Signal != "check failed" {
			continue
		}
		for i := range detail.Units.Units {
			if stageHasUnitRun(st.Name, detail.Units.Units[i].ID, detail) {
				detail.Units.Units[i].MaxAttempts = st.Loop.MaxAttempts + 1
			}
		}
	}
	detail.Failures = deriveFailures(detail)
	detail.Collaboration = h.collaborationEnabled()
	detail.Permissions = PermissionsSummary{CanWrite: h.canWrite(r)}
	if principal := h.principalSnapshot(r); principal != nil {
		detail.Principal = principal
	}
	markAddressed(detail.Feedback, runs.Items)
	if h.Feedback != nil {
		if plan, err := h.Feedback.Plan(r.Context(), ns, item.Name); err == nil {
			detail.FeedbackPlan = plan
		}
	}

	return &detail, &item, nil
}

// markAddressed marks a submitted note addressed once a succeeded, non-superseded run received it (ADR-0140 §3).
func markAddressed(notes []FeedbackSummary, runs []factoryv1.AgentRun) {
	received := map[string]bool{}
	for _, run := range runs {
		if run.Status.Phase == factoryv1.RunSucceeded && !factoryv1.IsSuperseded(run.Labels) {
			for _, n := range run.Status.Feedback {
				received[n] = true
			}
		}
	}
	for i := range notes {
		if notes[i].Submitted && received[notes[i].Name] {
			notes[i].State = "addressed"
		}
	}
}

// stageForCommit returns the stage of the run that produced a commit, or "" (the check's commit is the run's export).
func stageForCommit(runs []RunSummary, commit string) string {
	if commit == "" {
		return ""
	}
	for i := range runs {
		if runs[i].ExportRef != "" && runs[i].ExportRef == commit {
			return runs[i].Stage
		}
	}
	return ""
}

// transcript returns a run's observed and reported entries as two separate arrays (ADR-0080 §8).
func (h *Handler) transcript(w http.ResponseWriter, r *http.Request, run string) {
	if run == "" {
		http.NotFound(w, r)
		return
	}
	ns := h.namespace(r)
	// Resolve the run in the request's namespace first, so the query is scoped to a run that exists here (rule 9) and
	// can be bound to a Principal later. The recorder's key is still the run name; a namespace-aware recorder key is
	// deferred to the auth/Principal work (ADR-0105 §3).
	var agentRun factoryv1.AgentRun
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: run}, &agentRun); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	out := Transcript{Run: run, Observed: []TranscriptEntry{}, Reported: []TranscriptEntry{}}
	if h.Recorder != nil {
		entries, err := h.Recorder.Entries(r.Context(), run)
		if err != nil {
			internalError(w, r, err)
			return
		}
		for _, e := range entries {
			entry := TranscriptEntry{Seq: e.Seq, Role: e.Role, Content: e.Content, At: rfc3339(e.At)}
			if e.Source == transcript.Reported {
				out.Reported = append(out.Reported, entry)
			} else {
				out.Observed = append(out.Observed, entry)
			}
		}
	}
	writeJSON(w, out)
}

// createFeedback records one inline note on an artifact (ADR-0123 §3): the console's one write route, on the UI
// listener. It creates a Feedback resource owned by the item — it never moves the item, approves or decides. The
// producing run/stage/step is recorded from the artifact, so the engine delivers the note to the next run of that
// stage/step (ADR-0123 §2).
func (h *Handler) createFeedback(w http.ResponseWriter, r *http.Request, itemName string) {
	ns := h.namespace(r)
	var body struct {
		Artifact string `json:"artifact"`
		Quote    string `json:"quote"`
		Comment  string `json:"comment"`
		Author   string `json:"author"`
		// Draft creates the note as a draft, submitted later with the item's other drafts as one batch (ADR-0140).
		Draft bool `json:"draft"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Comment) == "" {
		http.Error(w, "a comment is required", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(body.Artifact) == "" {
		http.Error(w, "an artifact is required", http.StatusBadRequest)
		return
	}

	var item factoryv1.WorkItem
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: itemName}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	var artifact factoryv1.Artifact
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: ns, Name: body.Artifact}, &artifact); err != nil {
		if apierrors.IsNotFound(err) {
			http.Error(w, "artifact not found", http.StatusNotFound)
			return
		}
		internalError(w, r, err)
		return
	}
	if artifact.Spec.WorkItemRef.Name != item.Name {
		http.Error(w, "the artifact does not belong to this item", http.StatusBadRequest)
		return
	}
	// A note on superseded output (replaced by a newer version, or by a restart) would never reach a run that counts.
	if factoryv1.IsSuperseded(artifact.Labels) {
		http.Error(w, "the artifact was superseded; comment on its current version", http.StatusConflict)
		return
	}
	// The actor is server-attributed from the verified principal; a client-supplied author is ignored in authenticated
	// mode (only the loopback unauthenticated mode keeps the legacy free-text author, ADR-0220 §1).
	author := strings.TrimSpace(body.Author)
	if h.authenticated() || author == "" {
		author = h.principal(r)
	}

	fb := factoryv1.Feedback{
		ObjectMeta: metav1.ObjectMeta{
			GenerateName:    item.Name + "-feedback-",
			Namespace:       ns,
			OwnerReferences: []metav1.OwnerReference{workItemOwnerRef(&item)},
		},
		Spec: factoryv1.FeedbackSpec{
			WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: ns},
			TargetRef:   factoryv1.LocalRef{Name: artifact.Name, Namespace: ns},
			ProducedBy:  feedbackProducer(r.Context(), h.Client, ns, &artifact),
			Quote:       body.Quote,
			Comment:     body.Comment,
			Author:      author,
			Submitted:   !body.Draft,
		},
	}
	if err := h.Client.Create(r.Context(), &fb); err != nil {
		internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(summariseFeedback(&fb))
}

// feedbackProducer derives the run/agent/stage/step that produced an artifact from its producedBy run, so a note
// reaches the next run of that stage/step (ADR-0123 §2). An artifact with no producing run falls back to its stage.
func feedbackProducer(ctx context.Context, c client.Client, ns string, a *factoryv1.Artifact) factoryv1.FeedbackProducer {
	p := factoryv1.FeedbackProducer{Stage: a.Spec.Stage, Step: a.Spec.Stage}
	if a.Spec.ProducedBy == nil || a.Spec.ProducedBy.Name == "" {
		return p
	}
	p.Run = a.Spec.ProducedBy.Name
	var run factoryv1.AgentRun
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: p.Run}, &run); err == nil {
		p.Stage = run.Spec.Stage
		p.Step = run.Spec.Step
		p.Agent = run.Spec.AgentRef.Name
	}
	return p
}

// internalError logs the cause and returns a generic message, so the unauthenticated UI API never discloses internals.
func internalError(w http.ResponseWriter, r *http.Request, err error) {
	logf.FromContext(r.Context()).Error(err, "UI API request failed", "path", r.URL.Path)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

// belongsTo reports whether a child references the item by spec.workItemRef.name or by a WorkItem ownerReference.
func belongsTo(item string, ref factoryv1.LocalRef, owners []metav1.OwnerReference) bool {
	if ref.Name == item {
		return true
	}
	for _, o := range owners {
		if o.Kind == "WorkItem" && o.Name == item {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// autoRebase reports whether every repository of the item opts in to the automatic re-review (ADR-0211), so the
// outdated banner can say the factory re-reviews by itself. A repository that cannot be read does not opt in.
func (h *Handler) autoRebase(ctx context.Context, item *factoryv1.WorkItem) bool {
	if len(item.Spec.RepositoryRefs) == 0 {
		return false
	}
	for _, ref := range item.Spec.RepositoryRefs {
		var repo factoryv1.Repository
		if err := h.Client.Get(ctx, client.ObjectKey{Namespace: item.Namespace, Name: ref.Name}, &repo); err != nil {
			return false
		}
		pr := repo.Spec.PullRequests
		if pr == nil || pr.Review == nil || !pr.Review.AutoRebase {
			return false
		}
	}
	return true
}
