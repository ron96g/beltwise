package services

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"sync"

	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// Verifier resolves a run-scoped token to its run.
type Verifier interface {
	Verify(token string) (string, bool)
}

// WorkspaceBundles opens a run's workspace bundle (os.ErrNotExist: the run has no code state).
type WorkspaceBundles interface {
	WorkspaceBundle(run string) (*os.File, error)
}

// BundleChain serves the first bundle any of its stores has for a subject (runs and checks keep separate roots; their
// subjects never collide: a check's contains a "/").
type BundleChain []WorkspaceBundles

// WorkspaceBundle implements WorkspaceBundles.
func (c BundleChain) WorkspaceBundle(subject string) (*os.File, error) {
	for _, b := range c {
		f, err := b.WorkspaceBundle(subject)
		if !errors.Is(err, os.ErrNotExist) {
			return f, err
		}
	}
	return nil, os.ErrNotExist
}

// ExportSink stores a run's uploaded export, bounded and once (runtime.ErrExportConflict, runtime.ErrTooLarge,
// runtime.ErrRunEnded, os.ErrNotExist for an unknown run). It reports whether this call stored it.
type ExportSink interface {
	StoreExport(run string, r io.Reader, max int64) (bool, error)
}

// EventSink appends a run's reported events, append-only and idempotent by sequence.
type EventSink interface {
	AppendEvents(run string, events []runtime.Event) (int, error)
}

// ResultSink stores a run's reported result once, after its export when it exported code.
type ResultSink interface {
	StoreResult(run string, exported bool, r io.Reader, max int64) (bool, error)
}

// status maps the run file exchange's errors to HTTP.
func status(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, runtime.ErrTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case errors.Is(err, runtime.ErrExportConflict), errors.Is(err, runtime.ErrResultConflict), errors.Is(err, runtime.ErrRunEnded):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, runtime.ErrExportPending):
		http.Error(w, err.Error(), http.StatusPreconditionFailed)
	case errors.Is(err, os.ErrNotExist):
		http.Error(w, "the run takes no upload", http.StatusNotFound)
	default:
		http.Error(w, "not stored", http.StatusInternalServerError)
	}
}

// authorize checks the method and the run-scoped token, answering the request when either fails.
func authorize(w http.ResponseWriter, r *http.Request, v Verifier, method string) (string, bool) {
	if r.Method != method {
		w.Header().Set("Allow", method)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return "", false
	}
	run, ok := v.Verify(tokens.Bearer(r))
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}
	return run, ok
}

// SingleUseAudiences are the audiences whose token is spent by a successful workspace fetch: a check pod needs its
// token for nothing else, so it is revoked as soon as the bundle was served.
var SingleUseAudiences = map[tokens.Audience]bool{tokens.AudienceCheck: true}

// WorkspaceHandler serves GET WorkspacePath: the token's run's bundle only, read-only. 204 when the run has no code.
// With Audiences set, a single-use token is spent once its bundle was served in full: a second fetch with it
// is 410 Gone (the pod stops at once instead of retrying), and it is revoked when the pod's fetch step ended.
type WorkspaceHandler struct {
	Verifier  Verifier
	Bundles   WorkspaceBundles
	Audiences tokens.AudienceVerifier

	mu    sync.Mutex
	spent map[string]bool
}

