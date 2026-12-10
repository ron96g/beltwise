package acceptance

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/egress"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// c40Owner is an AgentRun (or CheckRun when check is set) in phase with its Ready condition changed at done, and its
// pod (when podPhase is set, ended at podEnd), token Secret and job ConfigMap in the run namespace.
type c40Owner struct {
	name     string
	check    bool
	phase    string
	done     time.Time
	podPhase corev1.PodPhase
	podEnd   time.Time
}

func c40Setup(t *testing.T, c client.Client, ns string, o c40Owner) map[string]client.Object {
	t.Helper()
	ctx := context.Background()
	var labels map[string]string
	if o.check {
		cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: o.name, Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo"}, Check: "build", Commit: "abc"}}
		if err := c.Create(ctx, cr); err != nil {
			t.Fatal(err)
		}
		if o.phase != "" {
			cr.Status.Phase = factoryv1.CheckRunPhase(o.phase)
			meta.SetStatusCondition(&cr.Status.Conditions, metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Done",
				LastTransitionTime: metav1.NewTime(o.done)})
			if err := c.Status().Update(ctx, cr); err != nil {
				t.Fatal(err)
			}
		}
		labels = map[string]string{"factory.ai-dlc.io/check": o.name, "factory.ai-dlc.io/check-uid": string(cr.UID), backend.LabelNamespace: "default"}
	} else {
		run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: o.name, Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "s", Step: "s"}}
		if err := c.Create(ctx, run); err != nil {
			t.Fatal(err)
		}
		if o.phase != "" {
			run.Status.Phase = factoryv1.RunPhase(o.phase)
			meta.SetStatusCondition(&run.Status.Conditions, metav1.Condition{Type: "Ready", Status: metav1.ConditionTrue, Reason: "Done",
				LastTransitionTime: metav1.NewTime(o.done)})
			if err := c.Status().Update(ctx, run); err != nil {
				t.Fatal(err)
			}
		}
		labels = map[string]string{backend.LabelRun: o.name, backend.LabelRunUID: string(run.UID), backend.LabelNamespace: "default"}
	}
	ann := map[string]string{backend.AnnotationRun: o.name}
	objs := map[string]client.Object{}
	if o.podPhase != "" {
		pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: o.name + "-pod"}}
		k1Object(t, c, ns, pod, labels, ann)
		pod.Status.Phase = o.podPhase
		if !o.podEnd.IsZero() {
			pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "c", Image: "x", State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{ExitCode: 0, StartedAt: metav1.NewTime(o.podEnd.Add(-time.Minute)),
					FinishedAt: metav1.NewTime(o.podEnd)}}}}
		}
		if err := c.Status().Update(ctx, pod); err != nil {
			t.Fatal(err)
		}
		objs[pod.Name] = pod
	}
	sec := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: o.name + "-token"}}
	k1Object(t, c, ns, sec, labels, ann)
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: o.name + "-job"}}
	k1Object(t, c, ns, cm, labels, ann)
	objs[sec.Name], objs[cm.Name] = sec, cm
	return objs
}

