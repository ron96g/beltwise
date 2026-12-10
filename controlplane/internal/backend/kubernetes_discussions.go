package backend

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// Labels of a discussion pod (ADR-0187 Resolved question 7).
const (
	LabelComponent       = "factory.ai-dlc.io/component"
	componentDiscussion  = "discussion"
	LabelDiscussion      = "factory.ai-dlc.io/discussion"
	AnnotationDiscussion = "factory.ai-dlc.io/discussion-key"
	// DefaultDiscussionTokenLifetime is the delivered discussion token's recorded lifetime, for adoption after a
	// restart; the manager renews the live token on every turn.
	DefaultDiscussionTokenLifetime = 12 * time.Hour
)

// DiscussionPodName, DiscussionTokenName and DiscussionJobName name a discussion's objects in the run namespace.
func DiscussionPodName(k discussion.Key) string   { return k.Name + "-discussion" }
func DiscussionTokenName(k discussion.Key) string { return k.Name + "-discussion-token" }
func DiscussionJobName(k discussion.Key) string   { return k.Name + "-discussion-job" }

// KubernetesDiscussions launches a discussion host as one warm pod per Discussion in the run namespace (ADR-0191,
// ADR-0187 Q7), on the shared PodSite. The init container clones the item's code from the bundle route with the
// discussion's token; the runner in serve-turns mode mounts it **read-only** (only OpenCode's own directories are
// writable) and pulls its turns from the runtime listener and posts its answers there (egress only, no pods/attach).
// The host on this side is a StreamHost over a Relay, so the manager, the routes and the record stay unchanged.
type KubernetesDiscussions struct {
	Site   *PodSite
	Files  *RunFiles
	Relays *discussion.Relays
	// PollInterval is how often a host's pod is watched; zero is two seconds.
	PollInterval time.Duration
	// TokenLifetime is the delivered token's recorded lifetime; zero is DefaultDiscussionTokenLifetime.
	TokenLifetime time.Duration
}

// Launch implements discussion.Launcher: create the pod, or reattach to the one already running for the discussion.
func (k *KubernetesDiscussions) Launch(ctx context.Context, spec discussion.Spec, token string) (discussion.Host, error) {
	s := k.Site
	pod, err := s.GetPod(ctx, DiscussionPodName(spec.Key))
	if err != nil {
		return nil, fmt.Errorf("read the discussion pod: %w", err)
	}
	if pod != nil && pod.Labels[LabelNamespace] == LabelValue(spec.Namespace) && pod.DeletionTimestamp.IsZero() &&
		pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
		return k.reattach(ctx, spec.Key, pod)
	}
	if pod != nil {
		// A pod of another namespace's discussion, or one that ended: it is not this session's.
		if pod.Labels[LabelNamespace] != LabelValue(spec.Namespace) {
			return nil, fmt.Errorf("the run namespace already holds %s for another namespace's discussion", pod.Name)
		}
		if err := k.remove(ctx, spec.Key); err != nil {
			return nil, err
		}
		if err := s.Gone(ctx, DiscussionPodName(spec.Key)); err != nil {
			return nil, err
		}
	}
	// The isolation first: a class the cluster cannot serve is refused before anything is created (ADR-0198 §4).
	iso := spec.Profile.Isolation
	if iso == nil {
		iso = &runtime.SandboxIsolation{}
	}
	if _, err := s.Isolate(&corev1.Pod{}, iso.Class, iso.RuntimeClassName, spec.Profile.AcceptWeakerIsolation); err != nil {
		return nil, fmt.Errorf("the discussion's sandbox: %w", err)
	}
	subject := discussion.Subject(spec.Key)
	nonce := strconv.FormatInt(s.Clock().UnixNano(), 36)
	if _, _, err := k.Files.Prepare(ctx, subject, nonce, spec.Seeds); err != nil {
		return nil, fmt.Errorf("prepare the discussion's code: %w", err)
	}
	pieces, err := RunPieces(runtime.RunSpec{Agent: spec.Agent, Skills: spec.Skills, Inputs: spec.Inputs, Repositories: spec.Repositories}, runtime.SandboxProfile{})
	if err != nil {
		return nil, err
	}
	labels := map[string]string{LabelComponent: componentDiscussion, LabelDiscussion: spec.Name, LabelNamespace: spec.Namespace, LabelWorkItem: spec.WorkItem}
	meta := func(name string) metav1.ObjectMeta {
		m := s.Meta(name, spec.Name, labels)
		m.Annotations[AnnotationDiscussion] = spec.Namespace + "/" + spec.Name
		return m
	}
	if err := createOrKeep(ctx, s.Client, &corev1.ConfigMap{ObjectMeta: meta(DiscussionJobName(spec.Key)), BinaryData: pieces}); err != nil {
		return nil, fmt.Errorf("deliver the discussion's job: %w", err)
	}
	lifetime := k.TokenLifetime
	if lifetime <= 0 {
		lifetime = DefaultDiscussionTokenLifetime
	}
	if err := s.CreateTokenSecret(ctx, meta(DiscussionTokenName(spec.Key)), token, tokens.AudienceDiscussion, lifetime); err != nil {
		return nil, fmt.Errorf("deliver the discussion's token: %w", err)
	}
	// The relay exists before the pod can poll it.
	rel := k.Relays.Open(subject)
	created := k.pod(meta(DiscussionPodName(spec.Key)), spec)
	if _, err := s.Isolate(&created, iso.Class, iso.RuntimeClassName, spec.Profile.AcceptWeakerIsolation); err != nil {
		k.Relays.Remove(subject, rel)
		_ = k.remove(ctx, spec.Key)
		return nil, err
	}
	if err := s.Client.Create(ctx, &created); err != nil {
		k.Relays.Remove(subject, rel)
		rel.Close(err)
		_ = k.remove(ctx, spec.Key)
		return nil, fmt.Errorf("create the discussion pod: %w", err)
	}
	return k.host(spec.Key, rel), nil
}

