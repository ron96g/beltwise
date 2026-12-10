package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifact"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/contentcheck"
	"github.com/ron96g/beltwise/controlplane/internal/diagram"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
)

// PublishArtifactDescriptor is the MCP descriptor of the `publish_artifact` tool (ADR-0119 §3): it is the factory's
// authoritative tool, so the agent is told the type and content it must supply.
func PublishArtifactDescriptor() mcp.Tool {
	return mcp.Tool{
		Name:        "publish_artifact",
		Description: "Publish a typed artifact for this run. The type must be one the run declared as an output; the content is validated against the type's JSON Schema. A refusal or violation is returned so you can repair and call again.",
		InputSchema: json.RawMessage(`{
			"type": "object",
			"properties": {
				"artifactType": {"type": "string", "description": "The declared output artifact type."},
				"content": {"type": "string", "description": "The artifact body."}
			},
			"required": ["artifactType", "content"]
		}`),
	}
}

// ArtifactPublisher records an artifact the agent publishes in-loop through the `publish_artifact` tool (ADR-0113 §3).
// It is the authority: it authorizes the requested type against the run's declared outputs, validates the content
// against the ArtifactType's JSON Schema, records the Artifact owned by the item, and returns structured feedback the
// agent repairs from — it never fails the whole run, and it records nothing on a refusal, violation or duplicate.
type ArtifactPublisher struct {
	Client    client.Client
	Types     artifacttype.Resolver
	Namespace string
	// Validators check a type's content against the item before it is recorded (ADR-0147: a units-of-work manifest and
	// a validation plan against the item's declared readiness checks). Optional; registered per type in cmd (rule 4).
	Validators map[string]ArtifactValidator
	// Enrichers write observed facts into a type's accepted content before it is recorded (ADR-0188 §2: a judge's
	// raisedBy families). Optional; registered per type in cmd (rule 4).
	Enrichers map[string]ArtifactEnricher
	// Diagrams parses every ```mermaid block of a markdown artifact with Mermaid's own parser (ADR-0160). Nil skips the
	// parse (tests); the composition root always wires it. Its error is an infrastructure fault: publish fails closed.
	Diagrams diagram.Validator
}

// ArtifactValidator validates an artifact's content in the context of its item and run. Violations are a repair error.
type ArtifactValidator interface {
	Validate(ctx context.Context, item *factoryv1alpha1.WorkItem, run *factoryv1alpha1.AgentRun, typ, content string) ([]string, map[string]any, error)
}

// ArtifactEnricher rewrites accepted content with facts only the control plane observes; it never adds violations.
type ArtifactEnricher interface {
	Enrich(ctx context.Context, item *factoryv1alpha1.WorkItem, run *factoryv1alpha1.AgentRun, typ, content string) (string, error)
}

