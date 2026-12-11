package source

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/credential"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

// DefaultGitHubAPI is the GitHub REST base URL.
const DefaultGitHubAPI = "https://api.github.com"

// maxForgeResponse bounds a forge's response body so a hostile source cannot exhaust memory (untrusted input).
const maxForgeResponse = 4 << 20

// GitHub is the `github` connector: it reads issues and posts comments through the GitHub REST API. The token is
// resolved from the source's connection.secretRef and sent as a Bearer header; it is never logged (AGENTS.md rule 16).
type GitHub struct {
	// BaseURL is the API base URL; empty means DefaultGitHubAPI. Tests point it at an httptest server.
	BaseURL string
	// Client is the HTTP client; nil means http.DefaultClient.
	Client *http.Client
	// Tokens resolves the token from the source's credential (static or a GitHub App, ADR-0222).
	Tokens Tokens
	// Identities names the login a credential acts as (the own-pull-request check); nil falls back to GET /user.
	Identities credential.Identities
}

func (g *GitHub) baseURL() string {
	if g.BaseURL == "" {
		return DefaultGitHubAPI
	}
	return strings.TrimRight(g.BaseURL, "/")
}

func (g *GitHub) client() *http.Client {
	if g.Client == nil {
		return http.DefaultClient
	}
	return g.Client
}

func (g *GitHub) token(ctx context.Context, src Source) (string, error) {
	if src.Connection.Credential.IsZero() || g.Tokens == nil {
		return "", nil
	}
	return g.Tokens.Token(ctx, g.credential(src))
}

// credential is the source's credential aimed at this connector's API and repository (an App discovers its
// installation from them).
func (g *GitHub) credential(src Source) credential.Ref {
	return src.Connection.Credential.For(g.baseURL(), src.Connection.Repo)
}

// Fetch reads the source repository's open issues, filtered by the source's labels, skipping pull requests.
func (g *GitHub) Fetch(ctx context.Context, src Source) ([]Item, error) {
	query := "state=open&per_page=50"
	if labels := strings.Join(src.Sync.Labels, ","); labels != "" {
		query += "&labels=" + url.QueryEscape(labels)
	}
	var issues []struct {
		githubItem
		PullRequest json.RawMessage `json:"pull_request"`
	}
	if err := g.getJSON(ctx, src, "issues?"+query, &issues); err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(issues))
	for _, i := range issues {
		if len(i.PullRequest) > 0 {
			continue // a pull request is not an issue
		}
		items = append(items, i.item())
	}
	return items, nil
}