// reattach takes over a running discussion pod: its delivered token is re-adopted for its remaining lifetime, and the
// pod — already past its warm-up when it was running — is ready at once.
func (k *KubernetesDiscussions) reattach(ctx context.Context, key discussion.Key, pod *corev1.Pod) (discussion.Host, error) {
	subject := discussion.Subject(key)
	rel := k.Relays.Open(subject)
	if err := k.Site.AdoptToken(ctx, subject, DiscussionTokenName(key)); err != nil {
		k.Relays.Remove(subject, rel)
		return nil, fmt.Errorf("adopt the discussion's token: %w", err)
	}
	if pod.Status.Phase == corev1.PodRunning {
		rel.InjectReady()
	}
	return k.host(key, rel), nil
}

// Recover implements discussion.Recoverer: every running discussion pod of the run namespace is reattached; one that
// is not running (ended, being deleted) or cannot be taken over is reaped with its Secret, ConfigMap and files.
func (k *KubernetesDiscussions) Recover(ctx context.Context) ([]discussion.Recovered, error) {
	var pods corev1.PodList
	if err := k.Site.Client.List(ctx, &pods, client.InNamespace(k.Site.Namespace), client.MatchingLabels{LabelComponent: componentDiscussion}); err != nil {
		return nil, err
	}
	var out []discussion.Recovered
	for i := range pods.Items {
		pod := &pods.Items[i]
		ns, name, ok := strings.Cut(pod.Annotations[AnnotationDiscussion], "/")
		if !ok || ns == "" || name == "" {
			continue
		}
		key := discussion.Key{Namespace: ns, Name: name}
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed || !pod.DeletionTimestamp.IsZero() {
			_ = k.remove(ctx, key)
			out = append(out, discussion.Recovered{Key: key, Reaped: fmt.Sprintf("its pod was not running (%s)", pod.Status.Phase)})
			continue
		}
		host, err := k.reattach(ctx, key, pod)
		if err == nil && !k.tokenLive(ctx, key) {
			_ = host.Close()
			err = errors.New("its token had expired")
		}
		if err != nil {
			// A pod that cannot be taken over is reaped: nothing may run unowned.
			_ = k.remove(ctx, key)
			out = append(out, discussion.Recovered{Key: key, Reaped: err.Error()})
			continue
		}
		out = append(out, discussion.Recovered{Key: key, Model: envValue(pod, "FACTORY_MODEL"), Host: host})
	}
	return out, nil
}

