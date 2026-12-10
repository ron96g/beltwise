// Package forge holds the factory's forge-neutral vocabulary (ADR-0163, rule 24): the values neutral types carry and
// every forge connector translates. It is a leaf package so any core package can use it.
package forge

import "strings"

// The factory's forge-neutral review vocabulary (ADR-0163 §2, rule 24). Neutral types carry these values; each
// connector translates them to its forge's terms.
const (
	// ReviewEventApprove approves the change request.
	ReviewEventApprove = "approve"
	// ReviewEventRequestChanges asks for changes before the change request can merge.
	ReviewEventRequestChanges = "request-changes"
	// ReviewEventComment comments without a verdict.
	ReviewEventComment = "comment"

	// SideNew is the head (new) version of a changed file; a finding with no side comments it.
	SideNew = "new"
	// SideOld is the base (old) version, e.g. a deleted line.
	SideOld = "old"
)

// NormalizeReviewEvent returns the neutral review event for event, accepting the pre-F1 GitHub spellings
// (APPROVE, REQUEST_CHANGES, COMMENT) still carried by queued outbox messages; ok is false for anything else.
func NormalizeReviewEvent(event string) (string, bool) {
	switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(event), "_", "-")) {
	case ReviewEventApprove:
		return ReviewEventApprove, true
	case ReviewEventRequestChanges:
		return ReviewEventRequestChanges, true
	case ReviewEventComment:
		return ReviewEventComment, true
	}
	return "", false
}

// NormalizeSide returns the neutral side for side: empty and new (or the legacy RIGHT) are SideNew, old (or the legacy
// LEFT) is SideOld; ok is false for anything else.
func NormalizeSide(side string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(side)) {
	case "", SideNew, "right":
		return SideNew, true
	case SideOld, "left":
		return SideOld, true
	}
	return "", false
}

// IsVerdict reports whether a neutral review event carries a verdict (approve or request changes).
func IsVerdict(event string) bool {
	return event == ReviewEventApprove || event == ReviewEventRequestChanges
}

// The verdicts a follow-up round gives a factory review thread (ADR-0172 §2).
const (
	// ThreadAddressed: the author's reply or commits address the finding; the factory reacts, it does not comment.
	ThreadAddressed = "addressed"
	// ThreadFollowUp: one more factory comment in the thread, only while the thread's budget is unused.
	ThreadFollowUp = "follow-up"
	// ThreadHandOver: the thread belongs to a human now; the factory reacts and lists it in the console.
	ThreadHandOver = "hand-over"
)

// FollowUpBudget is the number of factory comments a thread may hold: the original finding and one follow-up.
const FollowUpBudget = 2

// The neutral acknowledgements a ThreadAcknowledger places on a comment (ADR-0172 §6); each forge translates them
// (GitHub: +1 / eyes reactions; GitLab: thumbsup / eyes award emoji).
const (
	AckAddressed  = "addressed"
	AckHandedOver = "handed-over"
)
