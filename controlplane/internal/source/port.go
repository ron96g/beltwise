// Package source resolves Source definitions and maps their items to WorkItems.
//
// A Source is a definition CRD resolved from the API server through the Resolver port (ADR-0115 §1/§2). Its connector
// is registered per `type` (AGENTS.md rule 4): a Fetcher reads items and a CommentPublisher writes comments back. The
// Syncer maps fetched items to WorkItems — the anti-corruption layer that keeps vendor shapes out of the resource
// model (ADR-0104 §4). Concrete adapters are wired only in the composition root.
package source

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/credential"
)

// Connection is where a source's items live and how to authenticate. Only the secretRef is stored; the token is
// resolved from a secret and never enters a resource (AGENTS.md rule 16).
type Connection struct {
	// URL is the API base URL (e.g. a Jira instance).
	URL string
	// Repo is the repository a GitHub source reads (`owner/name`).
	Repo string
	// Credential is the connector's credential: a static secretRef or a minted one (ADR-0222); zero when none.
	Credential credential.Ref
}

// Sync is how a source is kept in step with the factory.
type Sync struct {
	// Mode is poll or webhook.
	Mode string
	// PollInterval is how often a poll source is synced.
	PollInterval string
	// Labels filters the items a source fetches.
	Labels []string
	// Bidirectional permits the factory to write back (comment on) the source's items.
	Bidirectional bool
}

// Defaults are the factory resources a synced item inherits.
type Defaults struct {
	// WorkflowRef names the Workflow that drives a synced item.
	WorkflowRef string
	// RepositoryRefs name the repositories a synced item works on.
	RepositoryRefs []string
}

// WriteBack are the explicit human-reviewed actions a source permits (ADR-0115 §3). The reply handler checks a reply's
// visibility against ReplyVisibilities before it delivers it.
type WriteBack struct {
	// ReplyVisibilities are the visibilities a reply may be posted with (`public`, `internal`).
	ReplyVisibilities []string
}

// Source is a resolved Source definition.
type Source struct {
	// Name is the definition's metadata.name.
	Name string
	// Type selects the connector (the registry key).
	Type string
	// Connection is where the items live.
	Connection Connection
	// Sync is how the source is kept in step.
	Sync Sync
	// Defaults are the resources a synced item inherits.
	Defaults Defaults
	// WriteBack are the explicit human-reviewed actions the source permits.
	WriteBack WriteBack
}

// Item is one item a connector fetched from a source.
type Item struct {
	// ExternalID is the item's id in the source (e.g. a GitHub issue number).
	ExternalID string
	// Title of the item.
	Title string
	// Description of the item.
	Description string
	// URL is the item's address in the source.
	URL string
	// Labels the item carries.
	Labels []string
	// Revision pins the commit the item works on (a pull request's head); empty for an issue.
	Revision string
	// UpdatedAt is when the item last changed in the source (zero when unknown).
	UpdatedAt time.Time
}

// ItemGetter fetches one item by its external id (ADR-0141). It is optional: a connector that implements it lets the
// console refresh a single item; otherwise the refresh syncs the whole source.
type ItemGetter interface {
	Get(ctx context.Context, src Source, externalID string) (Item, error)
}

// Resolver resolves a Source definition by name. Implementations: K8sResolver (from the API server, the definition
// CRD), MemoryResolver (tests).
type Resolver interface {
	Resolve(ctx context.Context, name string) (Source, error)
}

// Fetcher reads a source's items. It is registered per source type.
type Fetcher interface {
	Fetch(ctx context.Context, src Source) ([]Item, error)
}

// CommentPublisher posts a comment back to a source item. It is registered per source type.
type CommentPublisher interface {
	PostComment(ctx context.Context, src Source, externalID, body string) (json.RawMessage, error)
}

// PRRequest is a pull request to open for a source's repository (the publish effect's outbound call, rule 7).
type PRRequest struct {
	// Head is the branch/commit the pull request proposes.
	Head string
	// Base is the branch the pull request targets; empty means the repository's default branch.
	Base string
	// Title and Body are the pull request's title and description.
	Title string
	Body  string
	// Draft opens the pull request as a draft.
	Draft bool
}

// PullRequestPublisher opens a pull request for a source's repository. It is registered per source type (ISP: a type
// that supports fetching or comments need not support publishing). The result is the forge's response carrying the
// neutral `number` and `html_url` of the opened change request (a connector adds them when its forge names them
// differently, e.g. GitLab's iid/web_url), which the publish handler records.
type PullRequestPublisher interface {
	OpenDraftPR(ctx context.Context, src Source, req PRRequest) (json.RawMessage, error)
}

// IssueRequest is an issue to create in a source's tracker (the issue publish effect's outbound call, rule 7).
type IssueRequest struct {
	// Title is the issue's title.
	Title string
	// Body is the issue's description (Markdown).
	Body string
}

