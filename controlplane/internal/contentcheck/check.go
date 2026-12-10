// Package contentcheck checks a markdown artifact against its type's content contract (ADR-0146): required Mermaid
// diagrams and sections. Checks are registered (rule 4); publish_artifact runs every registered check and returns the
// violations as a structured repair error.
package contentcheck

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Violation is one unmet requirement, phrased so the agent can repair it.
type Violation struct {
	Check   string `json:"check"`
	Message string `json:"message"`
	// Diagram and Line locate a Mermaid parse error (ADR-0160): the 1-based diagram and the line within it.
	Diagram int `json:"diagram,omitempty"`
	Line    int `json:"line,omitempty"`
	// Field is the JSON pointer of the string field a diagram of a JSON artifact is in (ADR-0166); FieldLine is the
	// error's line within the published text (that field's text for a JSON artifact).
	Field     string `json:"field,omitempty"`
	FieldLine int    `json:"fieldLine,omitempty"`
}

// Check inspects markdown content against a contract.
type Check interface {
	Name() string
	Check(content string, contract *factoryv1alpha1.MarkdownContract) []Violation
}

var (
	mu     sync.Mutex
	checks []Check
)

// Register adds a check.
func Register(c Check) {
	mu.Lock()
	defer mu.Unlock()
	checks = append(checks, c)
}

// Run applies every registered check; nil contract → no violations.
func Run(content string, contract *factoryv1alpha1.MarkdownContract) []Violation {
	if contract == nil {
		return nil
	}
	mu.Lock()
	cs := append([]Check(nil), checks...)
	mu.Unlock()
	var out []Violation
	for _, c := range cs {
		out = append(out, c.Check(content, contract)...)
	}
	return out
}

func init() {
	Register(MermaidDiagrams{})
	Register(Sections{})
}

// Diagram is one fenced mermaid block.
type Diagram struct {
	Type string
	Body string
	// StartLine is the 1-based line of the content the diagram's body starts on.
	StartLine int
	// BodyStart and BodyEnd are the body's byte offsets in the content, so a caller can replace it.
	BodyStart, BodyEnd int
}

var fence = regexp.MustCompile("(?s)```mermaid[ \\t]*\\n(.*?)\\n?```")

// Diagrams extracts the fenced mermaid blocks and their diagram type (the first keyword).
func Diagrams(content string) []Diagram {
	var out []Diagram
	for _, idx := range fence.FindAllStringSubmatchIndex(content, -1) {
		body := content[idx[2]:idx[3]]
		d := Diagram{Body: body, StartLine: strings.Count(content[:idx[2]], "\n") + 1, BodyStart: idx[2], BodyEnd: idx[3]}
		for _, line := range strings.Split(body, "\n") {
			l := strings.TrimSpace(line)
			if l == "" || strings.HasPrefix(l, "%%") || strings.HasPrefix(l, "---") || strings.HasPrefix(l, "title:") {
				continue
			}
			d.Type = strings.Fields(l)[0]
			break
		}
		out = append(out, d)
	}
	return out
}

var knownTypes = map[string]bool{"classDiagram": true, "erDiagram": true, "sequenceDiagram": true, "flowchart": true, "graph": true,
	"stateDiagram": true, "stateDiagram-v2": true, "C4Context": true, "C4Container": true, "C4Component": true, "journey": true,
	"gantt": true, "pie": true, "mindmap": true, "timeline": true, "gitGraph": true}

// Validate is a lightweight syntax check (there is no Go Mermaid parser): a known diagram type, at least one statement
// after it, and balanced brackets/quotes. It catches empty, truncated and mistyped diagrams, not every Mermaid error.
func Validate(d Diagram) string {
	if !knownTypes[d.Type] {
		if d.Type == "" {
			return "the mermaid block is empty"
		}
		return "unknown mermaid diagram type " + `"` + d.Type + `"`
	}
	statements := 0
	seenType := false
	for _, line := range strings.Split(d.Body, "\n") {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "%%") {
			continue
		}
		if !seenType {
			seenType = true
			continue
		}
		statements++
	}
	if statements == 0 {
		return "the " + d.Type + " has no statements"
	}
	pairs := map[rune]rune{')': '(', ']': '[', '}': '{'}
	var stack []rune
	inQuote := false
	for _, r := range d.Body {
		switch {
		case r == '"':
			inQuote = !inQuote
		case inQuote:
		case r == '(' || r == '[' || r == '{':
			stack = append(stack, r)
		case r == ')' || r == ']' || r == '}':
			if len(stack) == 0 || stack[len(stack)-1] != pairs[r] {
				return "unbalanced brackets in the " + d.Type
			}
			stack = stack[:len(stack)-1]
		}
	}
	if inQuote {
		return "an unterminated quote in the " + d.Type
	}
	if len(stack) > 0 {
		return "unbalanced brackets in the " + d.Type
	}
	return ""
}

// MermaidDiagrams requires the contract's diagrams: each requirement is met by a distinct, valid diagram of one of its
// types; every mermaid block must be valid.
type MermaidDiagrams struct{}

func (MermaidDiagrams) Name() string { return "mermaid-diagrams" }

func (MermaidDiagrams) Check(content string, c *factoryv1alpha1.MarkdownContract) []Violation {
	var out []Violation
	ds := Diagrams(content)
	valid := make([]bool, len(ds))
	for i, d := range ds {
		if msg := Validate(d); msg != "" {
			out = append(out, Violation{Check: "mermaid-diagrams", Message: "invalid mermaid diagram #" + itoa(i+1) + ": " + msg})
		} else {
			valid[i] = true
		}
	}
	used := make([]bool, len(ds))
	for _, req := range c.Diagrams {
		met := false
		for i, d := range ds {
			if !valid[i] || used[i] {
				continue
			}
			for _, t := range req.Types {
				if d.Type == t {
					used[i], met = true, true
					break
				}
			}
			if met {
				break
			}
		}
		if !met {
			out = append(out, Violation{Check: "mermaid-diagrams", Message: "missing a ```mermaid diagram of " + req.Purpose +
				" (one of: " + strings.Join(req.Types, ", ") + ")"})
		}
	}
	return out
}

// Sections requires the contract's headings.
type Sections struct{}

func (Sections) Name() string { return "sections" }

var heading = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*#*\s*$`)

func (Sections) Check(content string, c *factoryv1alpha1.MarkdownContract) []Violation {
	have := map[string]bool{}
	for _, m := range heading.FindAllStringSubmatch(content, -1) {
		have[strings.ToLower(strings.TrimSpace(m[1]))] = true
	}
	var out []Violation
	for _, s := range c.RequiredSections {
		if !have[strings.ToLower(s)] {
			out = append(out, Violation{Check: "sections", Message: `missing the section "` + s + `"`})
		}
	}
	return out
}

func itoa(i int) string { return strconv.Itoa(i) }

// Requirements phrases a contract for the agent (delivered with the run's declared outputs, ADR-0146).
func Requirements(c *factoryv1alpha1.MarkdownContract) []string {
	if c == nil {
		return nil
	}
	var out []string
	for _, d := range c.Diagrams {
		out = append(out, "a ```mermaid diagram of "+d.Purpose+" (one of: "+strings.Join(d.Types, ", ")+")")
	}
	for _, s := range c.RequiredSections {
		out = append(out, `a section headed "`+s+`"`)
	}
	return out
}