func (h *WorkspaceHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	run, ok := authorize(w, r, h.Verifier, http.MethodGet)
	if !ok {
		return
	}
	singleUse := false
	if h.Audiences != nil {
		_, audience, _ := h.Audiences.VerifyAudience(tokens.Bearer(r))
		singleUse = SingleUseAudiences[audience]
	}
	if singleUse && h.isSpent(run) {
		http.Error(w, "the workspace was already fetched with this single-use token", http.StatusGone)
		return
	}
	f, err := h.Bundles.WorkspaceBundle(run)
	if errors.Is(err, os.ErrNotExist) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err != nil {
		http.Error(w, "workspace unavailable", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	w.Header().Set("content-type", "application/x-git-bundle")
	if _, err := io.Copy(w, f); err == nil && singleUse {
		h.markSpent(run)
	}
}

// ExportHandler serves POST ExportPath: the token's run's export, bounded by MaxBytes, stored once (201 stored, 200
// the same bytes again, 409 different bytes or after the result, 413 too large).
type ExportHandler struct {
	Verifier Verifier
	Sink     ExportSink
	MaxBytes int64
}

func (h *ExportHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	run, ok := authorize(w, r, h.Verifier, http.MethodPost)
	if !ok {
		return
	}
	if r.ContentLength > h.MaxBytes {
		status(w, runtime.ErrTooLarge)
		return
	}
	stored, err := h.Sink.StoreExport(run, r.Body, h.MaxBytes)
	if err != nil {
		status(w, err)
		return
	}
	created(w, stored)
}

func created(w http.ResponseWriter, stored bool) {
	if stored {
		w.WriteHeader(http.StatusCreated)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// EventsBatch is the body of POST EventsPath.
type EventsBatch struct {
	Events []runtime.Event `json:"events"`
}

// EventsHandler serves POST EventsPath: a bounded batch of the token's run's reported events (untrusted, rule 14),
// appended in sequence; a retried batch is idempotent. 413 beyond the bounds, 409 after the result.
type EventsHandler struct {
	Verifier Verifier
	Sink     EventSink
	// MaxBatchBytes bounds one batch.
	MaxBatchBytes int64
}

func (h *EventsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	run, ok := authorize(w, r, h.Verifier, http.MethodPost)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, h.MaxBatchBytes+1))
	if err != nil {
		http.Error(w, "unreadable batch", http.StatusBadRequest)
		return
	}
	if int64(len(body)) > h.MaxBatchBytes {
		status(w, runtime.ErrTooLarge)
		return
	}
	var batch EventsBatch
	if err := json.Unmarshal(body, &batch); err != nil {
		http.Error(w, "malformed batch", http.StatusBadRequest)
		return
	}
	if _, err := h.Sink.AppendEvents(run, batch.Events); err != nil {
		status(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ResultReport is the body of POST ResultPath: the run's result (untrusted, parsed by the control plane) and whether
// it uploaded an export first ("uploaded") or produced none ("none").
type ResultReport struct {
	Export string          `json:"export"`
	Result json.RawMessage `json:"result"`
}

// ResultHandler serves POST ResultPath: the token's run's result, once (201 stored, 200 the same bytes again, 409
// different), bounded (413), and only after its export is stored when it says it uploaded one (412 before).
type ResultHandler struct {
	Verifier Verifier
	Sink     ResultSink
	MaxBytes int64
}

func (h *ResultHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	run, ok := authorize(w, r, h.Verifier, http.MethodPost)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, h.MaxBytes+1))
	if err != nil {
		http.Error(w, "unreadable result", http.StatusBadRequest)
		return
	}
	if int64(len(body)) > h.MaxBytes {
		status(w, runtime.ErrTooLarge)
		return
	}
	var rep ResultReport
	if err := json.Unmarshal(body, &rep); err != nil || len(rep.Result) == 0 || (rep.Export != "uploaded" && rep.Export != "none") {
		http.Error(w, `malformed result: want {"export":"uploaded"|"none","result":{…}}`, http.StatusBadRequest)
		return
	}
	stored, err := h.Sink.StoreResult(run, rep.Export == "uploaded", bytes.NewReader(rep.Result), h.MaxBytes)
	if err != nil {
		status(w, err)
		return
	}
	created(w, stored)
}

func (h *WorkspaceHandler) isSpent(subject string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.spent[subject]
}

func (h *WorkspaceHandler) markSpent(subject string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.spent == nil {
		h.spent = map[string]bool{}
	}
	h.spent[subject] = true
}
