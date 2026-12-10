package discussion

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/contentcheck"
	"github.com/ron96g/beltwise/controlplane/internal/diagram"
)

// Roles the diagram check records (ADR-0208). The original answer and the repair exchange are reported (what the
// runtime said, and the factory's message to it); the validation results are observed (the factory's own parse).
const (
	RoleOriginal      = "assistant-original" // the answer before the repair, kept verbatim
	RoleRepairRequest = "factory-repair"     // the factory-initiated repair turn's message
	RoleRepairReply   = "repair-reply"       // the agent's answer to the repair turn
	RoleDiagramCheck  = "diagram-check"      // observed: the parse result (JSON)
)

// DiagramCheck is one recorded parse of an answer's diagrams.
type DiagramCheck struct {
	Phase  string          `json:"phase"` // answer | repair
	Count  int             `json:"count"`
	Errors []diagram.Error `json:"errors,omitempty"`
	// Unavailable is the parser's infrastructure fault (unavailable, timed out, input over the bounds).
	Unavailable string `json:"unavailable,omitempty"`
}

func (c DiagramCheck) json() string {
	b, _ := json.Marshal(c)
	return string(b)
}

// checkDiagrams parses the answer's mermaid blocks. A non-empty unavailable is a fault, never a verdict.
func checkDiagrams(ctx context.Context, v diagram.Validator, ds []contentcheck.Diagram) ([]diagram.Error, string) {
	bodies := make([]string, len(ds))
	for i, d := range ds {
		bodies[i] = d.Body
	}
	if over := diagram.Oversized(bodies); len(over) > 0 {
		return nil, over[0].Message
	}
	errs, err := v.Validate(ctx, bodies)
	if err != nil {
		return nil, err.Error()
	}
	return errs, ""
}

// RepairMessage is the fixed factory message of the one repair turn: each refused diagram with Mermaid's message and
// line, asking for the corrected diagrams only, in order.
func RepairMessage(ds []contentcheck.Diagram, errs []diagram.Error) string {
	var b strings.Builder
	b.WriteString("[factory] Mermaid could not parse ")
	if len(errs) == 1 {
		b.WriteString("a diagram in your last answer.")
	} else {
		fmt.Fprintf(&b, "%d diagrams in your last answer.", len(errs))
	}
	b.WriteString(" Reply with ONLY the corrected diagram(s), one ```mermaid block each, in this order, and nothing else." +
		" Quote labels that contain punctuation.\n")
	for i, e := range errs {
		fmt.Fprintf(&b, "\n%d. Diagram #%d", i+1, e.Diagram)
		if e.Line > 0 {
			fmt.Fprintf(&b, " (line %d)", e.Line)
		}
		b.WriteString(": " + e.Message + "\n")
		if e.Diagram >= 1 && e.Diagram <= len(ds) {
			b.WriteString("```mermaid\n" + ds[e.Diagram-1].Body + "\n```\n")
		}
	}
	return b.String()
}

// NoteUnvalidated and NoteUnrepaired begin the visible note appended to an answer whose diagrams are not known good.
const (
	NoteUnvalidated = "Diagram could not be validated"
	NoteUnrepaired  = "Diagram could not be repaired"
)

func note(kind string, lines []string) string {
	return "\n\n> **⚠ " + kind + ".** " + strings.Join(lines, " ") + "\n"
}

func describe(e diagram.Error) string {
	s := fmt.Sprintf("Diagram #%d", e.Diagram)
	if e.Line > 0 {
		s += fmt.Sprintf(" (line %d)", e.Line)
	}
	return s + ": " + strings.ReplaceAll(e.Message, "\n", " ")
}

// replaceBodies swaps the bodies of the given diagrams (1-based) in the content.
func replaceBodies(content string, ds []contentcheck.Diagram, fixed map[int]string) string {
	var b strings.Builder
	at := 0
	for i, d := range ds {
		body, ok := fixed[i+1]
		if !ok {
			continue
		}
		b.WriteString(content[at:d.BodyStart])
		b.WriteString(body)
		at = d.BodyEnd
	}
	b.WriteString(content[at:])
	return b.String()
}

// ApplyRepair folds a repair reply into the answer: each corrected diagram that now parses replaces its broken block;
// what stays broken is named in a visible note. reparse checks the corrected bodies (nil errs = all parse).
func ApplyRepair(answer string, ds []contentcheck.Diagram, broken []diagram.Error, repaired []string,
	reparse []diagram.Error, unavailable string) string {
	fixed := map[int]string{}
	var still []string
	if unavailable != "" {
		for _, e := range broken {
			still = append(still, describe(e))
		}
		return answer + note(NoteUnvalidated, append([]string{"The repaired diagram could not be checked: " + unavailable + "."}, still...))
	}
	bad := map[int]diagram.Error{}
	for _, e := range reparse {
		bad[e.Diagram] = e
	}
	for i, e := range broken {
		if i >= len(repaired) {
			still = append(still, describe(e)+" (no corrected diagram was sent)")
			continue
		}
		if re, ok := bad[i+1]; ok {
			re.Diagram = e.Diagram
			still = append(still, describe(re))
			continue
		}
		fixed[e.Diagram] = repaired[i]
	}
	out := replaceBodies(answer, ds, fixed)
	if len(still) > 0 {
		out += note(NoteUnrepaired, still)
	}
	return out
}
