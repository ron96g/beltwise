package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
)

// GitLabMergeRequests is the `gitlab-mr` connector (ADR-0163 F2): a project's open merge requests pinned at their head
// (`diff_refs.head_sha`), and every merge-request capability the factory uses — notes, opening/finding/updating the
// factory's merge request, its state, reviews (diff discussions + approve), the pr-context snapshot (discussions +
// pipelines), thread replies, award-emoji acknowledgements and revision comparison. It translates the neutral
// vocabulary to GitLab's terms; nothing GitLab-shaped leaves it.
type GitLabMergeRequests struct {
	*GitLab
}

type gitlabUser struct {
	Username string `json:"username"`
	Bot      bool   `json:"bot"`
}

// gitlabBotName matches the users GitLab creates for project and group access tokens.
var gitlabBotName = regexp.MustCompile(`^(project|group)_\d+_bot`)

func (u gitlabUser) kind() string { return AuthorKind(u.Bot || gitlabBotName.MatchString(u.Username)) }

type gitlabDiffRefs struct {
	BaseSHA  string `json:"base_sha"`
	HeadSHA  string `json:"head_sha"`
	StartSHA string `json:"start_sha"`
}

type gitlabMR struct {
	gitlabItem
	SHA          string          `json:"sha"`
	State        string          `json:"state"`
	SourceBranch string          `json:"source_branch"`
	DiffRefs     *gitlabDiffRefs `json:"diff_refs"`
	Author       gitlabUser      `json:"author"`
}

// head is the merge request's pinned revision: diff_refs.head_sha, else the list's sha.
func (m gitlabMR) head() string {
	if m.DiffRefs != nil && m.DiffRefs.HeadSHA != "" {
		return m.DiffRefs.HeadSHA
	}
	return m.SHA
}

func mrPath(iid string, rest string) string {
	p := "merge_requests/" + url.PathEscape(iid)
	if rest != "" {
		p += "/" + rest
	}
	return p
}

func (g GitLabMergeRequests) mr(ctx context.Context, src Source, iid string) (gitlabMR, error) {
	var m gitlabMR
	err := g.getJSON(ctx, src, mrPath(iid, ""), &m)
	return m, err
}

// Fetch reads the project's open merge requests carrying every one of the source's labels, pinned at their heads.
func (g GitLabMergeRequests) Fetch(ctx context.Context, src Source) ([]Item, error) {
	var mrs []gitlabMR
	if err := g.getJSON(ctx, src, "merge_requests?state=opened&per_page=50"+labelQuery(src.Sync.Labels), &mrs); err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(mrs))
	for _, m := range mrs {
		it := m.item()
		if !hasAllLabels(it.Labels, src.Sync.Labels) {
			continue
		}
		it.Revision = m.head()
		items = append(items, it)
	}
	return items, nil
}

// Get reads one merge request by its iid with its current head (ItemGetter).
func (g GitLabMergeRequests) Get(ctx context.Context, src Source, externalID string) (Item, error) {
	m, err := g.mr(ctx, src, externalID)
	if err != nil {
		return Item{}, err
	}
	it := m.item()
	it.Revision = m.head()
	return it, nil
}

// PostComment posts body as a note on the merge request.
func (g GitLabMergeRequests) PostComment(ctx context.Context, src Source, externalID, body string) (json.RawMessage, error) {
	return g.sendJSON(ctx, src, http.MethodPost, mrPath(externalID, "notes"), "note on merge request !"+externalID, map[string]any{"body": body})
}

// OpenDraftPR opens a merge request from the pushed head branch into base (the project's default branch when empty); a
// draft is titled `Draft: …`. The result is GitLab's merge request with the neutral `number` (iid) and `html_url`
// (web_url) the publish handler records.
func (g GitLabMergeRequests) OpenDraftPR(ctx context.Context, src Source, req PRRequest) (json.RawMessage, error) {
	base := req.Base
	if base == "" {
		var project struct {
			DefaultBranch string `json:"default_branch"`
		}
		if err := g.getJSON(ctx, src, "", &project); err != nil {
			return nil, err
		}
		base = project.DefaultBranch
		if base == "" {
			base = "main"
		}
	}
	title := req.Title
	if req.Draft && !strings.HasPrefix(strings.ToLower(title), "draft:") {
		title = "Draft: " + title
	}
	raw, err := g.sendJSON(ctx, src, http.MethodPost, "merge_requests", "merge request", map[string]any{
		"source_branch": req.Head, "target_branch": base, "title": title, "description": req.Body,
	})
	if err != nil {
		return nil, err
	}
	return withNeutralNumber(raw), nil
}

