// Package reviewmarker formats and reads the hidden marker the `prReview` effect adds to a posted review body
// (ADR-0158 §4). The marker is an attribution hint for a later pr-context snapshot, never authentication: anyone can
// write it, so a reader honours it only as a review body's trailing line naming the current item.
package reviewmarker

import (
	"fmt"
	"strings"
)

// Prefix starts every marker.
const Prefix = "<!-- software-factory:review"

// Format is the marker line for an item's review of a revision.
func Format(item, revision string) string {
	return fmt.Sprintf("%s item=%s revision=%s -->", Prefix, item, revision)
}

// Kinds of a marked thread reply (ADR-0172): a follow-up uses the thread's budget, an acknowledgement does not.
const (
	KindFollowUp  = "follow-up"
	KindAddressed = "addressed"
)

// FormatReply is the marker line of a factory reply in a review thread; kind is KindFollowUp or KindAddressed.
func FormatReply(item, revision, kind string) string {
	return fmt.Sprintf("%s item=%s revision=%s kind=%s -->", Prefix, item, revision, kind)
}

// Marker is a parsed trailing marker.
type Marker struct {
	Item, Revision, Kind string
}

// Parse reads a body's trailing marker line; ok is false when the body does not end with a well-formed one.
func Parse(body string) (Marker, bool) {
	item, ok := Item(body)
	if !ok {
		return Marker{}, false
	}
	m := Marker{Item: item}
	body = strings.TrimRight(body, " \t\r\n")
	last := body[strings.LastIndex(body, "\n")+1:]
	rest := strings.TrimSuffix(last[strings.Index(last, " revision=")+len(" revision="):], " -->")
	m.Revision, m.Kind, _ = strings.Cut(rest, " kind=")
	return m, true
}

// Item returns the item a body's trailing marker line names, and whether the body ends with a well-formed marker.
func Item(body string) (string, bool) {
	body = strings.TrimRight(body, " \t\r\n")
	i := strings.LastIndex(body, "\n")
	last := body[i+1:]
	rest, ok := strings.CutPrefix(last, Prefix+" item=")
	if !ok {
		return "", false
	}
	rest, ok = strings.CutSuffix(rest, " -->")
	if !ok {
		return "", false
	}
	item, _, ok := strings.Cut(rest, " revision=")
	if !ok || item == "" || strings.ContainsAny(item, " \t") {
		return "", false
	}
	return item, true
}
