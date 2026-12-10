package backend

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/ron96g/beltwise/controlplane/internal/isolation"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// The manager creates and removes runner pods, their token Secrets and job ConfigMaps in the run namespace only
// (ADR-0187 §2, Resolved question 2), and reads the runner's log (its reported events and result, §8).
// RBAC: the manager's rights in the run namespace (pods, pods/log, secrets, configmaps) are deliberately NOT kubebuilder
// markers — a marker would bind one fixed namespace, and config/default would move the Role into the manager's
// namespace. They live in config/runs/role.yaml, applied with the run namespace (ADR-0187 Resolved question 12); a test
// (AC-K1-36) checks that it covers every call the backend makes. In its own namespace the manager only reads the
// runtime listener's Service, to name its ClusterIP in the pods' /etc/hosts (--runtime-service):
// +kubebuilder:rbac:groups="",resources=services,verbs=get
// It lists the cluster's RuntimeClasses at startup, to refuse an isolation class it cannot serve (ADR-0198 §1):
// +kubebuilder:rbac:groups=node.k8s.io,resources=runtimeclasses,verbs=get;list

// Labels on everything the kubernetes backend creates for a run. Owner references cannot cross namespaces (the run
// namespace is not the AgentRun's), so the labels plus the AgentRun's cleanup finalizer (RunReclaimer) tie them to it.
const (
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelRun       = "factory.ai-dlc.io/run"
	LabelRunUID    = "factory.ai-dlc.io/run-uid"
	LabelWorkItem  = "factory.ai-dlc.io/work-item"
	LabelNamespace = "factory.ai-dlc.io/namespace"
	managedBy      = "software-factory"
	// AnnotationRun carries the full run name when the label value had to be shortened.
	AnnotationRun = "factory.ai-dlc.io/run-name"

	runnerContainer = "runner"
	tokenKey        = "token"
	caKey           = "ca.crt"
	// maxTailBytes and tailLines bound the log tail a failure message carries.
	maxTailBytes = 4 << 10
	tailLines    = 20
	// AnnotationTokenIssued and AnnotationTokenExpires record the delivered token's lifetime on its Secret, so a
	// restarted manager adopts it only for what remains of it (ADR-0187 Resolved question 11).
	AnnotationTokenIssued  = "factory.ai-dlc.io/token-issued-at"
	AnnotationTokenExpires = "factory.ai-dlc.io/token-expires-at"
	// AnnotationTokenAudience records the delivered token's audience (ADR-0187 Resolved question 14).
	AnnotationTokenAudience = "factory.ai-dlc.io/token-audience"
	// DefaultTerminalGrace is how long a pod may sit in a terminal phase before its missing result is a failure: the
	// runner posts its result before it exits, so this only covers the reconcile racing the post.
	DefaultTerminalGrace = 30 * time.Second
)

// DefaultRunNamespace is the default run namespace (config/runs); another is config/runs applied with it.
const DefaultRunNamespace = "factory-runs"

// PodLogs reads the tail of a runner container's log. It is diagnostics only — a failure message's context — never
// the run's report channel (that is the authenticated runtime routes, ADR-0187 Resolved question 10).
type PodLogs interface {
	Tail(ctx context.Context, namespace, pod, container string, lines int64) ([]byte, error)
}

// PodLogStream follows a container's log from its start (or from since): a check pod's output is the check's evidence,
// observed by the factory (ADR-0152), so here the pod log is the right channel.
type PodLogStream interface {
	Stream(ctx context.Context, namespace, pod, container string, since *time.Time) (io.ReadCloser, error)
}

// Stream implements PodLogStream (follow).
func (c ClientsetLogs) Stream(ctx context.Context, namespace, pod, container string, since *time.Time) (io.ReadCloser, error) {
	opts := &corev1.PodLogOptions{Container: container, Follow: true}
	if since != nil {
		t := metav1.NewTime(*since)
		opts.SinceTime = &t
	}
	return c.Clientset.CoreV1().Pods(namespace).GetLogs(pod, opts).Stream(ctx)
}

// ClientsetLogs is PodLogs and PodLogStream over the Kubernetes API.
type ClientsetLogs struct{ Clientset kubernetes.Interface }

