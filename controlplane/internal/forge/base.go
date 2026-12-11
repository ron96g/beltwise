package forge

import (
	"errors"
	"fmt"
)

// ResolvedBase is a work item's base resolved to the commit the item is pinned at (ADR-0168 §1).
type ResolvedBase struct {
	Commit string `json:"commit"`
	// Title and URL describe a change request base; Branch is its head branch (or the branch base itself).
	Title  string `json:"title,omitempty"`
	URL    string `json:"url,omitempty"`
	Branch string `json:"branch,omitempty"`
}

// BaseRefusal is a base the forge cannot serve as a start: a closed or unknown change request, a fork, a missing
// branch or commit (ADR-0168 §1/§4). Creation is refused with its reason; retrying cannot help.
type BaseRefusal struct{ Reason string }

func (e *BaseRefusal) Error() string { return e.Reason }

// RefuseBase returns a BaseRefusal with a formatted reason.
func RefuseBase(format string, args ...any) error {
	return &BaseRefusal{Reason: fmt.Sprintf(format, args...)}
}

// IsBaseRefusal reports whether err refuses the base (as opposed to a transient failure reading it).
func IsBaseRefusal(err error) bool {
	var r *BaseRefusal
	return errors.As(err, &r)
}
