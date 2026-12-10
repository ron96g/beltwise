// Package export renders a work item's design as one Markdown document (ADR-0177).
//
// The package is pure: it takes the item's already-projected state (Input) and returns bytes. Which artifacts belong to
// the design is decided by the caller from ArtifactType.spec.export.design (rule 4); how a JSON artifact reads is decided
// by a renderer registry keyed by type name with a schema-driven fallback, so JSON is never shown raw.
package export

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Exporter produces an item's design document. The UI API implements it; the MCP server (X1) reuses it later.
type Exporter interface {
	ExportDesign(ctx context.Context, namespace, item string) ([]byte, error)
}

// Item is the exported item's metadata.
type Item struct {
	Name, Namespace, Title string
	Source, SourceID       string
	SourceURL              string
	Repositories           []string
	Commit                 string
	PullRequestURL         string
	PullRequestNumber      int
	Workflow, Phase, Stage string
}

// Artifact is one live design artifact.
type Artifact struct {
	Name, Type, Stage, Format, Content string
	// Schema is the type's JSON Schema (nil when none); it drives the generic renderer's labels and order.
	Schema json.RawMessage
}

// Decision is one answered decision of the ledger.
type Decision struct {
	ID, Question, Choice, Note, By string
	At                             time.Time
}

// Note is one submitted feedback note.
type Note struct {
	Target, Stage, Quote, Comment, Author, State string
}

// Input is everything the document is built from. Artifacts must be live and design-marked; StageOrder is the
// workflow's stage order (phase → stage), used to sort them.
type Input struct {
	Item       Item
	StageOrder []string
	Artifacts  []Artifact
	Decisions  []Decision
	Feedback   []Note
	ExportedAt time.Time
}

// Limits bound the document (ADR-0177 §5).
type Limits struct {
	PerArtifact int
	Total       int
}

// DefaultLimits are the production caps.
var DefaultLimits = Limits{PerArtifact: 64 << 10, Total: 1 << 20}

// Renderer turns a JSON artifact's decoded value into Markdown under a heading of the given level.
type Renderer func(value any, schema map[string]any, level int) string

// Registry holds the dedicated renderers by ArtifactType name; any other JSON type uses the generic renderer.
type Registry map[string]Renderer

// DefaultRegistry is the registry with the built-in dedicated renderers.
func DefaultRegistry() Registry {
	return Registry{"implementation-plan": renderPlan, "pr-description": renderPRDescription}
}

// Document renders the design document.
func Document(in Input, reg Registry, lim Limits) []byte {
	if lim.PerArtifact <= 0 || lim.Total <= 0 {
		lim = DefaultLimits
	}
	if reg == nil {
		reg = DefaultRegistry()
	}
	slugs := map[string]int{}
	type section struct{ title, anchor, body string }
	var sections []section
	add := func(title, body string) {
		sections = append(sections, section{title, anchor(title, slugs), body})
	}

	arts := orderArtifacts(in.Artifacts, in.StageOrder)
	for _, a := range arts {
		if a.Type != "signal" {
			continue
		}
		add("Intent", artifactBody(a, reg, lim))
	}
	for _, a := range arts {
		if a.Type == "signal" {
			continue
		}
		title := humanize(a.Type)
		if a.Stage != "" {
			title += " (" + a.Stage + ")"
		}
		add(title, artifactBody(a, reg, lim))
	}
	if len(in.Decisions) > 0 {
		add("Decisions", renderDecisions(in.Decisions))
	}
	if len(in.Feedback) > 0 {
		add("Feedback", renderFeedback(in.Feedback))
	}

	var head strings.Builder
	title := in.Item.Title
	if title == "" {
		title = in.Item.Name
	}
	fmt.Fprintf(&head, "# %s — design\n\n", oneLine(title))
	head.WriteString(metadata(in))
	head.WriteString("\n## Contents\n\n")
	for _, s := range sections {
		fmt.Fprintf(&head, "- [%s](#%s)\n", s.title, s.anchor)
	}
	head.WriteString("\n")

	var out strings.Builder
	out.WriteString(head.String())
	for i, s := range sections {
		chunk := "## " + s.title + "\n\n" + strings.TrimRight(s.body, "\n") + "\n\n"
		if out.Len()+len(chunk) > lim.Total {
			var rest []string
			for _, r := range sections[i:] {
				rest = append(rest, r.title)
			}
			fmt.Fprintf(&out, "> **Cut:** the document reached its size limit (%d bytes); omitted sections: %s.\n",
				lim.Total, strings.Join(rest, ", "))
			break
		}
		out.WriteString(chunk)
	}
	return []byte(out.String())
}

func metadata(in Input) string {
	it := in.Item
	var b strings.Builder
	row := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "| %s | %s |\n", k, cell(v))
		}
	}
	b.WriteString("| | |\n|---|---|\n")
	row("Item", "`"+it.Name+"` ("+it.Namespace+")")
	src := it.Source
	if it.SourceID != "" {
		src = strings.TrimSpace(src + " " + it.SourceID)
	}
	if it.SourceURL != "" {
		src = fmt.Sprintf("[%s](%s)", strings.TrimSpace(orDefault(src, it.SourceURL)), it.SourceURL)
	}
	row("Source", src)
	row("Repositories", strings.Join(it.Repositories, ", "))
	if it.Commit != "" {
		row("Pinned commit", "`"+it.Commit+"`")
	}
	if it.PullRequestURL != "" {
		label := "pull request"
		if it.PullRequestNumber > 0 {
			label = fmt.Sprintf("#%d", it.PullRequestNumber)
		}
		row("Pull request", fmt.Sprintf("[%s](%s)", label, it.PullRequestURL))
	}
	row("Workflow", it.Workflow)
	row("Phase / stage", strings.Trim(it.Phase+" / "+it.Stage, " /"))
	row("Exported", in.ExportedAt.UTC().Format(time.RFC3339))
	return b.String()
}

