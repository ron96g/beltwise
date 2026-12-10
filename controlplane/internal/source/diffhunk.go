package source

import (
	"strconv"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
)

// DiffLines are the commentable lines of one file's unified-diff patch, per side, each mapped to the hunk it belongs
// to (ADR-0094 §5): a forge accepts a review comment only on a line of a hunk — the new side on an added or context
// line of the new file, the old side on a deleted or context line of the old one — and a multi-line comment only within
// one hunk.
type DiffLines struct {
	New map[int]int
	Old map[int]int
	// Added are the new-side lines the patch adds (not context): what a change actually changed (ADR-0172 §4).
	Added map[int]bool
	// ContextOld maps a context line's new-side number to its old-side number (a forge that positions a comment on an
	// unchanged line by both numbers, e.g. GitLab, needs it).
	ContextOld map[int]int
}

// ParsePatch parses a unified-diff patch (GitHub's `files[].patch`: hunks starting `@@ -a,b +c,d @@`) into its
// commentable lines. Anything it cannot parse contributes no line, so a malformed patch only makes findings
// non-inlinable, never wrong.
func ParsePatch(patch string) DiffLines {
	d := DiffLines{New: map[int]int{}, Old: map[int]int{}, Added: map[int]bool{}, ContextOld: map[int]int{}}
	hunk, oldLine, newLine := -1, 0, 0
	for _, raw := range strings.Split(patch, "\n") {
		if strings.HasPrefix(raw, "@@") {
			o, n, ok := parseHunkHeader(raw)
			if !ok {
				hunk = -1
				continue
			}
			hunk++
			oldLine, newLine = o, n
			continue
		}
		if hunk < 0 {
			continue
		}
		switch {
		case strings.HasPrefix(raw, "+"):
			d.New[newLine] = hunk
			d.Added[newLine] = true
			newLine++
		case strings.HasPrefix(raw, "-"):
			d.Old[oldLine] = hunk
			oldLine++
		case strings.HasPrefix(raw, `\`): // "\ No newline at end of file"
		default: // context (" " prefix; an empty line is a context line whose space was trimmed)
			d.New[newLine] = hunk
			d.Old[oldLine] = hunk
			d.ContextOld[newLine] = oldLine
			oldLine++
			newLine++
		}
	}
	return d
}

// parseHunkHeader reads the old and new start lines from `@@ -a[,b] +c[,d] @@ …`.
func parseHunkHeader(h string) (oldStart, newStart int, ok bool) {
	fields := strings.Fields(h)
	if len(fields) < 3 || !strings.HasPrefix(fields[1], "-") || !strings.HasPrefix(fields[2], "+") {
		return 0, 0, false
	}
	start := func(s string) (int, bool) {
		n, err := strconv.Atoi(strings.SplitN(s[1:], ",", 2)[0])
		return n, err == nil
	}
	o, ok1 := start(fields[1])
	n, ok2 := start(fields[2])
	return o, n, ok1 && ok2
}

// Commentable reports whether a comment on the neutral side (forge.SideNew by default; forge.NormalizeSide's spellings) from startLine (0: single line) to line falls on
// commentable lines of one hunk.
func (d DiffLines) Commentable(side string, startLine, line int) bool {
	s, ok := forge.NormalizeSide(side)
	if !ok {
		return false
	}
	lines := d.New
	if s == forge.SideOld {
		lines = d.Old
	}
	hunk, ok := lines[line]
	if !ok {
		return false
	}
	if startLine <= 0 || startLine == line {
		return true
	}
	if startLine > line {
		return false
	}
	for l := startLine; l < line; l++ {
		if h, ok := lines[l]; !ok || h != hunk {
			return false
		}
	}
	return true
}
