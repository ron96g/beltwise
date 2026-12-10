package ui

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// What is happening now (ADR-0152): the item's running work and a running check's live log, read-only.

// DefaultStaleAfter is how long a running run or check may be silent before the console warns.
const DefaultStaleAfter = 5 * time.Minute

// maxLogPage bounds one page of a check's live log.
const maxLogPage = 64 << 10

// ActivitySummary is one thing running for an item right now.
type ActivitySummary struct {
	// Kind is "run" or "check".
	Kind  string `json:"kind"`
	Name  string `json:"name"`
	Agent string `json:"agent,omitempty"`
	Stage string `json:"stage,omitempty"`
	Step  string `json:"step,omitempty"`
	Unit  string `json:"unit,omitempty"`
	Check string `json:"check,omitempty"`
	// Phase is Pending (queued) or Running.
	Phase     string `json:"phase"`
	StartedAt string `json:"startedAt,omitempty"`
	// ModelCalls is the number of observed model calls (a run).
	ModelCalls int `json:"modelCalls,omitempty"`
	// Scope is a scoped check's module scope, e.g. "changed [spectre]" (ADR-0155).
	Scope string `json:"scope,omitempty"`
	// LastAt and Last are the newest recorded activity: a tool/model call or event (a run), output (a check).
	LastAt string `json:"lastAt,omitempty"`
	Last   string `json:"last,omitempty"`
	// Attempt is a retried Unit run's attempt number (ADR-0156).
	Attempt int `json:"attempt,omitempty"`
}

// CheckLogPage is a page of a check's live log after a sequence number.
type CheckLogPage struct {
	Name    string            `json:"name"`
	Phase   string            `json:"phase"`
	Entries []TranscriptEntry `json:"entries"`
	// Next is the sequence to ask after next; Done is true once the check finished and the page reached the end.
	Next int  `json:"next"`
	Done bool `json:"done"`
}

func (h *Handler) staleAfter() time.Duration {
	if h.StaleAfter > 0 {
		return h.StaleAfter
	}
	return DefaultStaleAfter
}

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// checkLog serves `GET /api/v1/checkruns/{name}/log?after=<seq>`: the check's live output after a sequence, bounded
// and redacted, scoped to a CheckRun of the request's namespace (rule 9).
func (h *Handler) checkLog(w http.ResponseWriter, r *http.Request, name string) {
	if name == "" {
		http.NotFound(w, r)
		return
	}
	var cr factoryv1.CheckRun
	if err := h.Client.Get(r.Context(), client.ObjectKey{Namespace: h.namespace(r), Name: name}, &cr); err != nil {
		if apierrors.IsNotFound(err) {
			http.NotFound(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	page := CheckLogPage{Name: name, Phase: string(cr.Status.Phase), Entries: []TranscriptEntry{}, Next: after}
	terminal := cr.Status.Phase == factoryv1.CheckRunSucceeded || cr.Status.Phase == factoryv1.CheckRunFailed
	if h.Recorder != nil {
		entries, err := h.Recorder.Entries(r.Context(), transcript.CheckLogKey(name))
		if err != nil {
			internalError(w, r, err)
			return
		}
		size, more := 0, false
		for _, e := range entries {
			if e.Source != transcript.Observed || e.Seq <= after {
				continue
			}
			if size+len(e.Content) > maxLogPage && len(page.Entries) > 0 {
				more = true
				break
			}
			size += len(e.Content)
			page.Entries = append(page.Entries, TranscriptEntry{Seq: e.Seq, Role: e.Role, Content: redact.String(e.Content), At: rfc3339(e.At)})
			page.Next = e.Seq
		}
		page.Done = terminal && !more
	} else {
		page.Done = terminal
	}
	writeJSON(w, page)
}

// activity derives what is running for an item now: its live (not superseded) Pending/Running runs and checks, with
// their start and latest recorded activity (ADR-0152). No new kind: it reads the runs, checks and the transcript store.
func (h *Handler) activity(r *http.Request, item *factoryv1.WorkItem, runs []factoryv1.AgentRun, checks []factoryv1.CheckRun) []ActivitySummary {
	var out []ActivitySummary
	for i := range runs {
		run := &runs[i]
		if run.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(run.Labels) ||
			(run.Status.Phase != factoryv1.RunRunning && run.Status.Phase != factoryv1.RunPending && run.Status.Phase != "") {
			continue
		}
		a := ActivitySummary{Kind: "run", Name: run.Name, Agent: run.Spec.AgentRef.Name, Stage: run.Spec.Stage, Step: run.Spec.Step,
			Unit: run.Spec.Unit, Phase: string(run.Status.Phase), StartedAt: rfc3339(run.CreationTimestamp.Time)}
		if n, err := strconv.Atoi(run.Labels[factoryv1.RunAttemptLabel]); err == nil && n > 1 {
			a.Attempt = n
		}
		if a.Phase == "" {
			a.Phase = "Pending"
		}
		if h.Recorder != nil {
			if entries, err := h.Recorder.Entries(r.Context(), run.Name); err == nil {
				var last transcript.Entry
				for _, e := range entries {
					if e.Source == transcript.Observed && e.Role == "model" {
						a.ModelCalls++
					}
					if e.At.After(last.At) {
						last = e
					}
				}
				if !last.At.IsZero() {
					a.LastAt, a.Last = rfc3339(last.At), lastLabel(last)
				}
			}
		}
		out = append(out, a)
	}
	for i := range checks {
		cr := &checks[i]
		if cr.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(cr.Labels) ||
			(cr.Status.Phase != factoryv1.CheckRunRunning && cr.Status.Phase != factoryv1.CheckRunPending && cr.Status.Phase != "") {
			continue
		}
		a := ActivitySummary{Kind: "check", Name: cr.Name, Check: cr.Spec.RepositoryRef.Name + "/" + cr.Spec.Check,
			Stage: cr.Labels[factoryv1.CheckRunStageLabel], Phase: string(cr.Status.Phase), StartedAt: rfc3339(cr.CreationTimestamp.Time)}
		if a.Phase == "" {
			a.Phase = "Pending"
		}
		if sc := cr.Status.Scope; sc != nil {
			a.Scope = sc.Mode
			if len(sc.Modules) > 0 {
				a.Scope += " [" + strings.Join(sc.Modules, " ") + "]"
			}
		}
		if h.Recorder != nil {
			if entries, err := h.Recorder.Entries(r.Context(), transcript.CheckLogKey(cr.Name)); err == nil && len(entries) > 0 {
				e := entries[len(entries)-1]
				a.LastAt, a.Last = rfc3339(e.At), "output"
			}
		}
		out = append(out, a)
	}
	return out
}

// lastLabel names a transcript entry briefly: `tool bash`, `model call`, or the reported role.
func lastLabel(e transcript.Entry) string {
	switch {
	case strings.HasPrefix(e.Role, "tool:"):
		return "tool " + strings.TrimPrefix(e.Role, "tool:")
	case e.Role == "model":
		return "model call"
	default:
		return e.Role
	}
}
