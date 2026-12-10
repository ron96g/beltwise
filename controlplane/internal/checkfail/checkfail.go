// Package checkfail turns a failed check's log into feedback an agent can act on (ADR-0156): a bounded tail of the
// log and the failures extracted by a registry of extractors (rule 4) — a Go extractor first; others are seams.
package checkfail

import (
	"regexp"
	"strings"
	"sync"
)

// Failure is one extracted failure: a test, a file location, a message.
type Failure struct {
	Test    string `json:"test,omitempty"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Extractor finds failures in a log; it returns none when the log is not its kind.
type Extractor interface {
	Name() string
	Extract(log string) []Failure
}

var (
	mu         sync.RWMutex
	extractors []Extractor
)

// Register adds an extractor; all registered extractors contribute.
func Register(e Extractor) {
	mu.Lock()
	defer mu.Unlock()
	extractors = append(extractors, e)
}

func init() { Register(goExtractor{}) }

// MaxFailures bounds the extracted failures; MaxTail bounds the log tail.
const (
	MaxFailures = 50
	MaxTail     = 8 << 10
)

// Extract runs every extractor over the log (deduplicated, bounded).
func Extract(log string) []Failure {
	mu.RLock()
	es := append([]Extractor(nil), extractors...)
	mu.RUnlock()
	var out []Failure
	seen := map[Failure]bool{}
	for _, e := range es {
		for _, f := range e.Extract(log) {
			if !seen[f] && len(out) < MaxFailures {
				seen[f] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// Tail is the last MaxTail bytes of a log, cut at a line start.
func Tail(log string) string {
	if len(log) <= MaxTail {
		return log
	}
	t := log[len(log)-MaxTail:]
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[i+1:]
	}
	return "…\n" + t
}

var (
	goTestFail = regexp.MustCompile(`(?m)^\s*--- FAIL: (\S+)`)
	goPkgFail  = regexp.MustCompile(`(?m)^FAIL[ \t]+(\S+)`)
	goFileLine = regexp.MustCompile(`(?m)^\s*(?:\./)?([\w./-]+\.go):(\d+)(?::\d+)?:\s*(.+)$`)
)

// goExtractor finds Go test failures (`--- FAIL: TestX`), failed packages (`FAIL pkg`) and compiler/vet errors
// (`file.go:12:3: message`).
type goExtractor struct{}

func (goExtractor) Name() string { return "go" }

func (goExtractor) Extract(log string) []Failure {
	var out []Failure
	for _, m := range goTestFail.FindAllStringSubmatch(log, -1) {
		out = append(out, Failure{Test: m[1], Message: "test failed"})
	}
	for _, m := range goFileLine.FindAllStringSubmatch(log, -1) {
		line := 0
		for _, c := range m[2] {
			line = line*10 + int(c-'0')
		}
		out = append(out, Failure{File: m[1], Line: line, Message: strings.TrimSpace(m[3])})
	}
	for _, m := range goPkgFail.FindAllStringSubmatch(log, -1) {
		if m[1] != "" && !strings.HasPrefix(m[1], "---") {
			out = append(out, Failure{Message: "package " + m[1] + " failed"})
		}
	}
	return out
}
