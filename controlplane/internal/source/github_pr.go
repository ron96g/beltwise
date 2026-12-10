package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
)

// GitHubPullRequests is the `github-pr` connector (ADR-0094): it reads a repository's open pull requests, each pinned
// at its head commit (Item.Revision), and shares the `github` connector's HTTP client, auth and write-back (comments on
// and reviews of a pull request use the same REST endpoints).
type GitHubPullRequests struct {
	*GitHub
}

// Fetch reads the source repository's open pull requests that carry every one of the source's labels. The pulls API
// has no label filter, so the labels are matched client-side.
func (g GitHubPullRequests) Fetch(ctx context.Context, src Source) ([]Item, error) {
	var pulls []struct {
		githubItem
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := g.getJSON(ctx, src, "pulls?state=open&per_page=50", &pulls); err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(pulls))
	for _, p := range pulls {
		it := p.item()
		if !hasAllLabels(it.Labels, src.Sync.Labels) {
			continue
		}
		it.Revision = p.Head.SHA
		items = append(items, it)
	}
	return items, nil
}

// Get reads one pull request by its number (ItemGetter, ADR-0141): its content and its current head sha, so the console
// can refresh a single item and see that the pull request moved.
func (g GitHubPullRequests) Get(ctx context.Context, src Source, externalID string) (Item, error) {
	var pull struct {
		githubItem
		Head struct {
			SHA string `json:"sha"`
		} `json:"head"`
	}
	if err := g.getJSON(ctx, src, "pulls/"+url.PathEscape(externalID), &pull); err != nil {
		return Item{}, err
	}
	it := pull.item()
	it.Revision = pull.Head.SHA
	return it, nil
}

func hasAllLabels(have, want []string) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}
	return true
}

// prContextPages caps every paginated read of a snapshot (ADR-0158 §3).
const prContextPages = 5

// getPages GETs a paginated list (100 per page, at most prContextPages pages) and appends every page to out.
func getPages[T any](ctx context.Context, g GitHubPullRequests, src Source, path string, out *[]T) (truncated bool, err error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for page := 1; page <= prContextPages; page++ {
		var batch []T
		if err := g.getJSON(ctx, src, fmt.Sprintf("%s%sper_page=100&page=%d", path, sep, page), &batch); err != nil {
			return false, err
		}
		*out = append(*out, batch...)
		if len(batch) < 100 {
			return false, nil
		}
	}
	return true, nil
}

// githubVerdict translates a GitHub review state to the neutral verdict; DISMISSED and unknown states have none.
func githubVerdict(state string) string {
	switch state {
	case "APPROVED":
		return forge.ReviewEventApprove
	case "CHANGES_REQUESTED":
		return forge.ReviewEventRequestChanges
	case "COMMENTED":
		return forge.ReviewEventComment
	}
	return ""
}

type githubUser struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

func (u githubUser) kind() string { return AuthorKind(u.Type == "Bot") }