// IssuePublisher creates an issue in a source's tracker. It is registered per source type (ISP: a type that supports
// fetching, comments or pull requests need not support creating issues). The source's `writeBack.issues` permits it.
type IssuePublisher interface {
	CreateIssue(ctx context.Context, src Source, req IssueRequest) (json.RawMessage, error)
}

// ReviewFinding is one finding of a pull request review. It becomes an inline comment when it names a line in the diff
// (a file-level finding otherwise) (ADR-0094 §5).
type ReviewFinding struct {
	// Path is the file the finding is about.
	Path string
	// Line is the diff line the finding comments (the head version), or 0 for a file-level finding.
	Line int
	// StartLine is the first line of a multi-line comment; 0 for a single line.
	StartLine int
	// Side is SideNew (the head version, the default) or SideOld (the base version, e.g. a deleted line); the connector
	// translates it (ADR-0163).
	Side string
	// Message is the finding's text.
	Message string
	// Suggestion, when set, is replacement code for the commented lines (head version).
	Suggestion string
}

// ReviewRequest is one pull request review to post (the `prReview` publish effect's outbound call, rule 7): the reviewed
// commit, the neutral review event (approve | request-changes | comment), the review body and its inline findings.
type ReviewRequest struct {
	// CommitID is the revision the review is pinned to (the item's pinned head); empty uses the pull request's latest.
	CommitID string
	// Event is the neutral review event (ReviewEvent*); the connector translates it to its forge's term (ADR-0163).
	Event string
	// Body is the review's body (Markdown); it states the verdict.
	Body string
	// Findings are the review's inline findings.
	Findings []ReviewFinding
}

// ReviewPublisher posts a pull request review. It is registered per source type (ISP: a type that supports fetching,
// comments, pull requests or issues need not support posting reviews). The source's `writeBack.pullRequestReviews`
// permits the events it may post (ADR-0094 §6).
type ReviewPublisher interface {
	PostReview(ctx context.Context, src Source, externalID string, review ReviewRequest) (json.RawMessage, error)
}

// ReplyRequest is a service-desk reply to post on a ticket (the `reply` publish effect's outbound call, rule 7): the
// reply body (Markdown) and the visibility it is posted with (`public` or `internal`). The source's
// `writeBack.replyVisibilities` permits the visibilities it may post (ADR-0070).
type ReplyRequest struct {
	// Body is the reply's Markdown body.
	Body string
	// Visibility is how the reply is posted: `public` (visible to the requester) or `internal`.
	Visibility string
}

// ReplyPublisher posts a service-desk reply on a ticket. It is registered per source type (ISP: a type that supports
// fetching, comments, pull requests, issues or reviews need not support posting replies).
type ReplyPublisher interface {
	PostReply(ctx context.Context, src Source, externalID string, reply ReplyRequest) (json.RawMessage, error)
}

// Tokens resolves a connection's credential to its bearer token. Tokens are never stored in a resource (rule 16).
type Tokens interface {
	Token(ctx context.Context, ref credential.Ref) (string, error)
}

// connector is the set of capabilities a source type may register (ISP: any capability may be nil).
type connector struct {
	fetcher   Fetcher
	publisher CommentPublisher
	prs       PullRequestPublisher
	issues    IssuePublisher
	reviews   ReviewPublisher
	replies   ReplyPublisher
	prContext PullRequestContextGetter
	// prStatus and reviewReplies serve a pull request the factory opened (ADR-0161).
	prStatus      PullRequestStatusGetter
	reviewReplies ReviewReplyPublisher
	// prUpdates rewrites the title and description of a pull request the factory opened (ADR-0166).
	prUpdates PullRequestUpdater
	// acks and comparer serve a review's follow-up rounds (ADR-0172).
	acks     ThreadAcknowledger
	comparer RevisionComparer
	// bases and baseLog resolve and describe an item's base (ADR-0168).
	bases   BaseResolver
	baseLog BaseLogReader
	// changeRequests marks a type whose items are change requests (ADR-0221).
	changeRequests bool
}

// Registry holds the connector capabilities per source type (rule 4): a Fetcher, a CommentPublisher and/or a
// PullRequestPublisher. The core never switches on a source type.
type Registry struct {
	mu     sync.RWMutex
	byType map[string]connector
}

// NewRegistry returns an empty connector registry.
func NewRegistry() *Registry {
	return &Registry{byType: map[string]connector{}}
}

