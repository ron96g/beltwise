// Acceptance tests for secretRef as a Kubernetes SecretKeySelector (C8, ADR-0132).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

const secretValue = "s3cr3t-value-never-in-errors"

func secretNamespace(t *testing.T, c client.Client, name string) {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if err := c.Create(context.Background(), ns); err != nil && !apierrors.IsAlreadyExists(err) {
		t.Fatal(err)
	}
}

func createSecret(t *testing.T, c client.Client, ns, name string, data map[string]string) {
	t.Helper()
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}, StringData: data}
	if err := c.Create(context.Background(), s); err != nil {
		t.Fatal(err)
	}
}

func createGitHubSource(t *testing.T, c client.Client, ns, name string, ref *factoryv1.SecretKeySelector) {
	t.Helper()
	src := &factoryv1.Source{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Spec:       factoryv1.SourceSpec{Type: "github", Connection: &factoryv1.SourceConnection{Repo: "o/r", SecretRef: ref}},
	}
	if err := c.Create(context.Background(), src); err != nil {
		t.Fatal(err)
	}
}

// resolveSourceRef goes through the public path: the Source CR → source.K8sResolver → the typed ref.
func resolveSourceRef(t *testing.T, c client.Client, ns, name string) secret.Ref {
	t.Helper()
	src, err := (&source.K8sResolver{Client: c, Namespace: ns}).Resolve(context.Background(), name)
	if err != nil {
		t.Fatal(err)
	}
	return src.Connection.Credential.Static
}