// tokenLive says whether the discussion's delivered token was adopted (it had lifetime left).
func (k *KubernetesDiscussions) tokenLive(ctx context.Context, key discussion.Key) bool {
	var sec corev1.Secret
	if err := k.Site.Client.Get(ctx, client.ObjectKey{Namespace: k.Site.Namespace, Name: DiscussionTokenName(key)}, &sec); err != nil {
		return false
	}
	v, ok := k.Site.Tokens.(tokens.AudienceVerifier)
	if !ok {
		return true
	}
	_, _, live := v.VerifyAudience(string(sec.Data["token"]))
	return live
}

func envValue(pod *corev1.Pod, name string) string {
	for _, c := range pod.Spec.Containers {
		for _, e := range c.Env {
			if e.Name == name {
				return e.Value
			}
		}
	}
	return ""
}

// pod is the hardened discussion pod. Two init steps write the session: the code (bundle route) and the job pieces,
// then the discussion's OpenCode config (agent, skills, inputs). The runner mounts the session read-only: only
// OpenCode's state directory and /tmp are writable (ADR-0187 Q7, ADR-0191 §1).
func (k *KubernetesDiscussions) pod(meta metav1.ObjectMeta, spec discussion.Spec) corev1.Pod {
	s := k.Site
	env, mounts, volumes := s.Transport(DiscussionTokenName(spec.Key))
	env = append(env,
		corev1.EnvVar{Name: "FACTORY_SESSION", Value: "/session"},
		corev1.EnvVar{Name: "FACTORY_RUN", Value: spec.Name},
		corev1.EnvVar{Name: "FACTORY_NAMESPACE", Value: spec.Namespace},
		corev1.EnvVar{Name: "FACTORY_MODEL", Value: spec.Model},
		corev1.EnvVar{Name: "FACTORY_MAX_STEPS", Value: strconv.Itoa(spec.Agent.Steps)},
		corev1.EnvVar{Name: "HOME", Value: "/tmp"},
		corev1.EnvVar{Name: "LANG", Value: "C.UTF-8"})
	with := func(extra ...corev1.EnvVar) []corev1.EnvVar {
		return append(append([]corev1.EnvVar{}, env...), extra...)
	}
	tmp := corev1.VolumeMount{Name: "tmp", MountPath: "/tmp"}
	volumes = append(volumes,
		corev1.Volume{Name: "session", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: "state", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: "job", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: DiscussionJobName(spec.Key)}}}})
	initMounts := append(append([]corev1.VolumeMount{}, mounts...), corev1.VolumeMount{Name: "session", MountPath: "/session"}, tmp,
		corev1.VolumeMount{Name: "job", MountPath: "/var/run/factory/job", ReadOnly: true})
	runMounts := append(append([]corev1.VolumeMount{}, mounts...),
		corev1.VolumeMount{Name: "session", MountPath: "/session", ReadOnly: true},
		corev1.VolumeMount{Name: "state", MountPath: "/session/" + discussionStateDir}, tmp)
	fetch := s.WorkspaceInit(with(corev1.EnvVar{Name: "FACTORY_JOB", Value: "/var/run/factory/job"},
		corev1.EnvVar{Name: "FACTORY_WRITABLE", Value: discussionStateDir}), initMounts, "/session")
	configure := corev1.Container{Name: "configure", Image: s.Image, Command: []string{"node", s.dataplaneDir() + "/runner.ts"},
		WorkingDir: "/session", Env: with(corev1.EnvVar{Name: "FACTORY_MODE", Value: "materialize-discussion"}), VolumeMounts: initMounts,
		TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError}
	runner := corev1.Container{Name: runnerContainer, Image: s.Image, Command: []string{"node", s.dataplaneDir() + "/runner.ts"},
		WorkingDir: "/session", VolumeMounts: runMounts, TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError,
		Env: with(corev1.EnvVar{Name: "FACTORY_MODE", Value: "discuss"}, corev1.EnvVar{Name: "FACTORY_TURNS", Value: "http"},
			corev1.EnvVar{Name: "FACTORY_PREMATERIALIZED", Value: "1"})}
	return corev1.Pod{ObjectMeta: meta, Spec: s.PodSpec([]corev1.Container{fetch, configure}, []corev1.Container{runner}, volumes, 0)}
}