// PullRequestContext reads the pull request's reviews, inline threads, conversation and the CI of revision (ADR-0158).
// Threads are grouped from the REST review comments (outdated = no position at the head); resolution comes from the
// GraphQL reviewThreads when available and is otherwise false. Pending CI is recorded, never waited for.
func (g GitHubPullRequests) PullRequestContext(ctx context.Context, src Source, externalID, revision string) (PRContext, error) {
	n := url.PathEscape(externalID)
	out := PRContext{Revision: revision, FetchedAt: time.Now().UTC(), Reviews: []PRReview{}, ReviewThreads: []PRThread{}, Conversation: []PRComment{}, CI: PRCI{Checks: []PRCheck{}}}

	var reviews []struct {
		ID          int64      `json:"id"`
		User        githubUser `json:"user"`
		State       string     `json:"state"`
		CommitID    string     `json:"commit_id"`
		Body        string     `json:"body"`
		HTMLURL     string     `json:"html_url"`
		SubmittedAt time.Time  `json:"submitted_at"`
	}
	cut, err := getPages(ctx, g, src, "pulls/"+n+"/reviews", &reviews)
	if err != nil {
		return PRContext{}, err
	}
	out.Truncated = out.Truncated || cut
	for _, r := range reviews {
		if r.State == "PENDING" {
			continue
		}
		out.Reviews = append(out.Reviews, PRReview{ID: r.ID, Author: r.User.Login, AuthorKind: r.User.kind(), MarkedFor: markedFor(r.Body), State: r.State, Verdict: githubVerdict(r.State),
			CommitID: r.CommitID, Body: r.Body, URL: r.HTMLURL, SubmittedAt: r.SubmittedAt})
	}

	var comments []struct {
		ID           int64      `json:"id"`
		InReplyToID  int64      `json:"in_reply_to_id"`
		ReviewID     int64      `json:"pull_request_review_id"`
		User         githubUser `json:"user"`
		Path         string     `json:"path"`
		Line         *int       `json:"line"`
		OriginalLine *int       `json:"original_line"`
		Position     *int       `json:"position"`
		Body         string     `json:"body"`
		HTMLURL      string     `json:"html_url"`
		CreatedAt    time.Time  `json:"created_at"`
	}
	cut, err = getPages(ctx, g, src, "pulls/"+n+"/comments", &comments)
	if err != nil {
		return PRContext{}, err
	}
	out.Truncated = out.Truncated || cut
	threadOf := map[int64]int{}
	for _, c := range comments {
		comment := PRComment{ID: c.ID, Author: c.User.Login, AuthorKind: c.User.kind(), CreatedAt: c.CreatedAt, Body: c.Body, URL: c.HTMLURL, ReviewID: c.ReviewID}
		if m, ok := reviewmarker.Parse(c.Body); ok {
			comment.MarkedFor, comment.MarkKind = m.Item, m.Kind
		}
		if i, ok := threadOf[c.InReplyToID]; ok && c.InReplyToID != 0 {
			out.ReviewThreads[i].Comments = append(out.ReviewThreads[i].Comments, comment)
			threadOf[c.ID] = i
			continue
		}
		t := PRThread{ID: c.ID, ThreadID: strconv.FormatInt(c.ID, 10), Path: c.Path, Outdated: c.Position == nil, Comments: []PRComment{comment}}
		if c.Line != nil {
			t.Line = *c.Line
		} else if c.OriginalLine != nil {
			t.Line = *c.OriginalLine
		}
		threadOf[c.ID] = len(out.ReviewThreads)
		out.ReviewThreads = append(out.ReviewThreads, t)
	}
	if states, cut, err := g.threadStates(ctx, src, externalID); err == nil {
		out.ResolutionKnown = true
		out.Truncated = out.Truncated || cut
		for id, i := range threadOf {
			if s, ok := states[id]; ok {
				out.ReviewThreads[i].Resolved, out.ReviewThreads[i].Outdated = s.resolved, s.outdated
			}
		}
	} else {
		logf.FromContext(ctx).Info("pr-context: thread resolution unknown", "repo", src.Connection.Repo, "pull", externalID, "error", redact.String(err.Error()))
	}

	var issueComments []struct {
		User      githubUser `json:"user"`
		Body      string     `json:"body"`
		HTMLURL   string     `json:"html_url"`
		CreatedAt time.Time  `json:"created_at"`
	}
	cut, err = getPages(ctx, g, src, "issues/"+n+"/comments", &issueComments)
	if err != nil {
		return PRContext{}, err
	}
	out.Truncated = out.Truncated || cut
	for _, c := range issueComments {
		out.Conversation = append(out.Conversation, PRComment{Author: c.User.Login, AuthorKind: c.User.kind(), CreatedAt: c.CreatedAt, Body: c.Body, URL: c.HTMLURL})
	}

	if revision != "" {
		sha := url.PathEscape(revision)
		type checkRun struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			HTMLURL    string `json:"html_url"`
			Output     struct {
				Title   string `json:"title"`
				Summary string `json:"summary"`
			} `json:"output"`
		}
		var all []checkRun
		for page := 1; ; page++ {
			if page > prContextPages {
				out.Truncated = true
				break
			}
			var runs struct {
				TotalCount int        `json:"total_count"`
				CheckRuns  []checkRun `json:"check_runs"`
			}
			if err := g.getJSON(ctx, src, fmt.Sprintf("commits/%s/check-runs?per_page=100&page=%d", sha, page), &runs); err != nil {
				return PRContext{}, err
			}
			all = append(all, runs.CheckRuns...)
			if len(runs.CheckRuns) < 100 || len(all) >= runs.TotalCount {
				break
			}
		}
		for _, r := range all {
			summary := r.Output.Title
			if r.Output.Summary != "" {
				summary = strings.TrimSpace(summary + "\n" + r.Output.Summary)
			}
			out.CI.Checks = append(out.CI.Checks, PRCheck{Name: r.Name, Source: "check-run", Status: r.Status, Conclusion: r.Conclusion, Summary: summary, URL: r.HTMLURL})
		}
		var status struct {
			Statuses []struct {
				Context     string `json:"context"`
				State       string `json:"state"`
				Description string `json:"description"`
				TargetURL   string `json:"target_url"`
			} `json:"statuses"`
		}
		if err := g.getJSON(ctx, src, "commits/"+sha+"/status", &status); err != nil {
			return PRContext{}, err
		}
		for _, s := range status.Statuses {
			c := PRCheck{Name: s.Context, Source: "status", Status: "completed", Conclusion: s.State, Summary: s.Description, URL: s.TargetURL}
			if s.State == "pending" {
				c.Status, c.Conclusion = "in_progress", ""
			}
			out.CI.Checks = append(out.CI.Checks, c)
		}
	}
	out.CI.State = AggregateCI(out.CI.Checks)
	out.Bound()
	return out, nil
}

