package source

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// BranchPusher pushes a commit from the factory's mirror to a branch of a repository's remote (ADR-0161). It never
// force-pushes, so a commit someone else pushed to the branch is never overwritten.
type BranchPusher interface {
	PushBranch(ctx context.Context, repository, commit, branch string) error
}

// PullRequestHandler is the `publish-pr` outbox action: it resolves the message's Source and publishes the item's
// exported commit as its pull request (ADR-0117 §5, ADR-0161, rule 7). The first delivery pushes the commit to the
// item's branch and opens the pull request; a later one (the payload names the recorded number) only pushes the new
// commit to the same branch, so an item never has a second pull request. The result is vendor-neutral
// (PullRequestResult), so the engine records the pull request without reading a vendor's response.
type PullRequestHandler struct {
	// Sources resolves the Source definition the message targets.
	Sources Resolver
	// Connectors resolves the source type's PullRequestPublisher.
	Connectors *Registry
	// Branches pushes the commit to the item's branch; nil means the head is already on the remote (the payload's head
	// is proposed as is).
	Branches BranchPusher
	// Hosts opens the pull request on the repository's own remote when the item's source cannot (a manual item,
	// ADR-0161 §8); nil means only the source can.
	Hosts *RepositoryHosts
	// Items names the owning item's repository for a message enqueued before the payload carried it; optional.
	// Removal: once no publish-pr message enqueued before ADR-0161 remains Pending in any cluster, drop Items (and
	// Delivery.Owner's use here); the payload always carries the repository and branch since.
	Items ItemRepositories
}

// Action is the registry key; it equals OutboxMessage.spec.action for a publish effect.
func (h *PullRequestHandler) Action() string { return "publish-pr" }

// prPayload is the handler-specific request body the engine enqueues.
type prPayload struct {
	// Head is the item's exported commit.
	Head string `json:"head"`
	// Branch is the item's pull request branch the commit is pushed to; Repository names the Repository whose remote
	// holds it.
	Branch     string `json:"branch,omitempty"`
	Repository string `json:"repository,omitempty"`
	// Number and URL name the item's recorded pull request: set, the delivery only pushes (ADR-0161).
	Number int64  `json:"number,omitempty"`
	URL    string `json:"url,omitempty"`
	// Base is the branch the pull request targets; empty means the repository's default branch.
	Base string `json:"base,omitempty"`
	// Title is the pull request title.
	Title string `json:"title,omitempty"`
	// Body is the pull request description.
	Body string `json:"body,omitempty"`
	// Draft opens the pull request as a draft.
	Draft bool `json:"draft,omitempty"`
}

// PullRequestResult is a delivered `publish-pr` message's result: the item's pull request and the head just pushed.
type PullRequestResult struct {
	Number int64  `json:"number"`
	URL    string `json:"url,omitempty"`
	Branch string `json:"branch,omitempty"`
	Head   string `json:"head"`
}

// Deliver pushes the commit to the item's branch and opens the pull request once. An error that retrying cannot fix
// (no target, an invalid payload) is permanent (ADR-0161 §7).
func (h *PullRequestHandler) Deliver(ctx context.Context, d outbox.Delivery) (json.RawMessage, error) {
	var payload prPayload
	if err := json.Unmarshal(d.Payload, &payload); err != nil {
		return nil, outbox.Permanent(fmt.Errorf("publish-pr payload: %w", err))
	}
	if payload.Head == "" {
		return nil, outbox.Permanent(fmt.Errorf("publish-pr needs an exported commit (head)"))
	}
	// A message enqueued before the payload named the repository and branch takes them from its owning item.
	if payload.Repository == "" && h.Items != nil && d.Owner != "" {
		repo, err := h.Items.RepositoryOf(ctx, d.Namespace, d.Owner)
		if err != nil {
			return nil, err
		}
		payload.Repository = repo
		if payload.Branch == "" && repo != "" {
			payload.Branch = "factory/" + d.Owner
		}
	}
	var target Source
	if payload.Number == 0 {
		var err error
		if target, err = PullRequestTarget(ctx, h.Sources, h.Connectors, h.Hosts, d.SourceRef, payload.Repository); err != nil {
			return nil, err
		}
	}
	head := payload.Head
	if h.Branches != nil && payload.Branch != "" {
		if err := h.Branches.PushBranch(ctx, payload.Repository, payload.Head, payload.Branch); err != nil {
			return nil, fmt.Errorf("push %s: %w", payload.Branch, err)
		}
		head = payload.Branch
	}
	if payload.Number > 0 {
		// The pull request's description follows the change (ADR-0166): rewrite it with this round's title and body.
		if err := h.updateDescription(ctx, d.SourceRef, payload); err != nil {
			return nil, err
		}
		return json.Marshal(PullRequestResult{Number: payload.Number, URL: payload.URL, Branch: payload.Branch, Head: payload.Head})
	}
	publisher, _ := h.Connectors.PullRequestPublisher(target.Type)
	if publisher == nil {
		return nil, outbox.Permanent(fmt.Errorf("source type %q cannot open pull requests", target.Type))
	}
	finder, _ := publisher.(PullRequestFinder)
	found := func() (json.RawMessage, bool, error) {
		if finder == nil || payload.Branch == "" {
			return nil, false, nil
		}
		number, url, ok, err := finder.FindPullRequest(ctx, target, payload.Branch)
		if err != nil || !ok {
			return nil, false, err
		}
		res, err := json.Marshal(PullRequestResult{Number: number, URL: url, Branch: payload.Branch, Head: payload.Head})
		return res, true, err
	}
	// Idempotent: a pull request an earlier, lost delivery opened for the branch is recorded, never opened twice.
	if res, ok, err := found(); ok || err != nil {
		return res, err
	}
	raw, err := publisher.OpenDraftPR(ctx, target, PRRequest{
		Head:  head,
		Base:  payload.Base,
		Title: payload.Title,
		Body:  payload.Body,
		Draft: payload.Draft,
	})
	if err != nil {
		// "A pull request already exists" (opened concurrently): find and record it. A failed lookup is retried rather
		// than letting the open error fail the delivery for good.
		res, ok, ferr := found()
		if ferr != nil {
			return nil, ferr
		}
		if ok {
			return res, nil
		}
		return nil, err
	}
	var opened struct {
		Number  int64  `json:"number"`
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &opened); err != nil || opened.Number == 0 {
		return nil, fmt.Errorf("publish-pr: the source did not return the opened pull request's number")
	}
	return json.Marshal(PullRequestResult{Number: opened.Number, URL: opened.HTMLURL, Branch: payload.Branch, Head: payload.Head})
}

