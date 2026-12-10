package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// k1Object creates one labelled pod, Secret or ConfigMap in the run namespace as the backend would.
func k1Object(t *testing.T, c client.Client, ns string, obj client.Object, labels, annotations map[string]string) {
	t.Helper()
	l := map[string]string{backend.LabelManagedBy: "software-factory"}
	for k, v := range labels {
		l[k] = v
	}
	obj.SetNamespace(ns)
	obj.SetLabels(l)
	obj.SetAnnotations(annotations)
	if p, ok := obj.(*corev1.Pod); ok {
		p.Spec = corev1.PodSpec{Containers: []corev1.Container{{Name: "c", Image: "x"}}}
	}
	if err := c.Create(context.Background(), obj); err != nil {
		t.Fatal(err)
	}
}

// AC-K1-35: the orphan reaper sweeps the run namespace: a runner, check or discussion pod — with its Secret and
// ConfigMap — whose AgentRun, CheckRun or Discussion no longer exists (or is another one of the same name, by UID) is
// deleted, and so is a discussion host pod that is no longer running; everything else whose owner exists is kept, and
// so is anything whose owner cannot be told or that was just created.
func TestAC_K1_35_ReaperRemovesOnlyOrphans(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	ctx := context.Background()
	live := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "k1-reap-live", Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "s", Step: "s"}}
	check := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "k1-reap-check", Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo"}, Check: "build", Commit: "abc"}}
	disc := &factoryv1.Discussion{ObjectMeta: metav1.ObjectMeta{Name: "k1-reap-disc", Namespace: "default"}, Spec: factoryv1.DiscussionSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "discussion"}}}
	for _, o := range []client.Object{live, check, disc} {
		if err := c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	run := func(name, uid string) (map[string]string, map[string]string) {
		return map[string]string{backend.LabelRun: name, backend.LabelRunUID: uid, backend.LabelNamespace: "default"},
			map[string]string{backend.AnnotationRun: name}
	}
	keep := map[string]client.Object{}
	gone := map[string]client.Object{}
	l, a := run("k1-reap-live", string(live.UID))
	keep["live-runner"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "live-runner"}}
	k1Object(t, c, ns, keep["live-runner"], l, a)
	keep["live-token"] = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "live-token"}}
	k1Object(t, c, ns, keep["live-token"], l, a)
	l, a = run("k1-reap-gone", "uid-of-a-deleted-run")
	gone["gone-runner"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "gone-runner"}}
	k1Object(t, c, ns, gone["gone-runner"], l, a)
	gone["gone-token"] = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "gone-token"}}
	k1Object(t, c, ns, gone["gone-token"], l, a)
	gone["gone-job"] = &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "gone-job"}}
	k1Object(t, c, ns, gone["gone-job"], l, a)
	// The same name, another AgentRun (re-created): the old one's pod is an orphan.
	l, a = run("k1-reap-live", "uid-of-the-previous-run")
	gone["stale-runner"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "stale-runner"}}
	k1Object(t, c, ns, gone["stale-runner"], l, a)

	checkLabels := func(name, uid string) map[string]string {
		return map[string]string{"factory.ai-dlc.io/check": name, "factory.ai-dlc.io/check-uid": uid, backend.LabelNamespace: "default"}
	}
	keep["check-pod"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "check-pod"}}
	k1Object(t, c, ns, keep["check-pod"], checkLabels("k1-reap-check", string(check.UID)), map[string]string{backend.AnnotationRun: "k1-reap-check"})
	gone["orphan-check"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "orphan-check"}}
	k1Object(t, c, ns, gone["orphan-check"], checkLabels("k1-reap-nocheck", "u2"), map[string]string{backend.AnnotationRun: "k1-reap-nocheck"})

	discLabels := map[string]string{"factory.ai-dlc.io/component": "discussion", backend.LabelNamespace: "default"}
	keep["disc-pod"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "disc-pod"}}
	k1Object(t, c, ns, keep["disc-pod"], discLabels, map[string]string{backend.AnnotationDiscussion: "default/k1-reap-disc"})
	gone["orphan-disc"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "orphan-disc"}}
	k1Object(t, c, ns, gone["orphan-disc"], discLabels, map[string]string{backend.AnnotationDiscussion: "default/k1-reap-nodisc"})
	gone["orphan-disc-token"] = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "orphan-disc-token"}}
	k1Object(t, c, ns, gone["orphan-disc-token"], discLabels, map[string]string{backend.AnnotationDiscussion: "default/k1-reap-nodisc"})

	// A live Discussion's host pod that is no longer running is reaped too (its host never comes back), with its Secret.
	ended := &factoryv1.Discussion{ObjectMeta: metav1.ObjectMeta{Name: "k1-reap-ended", Namespace: "default"}, Spec: factoryv1.DiscussionSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "discussion"}}}
	if err := c.Create(ctx, ended); err != nil {
		t.Fatal(err)
	}
	endedPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "ended-disc"}}
	k1Object(t, c, ns, endedPod, discLabels, map[string]string{backend.AnnotationDiscussion: "default/k1-reap-ended"})
	endedPod.Status.Phase = corev1.PodFailed
	if err := c.Status().Update(ctx, endedPod); err != nil {
		t.Fatal(err)
	}
	gone["ended-disc"] = endedPod
	gone["ended-disc-token"] = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ended-disc-token"}}
	k1Object(t, c, ns, gone["ended-disc-token"], discLabels, map[string]string{backend.AnnotationDiscussion: "default/k1-reap-ended"})

	// Without an owner the reaper can name, nothing is reaped.
	keep["unknown"] = &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "unknown"}}
	k1Object(t, c, ns, keep["unknown"], map[string]string{backend.LabelRunUID: "x"}, nil)

	site := k1Site(c, ns, tokens.NewIssuer())
	reaper := &backend.Reaper{Site: &site, Owners: c, MinAge: -1}
	n, err := reaper.Sweep(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(gone) {
		t.Errorf("reaped %d objects, want %d", n, len(gone))
	}
	for name, o := range gone {
		if !k1GoneOrTerminating(t, c, ns, name, o) {
			t.Errorf("orphan %s was kept", name)
		}
	}
	for name, o := range keep {
		if k1GoneOrTerminating(t, c, ns, name, o) {
			t.Errorf("%s (owner exists or unknown) was reaped", name)
		}
	}
	// A young object is spared: an owner and its pod are created moments apart.
	young := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "young"}}
	l, a = run("k1-reap-young", "u3")
	k1Object(t, c, ns, young, l, a)
	if n, _ := (&backend.Reaper{Site: &site, Owners: c}).Sweep(ctx); n != 0 {
		t.Fatalf("a just-created object was reaped (%d)", n)
	}
}