// c40Sweep sweeps once at now (never before the objects were created) with the default retentions.
func c40Sweep(t *testing.T, c client.Client, ns string, now time.Time) {
	t.Helper()
	site := k1Site(c, ns, tokens.NewIssuer())
	site.Now = func() time.Time { return now }
	if _, err := (&backend.Reaper{Site: &site, Owners: c, MinAge: -1}).Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func c40Expect(t *testing.T, c client.Client, ns string, objs map[string]client.Object, gone bool, when string) {
	t.Helper()
	for name, o := range objs {
		if got := k1GoneOrTerminating(t, c, ns, name, o); got != gone {
			t.Errorf("%s: %s reaped=%v, want %v", when, name, got, gone)
		}
	}
}

// AC-C40-1: a Succeeded AgentRun's succeeded pod is deleted with its token Secret and job ConfigMap once
// --reap-succeeded-after (default 10m) has passed since the pod's container finished.
func TestAC_C40_1_SucceededPodReapedAfterRetention(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	end := time.Now()
	objs := c40Setup(t, c, ns, c40Owner{name: "c40-ok", phase: string(factoryv1.RunSucceeded), done: end, podPhase: corev1.PodSucceeded, podEnd: end})
	c40Sweep(t, c, ns, end.Add(backend.DefaultReapSucceededAfter+time.Second))
	c40Expect(t, c, ns, objs, true, "after retention")
}

// AC-C40-2: before the succeeded retention has passed, the pod, Secret and ConfigMap of a Succeeded run are kept.
func TestAC_C40_2_SucceededPodKeptBeforeRetention(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	end := time.Now()
	objs := c40Setup(t, c, ns, c40Owner{name: "c40-young", phase: string(factoryv1.RunSucceeded), done: end, podPhase: corev1.PodSucceeded, podEnd: end})
	c40Sweep(t, c, ns, end.Add(backend.DefaultReapSucceededAfter-time.Second))
	c40Expect(t, c, ns, objs, false, "before retention")
}

// AC-C40-3: a failed pod of a terminal owner (here a failed CheckRun) is kept for --reap-failed-after (default 24h)
// for debugging, then deleted with its Secret and ConfigMap.
func TestAC_C40_3_FailedPodKeptForADay(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	end := time.Now()
	objs := c40Setup(t, c, ns, c40Owner{name: "c40-failed", check: true, phase: string(factoryv1.CheckRunFailed), done: end, podPhase: corev1.PodFailed, podEnd: end})
	c40Sweep(t, c, ns, end.Add(23*time.Hour))
	c40Expect(t, c, ns, objs, false, "at 23h")
	c40Sweep(t, c, ns, end.Add(backend.DefaultReapFailedAfter+time.Second))
	c40Expect(t, c, ns, objs, true, "after 24h")
}

// AC-C40-4: the objects of an owner that is not terminal (a Running AgentRun) are never reaped, even when its pod has
// ended long ago — the controller may still consume the pod.
func TestAC_C40_4_RunningOwnerNeverReaped(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	end := time.Now()
	objs := c40Setup(t, c, ns, c40Owner{name: "c40-running", phase: string(factoryv1.RunRunning), done: end, podPhase: corev1.PodSucceeded, podEnd: end})
	c40Sweep(t, c, ns, end.Add(30*24*time.Hour))
	c40Expect(t, c, ns, objs, false, "running owner")
}

// AC-C40-5: a terminal owner whose pod is still Running keeps its pod, Secret and ConfigMap.
func TestAC_C40_5_TerminalOwnerWithRunningPodKept(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	done := time.Now()
	objs := c40Setup(t, c, ns, c40Owner{name: "c40-stillrunning", phase: string(factoryv1.RunFailed), done: done, podPhase: corev1.PodRunning})
	c40Sweep(t, c, ns, done.Add(30*24*time.Hour))
	c40Expect(t, c, ns, objs, false, "pod running")
}

// AC-C40-6: the orphan path is unchanged: objects whose owner no longer exists are reaped at once (no retention),
// and objects of an owner the reaper cannot name are kept.
func TestAC_C40_6_OrphanPathUnchanged(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	orphan := map[string]client.Object{"c40-orphan-pod": &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "c40-orphan-pod"}}}
	k1Object(t, c, ns, orphan["c40-orphan-pod"], map[string]string{backend.LabelRun: "c40-nope", backend.LabelRunUID: "u", backend.LabelNamespace: "default"},
		map[string]string{backend.AnnotationRun: "c40-nope"})
	unknown := map[string]client.Object{"c40-unknown": &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "c40-unknown"}}}
	k1Object(t, c, ns, unknown["c40-unknown"], map[string]string{backend.LabelRunUID: "x"}, nil)
	c40Sweep(t, c, ns, time.Now())
	c40Expect(t, c, ns, orphan, true, "orphan")
	c40Expect(t, c, ns, unknown, false, "unnamed owner")
}