// PRReplyHandler is the `publish-pr-reply` outbox action: one reply to one piece of review feedback on the item's pull
// request (ADR-0161) — in the review thread (ReviewReplyPublisher) or, for a submitted review, as a pull request comment
// (CommentPublisher). One message per feedback entry, so each is delivered exactly once.
type PRReplyHandler struct {
	Sources    Resolver
	Connectors *Registry
	Hosts      *RepositoryHosts
}

// Action is the registry key.
func (h *PRReplyHandler) Action() string { return "publish-pr-reply" }

// PRReplyPayload is the `publish-pr-reply` request body.
type PRReplyPayload struct {
	PullRequest int64  `json:"pullRequest"`
	Kind        string `json:"kind"`
	ID          int64  `json:"id"`
	Body        string `json:"body"`
	// Repository is the item's repository, whose remote hosts the pull request when the source cannot (ADR-0161 §8).
	Repository string `json:"repository,omitempty"`
}

// Deliver posts the reply through the connector.
func (h *PRReplyHandler) Deliver(ctx context.Context, d outbox.Delivery) (json.RawMessage, error) {
	var p PRReplyPayload
	if err := json.Unmarshal(d.Payload, &p); err != nil {
		return nil, outbox.Permanent(fmt.Errorf("publish-pr-reply payload: %w", err))
	}
	if p.PullRequest <= 0 || p.Body == "" {
		return nil, outbox.Permanent(fmt.Errorf("publish-pr-reply needs a pull request and a body"))
	}
	src, err := PullRequestTarget(ctx, h.Sources, h.Connectors, h.Hosts, d.SourceRef, p.Repository)
	if err != nil {
		return nil, err
	}
	number := strconv.FormatInt(p.PullRequest, 10)
	switch p.Kind {
	case "thread":
		replies, ok := h.Connectors.ReviewReplyPublisher(src.Type)
		if !ok {
			return nil, outbox.Permanent(fmt.Errorf("source type %q cannot reply in review threads", src.Type))
		}
		return replies.ReplyToReviewThread(ctx, src, number, strconv.FormatInt(p.ID, 10), p.Body)
	case "review":
		comments, ok := h.Connectors.CommentPublisher(src.Type)
		if !ok {
			return nil, outbox.Permanent(fmt.Errorf("source type %q cannot comment", src.Type))
		}
		return comments.PostComment(ctx, src, number, p.Body)
	default:
		return nil, outbox.Permanent(fmt.Errorf("publish-pr-reply: unknown feedback kind %q", p.Kind))
	}
}

// updateDescription rewrites the recorded pull request's title and body when its forge can (ADR-0166); a forge without
// the capability keeps the description it was opened with.
func (h *PullRequestHandler) updateDescription(ctx context.Context, sourceRef string, payload prPayload) error {
	if payload.Title == "" && payload.Body == "" {
		return nil
	}
	target, err := PullRequestTarget(ctx, h.Sources, h.Connectors, h.Hosts, sourceRef, payload.Repository)
	if err != nil {
		return err
	}
	updater, ok := h.Connectors.PullRequestUpdater(target.Type)
	if !ok {
		return nil
	}
	if err := updater.UpdatePullRequest(ctx, target, payload.Number, payload.Title, payload.Body); err != nil {
		return fmt.Errorf("update pull request #%d: %w", payload.Number, err)
	}
	return nil
}
