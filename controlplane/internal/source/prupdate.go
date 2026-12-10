package source

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
)

// PullRequestUpdater rewrites the title and description of an existing pull request (ADR-0166), so a later publish of
// the item keeps its pull request's description in step with the change. Setting the same text again is a no-op on the
// forge, so a retried delivery is harmless.
type PullRequestUpdater interface {
	UpdatePullRequest(ctx context.Context, src Source, number int64, title, body string) error
}

// RegisterPullRequestUpdates adds a source type's pull-request-update capability (ADR-0166). The type must already be
// registered; it panics on an unknown type, a nil updater or a duplicate registration.
func (r *Registry) RegisterPullRequestUpdates(sourceType string, u PullRequestUpdater) {
	if sourceType == "" || u == nil {
		panic("source: RegisterPullRequestUpdates needs a type and an updater")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterPullRequestUpdates for an unregistered type %q", sourceType))
	}
	if c.prUpdates != nil {
		panic(fmt.Sprintf("source: duplicate pull request updater for type %q", sourceType))
	}
	c.prUpdates = u
	r.byType[sourceType] = c
}

// PullRequestUpdater returns the pull-request updater registered for a source type, and whether one is.
func (r *Registry) PullRequestUpdater(sourceType string) (PullRequestUpdater, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.prUpdates == nil {
		return nil, false
	}
	return c.prUpdates, true
}

// UpdatePullRequest PATCHes the pull request's title and body through the GitHub REST API; an empty field is left as is.
func (g *GitHub) UpdatePullRequest(ctx context.Context, src Source, number int64, title, body string) error {
	fields := map[string]string{}
	if title != "" {
		fields["title"] = title
	}
	if body != "" {
		fields["body"] = body
	}
	if len(fields) == 0 {
		return nil
	}
	n := strconv.FormatInt(number, 10)
	_, err := g.doJSON(ctx, src, http.MethodPatch, "pulls/"+n, "pull request update #"+n, fields)
	return err
}