// AC-C8-1: a Source's secretRef {name, key} resolves to data[key] of the Secret in the Source's own namespace.
func TestAC_C8_1_ResolvesNameAndKeyFromReferencingNamespace(t *testing.T) {
	c := definitionClient(t)
	secretNamespace(t, c, "c8-team-a")
	createSecret(t, c, "c8-team-a", "github-token", map[string]string{"token": secretValue, "other": "x"})
	createGitHubSource(t, c, "c8-team-a", "gh", &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"})

	ref := resolveSourceRef(t, c, "c8-team-a", "gh")
	if ref.Namespace != "c8-team-a" || ref.Name != "github-token" || ref.Key != "token" {
		t.Fatalf("ref = %+v", ref)
	}
	got, err := (&secret.K8sResolver{Reader: c}).Secret(context.Background(), ref)
	if err != nil || got != secretValue {
		t.Fatalf("Secret = %q, %v", got, err)
	}
}

// AC-C8-2: a missing key is a clear error naming the Secret and key (never the value), and it does not fall back.
func TestAC_C8_2_MissingKeyErrors(t *testing.T) {
	c := definitionClient(t)
	secretNamespace(t, c, "c8-missing-key")
	createSecret(t, c, "c8-missing-key", "github-token", map[string]string{"other": secretValue})
	createGitHubSource(t, c, "c8-missing-key", "gh", &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"})
	ref := resolveSourceRef(t, c, "c8-missing-key", "gh")

	chain := secret.Chain{Primary: &secret.K8sResolver{Reader: c}, Fallback: secret.Memory{"github-token/token": "fallback"}}
	_, err := chain.Secret(context.Background(), ref)
	if err == nil || !strings.Contains(err.Error(), `no key "token"`) {
		t.Fatalf("err = %v, want a missing-key error", err)
	}
	if strings.Contains(err.Error(), secretValue) || strings.Contains(err.Error(), "fallback") {
		t.Fatalf("error leaks a value or fell back: %v", err)
	}
}

// AC-C8-3: there is no cross-namespace reference: a Secret in another namespace is never read.
func TestAC_C8_3_NoCrossNamespace(t *testing.T) {
	c := definitionClient(t)
	secretNamespace(t, c, "c8-team-x")
	secretNamespace(t, c, "c8-team-y")
	createSecret(t, c, "c8-team-y", "github-token", map[string]string{"token": secretValue})
	createGitHubSource(t, c, "c8-team-x", "gh", &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"})

	ref := resolveSourceRef(t, c, "c8-team-x", "gh")
	_, err := (&secret.K8sResolver{Reader: c}).Secret(context.Background(), ref)
	if !apierrors.IsNotFound(err) {
		t.Fatalf("err = %v, want NotFound (the Secret lives in another namespace)", err)
	}
	// The CRD has no namespace field on the selector: an authored namespace is pruned, never honoured.
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1", "kind": "Source",
		"metadata": map[string]any{"name": "gh-ns", "namespace": "c8-team-x"},
		"spec": map[string]any{"type": "github", "connection": map[string]any{"repo": "o/r",
			"secretRef": map[string]any{"name": "github-token", "key": "token", "namespace": "c8-team-y"}}},
	}}
	if err := c.Create(context.Background(), u); err == nil {
		if ref := resolveSourceRef(t, c, "c8-team-x", "gh-ns"); ref.Namespace != "c8-team-x" {
			t.Fatalf("ref namespace = %q, want the Source's", ref.Namespace)
		}
	}
}

// AC-C8-4: a NotFound Secret falls back to FACTORY_SECRET_<NAME>_<KEY> from the environment or the .env file.
func TestAC_C8_4_EnvAndDotEnvFallback(t *testing.T) {
	c := definitionClient(t)
	secretNamespace(t, c, "c8-fallback")
	createGitHubSource(t, c, "c8-fallback", "gh", &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"})
	createGitHubSource(t, c, "c8-fallback", "jira", &factoryv1.SecretKeySelector{Name: "jira-token", Key: "token"})

	if v := secret.EnvVar(secret.Ref{Name: "github-token", Key: "token"}); v != "FACTORY_SECRET_GITHUB_TOKEN_TOKEN" {
		t.Fatalf("EnvVar = %q", v)
	}
	t.Setenv("FACTORY_SECRET_GITHUB_TOKEN_TOKEN", "from-env")
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("FACTORY_SECRET_JIRA_TOKEN_TOKEN=from-dotenv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := secret.NewEnvResolver(envFile)
	if err != nil {
		t.Fatal(err)
	}
	chain := secret.Chain{Primary: &secret.K8sResolver{Reader: c}, Fallback: env}
	for name, want := range map[string]string{"gh": "from-env", "jira": "from-dotenv"} {
		got, err := chain.Secret(context.Background(), resolveSourceRef(t, c, "c8-fallback", name))
		if err != nil || got != want {
			t.Fatalf("%s: Secret = %q, %v; want %q", name, got, err, want)
		}
	}
	// An absent env file is skipped silently.
	if _, err := secret.NewEnvResolver(filepath.Join(t.TempDir(), "missing.env")); err != nil {
		t.Fatalf("absent env file: %v", err)
	}
}

// AC-C8-5: the .env file never overrides the real process environment.
func TestAC_C8_5_DotEnvNeverOverridesEnvironment(t *testing.T) {
	t.Setenv("FACTORY_SECRET_GITHUB_TOKEN_TOKEN", "real-env")
	envFile := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(envFile, []byte("FACTORY_SECRET_GITHUB_TOKEN_TOKEN=dotenv\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env, err := secret.NewEnvResolver(envFile)
	if err != nil {
		t.Fatal(err)
	}
	got, err := env.Secret(context.Background(), secret.Ref{Name: "github-token", Key: "token"})
	if err != nil || got != "real-env" {
		t.Fatalf("Secret = %q, %v; want the real environment", got, err)
	}
	if os.Getenv("FACTORY_SECRET_GITHUB_TOKEN_TOKEN") != "real-env" {
		t.Fatal("loading the env file changed the process environment")
	}
}

// AC-C8-6: the API server rejects a secretRef without a key (or name) on every kind that has one.
func TestAC_C8_6_CRDRejectsSecretRefWithoutKey(t *testing.T) {
	c := definitionClient(t)
	cases := map[string]map[string]any{
		"Source":        {"type": "github", "connection": map[string]any{"repo": "o/r", "secretRef": map[string]any{"name": "github-token"}}},
		"Repository":    {"git": map[string]any{"url": "https://example.com/r.git", "secretRef": map[string]any{"name": "github-token"}}},
		"ModelProvider": {"type": "openai-compatible", "baseUrl": "https://x", "models": map[string]any{"fast": "m"}, "secretRef": map[string]any{"name": "k"}},
	}
	for kind, spec := range cases {
		for _, ref := range []map[string]any{{"name": "n"}, {"name": "n", "key": ""}, {"key": "token"}} {
			s := deepCopyMap(spec)
			setSecretRef(s, ref)
			u := &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "factory.ai-dlc.io/v1alpha1", "kind": kind,
				"metadata": map[string]any{"name": "c8-nokey-" + strings.ToLower(kind), "namespace": "default"},
				"spec":     s,
			}}
			err := c.Create(context.Background(), u)
			if !apierrors.IsInvalid(err) {
				t.Fatalf("%s with secretRef %v: err = %v, want Invalid", kind, ref, err)
			}
		}
	}
}

func setSecretRef(spec map[string]any, ref map[string]any) {
	for _, k := range []string{"connection", "git"} {
		if sub, ok := spec[k].(map[string]any); ok {
			sub["secretRef"] = ref
			return
		}
	}
	spec["secretRef"] = ref
}

func deepCopyMap(m map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			out[k] = deepCopyMap(sub)
		} else {
			out[k] = v
		}
	}
	return out
}
