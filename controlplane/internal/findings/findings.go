// Package findings appends a human-confirmed finding to an item's review report (ADR-0191 §4/§5). The capability is
// registered per ArtifactType (rule 4): a type that can take a finding registers an Appender; any other type cannot.
package findings

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// DiscussionBranch is the `raisedBy.branch` a finding a discussion proposed is attributed to.
const DiscussionBranch = "discussion"

// Finding is a proposed review finding, in the factory's vocabulary (forge-neutral, ADR-0163).
type Finding struct {
	Path       string `json:"path,omitempty"`
	Line       int    `json:"line,omitempty"`
	StartLine  int    `json:"startLine,omitempty"`
	Side       string `json:"side,omitempty"`
	Severity   string `json:"severity"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// Appender is one report type's capability to take a finding.
type Appender interface {
	// Check returns the problems with f for this type, as repair messages; none means it fits.
	Check(f Finding) []string
	// Append returns content with f appended, attributed to the proposal id.
	Append(content string, f Finding, proposal string) (string, error)
}

// Registry maps an ArtifactType name to its Appender.
type Registry map[string]Appender

// Default is the registry of the report types that take a finding: the pull request review and the code review.
func Default() Registry {
	return Registry{"pr-review-report": PRReview{}, "code-review-report": CodeReview{}}
}

var (
	pathShape   = regexp.MustCompile(`^[^\s/]\S*$`)
	pathDotDot  = regexp.MustCompile(`(^|/)\.\.(/|$)`)
	pathLineSfx = regexp.MustCompile(`:[0-9]+(-[0-9]+)?$`)
	pathAnchor  = regexp.MustCompile(`#L[0-9]`)
)

// checkPath applies ADR-0136's rules: a repository-relative path with no location suffix.
func checkPath(path string) []string {
	var out []string
	switch {
	case len(path) > 400:
		out = append(out, "path: at most 400 characters")
	case !pathShape.MatchString(path):
		out = append(out, "path: a repository-relative file path without whitespace or a leading '/' (e.g. internal/x/y.go)")
	case pathDotDot.MatchString(path):
		out = append(out, "path: must not contain a '..' segment")
	case pathLineSfx.MatchString(path) || pathAnchor.MatchString(path):
		out = append(out, "path: put the line in `line` (and `startLine`), never ':51' or '#L51' in the path")
	}
	return out
}

func checkCommon(f Finding) []string {
	var out []string
	if f.Severity != "blocking" && f.Severity != "non-blocking" {
		out = append(out, `severity: one of "blocking", "non-blocking"`)
	}
	if n := len(strings.TrimSpace(f.Message)); n < 5 || len(f.Message) > 2000 {
		out = append(out, "message: 5 to 2000 characters saying what is wrong and why")
	}
	if f.Line < 0 || f.StartLine < 0 {
		out = append(out, "line/startLine: positive line numbers")
	}
	if f.StartLine > 0 && f.Line == 0 {
		out = append(out, "startLine: needs line (the last line of the range)")
	}
	if f.StartLine > 0 && f.Line > 0 && f.StartLine > f.Line {
		out = append(out, "startLine: must not be after line")
	}
	if len(f.Suggestion) > 4000 {
		out = append(out, "suggestion: at most 4000 characters")
	}
	return out
}

func raisedBy(proposal string) []any {
	return []any{map[string]any{"branch": DiscussionBranch, "findingId": proposal}}
}

func appendTo(content string, finding map[string]any) (string, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return "", fmt.Errorf("the report is not a JSON document: %w", err)
	}
	list, _ := doc["findings"].([]any)
	doc["findings"] = append(list, finding)
	out, err := json.Marshal(doc)
	return string(out), err
}

// PRReview appends to a `pr-review-report` (ADR-0136 paths, ADR-0170 raisedBy).
type PRReview struct{}

// Check implements Appender.
func (PRReview) Check(f Finding) []string {
	out := checkCommon(f)
	if f.Path != "" {
		out = append(out, checkPath(f.Path)...)
	}
	if f.Line > 0 && f.Path == "" {
		out = append(out, "line: needs path")
	}
	if f.Suggestion != "" && f.Line == 0 {
		out = append(out, "suggestion: needs line (it replaces exactly the commented lines)")
	}
	if f.Side != "" && f.Side != "new" && f.Side != "old" {
		out = append(out, `side: one of "new", "old"`)
	}
	return out
}

// Append implements Appender.
func (PRReview) Append(content string, f Finding, proposal string) (string, error) {
	m := map[string]any{"severity": f.Severity, "message": f.Message, "raisedBy": raisedBy(proposal)}
	if f.Path != "" {
		m["path"] = f.Path
	}
	if f.Line > 0 {
		m["line"] = f.Line
	}
	if f.StartLine > 0 {
		m["startLine"] = f.StartLine
	}
	if f.Side != "" {
		m["side"] = f.Side
	}
	if f.Suggestion != "" {
		m["suggestion"] = f.Suggestion
	}
	return appendTo(content, m)
}

// CodeReview appends to a `code-review-report`: a path is required; the suggestion becomes its `fix`.
type CodeReview struct{}

// Check implements Appender.
func (CodeReview) Check(f Finding) []string {
	out := checkCommon(f)
	if f.Path == "" {
		out = append(out, "path: required for a code review finding")
	} else {
		out = append(out, checkPath(f.Path)...)
	}
	if f.StartLine > 0 || f.Side != "" {
		out = append(out, "startLine/side: a code review finding takes only path and line")
	}
	if len(f.Suggestion) > 2000 {
		out = append(out, "suggestion: at most 2000 characters (it becomes the finding's fix)")
	}
	return out
}

// Append implements Appender.
func (CodeReview) Append(content string, f Finding, proposal string) (string, error) {
	m := map[string]any{"severity": f.Severity, "path": f.Path, "message": f.Message, "raisedBy": raisedBy(proposal)}
	if f.Line > 0 {
		m["line"] = f.Line
	}
	if f.Suggestion != "" {
		m["fix"] = f.Suggestion
	}
	return appendTo(content, m)
}