// Tail implements PodLogs, bounded by lines and maxTailBytes.
func (c ClientsetLogs) Tail(ctx context.Context, namespace, pod, container string, lines int64) ([]byte, error) {
	limit := int64(maxTailBytes)
	return c.Clientset.CoreV1().Pods(namespace).GetLogs(pod, &corev1.PodLogOptions{Container: container, TailLines: &lines, LimitBytes: &limit}).DoRaw(ctx)
}

// KubernetesProvider implements runtime.Provider with one runner Pod per AgentRun in a dedicated run namespace
// (ADR-0187 §2). The pod clones its workspace from the runtime listener (§3), reaches the factory only over it with the
// run-scoped token (§1, §9), uploads its export and posts its events and result there (§4, Resolved question 10). The
// pods are the durable state: a restarted manager finds a run's pod by its deterministic name and reattaches (§8).
type KubernetesProvider struct {
	PodSite
	// Logs reads a pod's log tail for a failure message (diagnostics only).
	Logs  PodLogs
	Files *RunFiles
	// TerminalGrace bounds how long a terminal pod without a result is waited for; zero is DefaultTerminalGrace.
	TerminalGrace time.Duration
	// Caches provides the profile's shared cache claim (ADR-0203), mounted read-only in runs (ADR-0205); nil means
	// every cache is a per-pod emptyDir.
	Caches CacheClaimer
}

// CacheClaimer ensures a sandbox profile's shared cache claim and returns its name (ISP: the one call runs need).
type CacheClaimer interface {
	Ensure(ctx context.Context, profile string) (string, error)
}

// Names of a run's objects in the run namespace (deterministic, so a restart finds them).
func RunnerPodName(run string) string   { return run + "-runner" }
func RunnerTokenName(run string) string { return run + "-runner-token" }
func RunnerJobName(run string) string   { return run + "-runner-job" }

// Create returns the item's session; the pods are per run, so there is nothing to provision.
func (p *KubernetesProvider) Create(_ context.Context, spec runtime.SessionSpec) (runtime.Session, error) {
	return &kubeSession{provider: p, spec: spec}, nil
}

// kubeSession holds only the item's resolved spec and a suspend flag, in memory. That is a seam: the runs are per pod
// and durable, the session has no state worth keeping across a restart yet (a per-item pod would need it).
type kubeSession struct {
	provider *KubernetesProvider
	spec     runtime.SessionSpec
	status   runtime.SessionStatus
}

func (s *kubeSession) Status(context.Context) (runtime.SessionStatus, error) {
	if s.status == "" {
		return runtime.SessionReady, nil
	}
	return s.status, nil
}
func (s *kubeSession) Suspend(context.Context) error { s.status = runtime.SessionSuspended; return nil }
func (s *kubeSession) Resume(context.Context) error  { s.status = runtime.SessionReady; return nil }
func (s *kubeSession) Dispose(context.Context) error { s.status = runtime.SessionFailed; return nil }