// Register adds a source type's capabilities. A nil half means the type does not support that capability (ISP). It
// panics on an empty or duplicate type — a programming error in the composition root.
func (r *Registry) Register(sourceType string, f Fetcher, p CommentPublisher) {
	if sourceType == "" {
		panic("source: Register with an empty type")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byType[sourceType]; ok {
		panic(fmt.Sprintf("source: duplicate connector for type %q", sourceType))
	}
	r.byType[sourceType] = connector{fetcher: f, publisher: p}
}

// RegisterPullRequests adds a source type's pull-request capability. The type must already be registered; it panics on
// an unknown type, a nil publisher or a duplicate registration — a programming error in the composition root.
func (r *Registry) RegisterPullRequests(sourceType string, prs PullRequestPublisher) {
	if sourceType == "" || prs == nil {
		panic("source: RegisterPullRequests needs a type and a publisher")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterPullRequests for an unregistered type %q", sourceType))
	}
	if c.prs != nil {
		panic(fmt.Sprintf("source: duplicate pull-request publisher for type %q", sourceType))
	}
	c.prs = prs
	r.byType[sourceType] = c
}

// Fetcher returns the fetcher registered for a source type, and whether one is registered.
func (r *Registry) Fetcher(sourceType string) (Fetcher, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.fetcher == nil {
		return nil, false
	}
	return c.fetcher, true
}

// CommentPublisher returns the comment publisher registered for a source type, and whether one is registered.
func (r *Registry) CommentPublisher(sourceType string) (CommentPublisher, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.publisher == nil {
		return nil, false
	}
	return c.publisher, true
}

// PullRequestPublisher returns the pull-request publisher registered for a source type, and whether one is registered.
func (r *Registry) PullRequestPublisher(sourceType string) (PullRequestPublisher, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.prs == nil {
		return nil, false
	}
	return c.prs, true
}

// RegisterIssues adds a source type's issue-creation capability. The type must already be registered; it panics on an
// unknown type, a nil publisher or a duplicate registration — a programming error in the composition root.
func (r *Registry) RegisterIssues(sourceType string, issues IssuePublisher) {
	if sourceType == "" || issues == nil {
		panic("source: RegisterIssues needs a type and a publisher")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterIssues for an unregistered type %q", sourceType))
	}
	if c.issues != nil {
		panic(fmt.Sprintf("source: duplicate issue publisher for type %q", sourceType))
	}
	c.issues = issues
	r.byType[sourceType] = c
}

// IssuePublisher returns the issue publisher registered for a source type, and whether one is registered.
func (r *Registry) IssuePublisher(sourceType string) (IssuePublisher, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.issues == nil {
		return nil, false
	}
	return c.issues, true
}

// RegisterReviews adds a source type's pull-request-review capability. The type must already be registered; it panics
// on an unknown type, a nil publisher or a duplicate registration — a programming error in the composition root.
func (r *Registry) RegisterReviews(sourceType string, reviews ReviewPublisher) {
	if sourceType == "" || reviews == nil {
		panic("source: RegisterReviews needs a type and a publisher")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterReviews for an unregistered type %q", sourceType))
	}
	if c.reviews != nil {
		panic(fmt.Sprintf("source: duplicate review publisher for type %q", sourceType))
	}
	c.reviews = reviews
	r.byType[sourceType] = c
}

// ReviewPublisher returns the review publisher registered for a source type, and whether one is registered.
func (r *Registry) ReviewPublisher(sourceType string) (ReviewPublisher, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.reviews == nil {
		return nil, false
	}
	return c.reviews, true
}

// RegisterReplies adds a source type's service-desk-reply capability. The type must already be registered; it panics on
// an unknown type, a nil publisher or a duplicate registration — a programming error in the composition root.
func (r *Registry) RegisterReplies(sourceType string, replies ReplyPublisher) {
	if sourceType == "" || replies == nil {
		panic("source: RegisterReplies needs a type and a publisher")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterReplies for an unregistered type %q", sourceType))
	}
	if c.replies != nil {
		panic(fmt.Sprintf("source: duplicate reply publisher for type %q", sourceType))
	}
	c.replies = replies
	r.byType[sourceType] = c
}

// ReplyPublisher returns the reply publisher registered for a source type, and whether one is registered.
func (r *Registry) ReplyPublisher(sourceType string) (ReplyPublisher, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.replies == nil {
		return nil, false
	}
	return c.replies, true
}

// RegisterPullRequestContext adds a source type's pull-request-context capability (ADR-0158). The type must already be
// registered; it panics on an unknown type, a nil getter or a duplicate registration.
func (r *Registry) RegisterPullRequestContext(sourceType string, g PullRequestContextGetter) {
	if sourceType == "" || g == nil {
		panic("source: RegisterPullRequestContext needs a type and a getter")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: RegisterPullRequestContext for an unregistered type %q", sourceType))
	}
	if c.prContext != nil {
		panic(fmt.Sprintf("source: duplicate pull request context getter for type %q", sourceType))
	}
	c.prContext = g
	r.byType[sourceType] = c
}

// PullRequestContextGetter returns the pull-request-context getter registered for a source type, and whether one is.
func (r *Registry) PullRequestContextGetter(sourceType string) (PullRequestContextGetter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	if !ok || c.prContext == nil {
		return nil, false
	}
	return c.prContext, true
}
