package acceptance

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// AC-OSS1-2: the public quickstart applies strictly and compiles without the private installation manifests.
func TestAC_OSS1_2_PublicQuickstartAppliesAndCompiles(t *testing.T) {
	root := repoRoot(t)
	exampleRoot := filepath.Join(root, "examples", "quickstart")
	c := definitionClient(t)
	ctx := context.Background()
	const ns = "oss1"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil && !strings.Contains(err.Error(), "already exists") {
		t.Fatal(err)
	}

	files, err := filepath.Glob(filepath.Join(exampleRoot, "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no public examples: %v", err)
	}
	applied := 0
	for _, f := range files {
		base := filepath.Base(f)
		if base == "kustomization.yaml" || base == "workitem.yaml" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("ron96g/software-factory-v2")) {
			t.Errorf("%s contains the old repository configuration", f)
		}
		dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
		for {
			obj := map[string]any{}
			if err := dec.Decode(&obj); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				t.Fatalf("decode %s: %v", f, err)
			}
			if len(obj) == 0 {
				continue
			}
			u := &unstructured.Unstructured{Object: obj}
			u.SetNamespace(ns)
			if err := c.Create(ctx, u, client.FieldValidation(metav1.FieldValidationStrict)); err != nil {
				t.Errorf("strict apply %s %s/%s: %v", f, u.GetKind(), u.GetName(), err)
			}
			applied++
		}
	}
	if applied < 8 {
		t.Fatalf("only %d quickstart resources applied; want the complete example set", applied)
	}

	data, err := os.ReadFile(filepath.Join(exampleRoot, "workflow.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf factoryv1.Workflow
	if err := yaml.UnmarshalStrict(data, &wf); err != nil {
		t.Fatal(err)
	}
	if _, err := workflow.Compile(&wf); err != nil {
		t.Fatalf("public guided-review workflow does not compile: %v", err)
	}
}