// discussionStateDir is OpenCode's state directory in the session: the only writable path under it.
const discussionStateDir = ".opencode-state"

// remove deletes the discussion's pod, token Secret, job ConfigMap and files.
func (k *KubernetesDiscussions) remove(ctx context.Context, key discussion.Key) error {
	err := k.Site.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: DiscussionPodName(key)}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: DiscussionTokenName(key)}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: DiscussionJobName(key)}})
	_ = k.Files.Reclaim(discussion.Subject(key))
	return err
}

// host is the manager-side host: the serve-turns protocol over the relay, a watcher on the pod, and Close removing it.
func (k *KubernetesDiscussions) host(key discussion.Key, rel *discussion.Relay) discussion.Host {
	h := &podHost{ended: make(chan error, 1), stopWatch: make(chan struct{})}
	subject := discussion.Subject(key)
	stop := func() error {
		h.once.Do(func() { close(h.stopWatch) })
		k.Relays.Remove(subject, rel)
		rel.Close(nil)
		return k.remove(context.Background(), key)
	}
	h.StreamHost = discussion.NewStreamHost(rel.In(), rel.Out(), stop)
	go k.watch(key, rel, h)
	return h
}

// watch fails the host when its pod ends, vanishes or cannot start: the reason reaches the Discussion (never a stall).
func (k *KubernetesDiscussions) watch(key discussion.Key, rel *discussion.Relay, h *podHost) {
	interval := k.PollInterval
	if interval <= 0 {
		interval = 2 * time.Second
	}
	for {
		select {
		case <-h.stopWatch:
			return
		case <-time.After(interval):
		}
		reason := k.podTrouble(key)
		if reason == "" {
			continue
		}
		err := errors.New(reason)
		rel.Close(err)
		h.ended <- err
		return
	}
}

// podTrouble is why the discussion pod can no longer answer, or "" while it can.
func (k *KubernetesDiscussions) podTrouble(key discussion.Key) string {
	pod, err := k.Site.GetPod(context.Background(), DiscussionPodName(key))
	if err != nil {
		return ""
	}
	if pod == nil {
		return "the discussion pod disappeared"
	}
	switch pod.Status.Phase {
	case corev1.PodSucceeded, corev1.PodFailed:
		why := string(pod.Status.Phase)
		if pod.Status.Reason != "" {
			why += ", " + pod.Status.Reason
		}
		return fmt.Sprintf("the discussion pod ended (%s)", why)
	}
	if why := InitFailure(pod); why != "" {
		return "the discussion pod could not prepare its session: " + why
	}
	for _, st := range append(append([]corev1.ContainerStatus{}, pod.Status.InitContainerStatuses...), pod.Status.ContainerStatuses...) {
		if w := st.State.Waiting; w != nil && podStartFailures[w.Reason] {
			return fmt.Sprintf("the discussion pod cannot start: %s: %s", w.Reason, w.Message)
		}
	}
	return ""
}

// podStartFailures are container waiting reasons that mean a pod can never start.
var podStartFailures = map[string]bool{"ErrImagePull": true, "ImagePullBackOff": true, "InvalidImageName": true,
	"CreateContainerConfigError": true, "CreateContainerError": true}

type podHost struct {
	*discussion.StreamHost
	ended     chan error
	stopWatch chan struct{}
	once      sync.Once
}

// Ended implements discussion.Ender.
func (h *podHost) Ended() <-chan error { return h.ended }
