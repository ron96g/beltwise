package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// k4Checks is the K1 check rig with shared caches on (ADR-0203).
func k4Checks(t *testing.T) *k1CheckRig {
	r := k1Checks(t)
	r.exec.Caches = &checks.CacheClaims{Client: r.c, Namespace: r.ns, StorageClass: "standard",
		AccessMode: corev1.ReadWriteOnce, Size: resource.MustParse("5Gi")}
	return r
}

func k4Profile(name string) backend.Profile {
	return backend.Profile{Name: name, Caches: []backend.Cache{{Name: "gomod", Env: "GOMODCACHE"}, {Name: "go-build", Env: "GOCACHE"}}}
}

// k4Run runs one check to its end and returns its pod (as created) and its evidence.
func k4Run(t *testing.T, r *k1CheckRig, name string, profile backend.Profile) (*corev1.Pod, string) {
	t.Helper()
	done := r.start(context.Background(), checks.Request{Name: name, UID: "uid-" + name, Commit: r.commit, Command: "make build", Profile: profile})
	pod := k1WaitPod(t, r.c, r.ns, name+"-check")
	r.logs.set(name+"-check", "ok\n", "")
	k1PodPhase(t, r.c, r.ns, name+"-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	out := k1Wait(t, done)
	if out.err != nil || !out.res.Passed {
		t.Fatalf("%s: result %+v err %v", name, out.res, out.err)
	}
	return pod, out.res.Log
}

func k4Claims(t *testing.T, r *k1CheckRig) []corev1.PersistentVolumeClaim {
	t.Helper()
	var l corev1.PersistentVolumeClaimList
	if err := r.c.List(context.Background(), &l, client.InNamespace(r.ns)); err != nil {
		t.Fatal(err)
	}
	return l.Items
}

// AC-K4-1: the check container mounts the profile's claim writable at /cache, the caches' env points into it, and the
// claim is created on demand with the configured class, mode and size, labelled, without an owner.
func TestAC_K4_1_CheckMountsProfileClaim(t *testing.T) {
	r := k4Checks(t)
	pod, _ := k4Run(t, r, "cr-a", k4Profile("go-build"))
	var claim string
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			claim = v.PersistentVolumeClaim.ClaimName
		}
		if strings.HasPrefix(v.Name, "cache-") {
			t.Fatalf("an emptyDir cache beside the shared claim: %s", v.Name)
		}
	}
	if claim != "factory-cache-go-build" {
		t.Fatalf("claim = %q", claim)
	}
	main := pod.Spec.Containers[0]
	mounted := false
	for _, m := range main.VolumeMounts {
		if m.Name == "cache" && m.MountPath == "/cache" && !m.ReadOnly {
			mounted = true
		}
	}
	env := map[string]string{}
	for _, e := range main.Env {
		env[e.Name] = e.Value
	}
	if !mounted || env["GOMODCACHE"] != "/cache/gomod" || env["GOCACHE"] != "/cache/go-build" {
		t.Fatalf("mounts %v env %v", main.VolumeMounts, env)
	}
	for _, m := range pod.Spec.InitContainers[0].VolumeMounts {
		if m.Name == "cache" {
			t.Fatal("the init container mounts the shared cache")
		}
	}
	var pvc corev1.PersistentVolumeClaim
	k1Get(t, r.c, r.ns, "factory-cache-go-build", &pvc)
	if pvc.Labels[backend.LabelManagedBy] != "software-factory" || pvc.Labels[checks.LabelCacheProfile] != "go-build" ||
		len(pvc.OwnerReferences) != 0 || pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "standard" ||
		len(pvc.Spec.AccessModes) != 1 || pvc.Spec.AccessModes[0] != corev1.ReadWriteOnce ||
		pvc.Spec.Resources.Requests.Storage().Cmp(resource.MustParse("5Gi")) != 0 {
		t.Fatalf("claim = %+v", pvc)
	}
}

// AC-K4-2: a later check of the profile reuses its claim, which outlives the checks; another profile gets its own.
func TestAC_K4_2_ClaimReusedPerProfileOnly(t *testing.T) {
	r := k4Checks(t)
	k4Run(t, r, "cr-1", k4Profile("go-build"))
	var first corev1.PersistentVolumeClaim
	k1Get(t, r.c, r.ns, "factory-cache-go-build", &first)
	k4Run(t, r, "cr-2", k4Profile("go-build"))
	var again corev1.PersistentVolumeClaim
	k1Get(t, r.c, r.ns, "factory-cache-go-build", &again)
	if again.UID != first.UID {
		t.Fatal("the second check of the profile did not reuse its claim")
	}
	pod, _ := k4Run(t, r, "cr-3", k4Profile("node-build"))
	if claimName(pod) != "factory-cache-node-build" {
		t.Fatalf("the other profile's check mounts %q", claimName(pod))
	}
	if n := len(k4Claims(t, r)); n != 2 {
		t.Fatalf("claims = %d, want one per profile", n)
	}
}