// withNeutralNumber adds the neutral `number`/`html_url` to a GitLab merge request (iid/web_url).
func withNeutralNumber(raw json.RawMessage) json.RawMessage {
	out := map[string]any{}
	if json.Unmarshal(raw, &out) != nil {
		return raw
	}
	out["number"], out["html_url"] = out["iid"], out["web_url"]
	b, err := json.Marshal(out)
	if err != nil {
		return raw
	}
	return b
}

// FindPullRequest finds the open merge request whose source branch is branch (PullRequestFinder).
func (g GitLabMergeRequests) FindPullRequest(ctx context.Context, src Source, branch string) (int64, string, bool, error) {
	var mrs []gitlabMR
	if err := g.getJSON(ctx, src, "merge_requests?state=opened&source_branch="+url.QueryEscape(branch), &mrs); err != nil {
		return 0, "", false, err
	}
	if len(mrs) == 0 {
		return 0, "", false, nil
	}
	return mrs[0].IID, mrs[0].WebURL, true, nil
}

// UpdatePullRequest rewrites the merge request's title and description (PUT); an empty field is left as is.
func (g GitLabMergeRequests) UpdatePullRequest(ctx context.Context, src Source, number int64, title, body string) error {
	fields := map[string]string{}
	if title != "" {
		fields["title"] = title
	}
	if body != "" {
		fields["description"] = body
	}
	if len(fields) == 0 {
		return nil
	}
	n := strconv.FormatInt(number, 10)
	_, err := g.sendJSON(ctx, src, http.MethodPut, mrPath(n, ""), "merge request update !"+n, fields)
	return err
}

// PullRequestStatus reads the merge request's state (opened → open, merged, closed/locked → closed), head and branch.
func (g GitLabMergeRequests) PullRequestStatus(ctx context.Context, src Source, number string) (PRStatus, error) {
	m, err := g.mr(ctx, src, number)
	if err != nil {
		return PRStatus{}, err
	}
	state := PRStateOpen
	switch m.State {
	case "merged":
		state = PRStateMerged
	case "closed", "locked":
		state = PRStateClosed
	}
	return PRStatus{State: state, Head: m.head(), Branch: m.SourceBranch, URL: m.WebURL}, nil
}

type gitlabPosition struct {
	NewPath string `json:"new_path"`
	OldPath string `json:"old_path"`
	NewLine *int   `json:"new_line"`
	OldLine *int   `json:"old_line"`
}

type gitlabNote struct {
	ID         int64           `json:"id"`
	Body       string          `json:"body"`
	Author     gitlabUser      `json:"author"`
	CreatedAt  time.Time       `json:"created_at"`
	System     bool            `json:"system"`
	Resolvable bool            `json:"resolvable"`
	Resolved   bool            `json:"resolved"`
	Position   *gitlabPosition `json:"position"`
}

type gitlabDiscussion struct {
	ID             string       `json:"id"`
	IndividualNote bool         `json:"individual_note"`
	Notes          []gitlabNote `json:"notes"`
}

// discussions reads up to maxPages pages of the merge request's discussions (prContextPages for a snapshot,
// allDiscussionPages for an idempotency lookup, which must see the whole merge request).
func (g GitLabMergeRequests) discussions(ctx context.Context, src Source, iid string, maxPages int) ([]gitlabDiscussion, bool, error) {
	var out []gitlabDiscussion
	cut, err := gitlabPages(ctx, g.GitLab, src, mrPath(iid, "discussions"), maxPages, &out)
	return out, cut, err
}

type gitlabFileDiff struct {
	lines   DiffLines
	oldPath string
	newPath string
}

