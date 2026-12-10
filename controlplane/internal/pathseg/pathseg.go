// Package pathseg turns a resource name into a safe single filesystem path segment. It is shared by the data-plane
// backend and the workspace preparer, which both materialize per-resource directories under a root.
package pathseg

import "strings"

// Sanitize replaces every character that is not [A-Za-z0-9._-] with '-'.
func Sanitize(name string) string {
	return strings.Map(func(c rune) rune {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '.', c == '_':
			return c
		default:
			return '-'
		}
	}, name)
}
