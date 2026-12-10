package export

import (
	"strings"
	"testing"
)

func TestDemoteHeadingsNestsWithoutSkippingAndIgnoresFences(t *testing.T) {
	got := demoteHeadings("## A\n```\n# not a heading\n```\n### B", 3)
	if got != "### A\n```\n# not a heading\n```\n#### B" {
		t.Fatalf("got %q", got)
	}
}

func TestCutClosesAnOpenFenceAndStatesTheCut(t *testing.T) {
	got := cut("intro\n```mermaid\ngraph TD\n  A-->B\n  B-->C\n```\n", 30)
	if strings.Count(got, "```")%2 != 0 || !strings.Contains(got, "> **Cut:**") {
		t.Fatalf("got %q", got)
	}
}

func TestAnchorsAreDeduplicated(t *testing.T) {
	seen := map[string]int{}
	if a, b := anchor("Spec (plan)", seen), anchor("Spec (plan)", seen); a != "spec-plan" || b != "spec-plan-1" {
		t.Fatalf("got %q %q", a, b)
	}
}
