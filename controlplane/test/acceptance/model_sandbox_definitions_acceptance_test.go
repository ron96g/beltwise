// Acceptance test for the authored ModelProvider and SandboxProfile definitions applying as CRs (C2, ADR-0116 §1).
// Registry: acceptance/criteria.yaml (ADR-0100, AGENTS.md rule 22).
package acceptance

import (
	"context"
	"path/filepath"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
)

// AC-C2-5: the authored model-providers/*.yaml and sandbox-profiles/*.yaml apply as CRs (strong typing; an unknown
// field is rejected).
func TestAC_C2_5_ModelAndSandboxDefinitionsApplyAsCRs(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()

	applyDefinitionFile(t, c, filepath.Join(definitionsRoot, "model-providers", "providers.yaml"))
	applyDefinitionFile(t, c, filepath.Join(definitionsRoot, "sandbox-profiles", "profiles.yaml"))

	// Every declared ModelProvider field round-trips (a typed field is never pruned).
	or := getUnstructured(t, c, "ModelProvider", "openrouter")
	if typ, found, _ := unstructured.NestedString(or.Object, "spec", "type"); !found || typ != "openai-compatible" {
		t.Fatalf("spec.type pruned: %v", or.Object["spec"])
	}
	if base, found, _ := unstructured.NestedString(or.Object, "spec", "baseUrl"); !found || base == "" {
		t.Fatalf("spec.baseUrl pruned: %v", or.Object["spec"])
	}
	if ref, found, _ := unstructured.NestedString(or.Object, "spec", "secretRef", "name"); !found || ref == "" {
		t.Fatalf("spec.secretRef.name pruned: %v", or.Object["spec"])
	}
	if model, found, _ := unstructured.NestedString(or.Object, "spec", "models", "fast"); !found || model != "google/gemini-3.8-flash" {
		t.Fatalf("spec.models.fast pruned: %v", or.Object["spec"])
	}
	if def, found, _ := unstructured.NestedBool(or.Object, "spec", "default"); !found || !def {
		t.Fatalf("spec.default pruned: %v", or.Object["spec"])
	}

	// Every declared SandboxProfile field round-trips, including the per-vendor tools[].via.with payload.
	gb := getUnstructured(t, c, "SandboxProfile", "go-build")
	if img, found, _ := unstructured.NestedString(gb.Object, "spec", "image"); !found || img == "" {
		t.Fatalf("spec.image pruned: %v", gb.Object["spec"])
	}
	if tc, found, _ := unstructured.NestedString(gb.Object, "spec", "env", "GOTOOLCHAIN"); !found || tc == "" {
		t.Fatalf("spec.env pruned: %v", gb.Object["spec"])
	}
	if iso, found, _ := unstructured.NestedString(gb.Object, "spec", "isolation", "class"); !found || iso != "gvisor" {
		t.Fatalf("spec.isolation pruned: %v", gb.Object["spec"])
	}
	if allow, found, _ := unstructured.NestedStringSlice(gb.Object, "spec", "network", "allow"); !found || len(allow) == 0 {
		t.Fatalf("spec.network.allow pruned: %v", gb.Object["spec"])
	}
	if ws, found, _ := unstructured.NestedString(gb.Object, "spec", "filesystem", "workspace"); !found || ws == "" {
		t.Fatalf("spec.filesystem pruned: %v", gb.Object["spec"])
	}
	if timeout, found, _ := unstructured.NestedString(gb.Object, "spec", "resources", "timeout"); !found || timeout == "" {
		t.Fatalf("spec.resources.timeout pruned: %v", gb.Object["spec"])
	}
	tools, found, _ := unstructured.NestedSlice(gb.Object, "spec", "tools")
	if !found || len(tools) == 0 {
		t.Fatalf("spec.tools pruned: %v", gb.Object["spec"])
	}
	tool0, ok := tools[0].(map[string]any)
	if !ok {
		t.Fatalf("spec.tools[0] is not an object: %v", tools[0])
	}
	via, ok := tool0["via"].(map[string]any)
	if !ok || via["type"] != "goInstall" {
		t.Fatalf("spec.tools[0].via.type pruned: %v", tool0)
	}
	// The per-vendor `via.with` payload stays open: the provisioner's field survives (ADR-0116 §1).
	with, ok := via["with"].(map[string]any)
	if !ok || with["module"] != "gotest.tools/gotestsum@v1.13.0" {
		t.Fatalf("spec.tools[0].via.with pruned: %v", via)
	}

	// An unknown ModelProvider spec field is rejected: the schema is the contract (strong typing).
	bogusProvider := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1",
		"kind":       "ModelProvider",
		"metadata":   map[string]any{"name": "bogus-provider", "namespace": "default"},
		"spec":       map[string]any{"type": "openai-compatible", "models": map[string]any{"fast": "x"}, "bogus": true},
	}}
	if err := c.Create(ctx, bogusProvider, client.FieldValidation(metav1.FieldValidationStrict)); err == nil {
		t.Fatal("a ModelProvider with an unknown spec field should be rejected (strong typing)")
	}

	// An unknown SandboxProfile spec field is rejected too.
	bogusProfile := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1",
		"kind":       "SandboxProfile",
		"metadata":   map[string]any{"name": "bogus-profile", "namespace": "default"},
		"spec":       map[string]any{"image": "x", "bogus": true},
	}}
	if err := c.Create(ctx, bogusProfile, client.FieldValidation(metav1.FieldValidationStrict)); err == nil {
		t.Fatal("a SandboxProfile with an unknown spec field should be rejected (strong typing)")
	}

	// The authored definitions resolve from the applied CRs through the Kubernetes-backed resolvers.
	provider, err := (&modelprovider.K8sResolver{Client: c, Namespace: "default"}).Resolve(ctx, "openrouter")
	if err != nil {
		t.Fatalf("resolve model provider: %v", err)
	}
	if provider.Type != "openai-compatible" || provider.Models["fast"] != "google/gemini-3.8-flash" || !provider.Default {
		t.Fatalf("resolved provider = %+v", provider)
	}
	profile, err := (&sandboxprofile.K8sResolver{Client: c, Namespace: "default"}).Resolve(ctx, "go-build")
	if err != nil {
		t.Fatalf("resolve sandbox profile: %v", err)
	}
	if profile.Image == "" || profile.Env["GOTOOLCHAIN"] == "" || profile.Isolation.Class != "gvisor" || len(profile.Tools) == 0 {
		t.Fatalf("resolved profile = %+v", profile)
	}
}