// AC-C40-7: a manager restart does not disturb a run in flight: a fresh reaper's sweep keeps a Running AgentRun's
// pod, Secret and ConfigMap, and the backend reattaches to the same pod.
func TestAC_C40_7_ReattachUnaffected(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	issuer := tokens.NewIssuer()
	site := k1Site(c, ns, issuer)
	p := &backend.KubernetesProvider{PodSite: site, Files: &backend.RunFiles{Root: t.TempDir()}}
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "c40-inflight", Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "s", Step: "s"}}
	if err := c.Create(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	run.Status.Phase = factoryv1.RunRunning
	if err := c.Status().Update(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	k1Start(t, p, k1Spec(run.Name, string(run.UID), "", ""), "tok")
	var pods corev1.PodList
	if err := c.List(context.Background(), &pods, client.InNamespace(ns), client.MatchingLabels{backend.LabelRun: run.Name}); err != nil || len(pods.Items) != 1 {
		t.Fatalf("runner pod: %v (%d)", err, len(pods.Items))
	}
	before := pods.Items[0].UID
	c40Sweep(t, c, ns, time.Now().Add(30*24*time.Hour))
	restarted := &backend.KubernetesProvider{PodSite: k1Site(c, ns, issuer), Files: &backend.RunFiles{Root: t.TempDir()}}
	k1Start(t, restarted, k1Spec(run.Name, string(run.UID), "", ""), "tok")
	if err := c.List(context.Background(), &pods, client.InNamespace(ns), client.MatchingLabels{backend.LabelRun: run.Name}); err != nil || len(pods.Items) != 1 {
		t.Fatalf("runner pod after restart: %v (%d)", err, len(pods.Items))
	}
	if pods.Items[0].UID != before || !pods.Items[0].DeletionTimestamp.IsZero() {
		t.Errorf("the sweep or the restart replaced the in-flight runner pod")
	}
}

// AC-C40-8: a terminal owner whose pod is already gone (deleted by hand) has its leftover Secret and ConfigMap reaped
// once the retention has passed since the owner completed.
func TestAC_C40_8_LeftoversOfAGonePodReaped(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	done := time.Now()
	objs := c40Setup(t, c, ns, c40Owner{name: "c40-podless", phase: string(factoryv1.RunSucceeded), done: done})
	c40Sweep(t, c, ns, done.Add(backend.DefaultReapSucceededAfter-time.Second))
	c40Expect(t, c, ns, objs, false, "before retention")
	c40Sweep(t, c, ns, done.Add(backend.DefaultReapSucceededAfter+time.Second))
	c40Expect(t, c, ns, objs, true, "after retention")
}

// AC-C40-9: a pod stuck before it ended (phase Pending/Unknown, e.g. Init:Unknown) under a terminal owner is reaped
// after the failed retention, measured from the owner's completion.
func TestAC_C40_9_StuckPodReapedAfterFailedRetention(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	done := time.Now()
	objs := c40Setup(t, c, ns, c40Owner{name: "c40-stuck", phase: string(factoryv1.RunFailed), done: done, podPhase: corev1.PodPending})
	c40Sweep(t, c, ns, done.Add(time.Hour))
	c40Expect(t, c, ns, objs, false, "at 1h")
	c40Sweep(t, c, ns, done.Add(backend.DefaultReapFailedAfter+time.Second))
	c40Expect(t, c, ns, objs, true, "after 24h")
}

// AC-C40-10: after a manager restart, RestoreEgress re-grants the egress allowlist only of checks still running: the
// egress token Secret of a terminal or deleted CheckRun is not re-adopted nor re-granted.
func TestAC_C40_10_RestoreEgressSkipsTerminalChecks(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	ctx := context.Background()
	mk := func(name, phase string, create bool) {
		uid := "uid-" + name
		if create {
			cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
				WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo"}, Check: "build", Commit: "abc"}}
			if err := c.Create(ctx, cr); err != nil {
				t.Fatal(err)
			}
			cr.Status.Phase = factoryv1.CheckRunPhase(phase)
			if err := c.Status().Update(ctx, cr); err != nil {
				t.Fatal(err)
			}
			uid = string(cr.UID)
		}
		k1Object(t, c, ns, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: checks.EgressTokenName(name)}},
			map[string]string{checks.LabelCheck: name, checks.LabelCheckUID: uid, backend.LabelNamespace: "default"},
			map[string]string{backend.AnnotationRun: name, checks.AnnotationEgressAllow: "proxy.golang.org"})
	}
	mk("c40-eg-running", string(factoryv1.CheckRunRunning), true)
	mk("c40-eg-done", string(factoryv1.CheckRunSucceeded), true)
	mk("c40-eg-gone", "", false)
	grants := &egress.Grants{}
	site := k1Site(c, ns, tokens.NewIssuer())
	exec := &checks.KubernetesExecutor{Site: &site, Owners: c, Egress: &checks.EgressSite{ProxyURL: "http://factory-egress:3128", Grants: grants}}
	if err := exec.RestoreEgress(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := grants.Lookup(checks.EgressSubject("c40-eg-running")); !ok {
		t.Error("the running check's grant was not restored")
	}
	for _, n := range []string{"c40-eg-done", "c40-eg-gone"} {
		if _, ok := grants.Lookup(checks.EgressSubject(n)); ok {
			t.Errorf("%s was re-granted", n)
		}
	}
}
