package checks

import (
	"context"
	"errors"
	"sync"
)

// FakeExecutor is an in-memory Executor for tests: it records every request and returns a scripted result.
type FakeExecutor struct {
	// Result, when set, is returned by every Execute.
	Result *Result
	// Sequence, when non-empty, scripts the next results in order (one per Execute); afterwards Result/the default apply.
	Sequence []Result
	// Err, when set, is returned by every Execute.
	Err error
	// Hold, when non-nil, makes Execute wait until it is closed or the context is done.
	Hold <-chan struct{}
	// RequireCommit makes Execute fail when the request names no commit, modelling the real executor: a check
	// materializes the commit into a throwaway checkout and cannot run against an empty commit (ADR-0103 §2). Tests
	// use it to prove a readiness check always has a commit to run against.
	RequireCommit bool
	// LiveLines are written to the request's Live writer before Hold, modelling output while the check runs.
	LiveLines []string

	mu       sync.Mutex
	requests []Request
}

// Execute records the request and returns the scripted result.
func (f *FakeExecutor) Execute(ctx context.Context, req Request) (Result, error) {
	if req.Live != nil {
		for _, l := range f.LiveLines {
			_, _ = req.Live.Write([]byte(l + "\n"))
		}
	}
	if f.Hold != nil {
		select {
		case <-f.Hold:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	if f.Err != nil {
		return Result{}, f.Err
	}
	if f.RequireCommit && req.Commit == "" {
		return Result{}, errors.New("no commit to run the check against")
	}
	f.mu.Lock()
	if len(f.Sequence) > 0 {
		r := f.Sequence[0]
		f.Sequence = f.Sequence[1:]
		f.mu.Unlock()
		return r, nil
	}
	f.mu.Unlock()
	if f.Result != nil {
		return *f.Result, nil
	}
	return Result{Passed: true, ExitCode: 0, Log: "ok"}, nil
}

// Requests returns a copy of the recorded requests.
func (f *FakeExecutor) Requests() []Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Request(nil), f.requests...)
}
