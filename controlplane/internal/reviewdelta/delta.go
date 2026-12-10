// Package reviewdelta is the review delta of a pull request review's follow-up round (ADR-0172 §4): what changed
// between the last reviewed revision and the pinned head. A follow-up round may raise new findings only on its lines.
package reviewdelta

import (
	"slices"
	"unicode/utf8"

	"github.com/ron96g/beltwise/controlplane/internal/source"
)

// Type is the ArtifactType of a review delta (a produced input).
const Type = "review-delta"

// Bounds of a delta: it is delivered to a model.
const (
	maxFiles = 300
	maxPatch = 20_000
)

// Delta is the review-delta artifact (its ArtifactType's schema).
type Delta struct {
	// From is the last reviewed revision, To the pinned head this round reviews.
	From string `json:"from"`
	To   string `json:"to"`
	// NewCommits is false when the head did not move: the round may raise no new findings.
	NewCommits bool   `json:"newCommits"`
	Files      []File `json:"files"`
	Truncated  bool   `json:"truncated"`
}

// File is one changed file: its path, the new-side line ranges the change added, and its (bounded) patch.
type File struct {
	Path    string   `json:"path"`
	Changed [][2]int `json:"changed"`
	Patch   string   `json:"patch,omitempty"`
}

// Build is the delta from..to of the compared files (nil when the head did not move).
func Build(from, to string, files []source.FileDiff, truncated bool) Delta {
	d := Delta{From: from, To: to, NewCommits: from != to, Files: []File{}, Truncated: truncated}
	if !d.NewCommits {
		return d
	}
	for _, f := range files {
		if len(d.Files) == maxFiles {
			d.Truncated = true
			break
		}
		patch := f.Patch
		if len(patch) > maxPatch {
			cut := maxPatch
			for cut > 0 && !utf8.RuneStart(patch[cut]) {
				cut--
			}
			patch, d.Truncated = patch[:cut]+"\n…", true
		}
		d.Files = append(d.Files, File{Path: f.Path, Changed: ranges(source.ParsePatch(f.Patch).Added), Patch: patch})
	}
	return d
}

// ranges folds a set of lines into sorted, inclusive [start, end] ranges.
func ranges(lines map[int]bool) [][2]int {
	sorted := make([]int, 0, len(lines))
	for l := range lines {
		sorted = append(sorted, l)
	}
	slices.Sort(sorted)
	out := [][2]int{}
	for _, l := range sorted {
		if n := len(out); n > 0 && out[n-1][1] == l-1 {
			out[n-1][1] = l
			continue
		}
		out = append(out, [2]int{l, l})
	}
	return out
}

// Covers reports whether the delta changed path from startLine (0: single line) to line on the new side.
func (d Delta) Covers(path string, startLine, line int) bool {
	if !d.NewCommits || line <= 0 {
		return false
	}
	if startLine <= 0 {
		startLine = line
	}
	for _, f := range d.Files {
		if f.Path != path {
			continue
		}
		for _, r := range f.Changed {
			if startLine >= r[0] && line <= r[1] {
				return true
			}
		}
	}
	return false
}
