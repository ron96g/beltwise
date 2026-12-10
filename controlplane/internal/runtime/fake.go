package runtime

import (
	"context"
	"fmt"
	"sync"
)

// Fake is an in-memory data plane for control-plane tests (the "fake data plane" of the boundary contract).
// It is never wired in a real deployment.
//
// A test scripts the outcome with Done/Result/Events/Export; Poll reports it. StartRun is idempotent per run name, so
// the reconciler can re-derive the same handle across reconciles (which is what a restart does).
type Fake struct {
	mu       sync.Mutex
	sessions map[string]*fakeSession
	// Done reports whether the run has finished; Result, Events and Export are what it reports.
	Done   bool
	Result RunResult
	Events []Event
	Export Export
	// Results overrides Result per run name, so a test can script a different outcome for each run (e.g. one
	// unit-result per Unit, ADR-0114).
	Results map[string]RunResult
	// Exports overrides Export per run name, so a test can script which runs export a bundle (e.g. only the implementing
	// runs produce a candidate, so a later run's base is provably the candidate and not a non-code stage's export).
	Exports map[string]Export
}

// NewFake returns an empty fake data plane.
func NewFake() *Fake {
	return &Fake{sessions: map[string]*fakeSession{}}
}

// Create provisions (or returns) the session for an item. Idempotent per work item.
func (f *Fake) Create(_ context.Context, spec SessionSpec) (Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := spec.Namespace + "/" + spec.WorkItem
	if s, ok := f.sessions[key]; ok {
		return s, nil
	}
	s := &fakeSession{fake: f, status: SessionReady, runs: map[string]*fakeRun{}, specs: map[string]RunSpec{}, spec: spec}
	f.sessions[key] = s
	return s, nil
}

// StartedRuns returns the run names started for a work item, in start order. Tests only.
func (f *Fake) StartedRuns(namespace, workItem string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[namespace+"/"+workItem]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(s.order))
	out = append(out, s.order...)
	return out
}

// Spec returns the run job the reconciler started for a run. Tests only.
func (f *Fake) Spec(namespace, workItem, run string) (RunSpec, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[namespace+"/"+workItem]
	if !ok {
		return RunSpec{}, false
	}
	spec, ok := s.specs[run]
	return spec, ok
}

// SessionSpec returns the session spec the reconciler provisioned for an item, so a test can assert what the control
// plane delivered to the data plane (e.g. the resolved sandbox profile). Tests only.
func (f *Fake) SessionSpec(namespace, workItem string) (SessionSpec, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.sessions[namespace+"/"+workItem]
	if !ok {
		return SessionSpec{}, false
	}
	return s.spec, true
}

type fakeSession struct {
	fake   *Fake
	status SessionStatus
	spec   SessionSpec
	runs   map[string]*fakeRun
	specs  map[string]RunSpec
	order  []string
}

func (s *fakeSession) Status(context.Context) (SessionStatus, error) { return s.status, nil }

// StartRun is idempotent per run name: the same name returns the same handle.
func (s *fakeSession) StartRun(_ context.Context, spec RunSpec, _ Secrets) (Run, error) {
	if spec.Protocol != Protocol {
		return nil, fmt.Errorf("unknown protocol %d", spec.Protocol)
	}
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()
	if r, ok := s.runs[spec.Run]; ok {
		return r, nil
	}
	r := &fakeRun{fake: s.fake, name: spec.Run}
	s.runs[spec.Run] = r
	s.specs[spec.Run] = spec
	s.order = append(s.order, spec.Run)
	return r, nil
}

func (s *fakeSession) Suspend(context.Context) error { s.status = SessionSuspended; return nil }
func (s *fakeSession) Resume(context.Context) error  { s.status = SessionReady; return nil }
func (s *fakeSession) Dispose(context.Context) error { s.status = SessionFailed; return nil }

type fakeRun struct {
	fake *Fake
	name string
}

func (r *fakeRun) Poll(context.Context) (RunResult, bool, error) {
	r.fake.mu.Lock()
	defer r.fake.mu.Unlock()
	if res, ok := r.fake.Results[r.name]; ok {
		return res, r.fake.Done, nil
	}
	return r.fake.Result, r.fake.Done, nil
}

func (r *fakeRun) Events(context.Context, int) ([]Event, error) { return r.fake.Events, nil }

func (r *fakeRun) Export(context.Context) (Export, error) {
	r.fake.mu.Lock()
	defer r.fake.mu.Unlock()
	if exp, ok := r.fake.Exports[r.name]; ok {
		return exp, nil
	}
	return r.fake.Export, nil
}

func (r *fakeRun) Cancel(context.Context) error { return nil }