// Tool returns the `publish_artifact` tool. Its input is `{ artifactType, content }`; the format comes from the type.
func (p *ArtifactPublisher) Tool() Tool {
	return func(ctx context.Context, run string, args json.RawMessage) (any, error) {
		var in struct {
			ArtifactType string `json:"artifactType"`
			Content      string `json:"content"`
		}
		if err := json.Unmarshal(args, &in); err != nil {
			return nil, fmt.Errorf("invalid arguments: %w", err)
		}
		if in.ArtifactType == "" {
			return nil, fmt.Errorf("artifactType is required")
		}

		var agentRun factoryv1alpha1.AgentRun
		if err := p.Client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: run}, &agentRun); err != nil {
			return nil, fmt.Errorf("locate run %q: %w", run, err)
		}

		// Authorize: the agent may only publish a type the stage declared as an output (ADR-0113 §3). A refusal names
		// the declared outputs and records nothing.
		if !artifact.DeclaredOutput(agentRun.Spec.Outputs, in.ArtifactType) {
			return map[string]any{
				"accepted": false,
				"reason":   fmt.Sprintf("artifact type %q is not one of the run's declared outputs", in.ArtifactType),
				"outputs":  agentRun.Spec.Outputs,
			}, nil
		}

		typ, err := p.Types.Resolve(ctx, in.ArtifactType)
		if err != nil {
			return nil, err
		}

		// Validate the content against the type's JSON Schema (a json type's schema is authoritative). A violation is
		// a structured error the agent repairs from; nothing is recorded. The type is the source of truth for the format.
		if typ.Schema != nil && factoryv1alpha1.ArtifactFormat(typ.Format) == factoryv1alpha1.ArtifactJSON {
			violations, err := typ.Schema.ValidateContent(in.Content)
			if err != nil {
				return nil, err
			}
			if len(violations) > 0 {
				return map[string]any{"accepted": false, "violations": violations}, nil
			}
		}

		// Every Mermaid diagram of a markdown artifact must parse with the console's Mermaid (ADR-0160), contract or not.
		if factoryv1alpha1.ArtifactFormat(typ.Format) == factoryv1alpha1.ArtifactMarkdown && p.Diagrams != nil {
			if violations, err := p.parseDiagrams(ctx, in.Content); err != nil {
				return nil, fmt.Errorf("%w; nothing was recorded — call publish_artifact again later", err)
			} else if len(violations) > 0 {
				return map[string]any{"accepted": false, "violations": violations,
					"repair": "fix each named Mermaid diagram so Mermaid parses it — quote node and edge labels that contain punctuation, e.g. A -. \"label\" .-> B or A[\"text (x)\"] — and call publish_artifact again"}, nil
			}
		}

		// A JSON artifact's Markdown string fields render through the same Markdown view (a pr-description's how,
		// ADR-0166), so their Mermaid diagrams must parse too — each field on its own, named by its JSON pointer.
		if factoryv1alpha1.ArtifactFormat(typ.Format) == factoryv1alpha1.ArtifactJSON && p.Diagrams != nil {
			var violations []contentcheck.Violation
			for _, f := range jsonStrings(in.Content) {
				vs, err := p.parseDiagrams(ctx, f.text)
				if err != nil {
					return nil, fmt.Errorf("%w; nothing was recorded — call publish_artifact again later", err)
				}
				for _, v := range vs {
					v.Field = f.pointer
					v.Message = f.pointer + ": " + v.Message
					violations = append(violations, v)
				}
			}
			if len(violations) > 0 {
				return map[string]any{"accepted": false, "violations": violations,
					"repair": "fix each named Mermaid diagram in the named JSON field so Mermaid parses it — quote labels that contain punctuation — and call publish_artifact again"}, nil
			}
		}

		// A markdown type's content contract (ADR-0146): required diagrams and sections, as a repair error.
		if factoryv1alpha1.ArtifactFormat(typ.Format) == factoryv1alpha1.ArtifactMarkdown && typ.Markdown != nil {
			if violations := contentcheck.Run(in.Content, typ.Markdown); len(violations) > 0 {
				return map[string]any{"accepted": false, "violations": violations,
					"repair": "add the missing parts (Mermaid diagrams go in ```mermaid fenced blocks) and call publish_artifact again"}, nil
			}
		}

		// A duplicate (the same run already published this type) is reported, and nothing new is created.
		name := artifact.Name(agentRun.Name, in.ArtifactType)
		var existing factoryv1alpha1.Artifact
		err = p.Client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: name}, &existing)
		if err == nil {
			return map[string]any{"accepted": false, "duplicate": true, "name": existing.Name}, nil
		}
		if !apierrors.IsNotFound(err) {
			return nil, err
		}

		var item factoryv1alpha1.WorkItem
		if err := p.Client.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: agentRun.Spec.WorkItemRef.Name}, &item); err != nil {
			return nil, fmt.Errorf("locate the run's item %q: %w", agentRun.Spec.WorkItemRef.Name, err)
		}
		if v := p.Validators[in.ArtifactType]; v != nil {
			violations, details, err := v.Validate(ctx, &item, &agentRun, in.ArtifactType, in.Content)
			if err != nil {
				return nil, err
			}
			if len(violations) > 0 {
				out := map[string]any{"accepted": false, "violations": violations,
					"repair": "fix the named problems (name only declared readiness checks, or make the obligation manual: {reviewFocus, review}) and call publish_artifact again"}
				for k, val := range details {
					out[k] = val
				}
				return out, nil
			}
		}
		if e := p.Enrichers[in.ArtifactType]; e != nil {
			if in.Content, err = e.Enrich(ctx, &item, &agentRun, in.ArtifactType, in.Content); err != nil {
				return nil, err
			}
		}
		recorded, err := artifact.Record(ctx, p.Client, &item, &agentRun, in.ArtifactType, in.Content)
		if err != nil {
			return nil, err
		}
		return map[string]any{"accepted": true, "name": recorded}, nil
	}
}

