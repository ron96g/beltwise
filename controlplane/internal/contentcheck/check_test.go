package contentcheck

import (
	"strings"
	"testing"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

var contract = &factoryv1alpha1.MarkdownContract{
	Diagrams: []factoryv1alpha1.DiagramRequirement{
		{Purpose: "the domain", Types: []string{"classDiagram", "erDiagram"}},
		{Purpose: "the flow", Types: []string{"sequenceDiagram", "flowchart"}},
	},
	RequiredSections: []string{"Glossary"},
}

const good = "# Model\n\n```mermaid\nclassDiagram\n  class Order {\n    +id\n  }\n  Order --> Line\n```\n\n" +
	"```mermaid\nsequenceDiagram\n  A->>B: call\n```\n\n## Glossary\n- Order"

func TestContentCheck(t *testing.T) {
	if v := Run(good, contract); len(v) != 0 {
		t.Fatalf("good content: %+v", v)
	}
	if v := Run("# Model\n## Glossary", contract); len(v) != 2 || !strings.Contains(v[0].Message, "the domain") {
		t.Fatalf("missing diagrams: %+v", v)
	}
	// One diagram cannot satisfy two requirements.
	if v := Run("```mermaid\nclassDiagram\n  A --> B\n```\n## Glossary", contract); len(v) != 1 || !strings.Contains(v[0].Message, "the flow") {
		t.Fatalf("one diagram: %+v", v)
	}
	for name, bad := range map[string]string{
		"unknown type":  "```mermaid\nclasDiagram\n  A --> B\n```",
		"empty":         "```mermaid\n\n```",
		"no statements": "```mermaid\nsequenceDiagram\n```",
		"unbalanced":    "```mermaid\nclassDiagram\n  class A {\n    +x\n```",
	} {
		v := Run(bad+"\n"+good, contract)
		if len(v) == 0 || !strings.Contains(v[0].Message, "invalid mermaid diagram #1") {
			t.Errorf("%s: %+v", name, v)
		}
	}
	if Run("anything", nil) != nil {
		t.Fatal("no contract must mean no violations")
	}
	if r := Requirements(contract); len(r) != 3 || !strings.Contains(r[0], "```mermaid diagram of the domain") {
		t.Fatalf("requirements = %v", r)
	}
}
