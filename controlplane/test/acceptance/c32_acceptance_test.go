package acceptance

// C32 (ADR-0195): the definitions live in the software-factory-manifests repository. The factory holds no definitions
// and never reads that repository; the engine's acceptance tests run against a pinned fixture (testdata/definitions).
// Registry: acceptance/criteria.yaml.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

// definitionDirs are the directories the definitions occupied before C32.
var definitionDirs = []string{"agents", "skills", "workflows", "artifacts", "sources", "repositories", "model-providers",
	"sandbox-profiles", "tool-servers", "knowledge-sources", "approval-policies", "schemas", "dist"}

// AC-C32-1: the factory repository holds no definitions: no definition directory, no generated CRs, no definition
// tooling or catalogs, and CI has no definitions job.
func TestAC_C32_1_FactoryHoldsNoDefinitions(t *testing.T) {
	root := repoRoot(t)
	for _, d := range definitionDirs {
		if _, err := os.Stat(filepath.Join(root, d)); err == nil {
			t.Errorf("%s/ is in the factory repository; definitions live in software-factory-manifests", d)
		}
	}
	for _, f := range []string{"tools/validate.py", "tools/definitions.py", "docs/reference/workflow-catalog.md",
		"docs/reference/agent-catalog.md", "docs/reference/skill-catalog.md"} {
		if _, err := os.Stat(filepath.Join(root, f)); err == nil {
			t.Errorf("%s is in the factory repository", f)
		}
	}
	ci, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ci), "validate.py") || strings.Contains(string(ci), "definitions.py") ||
		strings.Contains(string(ci), "software-factory-manifests") {
		t.Error("CI still validates or checks out the definitions")
	}
}

// AC-C32-2: no factory test reads a definition from outside the repository's test data: no Go or TypeScript test
// reaches the repository root's definition directories or the manifests repository. The guard is a heuristic (a
// textual scan for the relative paths and the repository name); a path built another way would escape it, and
// AC-C32-1 (the directories are gone) is the backstop.
func TestAC_C32_2_TestsReadNoDefinitionsOutsideTestdata(t *testing.T) {
	root := repoRoot(t)
	dirs := strings.Join(definitionDirs, "|")
	escape := regexp.MustCompile(`"\.\.",\s*"\.\.",\s*"\.\.",\s*"(` + dirs + `)"|\.\./\.\./\.\./(` + dirs + `)/|\.\./\.\./(` + dirs + `)/|software-factory-manifests`)
	self := filepath.Join(root, "controlplane", "test", "acceptance", "c32_acceptance_test.go")
	var hits []string
	for _, dir := range []string{"controlplane", "dataplane/test", "ui/test"} {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() && (d.Name() == "node_modules" || d.Name() == "testdata" || d.Name() == "bin") {
				return filepath.SkipDir
			}
			test := strings.HasSuffix(p, "_test.go") || strings.HasSuffix(p, ".test.ts") || strings.HasSuffix(p, ".spec.ts")
			if d.IsDir() || !test || p == self {
				return nil
			}
			raw, _ := os.ReadFile(p)
			for i, line := range strings.Split(string(raw), "\n") {
				if escape.MatchString(line) {
					rel, _ := filepath.Rel(root, p)
					hits = append(hits, rel+":"+itoa(i+1)+": "+strings.TrimSpace(line))
				}
			}
			return nil
		})
	}
	if len(hits) > 0 {
		t.Fatalf("tests read definitions outside their test data:\n%s", strings.Join(hits, "\n"))
	}
	if _, err := os.Stat(filepath.Join(definitionsRoot, "workflows", "factory-plan.yaml")); err != nil {
		t.Fatalf("the definition fixture is missing: %v", err)
	}
}

// AC-C32-3: the definition fixture is a valid snapshot: every fixture file applies to the API server with strict field
// validation, and every fixture workflow compiles.
func TestAC_C32_3_DefinitionFixtureAppliesAndCompiles(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()
	const ns = "c32"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil && !strings.Contains(err.Error(), "already exists") {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(definitionsRoot, "*", "*.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixture files: %v", err)
	}
	applied := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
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
			if err := c.Create(ctx, u, client.FieldValidation(metav1.FieldValidationStrict)); err != nil && !strings.Contains(err.Error(), "already exists") {
				t.Errorf("apply %s %s/%s: %v", f, u.GetKind(), u.GetName(), err)
			}
			applied++
		}
	}
	if applied == 0 {
		t.Fatal("nothing applied")
	}
	workflows, _ := filepath.Glob(filepath.Join(definitionsRoot, "workflows", "*.yaml"))
	for _, f := range workflows {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf factoryv1.Workflow
		if err := yaml.UnmarshalStrict(data, &wf); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if _, err := workflow.Compile(&wf); err != nil {
			t.Errorf("%s does not compile: %v", f, err)
		}
	}
}
