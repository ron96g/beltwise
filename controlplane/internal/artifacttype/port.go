// Package artifacttype resolves an ArtifactType definition and validates an artifact's content against its JSON Schema.
//
// An ArtifactType is a definition CRD (a KRM resource applied from the repository's artifacts/*.yaml, like Workflow); its
// spec carries the artifact's format and, optionally, a JSON Schema (draft 2020-12) its content must conform to
// (ADR-0113 §2). The control plane resolves it from the API server through a Resolver port; the concrete adapter
// (K8sResolver) is wired only in the composition root (AGENTS.md rule 3, rule 22).
package artifacttype

import (
	"context"
	"encoding/json"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// ArtifactType is a resolved ArtifactType definition.
type ArtifactType struct {
	// Name is the definition's metadata.name.
	Name string
	// Format is the artifact's format (markdown, json, yaml, git-ref).
	Format string
	// Collection reports whether the artifact is a collection of items.
	Collection bool
	// Description is the type's human-readable purpose. The run job uses it as a one-line description when it delivers
	// an artifact of this type as a stage input (ADR-0118 §4).
	Description string
	// Schema is the type's compiled JSON Schema, or nil when the type declares none (a markdown/yaml type is recorded
	// as-is). When set, an artifact's content must conform to it.
	Schema *Schema
	// RawSchema is the type's JSON Schema document as authored (nil when none). The console reads it to render an
	// artifact human-readably (ADR-0137); it is never used to validate.
	RawSchema json.RawMessage
	// Markdown is the content contract of a markdown type (ADR-0146); nil when none.
	Markdown *factoryv1alpha1.MarkdownContract
	// ExportDesign reports whether the type's artifacts belong to a work item's design export (ADR-0177).
	ExportDesign bool
}

// Resolver resolves an ArtifactType definition by name. Implementation: K8sResolver (reads the ArtifactType CRs).
type Resolver interface {
	Resolve(ctx context.Context, name string) (ArtifactType, error)
}