// StartRun creates the run's token Secret, job ConfigMap and Pod, or reattaches to the pod a previous manager created.
func (s *kubeSession) StartRun(ctx context.Context, spec runtime.RunSpec, secrets runtime.Secrets) (runtime.Run, error) {
	p := s.provider
	run := &kubeRun{provider: p, name: spec.Run}
	pod, err := p.GetPod(ctx, RunnerPodName(spec.Run))
	switch {
	case err != nil:
		return nil, fmt.Errorf("read the runner pod: %w (%w)", err, runtime.ErrTransient)
	case pod != nil && pod.Labels[LabelRunUID] != LabelValue(spec.RunUID):
		// A pod of a previous AgentRun with the same name (its cleanup did not finish): remove it; a later reconcile
		// starts this run.
		_ = p.deleteObjects(ctx, spec.Run)
		return nil, fmt.Errorf("a runner pod of a previous run %q is being removed: %w", spec.Run, runtime.ErrTransient)
	case pod != nil:
		if err := p.AdoptToken(ctx, spec.Run, RunnerTokenName(spec.Run)); err != nil {
			return nil, fmt.Errorf("adopt the run's token: %w (%w)", err, runtime.ErrTransient)
		}
		run.isolation = IsolationOf(pod)
		run.image = runnerImage(pod)
		return run, nil
	case p.Files.Started(spec.Run, spec.RunUID):
		// The pod existed and is gone: the run is not re-executed; Poll reports the infrastructure failure.
		return run, nil
	}

	// The isolation first: a class the cluster cannot serve is refused before anything is created (ADR-0198 §4).
	profile := s.spec.Profile
	created := p.pod(p.Meta(RunnerPodName(spec.Run), spec.Run, map[string]string{}), spec, profile, "", "", "")
	iso := profile.Isolation
	if iso == nil {
		iso = &runtime.SandboxIsolation{}
	}
	eff, err := p.Isolate(&created, iso.Class, iso.RuntimeClassName, profile.AcceptWeakerIsolation)
	if err != nil {
		return nil, fmt.Errorf("the run's sandbox: %w", err)
	}
	run.isolation = eff
	repository, base, err := p.Files.Prepare(ctx, spec.Run, spec.RunUID, spec.Seeds)
	if err != nil {
		return nil, err
	}
	pieces, err := RunPieces(spec, s.spec.Profile)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{LabelRun: spec.Run, LabelRunUID: spec.RunUID, LabelWorkItem: s.spec.WorkItem, LabelNamespace: spec.Namespace}
	if err := createOrKeep(ctx, p.Client, &corev1.ConfigMap{ObjectMeta: p.Meta(RunnerJobName(spec.Run), spec.Run, labels), BinaryData: pieces}); err != nil {
		return nil, fmt.Errorf("deliver the run job: %w", err)
	}
	if err := p.CreateTokenSecret(ctx, p.Meta(RunnerTokenName(spec.Run), spec.Run, labels), secrets.ToolToken, tokens.AudienceRun, ttl(spec.TTLSeconds)); err != nil {
		return nil, fmt.Errorf("deliver the run token: %w", err)
	}
	created = p.pod(p.Meta(RunnerPodName(spec.Run), spec.Run, labels), spec, profile, p.cacheClaim(ctx, profile), repository, base)
	run.image = runnerImage(&created)
	if _, err := p.Isolate(&created, iso.Class, iso.RuntimeClassName, profile.AcceptWeakerIsolation); err != nil {
		return nil, err
	}
	if err := createOrKeep(ctx, p.Client, &created); err != nil {
		return nil, fmt.Errorf("create the runner pod: %w", err)
	}
	return run, p.Files.MarkStarted(spec.Run, spec.RunUID)
}

// pod is the hardened runner pod (ADR-0187 §5, the pod-spec part). An init container clones the workspace bundle into
// the session emptyDir and copies the job pieces beside it; the runner then works there.
func (p *KubernetesProvider) pod(meta metav1.ObjectMeta, spec runtime.RunSpec, profile runtime.SandboxProfile, claim, repository, base string) corev1.Pod {
	env, mounts, volumes := p.Transport(RunnerTokenName(spec.Run))
	env = append(env,
		corev1.EnvVar{Name: "FACTORY_SESSION", Value: "/session"},
		corev1.EnvVar{Name: "FACTORY_JOB", Value: "/var/run/factory/job"},
		corev1.EnvVar{Name: "FACTORY_RUN", Value: spec.Run},
		corev1.EnvVar{Name: "FACTORY_NAMESPACE", Value: spec.Namespace},
		corev1.EnvVar{Name: "FACTORY_MODEL", Value: spec.Model.Name},
		corev1.EnvVar{Name: "FACTORY_TASK", Value: spec.Task.User},
		corev1.EnvVar{Name: "FACTORY_MAX_STEPS", Value: strconv.Itoa(int(spec.MaxSteps))},
		corev1.EnvVar{Name: "FACTORY_TTL_SECONDS", Value: strconv.Itoa(int(spec.TTLSeconds))},
		corev1.EnvVar{Name: "FACTORY_REPORT", Value: "http"},
		corev1.EnvVar{Name: "HOME", Value: "/tmp"},
		corev1.EnvVar{Name: "LANG", Value: "C.UTF-8"},
	)
	if spec.Unit != "" {
		env = append(env, corev1.EnvVar{Name: "FACTORY_UNIT", Value: spec.Unit})
	}
	if repository != "" {
		env = append(env, corev1.EnvVar{Name: "FACTORY_REPOSITORY", Value: repository},
			corev1.EnvVar{Name: "FACTORY_BASE_COMMIT", Value: base})
	}
	mounts = append(mounts,
		corev1.VolumeMount{Name: "session", MountPath: "/session"},
		corev1.VolumeMount{Name: "tmp", MountPath: "/tmp"},
		corev1.VolumeMount{Name: "job", MountPath: "/var/run/factory/job", ReadOnly: true})
	volumes = append(volumes,
		corev1.Volume{Name: "session", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: "job", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: RunnerJobName(spec.Run)}}}})
	// The caches are the runner container's only: the init container keeps the runner image and never sees them.
	init := p.WorkspaceInit(env, mounts, "/session")
	env, mounts, volumes = runCaches(profile, claim, append([]corev1.EnvVar{}, env...), append([]corev1.VolumeMount{}, mounts...), volumes)
	runner := corev1.Container{Name: runnerContainer, Image: p.RunImage(profile), Command: []string{"node", p.dataplaneDir() + "/runner.ts"},
		WorkingDir: "/session", Env: env, VolumeMounts: mounts, TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError}
	podSpec := p.PodSpec([]corev1.Container{init}, []corev1.Container{runner}, volumes, int64(spec.TTLSeconds))
	return corev1.Pod{ObjectMeta: meta, Spec: podSpec}
}