// diffs reads the merge request's changed files (paginated) keyed by their new and old paths.
func (g GitLabMergeRequests) diffs(ctx context.Context, src Source, iid string) (map[string]gitlabFileDiff, error) {
	var files []struct {
		OldPath string `json:"old_path"`
		NewPath string `json:"new_path"`
		Diff    string `json:"diff"`
	}
	if _, err := gitlabPages(ctx, g.GitLab, src, mrPath(iid, "diffs"), allDiscussionPages, &files); err != nil {
		return nil, err
	}
	out := map[string]gitlabFileDiff{}
	for _, f := range files {
		d := gitlabFileDiff{lines: ParsePatch(f.Diff), oldPath: f.OldPath, newPath: f.NewPath}
		out[f.NewPath] = d
		if _, ok := out[f.OldPath]; !ok {
			out[f.OldPath] = d
		}
	}
	return out, nil
}

// gitlabFindingBody is an inline finding's note: the message, a GitLab suggestion for the commented lines, the range
// when it spans several lines, and the review's factory marker so the thread is attributed to the item (ADR-0172 §3).
func gitlabFindingBody(f ReviewFinding, marker string) string {
	body := f.Message
	if f.StartLine > 0 && f.StartLine < f.Line {
		body = fmt.Sprintf("Lines %d–%d: %s", f.StartLine, f.Line, body)
	}
	if f.Suggestion != "" {
		above := 0
		if f.StartLine > 0 && f.StartLine < f.Line {
			above = f.Line - f.StartLine
		}
		body += fmt.Sprintf("\n\n```suggestion:-%d+0\n%s\n```", above, f.Suggestion)
	}
	if marker != "" {
		body += "\n\n" + marker
	}
	return body
}

// reviewMarker is the factory marker the review body ends with, if any.
func reviewMarker(body string) string {
	m, ok := reviewmarker.Parse(body)
	if !ok || m.Kind != "" {
		return ""
	}
	return reviewmarker.Format(m.Item, m.Revision)
}

