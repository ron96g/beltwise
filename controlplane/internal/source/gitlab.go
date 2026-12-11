package source

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// DefaultGitLabAPI is gitlab.com's REST base URL.
const DefaultGitLabAPI = "https://gitlab.com/api/v4"

// GitLab is the shared GitLab REST client (ADR-0163 F2): the project addressing, auth and error handling every GitLab
// connector uses. The API base is the source's connection.url (a self-managed instance; `/api/v4` is appended when
// missing), else BaseURL. The token comes from the source's connection.secretRef as a Bearer header and is never logged
// (rule 16).
type GitLab struct {
	// BaseURL is the default API base (e.g. https://gitlab.com/api/v4); empty means DefaultGitLabAPI.
	BaseURL string
	// Client is the HTTP client; nil means http.DefaultClient.
	Client *http.Client
	// Tokens resolves the token from the source's static secretRef; GitLab has no minted credential type (ADR-0222).
	Tokens Tokens
}

// apiBase is the API root for src: its connection.url when set, normalized to end in /api/v4.
func (g *GitLab) apiBase(src Source) string {
	base := src.Connection.URL
	if base == "" {
		base = g.BaseURL
	}
	if base == "" {
		base = DefaultGitLabAPI
	}
	return gitlabAPIBase(base)
}

func gitlabAPIBase(base string) string {
	base = strings.TrimRight(base, "/")
	if !strings.HasSuffix(base, "/api/v4") {
		base += "/api/v4"
	}
	return base
}

func (g *GitLab) client() *http.Client {
	if g.Client == nil {
		return http.DefaultClient
	}
	return g.Client
}

// projectURL is `{api}/projects/{url-encoded path}/{path}`; a project path may hold nested groups.
func (g *GitLab) projectURL(src Source, path string) (string, error) {
	if src.Connection.Repo == "" {
		return "", outbox.Permanent(fmt.Errorf("source %q: connection.repo (the GitLab project path) is required", src.Name))
	}
	u := g.apiBase(src) + "/projects/" + url.PathEscape(src.Connection.Repo)
	if path != "" {
		u += "/" + path
	}
	return u, nil
}

// do sends one request (payload JSON-encoded when non-nil) with the source's token and returns the bounded body and
// the response headers. A non-2xx status is a *StatusError, permanent unless retrying can help (gitlabPermanent).
func (g *GitLab) do(ctx context.Context, src Source, method, rawURL, what string, payload any) ([]byte, http.Header, error) {
	var token string
	if t := src.Connection.Credential.Type; t != "" {
		// A minted credential is GitHub-specific: never mint a GitHub token for a GitLab call.
		return nil, nil, outbox.Permanent(fmt.Errorf("source %q: credential type %q is not supported for GitLab; use secretRef", src.Name, t))
	}
	if !src.Connection.Credential.IsZero() && g.Tokens != nil {
		t, err := g.Tokens.Token(ctx, src.Connection.Credential)
		if err != nil {
			return nil, nil, err
		}
		token = t
	}
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := g.client().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, maxForgeResponse))
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		err := gitlabRefusal(what, src.Connection.Repo, res.StatusCode, raw)
		if gitlabPermanent(res.StatusCode) {
			return nil, nil, outbox.Permanent(err)
		}
		return nil, nil, err
	}
	return raw, res.Header, nil
}

// gitlabPermanent reports whether a refused request can never succeed on retry: a 4xx other than 401 (a token being
// rotated, bounded by the outbox's attempt cap), 408 and 429 (rate limit).
func gitlabPermanent(status int) bool {
	if status < 400 || status >= 500 {
		return false
	}
	switch status {
	case http.StatusUnauthorized, http.StatusRequestTimeout, http.StatusTooManyRequests:
		return false
	}
	return true
}