// RunImage is the image a run's agent runs in: the profile's toolchain image, else the runner image (ADR-0205). The
// workspace init container always uses the runner image. A profile image must contain the runner (ADR-0204); one that
// does not ends the run as an infrastructure failure naming the image.
func (p *KubernetesProvider) RunImage(profile runtime.SandboxProfile) string {
	if profile.Image != "" {
		return profile.Image
	}
	return p.Image
}

// runnerImage is the runner container's image in a pod.
func runnerImage(pod *corev1.Pod) string {
	for _, c := range pod.Spec.Containers {
		if c.Name == runnerContainer {
			return c.Image
		}
	}
	return ""
}

// cacheClaim is the profile's shared cache claim when a read-only cache needs it, or "": a run never fails because a
// cache cannot be shared (the caches then are per-pod emptyDirs, as in checks).
func (p *KubernetesProvider) cacheClaim(ctx context.Context, profile runtime.SandboxProfile) string {
	if p.Caches == nil || profile.Name == "" {
		return ""
	}
	for _, c := range profile.Caches {
		if c.RunAccess != runtime.CacheRunScratch {
			claim, err := p.Caches.Ensure(ctx, profile.Name)
			if err != nil {
				return ""
			}
			return claim
		}
	}
	return ""
}

// runCaches mounts the profile's caches into a run (ADR-0205): the shared claim read-only at /cache with each
// readOnly cache's env at /cache/<name>; a scratch cache — or every cache without a claim — a writable per-pod
// emptyDir. A run never writes the shared claim.
func runCaches(profile runtime.SandboxProfile, claim string, env []corev1.EnvVar, mounts []corev1.VolumeMount, volumes []corev1.Volume) ([]corev1.EnvVar, []corev1.VolumeMount, []corev1.Volume) {
	shared := false
	for _, c := range profile.Caches {
		if c.Name == "" || c.Env == "" || strings.ContainsAny(c.Name, "/. ") {
			continue
		}
		path := "/scratch/" + c.Name
		if c.RunAccess != runtime.CacheRunScratch && claim != "" {
			path = "/cache/" + c.Name
			if !shared {
				shared = true
				volumes = append(volumes, corev1.Volume{Name: "cache", VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: true}}})
				mounts = append(mounts, corev1.VolumeMount{Name: "cache", MountPath: "/cache", ReadOnly: true})
			}
		} else {
			vol := "scratch-" + c.Name
			volumes = append(volumes, corev1.Volume{Name: vol, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
			mounts = append(mounts, corev1.VolumeMount{Name: vol, MountPath: path})
		}
		env = append(env, corev1.EnvVar{Name: c.Env, Value: path})
	}
	return env, mounts, volumes
}

// ttl is the run token's lifetime: the run's TTL, one hour when unset (as the issuer defaults it).
func ttl(seconds int32) time.Duration {
	if seconds <= 0 {
		return time.Hour
	}
	return time.Duration(seconds) * time.Second
}

// ReclaimRun removes the run's pod, token Secret, job ConfigMap and files (ADR-0133 §8). It returns an error until the
// pod is gone, so the AgentRun's finalizer outlives it and a re-created run of the same name never meets it.
func (p *KubernetesProvider) ReclaimRun(ctx context.Context, _, _, run string) error {
	if err := p.deleteObjects(ctx, run); err != nil {
		return err
	}
	if err := p.Gone(ctx, RunnerPodName(run)); err != nil {
		return err
	}
	return p.Files.Reclaim(run)
}

