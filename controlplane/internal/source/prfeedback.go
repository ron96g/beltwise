package source

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Pull request states a PullRequestStatusGetter reports (ADR-0161).
const (
	PRStateOpen   = "open"
	PRStateMerged = "merged"
	PRStateClosed = "closed"
)

// PRStatus is a pull request's lifecycle state and head (vendor-neutral).
type PRStatus struct {
	// State is open, merged or closed (closed means closed unmerged).
	State  string
	Head   string
	Branch string
	URL    string
}

// PullRequestStatusGetter reads a pull request's state (ADR-0161). It is registered per source type (ISP: only a source
// whose repository can hold the factory's pull request supports it).
type PullRequestStatusGetter interface {
	PullRequestStatus(ctx context.Context, src Source, number string) (PRStatus, error)
}

// ReviewReplyPublisher replies in a pull request's review thread, addressed by the thread's neutral threadId (ADR-0161,
// ADR-0163, ADR-0172). It is registered per source type (ISP).
type ReviewReplyPublisher interface {
	ReplyToReviewThread(ctx context.Context, src Source, number, threadID, body string) (json.RawMessage, error)
}

// PullRequestStatus reads a pull request's state, head commit, head branch and URL.
func (g GitHubPullRequests) PullRequestStatus(ctx context.Context, src Source, number string) (PRStatus, error) {
	var pull struct {
		State   string `json:"state"`
		Merged  bool   `json:"merged"`
		HTMLURL string `json:"html_url"`
		Head    struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
	}
	if err := g.getJSON(ctx, src, "pulls/"+url.PathEscape(number), &pull); err != nil {
		return PRStatus{}, err
	}
	state := PRStateOpen
	switch {
	case pull.Merged:
		state = PRStateMerged
	case pull.State == "closed":
		state = PRStateClosed
	}
	return PRStatus{State: state, Head: pull.Head.SHA, Branch: pull.Head.Ref, URL: pull.HTMLURL}, nil
}

// ReplyToReviewThread posts body as a reply in the review thread threadID (on GitHub: the root comment's id).
func (g GitHubPullRequests) ReplyToReviewThread(ctx context.Context, src Source, number, threadID, body string) (json.RawMessage, error) {
	if _, err := strconv.ParseInt(threadID, 10, 64); err != nil {
		return nil, fmt.Errorf("github: thread id %q is not a review comment id", threadID)
	}
	path := fmt.Sprintf("pulls/%s/comments/%s/replies", url.PathEscape(number), threadID)
	return g.postJSON(ctx, src, path, "review reply #"+number, map[string]string{"body": body})
}

// RegisterPullRequestStatus adds a source type's pull-request-status capability (ADR-0161). The type must already be
// registered; it panics on an unknown type, a nil getter or a duplicate registration.
func (r *Registry) RegisterPullRequestStatus(sourceType string, g PullRequestStatusGetter) {
	if sourceType == "" || g == nil {
		panic("source: RegisterPullRequestStatus needs a type and a getter")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterPullRequestStatus for an unregistered type %q", sourceType))
	}
	if c.prStatus != nil {
		panic(fmt.Sprintf("source: duplicate pull request status getter for type %q", sourceType))
	}
	c.prStatus = g
	r.byType[sourceType] = c
}

// PullRequestStatusGetter returns the pull-request-status getter registered for a source type, and whether one is.
func (r *Registry) PullRequestStatusGetter(sourceType string) (PullRequestStatusGetter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.prStatus == nil {
		return nil, false
	}
	return c.prStatus, true
}

// RegisterReviewReplies adds a source type's review-thread-reply capability (ADR-0161). The type must already be
// registered; it panics on an unknown type, a nil publisher or a duplicate registration.
func (r *Registry) RegisterReviewReplies(sourceType string, p ReviewReplyPublisher) {
	if sourceType == "" || p == nil {
		panic("source: RegisterReviewReplies needs a type and a publisher")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterReviewReplies for an unregistered type %q", sourceType))
	}
	if c.reviewReplies != nil {
		panic(fmt.Sprintf("source: duplicate review reply publisher for type %q", sourceType))
	}
	c.reviewReplies = p
	r.byType[sourceType] = c
}

// ReviewReplyPublisher returns the review-thread-reply publisher registered for a source type, and whether one is.
func (r *Registry) ReviewReplyPublisher(sourceType string) (ReviewReplyPublisher, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.reviewReplies == nil {
		return nil, false
	}
	return c.reviewReplies, true
}

// PullRequestFinder finds the open pull request whose head is a branch of the source's repository (ADR-0161 §1), so a
// retried publish records the pull request a lost delivery already opened instead of opening (or failing on) a second.
// It is an optional capability of a PullRequestPublisher.
type PullRequestFinder interface {
	FindPullRequest(ctx context.Context, src Source, branch string) (number int64, url string, found bool, err error)
}

// FindPullRequest looks up the open pull request with head `<owner>:<branch>`.
func (g *GitHub) FindPullRequest(ctx context.Context, src Source, branch string) (int64, string, bool, error) {
	owner, _, _ := strings.Cut(src.Connection.Repo, "/")
	var pulls []struct {
		Number  int64  `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := g.getJSON(ctx, src, "pulls?state=open&head="+url.QueryEscape(owner+":"+branch), &pulls); err != nil {
		return 0, "", false, err
	}
	if len(pulls) == 0 {
		return 0, "", false, nil
	}
	return pulls[0].Number, pulls[0].HTMLURL, true, nil
}