// gitlabRefusal is a refused request's error: GitLab's message (`message` as a string, a field → messages map or a list,
// else `error`) on the first line, the bounded, redacted raw response after it (ADR-0165 §2).
func gitlabRefusal(what, repo string, status int, raw []byte) error {
	var body struct {
		Message json.RawMessage `json:"message"`
		Error   string          `json:"error"`
	}
	var texts []string
	if json.Unmarshal(raw, &body) == nil {
		var s string
		var list []string
		var fields map[string][]string
		switch {
		case json.Unmarshal(body.Message, &s) == nil && s != "":
			texts = append(texts, s)
		case json.Unmarshal(body.Message, &list) == nil && len(list) > 0:
			texts = append(texts, list...)
		case json.Unmarshal(body.Message, &fields) == nil && len(fields) > 0:
			for f, msgs := range fields {
				texts = append(texts, f+" "+strings.Join(msgs, ", "))
			}
		}
		if len(texts) == 0 && body.Error != "" {
			texts = append(texts, body.Error)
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
	return &StatusError{Status: status, Reason: redact.String(reason), Raw: redact.String(rawText), what: what, repo: repo, forgeName: "GitLab"}
}

// getJSON GETs a project path and decodes the (bounded, untrusted) response into out.
func (g *GitLab) getJSON(ctx context.Context, src Source, path string, out any) error {
	_, err := g.getJSONHeader(ctx, src, path, out)
	return err
}

func (g *GitLab) getJSONHeader(ctx context.Context, src Source, path string, out any) (http.Header, error) {
	u, err := g.projectURL(src, path)
	if err != nil {
		return nil, err
	}
	raw, h, err := g.do(ctx, src, http.MethodGet, u, "read of "+strings.SplitN(path, "?", 2)[0], nil)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, decodeError{fmt.Errorf("decode gitlab %s: %w", strings.SplitN(path, "?", 2)[0], err)}
	}
	return h, nil
}

// getAPI GETs an API-root path (e.g. `user`).
func (g *GitLab) getAPI(ctx context.Context, src Source, path string, out any) error {
	raw, _, err := g.do(ctx, src, http.MethodGet, g.apiBase(src)+"/"+path, "read of "+path, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

// sendJSON sends payload with method to a project path and returns the response as the delivery result.
func (g *GitLab) sendJSON(ctx context.Context, src Source, method, path, what string, payload any) (json.RawMessage, error) {
	u, err := g.projectURL(src, path)
	if err != nil {
		return nil, err
	}
	raw, _, err := g.do(ctx, src, method, u, what, payload)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// gitlabPages GETs a paginated project list (100 per page, at most maxPages pages) and appends every page to out.
func gitlabPages[T any](ctx context.Context, g *GitLab, src Source, path string, maxPages int, out *[]T) (truncated bool, err error) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	for page := 1; page <= maxPages; page++ {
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

// gitlabItem is the shape an issue and a merge request share.
type gitlabItem struct {
	IID         int64     `json:"iid"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	WebURL      string    `json:"web_url"`
	Labels      []string  `json:"labels"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (i gitlabItem) item() Item {
	return Item{ExternalID: strconv.FormatInt(i.IID, 10), Title: i.Title, Description: i.Description, URL: i.WebURL,
		Labels: append([]string{}, i.Labels...), UpdatedAt: i.UpdatedAt}
}

func labelQuery(labels []string) string {
	if l := strings.Join(labels, ","); l != "" {
		return "&labels=" + url.QueryEscape(l)
	}
	return ""
}

// GitLabIssues is the `gitlab` connector: a project's issues, written back through notes. It never opens merge
// requests itself: an issue item's merge request opens on its repository's remote through the `gitlab-mr` repository
// host (GitLab numbers issues and merge requests separately, so the issue source cannot address a merge request).
type GitLabIssues struct {
	*GitLab
}

// Fetch reads the project's open issues carrying every one of the source's labels.
func (g GitLabIssues) Fetch(ctx context.Context, src Source) ([]Item, error) {
	var issues []gitlabItem
	if err := g.getJSON(ctx, src, "issues?state=opened&per_page=50"+labelQuery(src.Sync.Labels), &issues); err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(issues))
	for _, i := range issues {
		items = append(items, i.item())
	}
	return items, nil
}

// Get reads one issue by its iid (ItemGetter).
func (g GitLabIssues) Get(ctx context.Context, src Source, externalID string) (Item, error) {
	var issue gitlabItem
	if err := g.getJSON(ctx, src, "issues/"+url.PathEscape(externalID), &issue); err != nil {
		return Item{}, err
	}
	return issue.item(), nil
}

// PostComment posts body as a note on the issue.
func (g GitLabIssues) PostComment(ctx context.Context, src Source, externalID, body string) (json.RawMessage, error) {
	return g.sendJSON(ctx, src, http.MethodPost, "issues/"+url.PathEscape(externalID)+"/notes", "note on issue #"+externalID, map[string]any{"body": body})
}

// CreateIssue creates an issue with the request's title and description.
func (g GitLabIssues) CreateIssue(ctx context.Context, src Source, req IssueRequest) (json.RawMessage, error) {
	return g.sendJSON(ctx, src, http.MethodPost, "issues", "issue", map[string]string{"title": req.Title, "description": req.Body})
}

// PostReply posts a service-desk reply as an issue note; the `internal` visibility makes it an internal note.
func (g GitLabIssues) PostReply(ctx context.Context, src Source, externalID string, reply ReplyRequest) (json.RawMessage, error) {
	payload := map[string]any{"body": reply.Body}
	switch reply.Visibility {
	case "", "public":
	case "internal":
		payload["internal"] = true
	default:
		return nil, outbox.Permanent(fmt.Errorf("gitlab: unknown reply visibility %q", reply.Visibility))
	}
	return g.sendJSON(ctx, src, http.MethodPost, "issues/"+url.PathEscape(externalID)+"/notes", "reply on issue #"+externalID, payload)
}

// GitLabHost recognizes a remote on the GitLab instance whose REST API is APIBase (the API's own host), so the
// `gitlab-mr` connector serves it. The project path may hold nested groups; the repository's git.secretRef
// authenticates it (rule 16), and the target carries the API base so a self-managed instance is addressed directly.
type GitLabHost struct {
	APIBase string
}

// Target maps https://<host>/<group>[/<sub>…]/<name>[.git], ssh://git@<host>/… or git@<host>:….
func (g GitLabHost) Target(repo repository.Repository) (Source, bool) {
	base := g.APIBase
	if base == "" {
		base = DefaultGitLabAPI
	}
	api, err := url.Parse(base)
	if err != nil || api.Host == "" {
		return Source{}, false
	}
	host, path, ok := remoteHostPath(repo.GitURL)
	// Hostnames only: the ssh and https ports of one instance differ.
	if !ok || !strings.EqualFold(stripPort(host), api.Hostname()) {
		return Source{}, false
	}
	project := strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(project, "/")
	if len(parts) < 2 {
		return Source{}, false
	}
	for _, p := range parts {
		if p == "" || p == "." || p == ".." || p == "-" {
			return Source{}, false
		}
	}
	return Source{Name: "repository/" + repo.Name,
		Connection: Connection{URL: gitlabAPIBase(base), Repo: project, Credential: repo.GitCredential}}, true
}

func stripPort(host string) string {
	if h, _, ok := strings.Cut(host, ":"); ok {
		return h
	}
	return host
}

// decodeError is a response GitLab sent that could not be decoded (retrying the same request will not fix it).
type decodeError struct{ error }

func (e decodeError) Unwrap() error { return e.error }