// orderArtifacts sorts by workflow stage order (unknown stages last, by name), keeping the given order within a stage.
func orderArtifacts(arts []Artifact, order []string) []Artifact {
	pos := map[string]int{}
	for i, s := range order {
		pos[s] = i
	}
	out := append([]Artifact(nil), arts...)
	idx := func(a Artifact) int {
		if p, ok := pos[a.Stage]; ok {
			return p
		}
		return len(order)
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := idx(out[i]), idx(out[j])
		if pi != pj {
			return pi < pj
		}
		if pi == len(order) && out[i].Stage != out[j].Stage {
			return out[i].Stage < out[j].Stage
		}
		return false
	})
	return out
}

func artifactBody(a Artifact, reg Registry, lim Limits) string {
	var body string
	switch a.Format {
	case "json":
		var v any
		if err := json.Unmarshal([]byte(a.Content), &v); err != nil {
			body = "_The artifact is not valid JSON; it is shown verbatim._\n\n" + fence("text", a.Content)
			break
		}
		var schema map[string]any
		_ = json.Unmarshal(a.Schema, &schema)
		if r, ok := reg[a.Type]; ok {
			body = r(v, schema, 3)
		} else {
			body = renderValue(v, schema, 3)
		}
	case "yaml":
		body = fence("yaml", a.Content)
	default:
		body = demoteHeadings(a.Content, 3)
	}
	body = fmt.Sprintf("_Artifact `%s`_\n\n%s", a.Name, strings.TrimSpace(body))
	return cut(body, lim.PerArtifact)
}

// cut bounds s to max bytes at a line boundary, closes an open code fence and states the cut.
func cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	kept := s[:end]
	if i := strings.LastIndex(kept, "\n"); i > 0 {
		kept = kept[:i]
	}
	if openFence(kept) {
		kept += "\n```"
	}
	return fmt.Sprintf("%s\n\n> **Cut:** this artifact is %d bytes; the export includes the first %d.\n", kept, len(s), len(kept))
}

func openFence(s string) bool {
	open := false
	for _, l := range strings.Split(s, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			open = !open
		}
	}
	return open
}

// demoteHeadings shifts ATX headings outside code fences so the artifact's top heading lands at level min (capped at
// 6), nesting the artifact under its section without skipping a level.
func demoteHeadings(s string, min int) string {
	lines := strings.Split(s, "\n")
	levels := make([]int, len(lines))
	top := 7
	inFence := false
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.HasPrefix(l, "#") {
			continue
		}
		level := len(l) - len(strings.TrimLeft(l, "#"))
		if level > 6 || (len(l) > level && l[level] != ' ') {
			continue
		}
		levels[i] = level
		if level < top {
			top = level
		}
	}
	shift := min - top
	if top == 7 || shift <= 0 {
		return s
	}
	for i, level := range levels {
		if level == 0 {
			continue
		}
		nl := level + shift
		if nl > 6 {
			nl = 6
		}
		lines[i] = strings.Repeat("#", nl) + lines[i][level:]
	}
	return strings.Join(lines, "\n")
}

func renderDecisions(ds []Decision) string {
	var b strings.Builder
	for _, d := range ds {
		fmt.Fprintf(&b, "### %s\n\n%s\n\n- **Choice:** %s\n", d.ID, strings.TrimSpace(d.Question), oneLine(d.Choice))
		if d.Note != "" {
			fmt.Fprintf(&b, "- **Note:** %s\n", oneLine(d.Note))
		}
		var who []string
		if d.By != "" {
			who = append(who, "by "+d.By)
		}
		if !d.At.IsZero() {
			who = append(who, d.At.UTC().Format(time.RFC3339))
		}
		if len(who) > 0 {
			fmt.Fprintf(&b, "- **Answered:** %s\n", strings.Join(who, ", "))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func renderFeedback(ns []Note) string {
	var b strings.Builder
	for _, n := range ns {
		where := n.Target
		if n.Stage != "" {
			where = n.Stage + " — `" + n.Target + "`"
		}
		fmt.Fprintf(&b, "- **%s** (%s", where, orDefault(n.State, "submitted"))
		if n.Author != "" {
			fmt.Fprintf(&b, ", %s", n.Author)
		}
		b.WriteString(")\n")
		if q := strings.TrimSpace(n.Quote); q != "" {
			fmt.Fprintf(&b, "  > %s\n", strings.ReplaceAll(q, "\n", "\n  > "))
		}
		fmt.Fprintf(&b, "\n  %s\n\n", strings.ReplaceAll(strings.TrimSpace(n.Comment), "\n", "\n  "))
	}
	return b.String()
}

func fence(lang, s string) string {
	return "```" + lang + "\n" + strings.TrimRight(s, "\n") + "\n```\n"
}

// anchor returns the GitHub-style anchor of a heading, deduplicated.
func anchor(title string, seen map[string]int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(title) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r == '-' || r == '_' || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r > 127:
			b.WriteRune(r)
		}
	}
	a := b.String()
	n := seen[a]
	seen[a] = n + 1
	if n > 0 {
		a = fmt.Sprintf("%s-%d", a, n)
	}
	return a
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