// PostReview posts a neutral review on a merge request (ADR-0163 §2): each finding on a commentable line of the diff
// becomes a positioned diff discussion (pinned to the merge request's diff_refs; a refused position moves the finding
// to the body), the verdict is approve → the approve endpoint, request-changes → revoking the token user's approval
// (GitLab has no request-changes on every tier; the body states the verdict), comment → nothing, and the summary is
// one note. A redelivery skips discussions and the note already posted, and an approval already given.
func (g GitLabMergeRequests) PostReview(ctx context.Context, src Source, externalID string, review ReviewRequest) (json.RawMessage, error) {
	event, ok := forge.NormalizeReviewEvent(review.Event)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("merge request review !%s: unknown review event %q", externalID, review.Event))
	}
	m, err := g.mr(ctx, src, externalID)
	if err != nil {
		return nil, err
	}
	existing, cut, err := g.discussions(ctx, src, externalID, allDiscussionPages)
	if err != nil {
		return nil, err
	}
	if cut {
		// Posting without seeing every discussion could duplicate one: retried, bounded by the outbox's attempt cap.
		return nil, fmt.Errorf("merge request !%s has more discussions than the connector reads (%d pages)", externalID, allDiscussionPages)
	}
	posted := map[string]bool{}
	var notes []string
	for _, d := range existing {
		if len(d.Notes) > 0 {
			posted[d.Notes[0].Body] = true
			if d.IndividualNote {
				notes = append(notes, d.Notes[0].Body)
			}
		}
	}
	marker := reviewMarker(review.Body)
	var located []ReviewFinding
	for _, f := range review.Findings {
		if f.Path != "" && f.Line > 0 {
			located = append(located, f)
		}
	}
	var diff map[string]gitlabFileDiff
	if len(located) > 0 && m.DiffRefs != nil {
		var err error
		if diff, err = g.diffs(ctx, src, externalID); err != nil && !diffDegrades(err) {
			// A server error or a broken connection is retried; a refused or undecodable diff inlines nothing.
			return nil, err
		}
	}
	var outside []ReviewFinding
	inline := 0
	for _, f := range located {
		file, ok := diff[f.Path]
		if !ok || !file.lines.Commentable(f.Side, f.StartLine, f.Line) {
			outside = append(outside, f)
			continue
		}
		body := gitlabFindingBody(f, marker)
		if posted[body] {
			inline++
			continue
		}
		pos := map[string]any{"position_type": "text", "base_sha": m.DiffRefs.BaseSHA, "start_sha": m.DiffRefs.StartSHA,
			"head_sha": m.DiffRefs.HeadSHA, "old_path": file.oldPath, "new_path": file.newPath}
		if s, _ := forge.NormalizeSide(f.Side); s == forge.SideOld {
			pos["old_line"] = f.Line
		} else {
			pos["new_line"] = f.Line
			if old, ok := file.lines.ContextOld[f.Line]; ok {
				pos["old_line"] = old
			}
		}
		_, err := g.sendJSON(ctx, src, http.MethodPost, mrPath(externalID, "discussions"), "review discussion on !"+externalID,
			map[string]any{"body": body, "position": pos})
		if err != nil {
			if statusOf(err) == http.StatusBadRequest {
				// GitLab refused the position: the finding is kept in the body.
				outside = append(outside, f)
				continue
			}
			return nil, err
		}
		posted[body] = true
		inline++
	}
	result := map[string]any{"mergeRequest": m.IID, "event": event, "discussions": inline, "outside": len(outside)}
	// The marker stays the note's last line (attribution and dedupe read it there), below the outside findings.
	core := withOutsideFindings(review.Body, outside)
	if marker != "" {
		trimmed := strings.TrimRight(strings.TrimSuffix(strings.TrimRight(review.Body, " \t\r\n"), marker), " \t\r\n")
		core = withOutsideFindings(trimmed, outside) + "\n\n" + marker
	}
	body := core
	if forge.IsVerdict(event) {
		refused, err := g.applyVerdict(ctx, src, externalID, event)
		if err != nil {
			return nil, err
		}
		if refused != "" {
			body = gitlabDowngradeBody(core, event)
			result["factoryDowngrade"] = map[string]string{"requestedEvent": event, "postedEvent": forge.ReviewEventComment, "reason": refused}
		} else if event == forge.ReviewEventRequestChanges {
			// GitLab has no request-changes state on every tier: the note itself states the verdict.
			body = "> **Verdict: request changes.**\n\n" + core
		}
	}
	if !summaryPosted(notes, marker, core) {
		raw, err := g.sendJSON(ctx, src, http.MethodPost, mrPath(externalID, "notes"), "review note on !"+externalID, map[string]any{"body": body})
		if err != nil {
			return nil, err
		}
		var note struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(raw, &note)
		result["note"] = note.ID
	}
	return json.Marshal(result)
}

// applyVerdict approves (approve) or revokes the token user's approval (request-changes). It returns a non-empty
// downgrade reason when GitLab refuses the approval (own-pull-request when the token user authored the merge request).
func (g GitLabMergeRequests) applyVerdict(ctx context.Context, src Source, iid, event string) (string, error) {
	var me gitlabUser
	if err := g.getAPI(ctx, src, "user", &me); err != nil {
		return "", err
	}
	var approvals struct {
		ApprovedBy []struct {
			User gitlabUser `json:"user"`
		} `json:"approved_by"`
	}
	if err := g.getJSON(ctx, src, mrPath(iid, "approvals"), &approvals); err != nil {
		return "", err
	}
	approved := false
	for _, a := range approvals.ApprovedBy {
		approved = approved || strings.EqualFold(a.User.Username, me.Username)
	}
	switch event {
	case forge.ReviewEventApprove:
		if approved {
			return "", nil
		}
		_, err := g.sendJSON(ctx, src, http.MethodPost, mrPath(iid, "approve"), "approval of !"+iid, map[string]any{})
		if approvalRefused(err) {
			if m, merr := g.mr(ctx, src, iid); merr == nil && strings.EqualFold(m.Author.Username, me.Username) {
				return "own-pull-request", nil
			}
			return "approval-refused", nil
		}
		return "", err
	case forge.ReviewEventRequestChanges:
		if !approved {
			return "", nil
		}
		_, err := g.sendJSON(ctx, src, http.MethodPost, mrPath(iid, "unapprove"), "approval revocation on !"+iid, map[string]any{})
		if approvalRefused(err) {
			// The approval stays; the note states the verdict, recorded as a downgrade rather than retried forever.
			return "approval-refused", nil
		}
		return "", err
	}
	return "", nil
}

