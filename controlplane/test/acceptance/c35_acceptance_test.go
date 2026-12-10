// Acceptance tests for C35 — Mermaid diagrams in discussion replies are validated and repaired, ADR-0208. Registry:
// acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/diagram"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

const c35Answer = "The release waits for a human:\n\n" + "```mermaid\n" + badFlow + "\n```\n\nThat is the gate."

// c35Rig is the M40 rig with a diagram validator and a host that answers repair turns with repair.
func c35Rig(t *testing.T, v diagram.Validator, repair string) (*m40Rig, *[]string) {
	r := newM40Rig(t)
	r.manager.Diagrams = v
	var mu sync.Mutex
	var repairs []string
	r.launcher.Reply = func(_ discussion.Spec, _, text string) ([]discussion.Event, string) {
		if strings.HasPrefix(text, "[factory]") {
			mu.Lock()
			repairs = append(repairs, text)
			mu.Unlock()
			return []discussion.Event{{Kind: discussion.EventText, Text: "hidden"}}, repair
		}
		return []discussion.Event{{Kind: discussion.EventText, Text: c35Answer}}, c35Answer
	}
	return r, &repairs
}

func c35End(t *testing.T, events []discussion.Event) string {
	t.Helper()
	end := events[len(events)-1]
	if end.Kind != discussion.EventEnd {
		t.Fatalf("last event = %+v", end)
	}
	return end.Text
}

func c35Entries(t *testing.T, r *m40Rig, name string) []transcript.Entry {
	es, _ := r.recorder.Entries(context.Background(), discussion.Subject(discussion.Key{Namespace: "default", Name: name}))
	return es
}

// AC-C35-1: a reply whose diagrams parse is shown unchanged, with no repair turn, and the parse is recorded observed.
func TestAC_C35_1_ValidDiagramPassesUnchanged(t *testing.T) {
	good := "See:\n\n" + fenced(quotedFlow)
	r, repairs := c35Rig(t, fakeMermaid, "")
	r.launcher.Reply = func(discussion.Spec, string, string) ([]discussion.Event, string) { return nil, good }
	_, s := r.open(t, "item-d")
	_, events := r.turn(t, s.Name, "draw it")
	if got := c35End(t, events); got != good || len(*repairs) != 0 {
		t.Fatalf("end = %q, repairs %d", got, len(*repairs))
	}
	found := false
	for _, e := range c35Entries(t, r, s.Name) {
		if e.Role == discussion.RoleDiagramCheck && e.Source == transcript.Observed && strings.Contains(e.Content, `"count":1`) {
			found = true
		}
	}
	if !found {
		t.Fatal("the diagram check was not recorded observed")
	}
}

// AC-C35-2: a refused diagram gets exactly one factory repair turn naming the diagram, Mermaid's message and line; the
// corrected diagram replaces the broken block in what the console shows (the end event and the history), with
// Mermaid's own parser too.
func TestAC_C35_2_RefusedDiagramIsRepairedOnce(t *testing.T) {
	for name, v := range map[string]func(*testing.T) diagram.Validator{
		"fake":    func(*testing.T) diagram.Validator { return fakeMermaid },
		"mermaid": func(t *testing.T) diagram.Validator { return realHelper(t) },
	} {
		t.Run(name, func(t *testing.T) {
			r, repairs := c35Rig(t, v(t), fenced(quotedFlow))
			_, s := r.open(t, "item-d")
			code, events := r.turn(t, s.Name, "draw the release flow")
			if code != http.StatusOK {
				t.Fatalf("turn = %d", code)
			}
			want := strings.Replace(c35Answer, badFlow, quotedFlow, 1)
			if got := c35End(t, events); got != want {
				t.Fatalf("end = %q, want %q", got, want)
			}
			if len(*repairs) != 1 || !strings.Contains((*repairs)[0], "Diagram #1 (line ") || !strings.Contains((*repairs)[0], badFlow) {
				t.Fatalf("repair turns = %q", *repairs)
			}
			for _, e := range events {
				if e.Text == "hidden" {
					t.Fatal("the repair turn's text was streamed as the answer")
				}
			}
			_, out := uiGet(t, r.base, "/api/v1/discussions/"+s.Name)
			var sum ui.DiscussionSummary
			_ = json.Unmarshal(out, &sum)
			last := ""
			for _, tr := range sum.Turns {
				if tr.Role == "assistant" {
					last = tr.Content
				}
			}
			if last != want {
				t.Fatalf("history shows %q", last)
			}
		})
	}
}

// AC-C35-3: a repair that is still refused is never retried: the reply keeps its block and carries a visible note with
// Mermaid's message.
func TestAC_C35_3_FailedRepairIsMarkedNotLooped(t *testing.T) {
	r, repairs := c35Rig(t, fakeMermaid, fenced(badFlow))
	_, s := r.open(t, "item-d")
	_, events := r.turn(t, s.Name, "draw it")
	got := c35End(t, events)
	if len(*repairs) != 1 || !strings.HasPrefix(got, c35Answer) || !strings.Contains(got, discussion.NoteUnrepaired) ||
		!strings.Contains(got, "Lexical error on line 2") {
		t.Fatalf("repairs %d, end = %q", len(*repairs), got)
	}
}

// AC-C35-4: when the parser is unavailable the turn still ends normally (never blocked), no repair is sent, and the reply
// is marked "could not be validated" with the reason.
func TestAC_C35_4_UnavailableValidatorFailsVisibly(t *testing.T) {
	down := diagram.Func(func(context.Context, []string) ([]diagram.Error, error) {
		return nil, errors.New("the mermaid helper timed out")
	})
	r, repairs := c35Rig(t, down, "")
	_, s := r.open(t, "item-d")
	_, events := r.turn(t, s.Name, "draw it")
	got := c35End(t, events)
	if len(*repairs) != 0 || !strings.HasPrefix(got, c35Answer) || !strings.Contains(got, discussion.NoteUnvalidated) ||
		!strings.Contains(got, "timed out") {
		t.Fatalf("repairs %d, end = %q", len(*repairs), got)
	}
}

// AC-C35-5: the original reply, the factory-initiated repair message and the agent's repair reply are recorded as
// reported entries, and each parse result as an observed entry (rule 14).
func TestAC_C35_5_RepairIsRecorded(t *testing.T) {
	r, _ := c35Rig(t, fakeMermaid, fenced(quotedFlow))
	_, s := r.open(t, "item-d")
	r.turn(t, s.Name, "draw it")
	reported := map[string]string{}
	checks := 0
	for _, e := range c35Entries(t, r, s.Name) {
		if e.Source == transcript.Reported {
			reported[e.Role] = e.Content
		} else if e.Role == discussion.RoleDiagramCheck {
			checks++
		}
	}
	if reported[discussion.RoleOriginal] != c35Answer || !strings.HasPrefix(reported[discussion.RoleRepairRequest], "[factory]") ||
		!strings.Contains(reported[discussion.RoleRepairReply], quotedFlow) || checks != 2 {
		t.Fatalf("reported = %v, observed checks = %d", reported, checks)
	}
}