// k1GoneOrTerminating: deleted, or being deleted (envtest runs no kubelet, so a pod may linger with a deletion stamp).
func k1GoneOrTerminating(t *testing.T, c client.Client, ns, name string, o client.Object) bool {
	t.Helper()
	fresh := o.DeepCopyObject().(client.Object)
	if k1Gone(t, c, ns, name, fresh) {
		return true
	}
	return !fresh.GetDeletionTimestamp().IsZero()
}

// k1Kustomize renders a kustomization with the repository's pinned kustomize.
func k1Kustomize(t *testing.T, dir string) []map[string]any {
	t.Helper()
	bin, err := filepath.Abs(filepath.Join("..", "..", "bin", "kustomize"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skip("bin/kustomize is not installed (make kustomize)")
	}
	out, err := exec.Command(bin, "build", filepath.Join("..", "..", "config", dir)).CombinedOutput()
	if err != nil {
		t.Fatalf("kustomize build %s: %v\n%s", dir, err, out)
	}
	var docs []map[string]any
	dec := yaml.NewYAMLOrJSONDecoder(strings.NewReader(string(out)), 4096)
	for {
		var d map[string]any
		if err := dec.Decode(&d); err != nil {
			break
		}
		if d != nil {
			docs = append(docs, d)
		}
	}
	return docs
}

func k1Doc(docs []map[string]any, kind, name string) map[string]any {
	for _, d := range docs {
		meta, _ := d["metadata"].(map[string]any)
		if d["kind"] == kind && meta["name"] == name {
			return d
		}
	}
	return nil
}

// AC-K1-36: the deployment manifests isolate the run namespace: config/runs is the namespace with Pod Security
// `restricted` enforced, the runner ServiceAccount without a token, the manager's Role (pods, Secrets, ConfigMaps,
// pod logs — covering every call the backend makes) bound to the manager in that namespace only, default-deny
// NetworkPolicy both ways, and egress from the factory's pods only to the manager's runtime port (no DNS, no ipBlock);
// config/kubernetes-backend adds the runtime Service and the manager's flags (TLS, the listener by Service name in
// /etc/hosts, --assert-networkpolicy-enforced);
// the generated ClusterRole carries no right on pods or on writing Secrets.
func TestAC_K1_36_DeploymentManifestsIsolateTheRunNamespace(t *testing.T) {
	docs := k1Kustomize(t, "runs")
	ns := k1Doc(docs, "Namespace", "factory-runs")
	if ns == nil {
		t.Fatal("no factory-runs namespace")
	}
	labels := ns["metadata"].(map[string]any)["labels"].(map[string]any)
	if labels["pod-security.kubernetes.io/enforce"] != "restricted" {
		t.Fatalf("namespace labels = %v", labels)
	}
	sa := k1Doc(docs, "ServiceAccount", "factory-runner")
	if sa == nil || sa["automountServiceAccountToken"] != false {
		t.Fatalf("runner ServiceAccount = %v", sa)
	}
	for _, d := range docs {
		if d["kind"] == "RoleBinding" {
			ref := d["roleRef"].(map[string]any)
			if ref["kind"] != "Role" || ref["name"] != "factory-manager" {
				t.Fatalf("binding = %v", ref)
			}
		}
		if d["kind"] == "ClusterRole" || d["kind"] == "ClusterRoleBinding" {
			t.Fatalf("config/runs grants cluster-wide rights: %v", d["metadata"])
		}
	}
	deny := k1Doc(docs, "NetworkPolicy", "default-deny")
	if deny == nil {
		t.Fatal("no default-deny NetworkPolicy")
	}
	spec := deny["spec"].(map[string]any)
	if len(spec["podSelector"].(map[string]any)) != 0 || len(spec["policyTypes"].([]any)) != 2 {
		t.Fatalf("default-deny = %v", spec)
	}
	egress := k1Doc(docs, "NetworkPolicy", "factory-pods-to-runtime")["spec"].(map[string]any)["egress"].([]any)
	// One allow only: the manager's runtime port. No DNS (the pods name the listener in /etc/hosts), no ipBlock.
	if len(egress) != 1 || len(egress[0].(map[string]any)["ports"].([]any)) != 1 {
		t.Fatalf("egress allows more than the runtime listener: %v", egress)
	}
	nps := 0
	for _, d := range docs {
		if d["kind"] == "NetworkPolicy" {
			nps++
		}
	}
	// The one other allow is to the egress allowlist proxy (ADR-0202, proven by AC-K3-8).
	if nps != 3 || k1Doc(docs, "NetworkPolicy", "factory-pods-to-egress") == nil {
		t.Fatalf("NetworkPolicies = %d, want default-deny, the runtime allow and the egress-proxy allow only", nps)
	}
	for _, rule := range egress {
		for _, to := range rule.(map[string]any)["to"].([]any) {
			if _, ip := to.(map[string]any)["ipBlock"]; ip {
				t.Fatalf("an ipBlock opens egress beyond the runtime listener and DNS: %v", to)
			}
		}
	}
	runtimePort := egress[0].(map[string]any)["ports"].([]any)[0].(map[string]any)["port"]
	if runtimePort != int64(9443) && runtimePort != float64(9443) {
		t.Fatalf("egress port = %v, want the runtime listener's 9443", runtimePort)
	}

	bin, _ := filepath.Abs(filepath.Join("..", "..", "bin", "kustomize"))
	out, err := exec.Command(bin, "build", filepath.Join("..", "..", "config", "kind")).CombinedOutput()
	if err != nil {
		t.Fatalf("kustomize build config/kind (default + kubernetes-backend): %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "name: controlplane-factory-runtime\n  namespace: controlplane-system") {
		t.Error("the runtime Service is not in the manager's namespace under its prefixed name")
	}
	for _, want := range []string{"name: controlplane-factory-runtime", "--runtime-backend=kubernetes", "--runtime-tls-cert=", "--assert-networkpolicy-enforced",
		"--run-namespace=factory-runs", "secretName: factory-runtime-tls", "--runtime-url=https://factory-runtime:9443",
		"--runtime-service=controlplane-system/controlplane-factory-runtime"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("the kubernetes-backend component lacks %q", want)
		}
	}
	// The Role covers every call the backend makes in the run namespace (PodSite, Reaper, ClientsetLogs).
	need := map[string][]string{"pods": {"get", "list", "create", "delete"}, "pods/log": {"get"},
		"secrets": {"get", "list", "create", "delete"}, "configmaps": {"get", "list", "create", "delete"}, "persistentvolumeclaims": {"get", "create"}}
	have := map[string]map[string]bool{}
	for _, rule := range k1Doc(docs, "Role", "factory-manager")["rules"].([]any) {
		r := rule.(map[string]any)
		for _, res := range r["resources"].([]any) {
			if have[res.(string)] == nil {
				have[res.(string)] = map[string]bool{}
			}
			for _, v := range r["verbs"].([]any) {
				have[res.(string)][v.(string)] = true
			}
		}
	}
	for res, verbs := range need {
		for _, v := range verbs {
			if !have[res][v] {
				t.Errorf("config/runs/role.yaml lacks %s on %s", v, res)
			}
		}
	}
	role, err := os.ReadFile(filepath.Join("..", "..", "config", "rbac", "role.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(role), "namespace: factory-runs") || strings.Contains(string(role), "- pods\n") {
		t.Fatal("the generated RBAC still grants pod rights (they belong to config/runs)")
	}
}