func gitlabDowngradeBody(body, event string) string {
	verdict := map[string]string{forge.ReviewEventApprove: "approve", forge.ReviewEventRequestChanges: "request changes"}[event]
	return fmt.Sprintf("> **Verdict: %s.** Posted as a comment because GitLab refused the approval "+
		"(e.g. the reviewer authored this merge request).\n\n%s", verdict, body)
}

// noteURL is a note's address in the merge request.
func noteURL(mrURL string, id int64) string {
	if mrURL == "" {
		return ""
	}
	return fmt.Sprintf("%s#note_%d", mrURL, id)
}

// PullRequestContext reads the merge request's discussions, approvals and the CI of revision (ADR-0158): a discussion
// that is not an individual note is a thread (threadId = the discussion id; resolved when every resolvable note is),
// an individual note is conversation, an approval is an approve review, and the factory's marked summary note is a
// review that attributes its diff discussions (the marker is an attribution hint, ADR-0158 §4). GitLab has no
// "outdated" flag on a discussion, so Outdated stays false. Pending CI is recorded, never waited for.
func (g GitLabMergeRequests) PullRequestContext(ctx context.Context, src Source, externalID, revision string) (PRContext, error) {
	out := PRContext{Revision: revision, FetchedAt: time.Now().UTC(), Reviews: []PRReview{}, ReviewThreads: []PRThread{},
		Conversation: []PRComment{}, CI: PRCI{Checks: []PRCheck{}}, ResolutionKnown: true}
	m, err := g.mr(ctx, src, externalID)
	if err != nil {
		return PRContext{}, err
	}
	discussions, cut, err := g.discussions(ctx, src, externalID, prContextPages)
	if err != nil {
		return PRContext{}, err
	}
	out.Truncated = cut
	reviewOf := map[string]int64{} // item → its latest summary review id
	for _, d := range discussions {
		if !d.IndividualNote || len(d.Notes) == 0 || d.Notes[0].System {
			continue
		}
		n := d.Notes[0]
		if mk, ok := reviewmarker.Parse(n.Body); ok && mk.Kind == "" {
			out.Reviews = append(out.Reviews, PRReview{ID: n.ID, Author: n.Author.Username, AuthorKind: n.Author.kind(), MarkedFor: mk.Item,
				State: "COMMENTED", Verdict: forge.ReviewEventComment, Body: n.Body, URL: noteURL(m.WebURL, n.ID), SubmittedAt: n.CreatedAt})
			reviewOf[mk.Item] = max(reviewOf[mk.Item], n.ID)
		}
	}
	for _, d := range discussions {
		var notes []gitlabNote
		for _, n := range d.Notes {
			if !n.System {
				notes = append(notes, n)
			}
		}
		if len(notes) == 0 {
			continue
		}
		comment := func(n gitlabNote) PRComment {
			c := PRComment{ID: n.ID, Author: n.Author.Username, AuthorKind: n.Author.kind(), CreatedAt: n.CreatedAt, Body: n.Body, URL: noteURL(m.WebURL, n.ID)}
			if mk, ok := reviewmarker.Parse(n.Body); ok {
				c.MarkedFor, c.MarkKind = mk.Item, mk.Kind
			}
			return c
		}
		if d.IndividualNote {
			out.Conversation = append(out.Conversation, comment(notes[0]))
			continue
		}
		t := PRThread{ID: notes[0].ID, ThreadID: d.ID, Comments: []PRComment{}}
		resolvable, resolved := false, true
		for i, n := range notes {
			c := comment(n)
			if i == 0 && c.MarkedFor != "" && c.MarkKind == "" {
				id, ok := reviewOf[c.MarkedFor]
				if !ok {
					// A diff discussion whose summary note is gone (or not yet posted) still belongs to its review.
					id = n.ID
					out.Reviews = append(out.Reviews, PRReview{ID: id, Author: n.Author.Username, AuthorKind: n.Author.kind(), MarkedFor: c.MarkedFor, State: "COMMENTED"})
					reviewOf[c.MarkedFor] = id
				}
				c.ReviewID = id
			}
			t.Comments = append(t.Comments, c)
			if n.Resolvable {
				resolvable = true
				resolved = resolved && n.Resolved
			}
		}
		t.Resolved = resolvable && resolved
		if p := notes[0].Position; p != nil {
			t.Path = p.NewPath
			switch {
			case p.NewLine != nil:
				t.Line = *p.NewLine
			case p.OldLine != nil:
				t.Path, t.Line = p.OldPath, *p.OldLine
			}
		}
		out.ReviewThreads = append(out.ReviewThreads, t)
	}

	var approvals struct {
		ApprovedBy []struct {
			User gitlabUser `json:"user"`
		} `json:"approved_by"`
	}
	if err := g.getJSON(ctx, src, mrPath(externalID, "approvals"), &approvals); err != nil {
		return PRContext{}, err
	}
	for _, a := range approvals.ApprovedBy {
		out.Reviews = append(out.Reviews, PRReview{Author: a.User.Username, AuthorKind: a.User.kind(), State: "APPROVED", Verdict: forge.ReviewEventApprove})
	}

	if revision != "" {
		var pipelines []struct {
			ID     int64  `json:"id"`
			WebURL string `json:"web_url"`
		}
		if err := g.getJSON(ctx, src, "pipelines?sha="+url.QueryEscape(revision)+"&order_by=id&sort=desc&per_page=1", &pipelines); err != nil {
			return PRContext{}, err
		}
		if len(pipelines) > 0 {
			var jobs []struct {
				Name         string `json:"name"`
				Stage        string `json:"stage"`
				Status       string `json:"status"`
				AllowFailure bool   `json:"allow_failure"`
				WebURL       string `json:"web_url"`
			}
			cut, err := gitlabPages(ctx, g.GitLab, src, fmt.Sprintf("pipelines/%d/jobs", pipelines[0].ID), prContextPages, &jobs)
			if err != nil {
				return PRContext{}, err
			}
			out.Truncated = out.Truncated || cut
			for _, j := range jobs {
				status, conclusion := gitlabJobState(j.Status, j.AllowFailure)
				out.CI.Checks = append(out.CI.Checks, PRCheck{Name: j.Name, Source: "pipeline-job", Status: status, Conclusion: conclusion,
					Summary: "stage " + j.Stage + ": " + j.Status, URL: j.WebURL})
			}
		}
	}
	out.CI.State = AggregateCI(out.CI.Checks)
	out.Bound()
	return out, nil
}

