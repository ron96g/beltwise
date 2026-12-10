package artifacttype

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Schema is a compiled JSON Schema (draft 2020-12) an ArtifactType declares. It validates a JSON document — the decoded
// content of a `json` artifact — against the type's contract (ADR-0113 §3).
type Schema struct {
	// Version is the schema's version string (ArtifactType.spec.schema.version).
	Version string

	raw      json.RawMessage
	compiled *jsonschema.Schema
}

// CompileSchema compiles a JSON Schema document decoded from YAML/JSON (ArtifactType.spec.schema.jsonSchema).
func CompileSchema(version string, doc map[string]any) (*Schema, error) {
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("encode schema: %w", err)
	}
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode schema: %w", err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("schema.json", parsed); err != nil {
		return nil, fmt.Errorf("add schema resource: %w", err)
	}
	compiled, err := compiler.Compile("schema.json")
	if err != nil {
		return nil, fmt.Errorf("compile schema: %w", err)
	}
	return &Schema{Version: version, raw: raw, compiled: compiled}, nil
}

// Raw returns the schema document as JSON, so the control plane can deliver it to the agent (ADR-0113 §5).
func (s *Schema) Raw() json.RawMessage { return s.raw }

// ValidateJSON checks that content is valid JSON and conforms to the schema. It returns a clear error a run can be
// failed with, so a model cannot advance on malformed output (ADR-0113 §3).
func (s *Schema) ValidateJSON(content string) error {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(content))
	if err != nil {
		return fmt.Errorf("content is not valid JSON: %w", err)
	}
	if err := s.compiled.Validate(doc); err != nil {
		return fmt.Errorf("content does not conform to its schema: %w", err)
	}
	return nil
}

// Violation is one JSON Schema violation: the instance path (a JSON pointer) and a message, so an agent can repair it.
type Violation struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// ValidateContent returns the schema violations of content (nil when it conforms). The paths and messages are the
// structured feedback the agent repairs from when it publishes an artifact (ADR-0113 §3).
func (s *Schema) ValidateContent(content string) ([]Violation, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(content))
	if err != nil {
		return []Violation{{Message: "content is not valid JSON: " + err.Error()}}, nil
	}
	if err := s.compiled.Validate(doc); err != nil {
		var ve *jsonschema.ValidationError
		if errors.As(err, &ve) {
			return collectViolations(ve), nil
		}
		return []Violation{{Message: err.Error()}}, nil
	}
	return nil, nil
}

// collectViolations flattens a ValidationError tree into leaf violations with their instance paths.
func collectViolations(ve *jsonschema.ValidationError) []Violation {
	if len(ve.Causes) == 0 {
		return []Violation{{Path: "/" + strings.Join(ve.InstanceLocation, "/"), Message: ve.Error()}}
	}
	var out []Violation
	for _, c := range ve.Causes {
		out = append(out, collectViolations(c)...)
	}
	return out
}
