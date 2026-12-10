package backend

import (
	"context"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Owner labels of the objects the kubernetes backend creates (runner, check and discussion pods with their Secrets and
// ConfigMaps). LabelCheck/LabelCheckUID mirror the checks package's (which imports this one).
const (
	ownerLabelCheck    = "factory.ai-dlc.io/check"
	ownerLabelCheckUID = "factory.ai-dlc.io/check-uid"
	// DefaultReapInterval is how often the run namespace is swept.
	DefaultReapInterval = 2 * time.Minute
	// DefaultReapSucceededAfter keeps a terminal owner's succeeded pod this long after it ended (ADR-0214).
	DefaultReapSucceededAfter = 10 * time.Minute
	// DefaultReapFailedAfter keeps a terminal owner's failed (or never-ended) pod this long, for debugging.
	DefaultReapFailedAfter = 24 * time.Hour
	// DefaultReapMaxPerSweep bounds the owners whose objects one sweep deletes.
	DefaultReapMaxPerSweep = 200
	// DefaultReapMinAge spares objects younger than this (an owner and its pod are created moments apart).
	DefaultReapMinAge = time.Minute
)

// Reaper removes what the kubernetes backend created in the run namespace and nothing needs any more. Orphans: a runner, check or
// discussion pod — with its Secret and ConfigMap — whose AgentRun, CheckRun or Discussion no longer exists (or is
// another one of the same name, by UID). A live owner's objects are reaped only once the owner is terminal and its
// pods have ended past the retention (ADR-0214); otherwise the owner's finalizer or its session cleans them up. It sweeps at startup and periodically (a controller-runtime Runnable); owner references cannot
// do this, because the run namespace is not the owners' (ADR-0187 Resolved question 9).
type Reaper struct {
	Site *PodSite
	// Owners reads the owning resources, uncached (the API reader), so a just-created owner is never missed.
	Owners   client.Reader
	Interval time.Duration
	MinAge   time.Duration
	// SucceededAfter / FailedAfter are the retentions of a terminal owner's objects by pod outcome (ADR-0214).
	SucceededAfter time.Duration
	FailedAfter    time.Duration
	// MaxPerSweep bounds the owners reaped per sweep (the rest wait for the next one).
	MaxPerSweep int
}

func orDefault(d, def time.Duration) time.Duration {
	if d <= 0 {
		return def
	}
	return d
}

// Start sweeps until ctx ends.
func (r *Reaper) Start(ctx context.Context) error {
	interval := r.Interval
	if interval <= 0 {
		interval = DefaultReapInterval
	}
	for {
		if n, err := r.Sweep(ctx); err != nil {
			logf.FromContext(ctx).Error(err, "Could not sweep the run namespace")
		} else if n > 0 {
			logf.FromContext(ctx).Info("Swept the run namespace", "reaped", n)
		} else {
			logf.FromContext(ctx).V(1).Info("Swept the run namespace", "reaped", 0)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// OwnerKind is one kind of resource that owns objects in the run namespace (rule 4: a registered table, not a switch).
type OwnerKind struct {
	// Label marks the objects it owns (it is set on them).
	Label string
	// New returns an empty object of the owner's kind, to read it with.
	New func() client.Object
	// Owner names the owner from an object's labels and annotations: namespace, name and UID ("" when the object
	// records none); ok is false when they cannot tell.
	Owner func(labels, annotations map[string]string) (ns, name, uid string, ok bool)
	// ReapEnded also reaps a live owner's objects once its pod is no longer running (a discussion's host is long-lived:
	// an ended pod is never coming back; a run's or check's ended pod stays until its owner is reclaimed).
	ReapEnded bool
	// Terminal says whether a live owner is done with its objects — its status is final, written only after the
	// controller consumed the pod (export, log tail, transcript) — and since when; nil means never (ADR-0214).
	Terminal func(owner client.Object) (done bool, since time.Time)
}

// readySince is when the owner's Ready condition last changed: the moment its terminal status was written.
func readySince(conds []metav1.Condition) time.Time {
	if c := meta.FindStatusCondition(conds, "Ready"); c != nil {
		return c.LastTransitionTime.Time
	}
	return time.Time{}
}

// OwnerKinds is the registered table of owners the reaper knows.
var OwnerKinds = []OwnerKind{
	{Label: LabelRunUID, New: func() client.Object { return &factoryv1.AgentRun{} },
		Terminal: func(o client.Object) (bool, time.Time) {
			r := o.(*factoryv1.AgentRun)
			done := r.Status.Phase == factoryv1.RunSucceeded || r.Status.Phase == factoryv1.RunFailed
			return done, readySince(r.Status.Conditions)
		},
		Owner: func(l, a map[string]string) (string, string, string, bool) {
			return l[LabelNamespace], a[AnnotationRun], l[LabelRunUID], l[LabelNamespace] != "" && a[AnnotationRun] != ""
		}},
	{Label: ownerLabelCheckUID, New: func() client.Object { return &factoryv1.CheckRun{} },
		Terminal: func(o client.Object) (bool, time.Time) {
			c := o.(*factoryv1.CheckRun)
			done := c.Status.Phase == factoryv1.CheckRunSucceeded || c.Status.Phase == factoryv1.CheckRunFailed
			return done, readySince(c.Status.Conditions)
		},
		Owner: func(l, a map[string]string) (string, string, string, bool) {
			return l[LabelNamespace], a[AnnotationRun], l[ownerLabelCheckUID], l[LabelNamespace] != "" && a[AnnotationRun] != ""
		}},
	{Label: LabelComponent, New: func() client.Object { return &factoryv1.Discussion{} }, ReapEnded: true,
		Owner: func(l, a map[string]string) (string, string, string, bool) {
			if l[LabelComponent] != componentDiscussion {
				return "", "", "", false
			}
			ns, name, ok := strings.Cut(a[AnnotationDiscussion], "/")
			return ns, name, "", ok && ns != "" && name != ""
		}},
}

func ownerKindOf(o client.Object) (*OwnerKind, string, string, string, bool) {
	for i := range OwnerKinds {
		k := &OwnerKinds[i]
		if o.GetLabels()[k.Label] == "" {
			continue
		}
		ns, name, uid, ok := k.Owner(o.GetLabels(), o.GetAnnotations())
		if ok {
			return k, ns, name, uid, true
		}
	}
	return nil, "", "", "", false
}

// Sweep removes the orphans once and returns how many objects it deleted.
func (r *Reaper) Sweep(ctx context.Context) (int, error) {
	minAge := r.MinAge
	if minAge < 0 {
		minAge = 0
	} else if minAge == 0 {
		minAge = DefaultReapMinAge
	}
	var pods corev1.PodList
	var secrets corev1.SecretList
	var configs corev1.ConfigMapList
	sel := []client.ListOption{client.InNamespace(r.Site.Namespace), client.MatchingLabels{LabelManagedBy: managedBy}}
	for _, l := range []client.ObjectList{&pods, &secrets, &configs} {
		if err := r.Site.Client.List(ctx, l, sel...); err != nil {
			return 0, err
		}
	}
	type owner struct {
		kind           *OwnerKind
		ns, name, uid  string
		objs           []client.Object
		pods           []*corev1.Pod
		ended, youngst bool
	}
	owners := map[string]*owner{}
	add := func(o client.Object, ended bool) *owner {
		kind, ns, name, uid, ok := ownerKindOf(o)
		if !ok {
			return nil
		}
		key := kind.Label + "|" + ns + "/" + name + "|" + uid
		ow := owners[key]
		if ow == nil {
			ow = &owner{kind: kind, ns: ns, name: name, uid: uid}
			owners[key] = ow
		}
		ow.objs = append(ow.objs, o)
		ow.ended = ow.ended || ended
		if r.Site.Clock().Sub(o.GetCreationTimestamp().Time) < minAge {
			ow.youngst = true
		}
		return ow
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		if ow := add(p, p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed); ow != nil {
			ow.pods = append(ow.pods, p)
		}
	}
	for i := range secrets.Items {
		add(&secrets.Items[i], false)
	}
	for i := range configs.Items {
		add(&configs.Items[i], false)
	}
	maxOwners := r.MaxPerSweep
	if maxOwners <= 0 {
		maxOwners = DefaultReapMaxPerSweep
	}
	n, reaped := 0, 0
	for _, ow := range owners {
		if ow.youngst || reaped >= maxOwners {
			continue
		}
		reap := ow.kind.ReapEnded && ow.ended
		if !reap {
			obj, live, err := r.ownerLive(ctx, ow.kind, ow.ns, ow.name, ow.uid)
			if err != nil {
				return n, err
			}
			reap = !live || (obj != nil && r.retained(ow.kind, obj, ow.pods))
		}
		if !reap {
			continue
		}
		reaped++
		for _, o := range ow.objs {
			if err := r.Site.Client.Delete(ctx, o, client.GracePeriodSeconds(0)); client.IgnoreNotFound(err) != nil {
				return n, err
			}
			n++
		}
	}
	return n, nil
}

// ownerLive says whether the owner exists (with the same UID where the objects record one). An owner the reaper
// cannot name (a shortened label) counts as live: never reap what cannot be proven orphaned.
// The owner is returned when it is live and the same one.
func (r *Reaper) ownerLive(ctx context.Context, kind *OwnerKind, ns, name, uid string) (client.Object, bool, error) {
	if len(ns) >= 63 {
		return nil, true, nil
	}
	obj := kind.New()
	err := r.Owners.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	if uid != "" && LabelValue(string(obj.GetUID())) != uid {
		return nil, false, nil
	}
	return obj, true, nil
}

// retained says whether a live owner's objects have outlived their retention (ADR-0214): the owner is terminal, none
// of its pods is running, and the retention of the pods' outcome has passed since they ended (else since the owner
// completed). All pods succeeded (or none is left) → SucceededAfter; a failed, unknown or stuck pod → FailedAfter.
// Without a time to measure from, nothing is reaped.
func (r *Reaper) retained(kind *OwnerKind, obj client.Object, pods []*corev1.Pod) bool {
	if kind.Terminal == nil {
		return false
	}
	done, since := kind.Terminal(obj)
	if !done {
		return false
	}
	retention := orDefault(r.SucceededAfter, DefaultReapSucceededAfter)
	var ended time.Time
	for _, p := range pods {
		switch p.Status.Phase {
		case corev1.PodRunning:
			return false
		case corev1.PodSucceeded:
		default: // Failed, Unknown, or Pending (stuck in init) under a terminal owner.
			retention = orDefault(r.FailedAfter, DefaultReapFailedAfter)
		}
		if t := podEnded(p); t.After(ended) {
			ended = t
		}
	}
	if ended.IsZero() {
		ended = since
	}
	if ended.IsZero() {
		return false
	}
	return r.Site.Clock().Sub(ended) >= retention
}

// podEnded is the latest container finishedAt of a pod (init containers included); zero when none terminated.
func podEnded(p *corev1.Pod) time.Time {
	var t time.Time
	for _, list := range [][]corev1.ContainerStatus{p.Status.InitContainerStatuses, p.Status.ContainerStatuses} {
		for _, c := range list {
			if c.State.Terminated != nil && c.State.Terminated.FinishedAt.After(t) {
				t = c.State.Terminated.FinishedAt.Time
			}
		}
	}
	return t
}

// OwnerDone says whether the owner of an object in the run namespace is provably done with it: gone (or another one
// of the same name) or terminal. An owner it cannot name or read counts as not done.
func OwnerDone(ctx context.Context, owners client.Reader, o client.Object) (bool, error) {
	kind, ns, name, uid, ok := ownerKindOf(o)
	if !ok {
		return false, nil
	}
	obj, live, err := (&Reaper{Owners: owners}).ownerLive(ctx, kind, ns, name, uid)
	if err != nil || !live {
		return !live && err == nil, err
	}
	if obj == nil || kind.Terminal == nil {
		return false, nil
	}
	done, _ := kind.Terminal(obj)
	return done, nil
}