// gitlabJobState translates a GitLab job status to the neutral check status and conclusion (AggregateCI's terms).
func gitlabJobState(status string, allowFailure bool) (string, string) {
	switch status {
	case "success":
		return "completed", "success"
	case "failed":
		if allowFailure {
			return "completed", "neutral"
		}
		return "completed", "failure"
	case "canceled", "canceling":
		return "completed", "cancelled"
	case "skipped":
		return "completed", "skipped"
	case "manual":
		// A manual job waits for a human; it never blocks the aggregate.
		return "completed", "skipped"
	}
	return "in_progress", ""
}

// discussionID resolves a thread id to the GitLab discussion: a discussion id as given, a numeric root note id (what a
// feedback plan names) looked up among the merge request's discussions.
func (g GitLabMergeRequests) discussionID(ctx context.Context, src Source, iid, threadID string) (string, error) {
	if _, err := strconv.ParseInt(threadID, 10, 64); err != nil {
		return threadID, nil
	}
	discussions, _, err := g.discussions(ctx, src, iid, allDiscussionPages)
	if err != nil {
		return "", err
	}
	for _, d := range discussions {
		if len(d.Notes) > 0 && strconv.FormatInt(d.Notes[0].ID, 10) == threadID {
			return d.ID, nil
		}
	}
	return "", outbox.Permanent(fmt.Errorf("gitlab: merge request !%s has no discussion starting with note %s", iid, threadID))
}

