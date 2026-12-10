package approvalpolicy

import (
	"context"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/decisions"
)

// memo caches a gate's facts for one evaluation, so several rules read one diff and one listing.
type memo struct {
	f         Facts
	change    *Change
	changeErr error
	checks    *[]Check
	checksErr error
	artifacts map[string]memoArtifact
}

type memoArtifact struct {
	content string
	ok      bool
	err     error
}

func memoFacts(f Facts) Facts { return &memo{f: f, artifacts: map[string]memoArtifact{}} }

func (m *memo) Change(ctx context.Context) (Change, error) {
	if m.change == nil && m.changeErr == nil {
		c, err := m.f.Change(ctx)
		m.change, m.changeErr = &c, err
	}
	return *m.change, m.changeErr
}

func (m *memo) Checks(ctx context.Context) ([]Check, error) {
	if m.checks == nil && m.checksErr == nil {
		c, err := m.f.Checks(ctx)
		m.checks, m.checksErr = &c, err
	}
	return *m.checks, m.checksErr
}

func (m *memo) Artifact(ctx context.Context, types ...string) (string, bool, error) {
	key := strings.Join(types, ",")
	a, ok := m.artifacts[key]
	if !ok {
		a.content, a.ok, a.err = m.f.Artifact(ctx, types...)
		m.artifacts[key] = a
	}
	return a.content, a.ok, a.err
}

func (m *memo) ArtifactAt(ctx context.Context, types ...string) (string, bool, error) {
	key := "@" + strings.Join(types, ",")
	a, ok := m.artifacts[key]
	if !ok {
		a.content, a.ok, a.err = m.f.ArtifactAt(ctx, types...)
		m.artifacts[key] = a
	}
	return a.content, a.ok, a.err
}

func (m *memo) HasCandidate() bool { return m.f.HasCandidate() }

func (m *memo) ChecksDeclared(ctx context.Context) (bool, error) { return m.f.ChecksDeclared(ctx) }

func (m *memo) Ledger(ctx context.Context) (decisions.Ledger, error) { return m.f.Ledger(ctx) }