func claimName(pod *corev1.Pod) string {
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			return v.PersistentVolumeClaim.ClaimName
		}
	}
	return ""
}

// AC-K4-3: an unavailable claim degrades to emptyDir caches with the reason in the evidence; caches off creates none.
func TestAC_K4_3_DegradesToEmptyDir(t *testing.T) {
	r := k4Checks(t)
	ctx := context.Background()
	// A claim of the name that is not the factory's cache of the profile.
	foreign := corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "factory-cache-foreign", Namespace: r.ns},
		Spec: corev1.PersistentVolumeClaimSpec{AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}}}}
	if err := r.c.Create(ctx, &foreign); err != nil {
		t.Fatal(err)
	}
	// A claim being deleted (held by a finalizer).
	dying := foreign.DeepCopy()
	dying.ObjectMeta = metav1.ObjectMeta{Name: "factory-cache-dying", Namespace: r.ns, Finalizers: []string{"test/hold"},
		Labels: map[string]string{checks.LabelCacheProfile: "dying"}}
	if err := r.c.Create(ctx, dying); err != nil {
		t.Fatal(err)
	}
	if err := r.c.Delete(ctx, dying); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ profile, why string }{{"foreign", "not the factory's cache"}, {"dying", "being deleted"}} {
		pod, log := k4Run(t, r, "cr-"+tc.profile, k4Profile(tc.profile))
		if claimName(pod) != "" {
			t.Fatalf("%s: mounted the unusable claim", tc.profile)
		}
		if !strings.Contains(log, "gomod→GOMODCACHE (emptyDir, not shared: shared cache unavailable: ") || !strings.Contains(log, tc.why) {
			t.Fatalf("%s: evidence = %q", tc.profile, log)
		}
	}

	off := k1Checks(t)
	pod, log := k4Run(t, off, "cr-off", k4Profile("go-build"))
	if claimName(pod) != "" || len(k4Claims(t, off)) != 0 || !strings.Contains(log, "go-build→GOCACHE (emptyDir, not shared)") {
		t.Fatalf("caches off: claim %q evidence %q", claimName(pod), log)
	}
	dying.Finalizers = nil
	_ = r.c.Update(ctx, dying)
}

// AC-K4-4: the evidence names the shared claim, also after a restarted manager reattaches to the check pod.
func TestAC_K4_4_EvidenceNamesSharedClaim(t *testing.T) {
	r := k4Checks(t)
	_, log := k4Run(t, r, "cr-ev", k4Profile("go-build"))
	if !strings.HasPrefix(log, "=== sandbox: backend=kubernetes; network=none; caches=gomod→GOMODCACHE (pvc factory-cache-go-build, shared), go-build→GOCACHE (pvc factory-cache-go-build, shared) ===") {
		t.Fatalf("evidence = %q", log)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := r.start(ctx, checks.Request{Name: "cr-re", UID: "uid-re", Commit: r.commit, Command: "make build", Profile: k4Profile("go-build")})
	k1WaitPod(t, r.c, r.ns, "cr-re-check")
	cancel()
	k1Wait(t, done)
	issuer2 := tokens.NewIssuer()
	site2 := k1Site(r.c, r.ns, issuer2)
	exec2 := &checks.KubernetesExecutor{Site: &site2, Files: r.files, Tokens: issuer2, Logs: r.logs, MirrorRoot: r.exec.MirrorRoot}
	req := checks.Request{Name: "cr-re", UID: "uid-re", Commit: r.commit, Command: "make build", Profile: k4Profile("go-build")}
	if _, _, err := exec2.Poll(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	r.logs.set("cr-re-check", "ok\n", "ok\n")
	k1PodPhase(t, r.c, r.ns, "cr-re-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	res, ended, err := exec2.Poll(context.Background(), req)
	if err != nil || !ended || !strings.Contains(res.Log, "(pvc factory-cache-go-build, shared)") {
		t.Fatalf("reattached: ended %v err %v evidence %q", ended, err, res.Log)
	}
}

// AC-K4-5 (manifests half; the flag validation is in cmd/backends_test.go): the run namespace's Role creates and reads
// claims but never deletes one, and the kind overlay shares caches on a ReadWriteOnce local-path claim.
func TestAC_K4_5_ManifestsGrantClaimsAndKindSharesCaches(t *testing.T) {
	role, err := os.ReadFile(filepath.Join("..", "..", "config", "runs", "role.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(role), "resources: [persistentvolumeclaims]\n    verbs: [get, create]") {
		t.Fatalf("config/runs/role.yaml does not grant get/create (only) on persistentvolumeclaims:\n%s", role)
	}
	kind, err := os.ReadFile(filepath.Join("..", "..", "config", "kind", "manager_resources.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--cache-mode=pvc", "--cache-access-mode=ReadWriteOnce", "--cache-storage-class=standard"} {
		if !strings.Contains(string(kind), want) {
			t.Errorf("the kind overlay lacks %s", want)
		}
	}
}