// parseDiagrams returns a violation per ```mermaid block Mermaid refuses; an error is an infrastructure fault.
func (p *ArtifactPublisher) parseDiagrams(ctx context.Context, content string) ([]contentcheck.Violation, error) {
	ds := contentcheck.Diagrams(content)
	if len(ds) == 0 {
		return nil, nil
	}
	bodies := make([]string, len(ds))
	for i, d := range ds {
		bodies[i] = d.Body
	}
	errs := diagram.Oversized(bodies)
	if len(errs) == 0 {
		var err error
		if errs, err = p.Diagrams.Validate(ctx, bodies); err != nil {
			return nil, err
		}
	}
	out := make([]contentcheck.Violation, 0, len(errs))
	for _, e := range errs {
		msg := fmt.Sprintf("mermaid diagram #%d", e.Diagram)
		if e.Line > 0 {
			msg += fmt.Sprintf(" (line %d)", e.Line)
		}
		v := contentcheck.Violation{Check: "mermaid-parse", Message: msg + ": " + e.Message, Diagram: e.Diagram, Line: e.Line}
		if e.Line > 0 && e.Diagram >= 1 && e.Diagram <= len(ds) {
			v.FieldLine = ds[e.Diagram-1].StartLine + e.Line - 1
		}
		out = append(out, v)
	}
	return out, nil
}

// jsonString is one string value of a JSON document and its JSON pointer.
type jsonString struct{ pointer, text string }

// jsonStrings lists the string values of a JSON document that contain a Mermaid fence, in a stable order.
func jsonStrings(content string) []jsonString {
	var doc any
	if json.Unmarshal([]byte(content), &doc) != nil {
		return nil
	}
	var out []jsonString
	esc := strings.NewReplacer("~", "~0", "/", "~1")
	var walk func(ptr string, v any)
	walk = func(ptr string, v any) {
		switch x := v.(type) {
		case string:
			if strings.Contains(x, "```mermaid") {
				out = append(out, jsonString{pointer: ptr, text: x})
			}
		case []any:
			for i, e := range x {
				walk(fmt.Sprintf("%s/%d", ptr, i), e)
			}
		case map[string]any:
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(ptr+"/"+esc.Replace(k), x[k])
			}
		}
	}
	walk("", doc)
	return out
}

// ValidatorChain runs every validator for one type and returns all their violations as one repair error, so the agent
// repairs everything in one round; details are merged (a later validator's key wins).
type ValidatorChain []ArtifactValidator

// Validate implements ArtifactValidator.
func (c ValidatorChain) Validate(ctx context.Context, item *factoryv1alpha1.WorkItem, run *factoryv1alpha1.AgentRun, typ, content string) ([]string, map[string]any, error) {
	var violations []string
	var details map[string]any
	for _, v := range c {
		vs, d, err := v.Validate(ctx, item, run, typ, content)
		if err != nil {
			return nil, nil, err
		}
		if len(vs) == 0 {
			continue
		}
		violations = append(violations, vs...)
		for k, val := range d {
			if details == nil {
				details = map[string]any{}
			}
			if prev, ok := details[k].(string); ok && k == "repair" {
				if s, ok := val.(string); ok && s != prev {
					val = prev + "; " + s
				}
			}
			details[k] = val
		}
	}
	return violations, details, nil
}