// ReplyToReviewThread posts body as a note in the discussion threadID (a discussion id or its root note id).
func (g GitLabMergeRequests) ReplyToReviewThread(ctx context.Context, src Source, number, threadID, body string) (json.RawMessage, error) {
	id, err := g.discussionID(ctx, src, number, threadID)
	if err != nil {
		return nil, err
	}
	return g.sendJSON(ctx, src, http.MethodPost, mrPath(number, "discussions/"+url.PathEscape(id)+"/notes"), "review reply on !"+number, map[string]any{"body": body})
}

// gitlabEmoji translates a neutral acknowledgement to GitLab's award emoji (ADR-0172 §6).
func gitlabEmoji(kind string) (string, bool) {
	switch kind {
	case forge.AckAddressed:
		return "thumbsup", true
	case forge.AckHandedOver:
		return "eyes", true
	}
	return "", false
}

// Acknowledge awards thumbsup (addressed) or eyes (handed over) on a merge request note. GitLab refuses an emoji the
// user already awarded ("has already been taken"); that is the acknowledgement already being there, a no-op.
func (g GitLabMergeRequests) Acknowledge(ctx context.Context, src Source, number string, target ThreadComment, kind string) (json.RawMessage, error) {
	name, ok := gitlabEmoji(kind)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("unknown acknowledgement %q (want %s or %s)", kind, forge.AckAddressed, forge.AckHandedOver))
	}
	if _, err := strconv.ParseInt(target.CommentID, 10, 64); err != nil {
		return nil, outbox.Permanent(fmt.Errorf("gitlab: note id %q is not a note id", target.CommentID))
	}
	raw, err := g.sendJSON(ctx, src, http.MethodPost, mrPath(number, "notes/"+target.CommentID+"/award_emoji"), "award emoji on !"+number, map[string]string{"name": name})
	var se *StatusError
	if errors.As(err, &se) && strings.Contains(strings.ToLower(se.Reason), "already been taken") {
		return json.Marshal(map[string]any{"name": name, "alreadyAwarded": true})
	}
	return raw, err
}

// CompareRevisions reads GitLab's comparison of base..head (per-file diffs); a comparison GitLab timed out or capped is
// reported truncated.
func (g GitLabMergeRequests) CompareRevisions(ctx context.Context, src Source, base, head string) ([]FileDiff, bool, error) {
	var cmp struct {
		Diffs []struct {
			NewPath string `json:"new_path"`
			Diff    string `json:"diff"`
		} `json:"diffs"`
		CompareTimeout bool `json:"compare_timeout"`
		Overflow       bool `json:"overflow"`
	}
	if err := g.getJSON(ctx, src, "repository/compare?from="+url.QueryEscape(base)+"&to="+url.QueryEscape(head), &cmp); err != nil {
		return nil, false, err
	}
	out := make([]FileDiff, 0, len(cmp.Diffs))
	for _, d := range cmp.Diffs {
		out = append(out, FileDiff{Path: d.NewPath, Patch: d.Diff})
	}
	return out, cmp.CompareTimeout || cmp.Overflow, nil
}

// allDiscussionPages bounds an idempotency lookup of a merge request's discussions (and its diff files).
const allDiscussionPages = 100

// diffDegrades reports whether a failed diff read only degrades the review (findings go to the body): GitLab refused
// it (4xx) or sent something undecodable. A server error or a transport failure is retried instead.
func diffDegrades(err error) bool {
	var de decodeError
	s := statusOf(err)
	return errors.As(err, &de) || (s >= 400 && s < 500)
}

// approvalRefused reports whether GitLab refused an approval or its revocation for the user: 401/403, 405 (approval
// not allowed, e.g. self-approval) or a 422 whose message says the approval is not allowed.
func approvalRefused(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.Status {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed:
		return true
	case http.StatusUnprocessableEntity:
		r := strings.ToLower(se.Reason)
		return strings.Contains(r, "approv") || strings.Contains(r, "not allowed")
	}
	return false
}

// summaryPosted reports whether the review's summary note is already on the merge request: an individual note with the
// review's factory marker whose body ends with the summary (the verdict line or a downgrade prefix may differ between
// attempts). Without a marker, the note must end with the summary.
func summaryPosted(notes []string, marker, core string) bool {
	for _, n := range notes {
		if (marker == "" || reviewMarker(n) == marker) && strings.HasSuffix(n, core) {
			return true
		}
	}
	return false
}
