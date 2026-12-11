package source

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
)

// Base kinds an item may start from (ADR-0168 §1).
const (
	BaseKindPullRequest = factoryv1.BaseKindPullRequest
	BaseKindBranch      = factoryv1.BaseKindBranch
	BaseKindCommit      = factoryv1.BaseKindCommit
)

// BaseContextType is the ArtifactType the base-context input is recorded as (ADR-0168 §3).
const BaseContextType = "base-context"

// MaxBaseCommits bounds the commit log a branch/commit base records.
const MaxBaseCommits = 50

// BaseRef names what an item starts from in vendor-neutral terms: a change request (pull/merge request) by number, a
// branch, or a commit.
type BaseRef struct {
	Kind        string
	PullRequest int64
	Branch      string
	Commit      string
}

// Describe is a short human label ("pull request #12", "branch feat/x", "commit abc123").
func (b BaseRef) Describe() string {
	switch b.Kind {
	case BaseKindPullRequest:
		return "pull request #" + strconv.FormatInt(b.PullRequest, 10)
	case BaseKindBranch:
		return "branch " + b.Branch
	case BaseKindCommit:
		return "commit " + b.Commit
	}
	return "base " + b.Kind
}

// ResolvedBase is a base resolved to its commit (the neutral vocabulary, ADR-0163).
type ResolvedBase = forge.ResolvedBase

// IsBaseRefusal reports whether err refuses the base.
func IsBaseRefusal(err error) bool { return forge.IsBaseRefusal(err) }

var refuseBase = forge.RefuseBase

// BaseResolver resolves a base to the commit to pin (ADR-0168 §1). It is registered per repository host type (ISP,
// rule 24): only a forge that can read change requests, branches and commits supports it.
type BaseResolver interface {
	ResolveBase(ctx context.Context, src Source, ref BaseRef) (ResolvedBase, error)
}

// BaseCommit is one commit of a branch/commit base's log.
type BaseCommit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	Author  string `json:"author,omitempty"`
}

// BaseLog is the commits between the repository's default branch and a base commit (oldest first, bounded).
type BaseLog struct {
	DefaultBranch string       `json:"defaultBranch"`
	Commits       []BaseCommit `json:"commits"`
	Truncated     bool         `json:"truncated"`
}

// BaseLogReader reads a branch/commit base's commit log against the default branch (ADR-0168 §3). Registered per host
// type (ISP).
type BaseLogReader interface {
	BaseLog(ctx context.Context, src Source, commit string) (BaseLog, error)
}

// RegisterBaseResolver adds a host type's base resolver. The type must already be registered.
func (r *Registry) RegisterBaseResolver(sourceType string, b BaseResolver) {
	r.update(sourceType, "base resolver", b == nil, func(c *connector) bool {
		if c.bases != nil {
			return false
		}
		c.bases = b
		return true
	})
}

// BaseResolver returns the base resolver registered for a type, and whether one is.
func (r *Registry) BaseResolver(sourceType string) (BaseResolver, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	return c.bases, ok && c.bases != nil
}

// RegisterBaseLog adds a host type's base log reader. The type must already be registered.
func (r *Registry) RegisterBaseLog(sourceType string, l BaseLogReader) {
	r.update(sourceType, "base log reader", l == nil, func(c *connector) bool {
		if c.baseLog != nil {
			return false
		}
		c.baseLog = l
		return true
	})
}

// BaseLogReader returns the base log reader registered for a type, and whether one is.
func (r *Registry) BaseLogReader(sourceType string) (BaseLogReader, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byType[sourceType]
	return c.baseLog, ok && c.baseLog != nil
}