func (p *KubernetesProvider) deleteObjects(ctx context.Context, run string) error {
	return p.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: RunnerPodName(run)}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: RunnerTokenName(run)}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: RunnerJobName(run)}})
}

// endRun deletes what a finished run no longer needs: its token Secret (the run's identity; the controller revokes the
// token itself) and its workspace bundle. The pod stays until the run is reclaimed.
func (p *KubernetesProvider) endRun(ctx context.Context, run string) {
	p.DeleteSecret(ctx, RunnerTokenName(run))
	p.Files.DropWorkspace(run)
}

type kubeRun struct {
	provider  *KubernetesProvider
	name      string
	isolation isolation.Effective
	image     string
}

// Image implements runtime.ImageReporter.
func (r *kubeRun) Image() string { return r.image }

// Isolation implements runtime.IsolationReporter.
func (r *kubeRun) Isolation() (string, string) { return r.isolation.Class, r.isolation.RuntimeClass }

// CanaryExempt implements runtime.CanaryExemptReporter.
func (r *kubeRun) CanaryExempt() []string { return r.isolation.CanaryExempt }

// Poll derives the run's state from the result it posted (untrusted, parsed like bwrap's result.json) and its pod: an
// accepted result wins — and the ordering export → result → endRun holds, because the runtime surface accepts the
// result only after the export; a pending or running pod is not done; a pod that ended without a result is an
// infrastructure failure after a bounded grace, and one that disappeared is at once (ADR-0178: never stall). An API
// error is returned, so the controller backs off and records it.
func (r *kubeRun) Poll(ctx context.Context) (runtime.RunResult, bool, error) {
	p := r.provider
	if result := p.Files.Result(r.name); result != nil {
		p.endRun(ctx, r.name)
		return parseResult(result), true, nil
	}
	pod, err := p.GetPod(ctx, RunnerPodName(r.name))
	if err != nil {
		return runtime.RunResult{}, false, fmt.Errorf("read the runner pod: %w", err)
	}
	if pod == nil {
		p.endRun(ctx, r.name)
		return infraFailure("the runner pod disappeared before it reported a result"), true, nil
	}
	// A failed init step (the network canary, the workspace fetch) is an infrastructure failure at once, with its reason.
	if why := InitFailure(pod); why != "" {
		p.endRun(ctx, r.name)
		return infraFailure("the runner pod could not prepare the run: " + why), true, nil
	}
	if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed {
		return runtime.RunResult{}, false, nil
	}
	grace := p.TerminalGrace
	if grace <= 0 {
		grace = DefaultTerminalGrace
	}
	now := p.now()
	if now.Sub(p.Files.TerminalSince(r.name, now)) < grace {
		return runtime.RunResult{}, false, nil
	}
	p.endRun(ctx, r.name)
	why := string(pod.Status.Phase)
	if pod.Status.Reason != "" {
		why += ", " + pod.Status.Reason
	}
	msg := fmt.Sprintf("the runner pod ended (%s) without reporting a result", why)
	if img := runnerImage(pod); img != "" && img != p.Image {
		msg += fmt.Sprintf(" (the run used the sandbox profile's image %s, which must contain the factory runner at %s — build it FROM the runner image, ADR-0204)", img, p.dataplaneDir())
	}
	if p.Logs != nil {
		if tail, err := p.Logs.Tail(ctx, p.Namespace, pod.Name, runnerContainer, tailLines); err == nil && len(bytes.TrimSpace(tail)) > 0 {
			msg += "; log tail:\n" + string(bytes.TrimSpace(tail))
		}
	}
	return infraFailure(msg), true, nil
}

func infraFailure(msg string) runtime.RunResult {
	return runtime.RunResult{Status: runtime.RunFailed, Message: msg, FailureClass: runtime.FailureInfrastructure}
}

// Events returns the runner's reported events (untrusted), as posted to the runtime surface.
func (r *kubeRun) Events(_ context.Context, afterSeq int) ([]runtime.Event, error) {
	return r.provider.Files.Events(r.name, afterSeq), nil
}

// Export returns the bundle the runner uploaded to the runtime listener, or an empty export.
func (r *kubeRun) Export(context.Context) (runtime.Export, error) {
	return r.provider.Files.Export(r.name), nil
}

// Cancel stops the run: its pod and token go; the files stay until the run is reclaimed.
func (r *kubeRun) Cancel(ctx context.Context) error {
	return r.provider.deleteObjects(ctx, r.name)
}
