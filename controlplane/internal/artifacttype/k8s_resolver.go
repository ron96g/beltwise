package artifacttype

import (
	"context"
	"encoding/json"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// K8sResolver resolves ArtifactType definitions from the API server (the definition CRD, ADR-0113 §2, AGENTS.md rule 22).
// It reads the `ArtifactType` resources and compiles each type's JSON Schema when it resolves it. It is the only
// ArtifactType resolver wired into the control plane; a file-backed loader is not an acceptable seam for a kind.
type K8sResolver struct {
	Client client.Client
	// Namespace the ArtifactType resources live in; empty means "default" (the factory runs single-namespace for now).
	Namespace string
}

// Resolve reads the named ArtifactType and compiles its schema.
func (r *K8sResolver) Resolve(ctx context.Context, name string) (ArtifactType, error) {
	ns := r.Namespace
	if ns == "" {
		ns = "default"
	}
	var at factoryv1.ArtifactType
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &at); err != nil {
		return ArtifactType{}, fmt.Errorf("resolve artifact type %q: %w", name, err)
	}
	return fromResource(&at)
}

// fromResource projects an ArtifactType resource to the resolver's value, compiling its JSON Schema when it declares one.
func fromResource(at *factoryv1.ArtifactType) (ArtifactType, error) {
	t := ArtifactType{Name: at.Name, Format: at.Spec.Format, Collection: at.Spec.Collection, Description: at.Spec.Description, Markdown: at.Spec.Markdown}
	t.ExportDesign = at.Spec.Export != nil && at.Spec.Export.Design
	if at.Spec.Schema == nil || len(at.Spec.Schema.JSONSchema.Raw) == 0 {
		return t, nil
	}
	var doc map[string]any
	if err := json.Unmarshal(at.Spec.Schema.JSONSchema.Raw, &doc); err != nil {
		return ArtifactType{}, fmt.Errorf("artifact type %q: decode schema: %w", at.Name, err)
	}
	schema, err := CompileSchema(at.Spec.Schema.Version, doc)
	if err != nil {
		return ArtifactType{}, fmt.Errorf("artifact type %q: %w", at.Name, err)
	}
	t.Schema = schema
	t.RawSchema = append(json.RawMessage(nil), at.Spec.Schema.JSONSchema.Raw...)
	return t, nil
}