// update applies set to a registered type's connector; it panics on a nil capability, an unknown type or a duplicate.
func (r *Registry) update(sourceType, what string, isNil bool, set func(*connector) bool) {
	if sourceType == "" || isNil {
		panic("source: registering a " + what + " needs a type and an implementation")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.byType[sourceType]
	if !ok {
		panic(fmt.Sprintf("source: %s for an unregistered type %q", what, sourceType))
	}
	if !set(&c) {
		panic(fmt.Sprintf("source: duplicate %s for type %q", what, sourceType))
	}
	r.byType[sourceType] = c
}

// BaseResolvers resolves a host type's base resolver (ISP; *Registry satisfies it).
type BaseResolvers interface {
	BaseResolver(sourceType string) (BaseResolver, bool)
}

// Bases resolves an item's base through its repository's host (ADR-0168 §1): a manual item has no source connector
// for the repository, so resolution goes through the repository host registry keyed by host type (rule 24).
type Bases struct {
	Hosts     *RepositoryHosts
	Resolvers BaseResolvers
}

// Resolve resolves ref on the named repository. A repository no host serves, or whose host cannot resolve a base, is
// refused.
func (b Bases) Resolve(ctx context.Context, repo string, base factoryv1.WorkItemBase) (ResolvedBase, error) {
	ref := RefOf(base)
	if err := ref.validate(); err != nil {
		return ResolvedBase{}, err
	}
	target, ok, err := b.Hosts.Target(ctx, repo)
	if err != nil {
		return ResolvedBase{}, err
	}
	if !ok {
		return ResolvedBase{}, refuseBase("repository %q is not hosted on a forge the factory can read a base from", repo)
	}
	res, ok := b.Resolvers.BaseResolver(target.Type)
	if !ok {
		return ResolvedBase{}, refuseBase("the %s host of repository %q cannot resolve a base", target.Type, repo)
	}
	return res.ResolveBase(ctx, target, ref)
}

func (b BaseRef) validate() error {
	switch b.Kind {
	case BaseKindPullRequest:
		if b.PullRequest <= 0 {
			return refuseBase("a pull request base needs a positive number")
		}
	case BaseKindBranch:
		if strings.TrimSpace(b.Branch) == "" {
			return refuseBase("a branch base needs a branch name")
		}
	case BaseKindCommit:
		if strings.TrimSpace(b.Commit) == "" {
			return refuseBase("a commit base needs a commit")
		}
	default:
		return refuseBase("unknown base kind %q (want pullRequest, branch or commit)", b.Kind)
	}
	return nil
}

// absent: the forge says the thing does not exist (or the sha is not a commit).
func absent(err error) bool {
	s := statusOf(err)
	return s == http.StatusNotFound || s == http.StatusUnprocessableEntity
}

// --- GitHub ---

type githubPull struct {
	githubItem
	State string `json:"state"`
	Head  struct {
		SHA  string `json:"sha"`
		Ref  string `json:"ref"`
		Repo *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Repo struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

// ResolveBase resolves an open, same-repository pull request to its head, a branch to its tip, or a commit to itself.
func (g GitHubPullRequests) ResolveBase(ctx context.Context, src Source, ref BaseRef) (ResolvedBase, error) {
	switch ref.Kind {
	case BaseKindPullRequest:
		var p githubPull
		if err := g.getJSON(ctx, src, "pulls/"+strconv.FormatInt(ref.PullRequest, 10), &p); err != nil {
			if absent(err) {
				return ResolvedBase{}, refuseBase("pull request #%d was not found in %s", ref.PullRequest, src.Connection.Repo)
			}
			return ResolvedBase{}, err
		}
		if p.State != "open" {
			return ResolvedBase{}, refuseBase("pull request #%d is %s, not open", ref.PullRequest, p.State)
		}
		if p.Head.Repo == nil || !strings.EqualFold(p.Head.Repo.FullName, p.Base.Repo.FullName) {
			return ResolvedBase{}, refuseBase("pull request #%d comes from a fork; the factory can only start from a pull request in the same repository", ref.PullRequest)
		}
		return ResolvedBase{Commit: p.Head.SHA, Title: p.Title, URL: p.HTMLURL, Branch: p.Head.Ref}, nil
	case BaseKindBranch:
		var b struct {
			Commit struct {
				SHA string `json:"sha"`
			} `json:"commit"`
		}
		if err := g.getJSON(ctx, src, "branches/"+url.PathEscape(ref.Branch), &b); err != nil {
			if absent(err) {
				return ResolvedBase{}, refuseBase("branch %q was not found in %s", ref.Branch, src.Connection.Repo)
			}
			return ResolvedBase{}, err
		}
		return ResolvedBase{Commit: b.Commit.SHA, Branch: ref.Branch}, nil
	case BaseKindCommit:
		var c struct {
			SHA string `json:"sha"`
		}
		if err := g.getJSON(ctx, src, "commits/"+url.PathEscape(ref.Commit), &c); err != nil {
			if absent(err) {
				return ResolvedBase{}, refuseBase("commit %q was not found in %s", ref.Commit, src.Connection.Repo)
			}
			return ResolvedBase{}, err
		}
		return ResolvedBase{Commit: c.SHA}, nil
	}
	return ResolvedBase{}, ref.validate()
}

// BaseLog reads the commits from the default branch to commit (GitHub's compare, oldest first).
func (g GitHubPullRequests) BaseLog(ctx context.Context, src Source, commit string) (BaseLog, error) {
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.getAPI(ctx, src, "repos/"+src.Connection.Repo, &repo); err != nil {
		return BaseLog{}, err
	}
	var cmp struct {
		Commits []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
				Author  struct {
					Name string `json:"name"`
				} `json:"author"`
			} `json:"commit"`
		} `json:"commits"`
	}
	if err := g.getJSON(ctx, src, "compare/"+url.PathEscape(repo.DefaultBranch)+"..."+url.PathEscape(commit), &cmp); err != nil {
		return BaseLog{}, err
	}
	out := BaseLog{DefaultBranch: repo.DefaultBranch, Commits: []BaseCommit{}}
	for _, c := range cmp.Commits {
		out.Commits = append(out.Commits, BaseCommit{SHA: c.SHA, Subject: subject(c.Commit.Message), Author: c.Commit.Author.Name})
	}
	out.Commits, out.Truncated = boundCommits(out.Commits)
	return out, nil
}

// --- GitLab ---

// ResolveBase resolves an opened, same-project merge request to its head, a branch to its tip, or a commit to itself.
func (g GitLabMergeRequests) ResolveBase(ctx context.Context, src Source, ref BaseRef) (ResolvedBase, error) {
	switch ref.Kind {
	case BaseKindPullRequest:
		var m struct {
			gitlabMR
			SourceProjectID int64 `json:"source_project_id"`
			TargetProjectID int64 `json:"target_project_id"`
		}
		if err := g.getJSON(ctx, src, mrPath(strconv.FormatInt(ref.PullRequest, 10), ""), &m); err != nil {
			if absent(err) {
				return ResolvedBase{}, refuseBase("merge request !%d was not found in %s", ref.PullRequest, src.Connection.Repo)
			}
			return ResolvedBase{}, err
		}
		if m.State != "opened" {
			return ResolvedBase{}, refuseBase("merge request !%d is %s, not open", ref.PullRequest, m.State)
		}
		if m.SourceProjectID != m.TargetProjectID {
			return ResolvedBase{}, refuseBase("merge request !%d comes from a fork; the factory can only start from a merge request in the same project", ref.PullRequest)
		}
		return ResolvedBase{Commit: m.head(), Title: m.Title, URL: m.WebURL, Branch: m.SourceBranch}, nil
	case BaseKindBranch:
		var b struct {
			Commit struct {
				ID string `json:"id"`
			} `json:"commit"`
		}
		if err := g.getJSON(ctx, src, "repository/branches/"+url.PathEscape(ref.Branch), &b); err != nil {
			if absent(err) {
				return ResolvedBase{}, refuseBase("branch %q was not found in %s", ref.Branch, src.Connection.Repo)
			}
			return ResolvedBase{}, err
		}
		return ResolvedBase{Commit: b.Commit.ID, Branch: ref.Branch}, nil
	case BaseKindCommit:
		var c struct {
			ID string `json:"id"`
		}
		if err := g.getJSON(ctx, src, "repository/commits/"+url.PathEscape(ref.Commit), &c); err != nil {
			if absent(err) {
				return ResolvedBase{}, refuseBase("commit %q was not found in %s", ref.Commit, src.Connection.Repo)
			}
			return ResolvedBase{}, err
		}
		return ResolvedBase{Commit: c.ID}, nil
	}
	return ResolvedBase{}, ref.validate()
}

// BaseLog reads the commits from the default branch to commit (GitLab's compare, oldest first).
func (g GitLabMergeRequests) BaseLog(ctx context.Context, src Source, commit string) (BaseLog, error) {
	var project struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := g.getJSON(ctx, src, "", &project); err != nil {
		return BaseLog{}, err
	}
	var cmp struct {
		Commits []struct {
			ID         string `json:"id"`
			Title      string `json:"title"`
			AuthorName string `json:"author_name"`
		} `json:"commits"`
	}
	q := "repository/compare?from=" + url.QueryEscape(project.DefaultBranch) + "&to=" + url.QueryEscape(commit)
	if err := g.getJSON(ctx, src, q, &cmp); err != nil {
		return BaseLog{}, err
	}
	out := BaseLog{DefaultBranch: project.DefaultBranch, Commits: []BaseCommit{}}
	for _, c := range cmp.Commits {
		out.Commits = append(out.Commits, BaseCommit{SHA: c.ID, Subject: subject(c.Title), Author: c.AuthorName})
	}
	out.Commits, out.Truncated = boundCommits(out.Commits)
	return out, nil
}

func subject(message string) string {
	s, _, _ := strings.Cut(message, "\n")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return strings.TrimSpace(s)
}

// boundCommits keeps the newest MaxBaseCommits commits (the ones nearest the base).
func boundCommits(c []BaseCommit) ([]BaseCommit, bool) {
	if len(c) <= MaxBaseCommits {
		return c, false
	}
	return c[len(c)-MaxBaseCommits:], true
}

// RefOf is the neutral BaseRef of a WorkItem's base.
func RefOf(b factoryv1.WorkItemBase) BaseRef {
	return BaseRef{Kind: b.Kind, PullRequest: b.PullRequest, Branch: b.Branch, Commit: b.Commit}
}