// githubItem is the shape an issue and a pull request share.
type githubItem struct {
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	HTMLURL string `json:"html_url"`
	Labels  []struct {
		Name string `json:"name"`
	} `json:"labels"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (i githubItem) item() Item {
	labels := make([]string, 0, len(i.Labels))
	for _, l := range i.Labels {
		labels = append(labels, l.Name)
	}
	return Item{ExternalID: strconv.Itoa(i.Number), Title: i.Title, Description: i.Body, URL: i.HTMLURL, Labels: labels, UpdatedAt: i.UpdatedAt}
}

// Get reads one issue by its number (ItemGetter, ADR-0141), so the console can refresh a single item.
func (g *GitHub) Get(ctx context.Context, src Source, externalID string) (Item, error) {
	var issue githubItem
	if err := g.getJSON(ctx, src, "issues/"+url.PathEscape(externalID), &issue); err != nil {
		return Item{}, err
	}
	return issue.item(), nil
}

// getJSON GETs `/repos/{repo}/{path}` and decodes the (size-bounded, untrusted) response into out.
func (g *GitHub) getJSON(ctx context.Context, src Source, path string, out any) error {
	if src.Connection.Repo == "" {
		return fmt.Errorf("source %q: connection.repo is required", src.Name)
	}
	return g.getAPI(ctx, src, fmt.Sprintf("repos/%s/%s", src.Connection.Repo, path), out)
}

// getAPI GETs `/{path}` of the API root (e.g. `user`) with the source's token and decodes the bounded response.
func (g *GitHub) getAPI(ctx context.Context, src Source, path string, out any) error {
	token, err := g.token(ctx, src)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/%s", g.baseURL(), path), nil)
	if err != nil {
		return err
	}
	g.auth(req, token)
	res, err := g.client().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return &StatusError{Status: res.StatusCode, msg: fmt.Sprintf("github fetch %s: %s", src.Connection.Repo, strings.TrimSpace(string(body)))}
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, maxForgeResponse)).Decode(out); err != nil {
		return fmt.Errorf("decode github %s: %w", strings.SplitN(path, "?", 2)[0], err)
	}
	return nil
}

// postJSON POSTs payload to `/repos/{repo}/{path}` (see doJSON).
func (g *GitHub) postJSON(ctx context.Context, src Source, path, what string, payload any) (json.RawMessage, error) {
	return g.doJSON(ctx, src, http.MethodPost, path, what, payload)
}

// doJSON sends payload as JSON with method to `/repos/{repo}/{path}` and returns the response body as the delivery
// result; what names the call in an error message. Every GitHub write goes through it, so a refusal reads the same and a
// permanent status is classified once (ADR-0161 §7).
func (g *GitHub) doJSON(ctx context.Context, src Source, method, path, what string, payload any) (json.RawMessage, error) {
	if src.Connection.Repo == "" {
		return nil, fmt.Errorf("source %q: connection.repo is required", src.Name)
	}
	token, err := g.token(ctx, src)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, fmt.Sprintf("%s/repos/%s/%s", g.baseURL(), src.Connection.Repo, path), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	g.auth(req, token)
	req.Header.Set("Content-Type", "application/json")
	res, err := g.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		err := refusal(what, src.Connection.Repo, res.StatusCode, raw)
		if permanentStatus(res.StatusCode, raw) {
			return nil, outbox.Permanent(err)
		}
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// permanentStatus reports whether a write's HTTP status can never succeed on retry (ADR-0161 §7): a 4xx other than a
// rate limit (429, or a 403 primary/secondary rate limit), a 401, or a 422 on the head/base of a just-pushed branch.
func permanentStatus(status int, body []byte) bool {
	if status < 400 || status >= 500 || status == http.StatusTooManyRequests {
		return false
	}
	lower := strings.ToLower(string(body))
	switch {
	case status == http.StatusForbidden && strings.Contains(lower, "rate limit"):
		return false
	case status == http.StatusUnauthorized:
		// A token being rotated: retried, bounded by the outbox's attempt cap.
		return false
	case status == http.StatusUnprocessableEntity && (strings.Contains(lower, `"field":"head"`) || strings.Contains(lower, `"field":"base"`)):
		// The branch just pushed is not visible to the API yet: retried, bounded by the attempt cap.
		return false
	}
	return true
}

// PostComment posts body as a comment on an issue and returns the created comment as the delivery result.
func (g *GitHub) PostComment(ctx context.Context, src Source, externalID, body string) (json.RawMessage, error) {
	return g.postJSON(ctx, src, "issues/"+url.PathEscape(externalID)+"/comments", "comment #"+externalID, map[string]string{"body": body})
}

func (g *GitHub) auth(req *http.Request, token string) {
	req.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

// OpenDraftPR opens a pull request from head into base through the GitHub REST API and returns the created pull request
// as the delivery result (ADR-0117 §5). Pushing the head ref into the repository is the runner's export path; this call
// only opens the pull request. The token is resolved from the source's connection.secretRef (rule 16).
func (g *GitHub) OpenDraftPR(ctx context.Context, src Source, req PRRequest) (json.RawMessage, error) {
	base := req.Base
	if base == "" {
		base = "main"
	}
	return g.postJSON(ctx, src, "pulls", "pull request", map[string]any{
		"title": req.Title,
		"head":  req.Head,
		"base":  base,
		"body":  req.Body,
		"draft": req.Draft,
	})
}

// PostReview posts one pull request review through the GitHub REST API and returns the created review as the delivery
// result (ADR-0094 §5). The review is pinned to the reviewed commit (commit_id). A finding becomes an inline comment only
// when its path is in the pull request's diff and its line (and startLine) fall on commentable lines of one hunk of that
// side; every other located finding moves to the body under "Findings outside the diff", so one bad location never makes
// GitHub reject (422) the whole review. If GitHub still rejects the comments, the review is posted once more with every
// finding in the body. The token is resolved from the source's connection.secretRef (rule 16).
func (g *GitHub) PostReview(ctx context.Context, src Source, externalID string, review ReviewRequest) (json.RawMessage, error) {
	event, ok := forge.NormalizeReviewEvent(review.Event)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("pull request review #%s: unknown review event %q", externalID, review.Event))
	}
	review.Event = event
	path := "pulls/" + url.PathEscape(externalID) + "/reviews"
	what := "pull request review #" + externalID
	located := make([]ReviewFinding, 0, len(review.Findings))
	for _, f := range review.Findings {
		if f.Path != "" && f.Line > 0 {
			located = append(located, f)
		}
	}
	var diff map[string]DiffLines
	if len(located) > 0 {
		// A diff that cannot be read inlines nothing; the review is still posted.
		diff, _ = g.pullRequestDiff(ctx, src, externalID)
	}
	var inline, outside []ReviewFinding
	for _, f := range located {
		if lines, ok := diff[f.Path]; ok && lines.Commentable(f.Side, f.StartLine, f.Line) {
			inline = append(inline, f)
		} else {
			outside = append(outside, f)
		}
	}
	post := func(comments []ReviewFinding, outside []ReviewFinding) (json.RawMessage, error) {
		payload := map[string]any{"body": withOutsideFindings(review.Body, outside), "event": githubReviewEvent[review.Event]}
		if review.CommitID != "" {
			payload["commit_id"] = review.CommitID
		}
		if c := reviewComments(comments); len(c) > 0 {
			payload["comments"] = c
		}
		return g.postJSON(ctx, src, path, what, payload)
	}
	// GitHub never lets a pull request's author approve or request changes on it; when the factory's token user is the
	// author, the same review is posted as a comment that states the verdict (ADR-0165 §3). Checked before posting; the
	// 422 text is the fallback when the check cannot be made.
	requested := review.Event
	downgraded := false
	if forge.IsVerdict(requested) && g.authoredByTokenUser(ctx, src, externalID) {
		review.Body, review.Event, downgraded = downgradeBody(review.Body, requested), forge.ReviewEventComment, true
	}
	postAll := func() (json.RawMessage, error) {
		res, err := post(inline, outside)
		if err != nil && len(inline) > 0 && statusOf(err) == http.StatusUnprocessableEntity && !ownPullRequestRefusal(err) {
			return post(nil, located)
		}
		return res, err
	}
	res, err := postAll()
	if err != nil && !downgraded && forge.IsVerdict(requested) && ownPullRequestRefusal(err) {
		review.Body, review.Event, downgraded = downgradeBody(review.Body, requested), forge.ReviewEventComment, true
		res, err = postAll()
	}
	if err != nil || !downgraded {
		return res, err
	}
	return withDowngrade(res, requested), nil
}

// githubReviewEvent translates the neutral review event to GitHub's (ADR-0163 §2).
var githubReviewEvent = map[string]string{
	forge.ReviewEventApprove:        "APPROVE",
	forge.ReviewEventRequestChanges: "REQUEST_CHANGES",
	forge.ReviewEventComment:        "COMMENT",
}

// githubSide translates a neutral finding side to GitHub's review-comment side; ReviewHandler.Deliver has already
// refused an unknown side.
func githubSide(side string) string {
	if s, _ := forge.NormalizeSide(side); s == forge.SideOld {
		return "LEFT"
	}
	return "RIGHT"
}

// authoredByTokenUser reports whether the token's user opened the pull request; false when either cannot be read.
func (g *GitHub) authoredByTokenUser(ctx context.Context, src Source, externalID string) bool {
	var me struct {
		Login string `json:"login"`
	}
	var pr struct {
		User struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if g.Identities != nil && !src.Connection.Credential.IsZero() {
		login, err := g.Identities.Identity(ctx, g.credential(src))
		switch {
		case err == nil:
			me.Login = login
		case !errors.Is(err, credential.ErrUnknownIdentity):
			logf.FromContext(ctx).Info("credential identity unavailable; falling back to GET /user", "source", src.Name, "error", redact.String(err.Error()))
		}
	}
	if me.Login == "" && (g.getAPI(ctx, src, "user", &me) != nil || me.Login == "") {
		return false
	}
	if g.getJSON(ctx, src, "pulls/"+url.PathEscape(externalID), &pr) != nil {
		return false
	}
	return strings.EqualFold(me.Login, pr.User.Login)
}

// ownPullRequestRefusal reports whether GitHub refused a review event because the reviewer authored the pull request.
func ownPullRequestRefusal(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(se.Reason), "your own pull request")
}

// downgradeBody states, above the review, the verdict event the review carries and why it is posted as a comment.
func downgradeBody(body, event string) string {
	verdict := map[string]string{forge.ReviewEventApprove: "approve", forge.ReviewEventRequestChanges: "request changes"}[event]
	return fmt.Sprintf("> **Verdict: %s.** Posted as a comment because the reviewer authored this pull request "+
		"(GitHub does not allow approving or requesting changes on your own pull request).\n\n%s", verdict, body)
}

// withDowngrade records on the delivery result, in the neutral vocabulary, that the review was posted as a comment
// instead of event.
func withDowngrade(res json.RawMessage, event string) json.RawMessage {
	out := map[string]any{}
	_ = json.Unmarshal(res, &out)
	out["factoryDowngrade"] = map[string]string{"requestedEvent": event, "postedEvent": forge.ReviewEventComment, "reason": "own-pull-request"}
	raw, err := json.Marshal(out)
	if err != nil {
		return res
	}
	return raw
}

// StatusError is a write the forge refused with an HTTP status; Error() is a readable first line (the forge's error
// texts) and the bounded, redacted raw response on the next.
type StatusError struct {
	Status int
	Reason string
	Raw    string
	what   string
	repo   string
	// forge names the refusing forge in the message; empty means GitHub.
	forgeName string
	// msg, when set, is the whole message (a failed read keeps its historical wording).
	msg string
}

func (e *StatusError) Error() string {
	if e.msg != "" {
		return e.msg
	}
	name := e.forgeName
	if name == "" {
		name = "GitHub"
	}
	return fmt.Sprintf("%s refused the %s on %s (HTTP %d): %s\nresponse: %s", name, e.what, e.repo, e.Status, e.Reason, e.Raw)
}

// maxRefusalRaw bounds the raw response a refusal keeps.
const maxRefusalRaw = 4 << 10

// statusOf is the HTTP status of a refused write or a failed read, or 0.
func statusOf(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// refusal is a failed write's error: a readable first line (GitHub's own message and error texts) and the raw
// response on the next line, so a blocked item can name the reason and keep the details (ADR-0165 §2).
func refusal(what, repo string, status int, raw []byte) error {
	var body struct {
		Message string            `json:"message"`
		Errors  []json.RawMessage `json:"errors"`
	}
	var texts []string
	if json.Unmarshal(raw, &body) == nil {
		for _, e := range body.Errors {
			var s string
			var obj struct {
				Message string `json:"message"`
				Code    string `json:"code"`
				Field   string `json:"field"`
			}
			switch {
			case json.Unmarshal(e, &s) == nil && s != "":
				texts = append(texts, s)
			case json.Unmarshal(e, &obj) == nil && obj.Message != "":
				texts = append(texts, obj.Message)
			case obj.Code != "":
				texts = append(texts, strings.TrimSpace(obj.Field+" "+obj.Code))
			}
		}
		if len(texts) == 0 && body.Message != "" {
			texts = append(texts, body.Message)
		}
	}
	reason := strings.Join(texts, "; ")
	if reason == "" {
		reason = http.StatusText(status)
	}
	rawText := strings.TrimSpace(string(raw))
	if len(rawText) > maxRefusalRaw {
		rawText = rawText[:maxRefusalRaw] + "…"
	}
	return &StatusError{Status: status, Reason: redact.String(reason), Raw: redact.String(rawText), what: what, repo: repo}
}

// pullRequestDiff reads the pull request's changed files (paginated, at most GitHub's 3000) and parses each patch. A
// file without a patch (binary, too large) has no commentable line.
func (g *GitHub) pullRequestDiff(ctx context.Context, src Source, externalID string) (map[string]DiffLines, error) {
	const perPage = 100
	out := map[string]DiffLines{}
	for page := 1; page <= 30; page++ {
		var files []struct {
			Filename string `json:"filename"`
			Patch    string `json:"patch"`
		}
		q := fmt.Sprintf("pulls/%s/files?per_page=%d&page=%d", url.PathEscape(externalID), perPage, page)
		if err := g.getJSON(ctx, src, q, &files); err != nil {
			return out, err
		}
		for _, f := range files {
			out[f.Filename] = ParsePatch(f.Patch)
		}
		if len(files) < perPage {
			break
		}
	}
	return out, nil
}

// withOutsideFindings appends the located findings that cannot be inline comments to the review body, with their
// location, so nothing the reviewer wrote is lost.
func withOutsideFindings(body string, outside []ReviewFinding) string {
	if len(outside) == 0 {
		return body
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(body, "\n"))
	b.WriteString("\n\n**Findings outside the diff**\n")
	for _, f := range outside {
		where := fmt.Sprintf("%s:%d", f.Path, f.Line)
		if f.StartLine > 0 && f.StartLine != f.Line {
			where = fmt.Sprintf("%s:%d-%d", f.Path, f.StartLine, f.Line)
		}
		if s, _ := forge.NormalizeSide(f.Side); s == forge.SideOld {
			where += " (base)"
		}
		fmt.Fprintf(&b, "- `%s` — %s\n", where, f.Message)
	}
	return strings.TrimRight(b.String(), "\n")
}

// reviewComments turns inline findings into GitHub review comments; a `suggestion` renders as GitHub's applicable
// suggestion block (ADR-0094 §5).
func reviewComments(findings []ReviewFinding) []map[string]any {
	out := make([]map[string]any, 0, len(findings))
	for _, f := range findings {
		if f.Path == "" || f.Line <= 0 {
			continue
		}
		body := f.Message
		if f.Suggestion != "" {
			body += "\n\n```suggestion\n" + f.Suggestion + "\n```"
		}
		comment := map[string]any{"path": f.Path, "line": f.Line, "body": body}
		comment["side"] = githubSide(f.Side)
		if f.StartLine > 0 && f.StartLine != f.Line {
			comment["start_line"] = f.StartLine
			comment["start_side"] = githubSide(f.Side)
		}
		out = append(out, comment)
	}
	return out
}

// CreateIssue creates an issue in the source repository through the GitHub REST API and returns the created issue as
// the delivery result (ADR-0084, ADR-0129 §1). The token is resolved from the source's connection.secretRef (rule 16).
func (g *GitHub) CreateIssue(ctx context.Context, src Source, req IssueRequest) (json.RawMessage, error) {
	return g.postJSON(ctx, src, "issues", "issue", map[string]string{"title": req.Title, "body": req.Body})
}
