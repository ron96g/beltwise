package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// ThreadComment addresses one comment of a review thread in neutral terms (ADR-0163): the thread's threadId and the
// comment's id in the source.
type ThreadComment struct {
	ThreadID  string
	CommentID string
}

// ThreadAcknowledger places the factory's neutral acknowledgement (forge.AckAddressed / forge.AckHandedOver) on a
// review thread's comment (ADR-0172 §6). Placing the same acknowledgement twice is a no-op. It is registered per source
// type (rule 24, ISP).
type ThreadAcknowledger interface {
	Acknowledge(ctx context.Context, src Source, number string, target ThreadComment, kind string) (json.RawMessage, error)
}

// FileDiff is one changed file between two revisions: its path and its unified-diff patch (may be empty for a binary).
type FileDiff struct {
	Path  string
	Patch string
}

// RevisionComparer reads the per-file diff between two revisions of a source's repository (ADR-0172 §4: the review
// delta). It is registered per source type (ISP).
type RevisionComparer interface {
	CompareRevisions(ctx context.Context, src Source, base, head string) (files []FileDiff, truncated bool, err error)
}

// githubReaction translates a neutral acknowledgement to GitHub's reaction content.
func githubReaction(kind string) (string, bool) {
	switch kind {
	case forge.AckAddressed:
		return "+1", true
	case forge.AckHandedOver:
		return "eyes", true
	}
	return "", false
}

// Acknowledge reacts on a pull request review comment (+1 for addressed, eyes for handed over). GitHub answers an
// existing identical reaction with 200, so a retry is a no-op.
func (g GitHubPullRequests) Acknowledge(ctx context.Context, src Source, number string, target ThreadComment, kind string) (json.RawMessage, error) {
	content, ok := githubReaction(kind)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("unknown acknowledgement %q (want %s or %s)", kind, forge.AckAddressed, forge.AckHandedOver))
	}
	if _, err := strconv.ParseInt(target.CommentID, 10, 64); err != nil {
		return nil, outbox.Permanent(fmt.Errorf("github: comment id %q is not a review comment id", target.CommentID))
	}
	return g.postJSON(ctx, src, "pulls/comments/"+target.CommentID+"/reactions", "reaction on #"+number, map[string]string{"content": content})
}

// CompareRevisions reads GitHub's comparison of base...head (files with their patches; GitHub caps the list at 300).
func (g GitHubPullRequests) CompareRevisions(ctx context.Context, src Source, base, head string) ([]FileDiff, bool, error) {
	var cmp struct {
		Files []struct {
			Filename string `json:"filename"`
			Patch    string `json:"patch"`
		} `json:"files"`
	}
	if err := g.getJSON(ctx, src, "compare/"+url.PathEscape(base)+"..."+url.PathEscape(head), &cmp); err != nil {
		return nil, false, err
	}
	out := make([]FileDiff, 0, len(cmp.Files))
	for _, f := range cmp.Files {
		out = append(out, FileDiff{Path: f.Filename, Patch: f.Patch})
	}
	return out, len(cmp.Files) >= 300, nil
}

// RegisterThreadAcknowledger adds a source type's thread-acknowledgement capability (ADR-0172). The type must already be
// registered; it panics on an unknown type, a nil acknowledger or a duplicate registration.
func (r *Registry) RegisterThreadAcknowledger(sourceType string, a ThreadAcknowledger) {
	if sourceType == "" || a == nil {
		panic("source: RegisterThreadAcknowledger needs a type and an acknowledger")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterThreadAcknowledger for an unregistered type %q", sourceType))
	}
	if c.acks != nil {
		panic(fmt.Sprintf("source: duplicate thread acknowledger for type %q", sourceType))
	}
	c.acks = a
	r.byType[sourceType] = c
}

// ThreadAcknowledger returns the thread acknowledger registered for a source type, and whether one is.
func (r *Registry) ThreadAcknowledger(sourceType string) (ThreadAcknowledger, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.acks == nil {
		return nil, false
	}
	return c.acks, true
}

// RegisterRevisionComparer adds a source type's revision-comparison capability (ADR-0172). The type must already be
// registered; it panics on an unknown type, a nil comparer or a duplicate registration.
func (r *Registry) RegisterRevisionComparer(sourceType string, c RevisionComparer) {
	if sourceType == "" || c == nil {
		panic("source: RegisterRevisionComparer needs a type and a comparer")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	conn, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterRevisionComparer for an unregistered type %q", sourceType))
	}
	if conn.comparer != nil {
		panic(fmt.Sprintf("source: duplicate revision comparer for type %q", sourceType))
	}
	conn.comparer = c
	r.byType[sourceType] = conn
}

// RevisionComparer returns the revision comparer registered for a source type, and whether one is.
func (r *Registry) RevisionComparer(sourceType string) (RevisionComparer, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.comparer == nil {
		return nil, false
	}
	return c.comparer, true
}