type threadState struct{ resolved, outdated bool }

// markedFor is the item a review body's trailing factory marker names, else empty.
func markedFor(body string) string {
	item, _ := reviewmarker.Item(body)
	return item
}

// threadStates reads the pull request's review threads over GraphQL, keyed by the database id of each thread's comments.
// truncated reports that the first 100 threads, or a thread's first 100 comments, did not cover them all.
func (g GitHubPullRequests) threadStates(ctx context.Context, src Source, externalID string) (states map[int64]threadState, truncated bool, err error) {
	owner, name, ok := strings.Cut(src.Connection.Repo, "/")
	number, err := strconv.Atoi(externalID)
	if !ok || err != nil {
		return nil, false, fmt.Errorf("not a pull request: %s#%s", src.Connection.Repo, externalID)
	}
	const query = `query($owner:String!,$name:String!,$number:Int!){repository(owner:$owner,name:$name){pullRequest(number:$number){reviewThreads(first:100){pageInfo{hasNextPage} nodes{isResolved isOutdated comments(first:100){pageInfo{hasNextPage} nodes{databaseId}}}}}}}`
	token, err := g.token(ctx, src)
	if err != nil {
		return nil, false, err
	}
	body, _ := json.Marshal(map[string]any{"query": query, "variables": map[string]any{"owner": owner, "name": name, "number": number}})
	endpoint := g.baseURL() + "/graphql"
	if base, found := strings.CutSuffix(g.baseURL(), "/api/v3"); found {
		endpoint = base + "/api/graphql"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	g.auth(req, token)
	req.Header.Set("Content-Type", "application/json")
	res, err := g.client().Do(req)
	if err != nil {
		return nil, false, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("github graphql: HTTP %d", res.StatusCode)
	}
	var data struct {
		Data struct {
			Repository struct {
				PullRequest struct {
					ReviewThreads struct {
						PageInfo struct {
							HasNextPage bool `json:"hasNextPage"`
						} `json:"pageInfo"`
						Nodes []struct {
							IsResolved bool `json:"isResolved"`
							IsOutdated bool `json:"isOutdated"`
							Comments   struct {
								PageInfo struct {
									HasNextPage bool `json:"hasNextPage"`
								} `json:"pageInfo"`
								Nodes []struct {
									DatabaseID int64 `json:"databaseId"`
								} `json:"nodes"`
							} `json:"comments"`
						} `json:"nodes"`
					} `json:"reviewThreads"`
				} `json:"pullRequest"`
			} `json:"repository"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxForgeResponse)).Decode(&data); err != nil {
		return nil, false, err
	}
	threads := data.Data.Repository.PullRequest.ReviewThreads
	out := map[int64]threadState{}
	truncated = threads.PageInfo.HasNextPage
	for _, t := range threads.Nodes {
		truncated = truncated || t.Comments.PageInfo.HasNextPage
		for _, c := range t.Comments.Nodes {
			out[c.DatabaseID] = threadState{resolved: t.IsResolved, outdated: t.IsOutdated}
		}
	}
	return out, truncated, nil
}
