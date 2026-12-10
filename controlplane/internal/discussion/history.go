package discussion

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/ron96g/beltwise/controlplane/internal/findings"
	"github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// RoleResumed marks in the record where a relaunched host was primed with the conversation's history (ADR-0213): the
// factory's own act, so an observed entry. It is not a conversation boundary; its content is a ResumeMarker as JSON.
const RoleResumed = "resumed"

// RoleHistoryUnavailable is the observed note that a relaunched host could not be primed (the record was unreadable).
const RoleHistoryUnavailable = "history-unavailable"

// RoleSessionStart is the factory's observed record of one host launch and the commit it was pinned to (ADR-0213).
const RoleSessionStart = "session-start"

// History bounds (ADR-0213 §2): one entry and the whole replay.
const (
	DefaultHistoryBudget = 48 << 10
	maxHistoryEntry      = 8 << 10
	// historyOverhead is reserved for the host's preamble and delimiters, so the delivered block stays within budget.
	historyOverhead = 1 << 10
)

// History is the current conversation's earlier turns a relaunched host is primed with before the next human turn
// (ADR-0213). Recorded, untrusted data — the host delivers it as a delimited transcript, never as instructions.
type History struct {
	Entries []HistoryEntry `json:"entries"`
	// Omitted counts the oldest entries dropped to fit the budget; Shortened the entries cut to the per-entry bound.
	Omitted   int `json:"omitted,omitempty"`
	Shortened int `json:"shortened,omitempty"`
	// PreviousCommit is the commit the earlier turns were answered on, when it differs from Commit (the new session's).
	PreviousCommit string `json:"previousCommit,omitempty"`
	Commit         string `json:"commit,omitempty"`
}

// HistoryEntry is one replayed entry: role is user, assistant, finding or decision.
type HistoryEntry struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// entrySize is an entry's encoded size: the host renders each as one JSON line, and Go's encoding (which escapes
// <, > and &) is an upper bound of the host's.
func entrySize(e HistoryEntry) int {
	b, _ := json.Marshal(e)
	return len(b) + 1
}

// cut shortens text to at most n bytes on a rune boundary.
func cut(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}

// ResumeMarker is the content of a RoleResumed entry.
type ResumeMarker struct {
	Launch         int    `json:"launch"`
	Conversation   int    `json:"conversation"`
	Replayed       int    `json:"replayed"`
	Omitted        int    `json:"omitted,omitempty"`
	Shortened      int    `json:"shortened,omitempty"`
	Commit         string `json:"commit,omitempty"`
	PreviousCommit string `json:"previousCommit,omitempty"`
}

func (r ResumeMarker) json() string {
	b, _ := json.Marshal(r)
	return string(b)
}

// BuildHistory derives the current conversation's history from a discussion's record: the human's questions, the
// answers the console showed, the findings the agent proposed and the human's decisions on them (decisions maps a
// proposal id to confirmed/discarded). Each text is redacted; an entry beyond the per-entry bound is shortened, and
// beyond budget the oldest entries are dropped. Pure.
func BuildHistory(entries []transcript.Entry, decisions map[string]string, budget int) History {
	if budget <= 0 {
		budget = DefaultHistoryBudget
	}
	var reported []transcript.Entry
	for _, e := range entries {
		if e.Source == transcript.Reported {
			reported = append(reported, e)
		}
	}
	sort.SliceStable(reported, func(i, j int) bool { return reported[i].Seq < reported[j].Seq })
	start, since := 0, time.Time{}
	for i, e := range reported {
		if e.Role == RoleConversation {
			start, since = i+1, e.At
		}
	}
	type timed struct {
		at time.Time
		HistoryEntry
	}
	var out []timed
	for _, e := range reported[start:] {
		if e.Role == "user" || e.Role == "assistant" {
			out = append(out, timed{e.At, HistoryEntry{Role: e.Role, Text: e.Content}})
		}
	}
	for _, e := range entries {
		if e.Source != transcript.Observed || e.Role != "tool-result:propose_review_finding" || e.At.Before(since) {
			continue
		}
		var answer struct {
			Accepted bool `json:"accepted"`
			Proposal struct {
				ID      string           `json:"id"`
				Finding findings.Finding `json:"finding"`
			} `json:"proposal"`
		}
		if json.Unmarshal([]byte(e.Content), &answer) != nil || !answer.Accepted || answer.Proposal.ID == "" {
			continue
		}
		f := answer.Proposal.Finding
		loc := f.Path
		if loc != "" && f.Line > 0 {
			loc += ":" + strconv.Itoa(f.Line)
		}
		text := fmt.Sprintf("proposal %s [%s] %s %s", answer.Proposal.ID, f.Severity, loc, f.Message)
		out = append(out, timed{e.At, HistoryEntry{Role: "finding", Text: text}})
		if action := decisions[answer.Proposal.ID]; action != "" {
			out = append(out, timed{e.At, HistoryEntry{Role: "decision", Text: "proposal " + answer.Proposal.ID + " " + action + " by the human"}})
		}
	}
	// A finding belongs after the turn it was proposed in: order by time, the record's order kept among equals.
	sort.SliceStable(out, func(i, j int) bool { return out[i].at.Before(out[j].at) })
	h := History{}
	size := 0
	for _, t := range out {
		text := redact.String(t.Text)
		if len(text) > maxHistoryEntry {
			kept := cut(text, maxHistoryEntry)
			text = kept + fmt.Sprintf("\n…[shortened, %d bytes omitted]", len(text)-len(kept))
			h.Shortened++
		}
		e := HistoryEntry{Role: t.Role, Text: text}
		h.Entries = append(h.Entries, e)
		size += entrySize(e)
	}
	for size > budget-historyOverhead && len(h.Entries) > 0 {
		size -= entrySize(h.Entries[0])
		h.Entries = h.Entries[1:]
		h.Omitted++
	}
	return h
}

// lastCommit is the commit of the last recorded launch (the factory's observed record); empty when none was recorded.
func lastCommit(entries []transcript.Entry) string {
	commit := ""
	for _, e := range entries {
		if e.Source == transcript.Observed && e.Role == RoleSessionStart {
			commit = e.Content
		}
	}
	return commit
}
