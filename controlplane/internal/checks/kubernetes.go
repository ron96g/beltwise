package checks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/egress"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/isolation"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// Check pod names and labels in the run namespace (deterministic, so a restarted manager reattaches).
const (
	LabelCheck    = "factory.ai-dlc.io/check"
	LabelCheckUID = "factory.ai-dlc.io/check-uid"
	// AnnotationEgressAllow on a check's egress token Secret is the profile's network.allow it was granted (ADR-0202).
	AnnotationEgressAllow = "factory.ai-dlc.io/egress-allow"
	checkContainer        = "check"
	// startAllowance is added to the check's timeout for the pod's deadline: the workspace fetch runs before it.
	startAllowance = 120
	// DefaultStartTimeout bounds how long a check pod may stay pending (scheduling, image pull) before it is an
	// infrastructure failure (ADR-0187 Resolved question 13).
	DefaultStartTimeout = 10 * time.Minute
)

// CheckPodName, CheckTokenName and CheckSubject name a CheckRun's pod, its token Secret and its token's subject. The
// subject contains a "/", so it can never be an AgentRun's name.
func CheckPodName(check string) string   { return check + "-check" }
func CheckTokenName(check string) string { return check + "-check-token" }
func CheckSubject(check string) string   { return "check/" + check }

// EgressTokenName and EgressSubject name a check's egress-proxy credential: its own token (audience egress, ADR-0202),
// kept for the check's whole life, apart from the single-use fetch token.
func EgressTokenName(check string) string { return check + "-check-egress" }
func EgressSubject(check string) string   { return "egress/check/" + check }

// EgressSite is the egress allowlist proxy check pods reach the internet through (ADR-0202).
type EgressSite struct {
	// ProxyURL is the proxy as pods reach it (http://host:port, the host in the pods' hostAliases).
	ProxyURL string
	// Grants registers what each check's egress token may reach.
	Grants egress.Granter
}

// proxyURL is the URL with the pod's egress token as the password, expanded by the kubelet from the token Secret.
func (s *EgressSite) proxyURL() string {
	scheme, rest, ok := strings.Cut(s.ProxyURL, "://")
	if !ok {
		scheme, rest = "http", s.ProxyURL
	}
	return scheme + "://egress:$(FACTORY_EGRESS_TOKEN)@" + rest
}

// KubernetesExecutor runs each CheckRun as one Pod in the run namespace (ADR-0187 §6), hardened like a runner pod
// (the shared PodSite). An init container fetches the candidate commit's workspace bundle from the runtime listener with
// a single-use check token (audience `check`) — the pod never mounts the mirror — into a writable emptyDir checkout; the
// check container runs the command there in the profile's image, with HOME/TMPDIR on a tmpfs and **no token**. The
// factory follows the check container's log into the live log (ADR-0152); the exit code is the verdict.
//
// It is a Poller: the CheckRun controller polls it and requeues, so a reconcile worker is never held for a whole check;
// the log follower lives in the executor between polls, and a restarted manager reattaches to the pod.
//
// Profile mapping on pods (ADR-0151, ADR-0199, ADR-0202): network `none`, or `allowlist` through the egress allowlist
// proxy when it is configured (open is refused); caches on the profile's shared claim when Caches is set, else (or when
// the claim cannot be provided) per-pod emptyDirs (ADR-0203); declared tools come from the profile's image (no installer runs).
type KubernetesExecutor struct {
	Site *backend.PodSite
	// Files holds the per-check workspace bundles (a root separate from the runs').
	Files *backend.RunFiles
	// MirrorRoot is the factory-owned mirrors' root the candidate commit is located in.
	MirrorRoot string
	// Tokens issues and revokes the check-scoped token.
	Tokens tokens.Issuer
	Logs   backend.PodLogStream
	// PollInterval is Execute's interval between polls; zero is one second.
	PollInterval time.Duration
	// StartTimeout bounds how long a pod may stay pending; zero is DefaultStartTimeout.
	StartTimeout time.Duration
	// Egress is the egress allowlist proxy; nil refuses a profile asking for network allowlist.
	Egress *EgressSite
	// Owners reads the CheckRuns (uncached) so RestoreEgress re-grants only live checks; nil re-grants every token.
	Owners client.Reader
	// Caches provides a profile's caches as its shared claim; nil gives every check emptyDir caches (ADR-0203).
	Caches *CacheClaims

	mu        sync.Mutex
	followers map[string]*follower
}

// follower is one check's log stream and evidence buffer, kept between polls.
type follower struct {
	uid        string
	reattached bool
	attachedAt time.Time
	live       io.Writer
	mu         sync.Mutex
	buf        bytes.Buffer
	streaming  bool
	streamed   sync.WaitGroup
	cancel     context.CancelFunc
	tokenSpent bool
	isolation  isolation.Effective
	// caches is the evidence header's caches description.
	caches string
}

func (f *follower) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.buf.Write(p)
	if f.live != nil {
		_, _ = f.live.Write(p)
	}
	return len(p), nil
}

// pullFailures are container waiting reasons that mean the check can never start: an infrastructure failure.
var pullFailures = map[string]bool{"ErrImagePull": true, "ImagePullBackOff": true, "InvalidImageName": true,
	"CreateContainerConfigError": true, "CreateContainerError": true}

// Execute runs the check to its end by polling (for callers that want a blocking executor).
func (e *KubernetesExecutor) Execute(ctx context.Context, req Request) (Result, error) {
	interval := e.PollInterval
	if interval <= 0 {
		interval = time.Second
	}
	for {
		res, done, err := e.Poll(ctx, req)
		if err != nil || done {
			return res, err
		}
		select {
		case <-ctx.Done():
			return Result{}, fmt.Errorf("%w (%w)", ctx.Err(), runtime.ErrTransient)
		case <-time.After(interval):
		}
	}
}

// Poll starts the check's pod, or reattaches to it, observes it once and returns its verdict when it ended. An API
// error is transient (runtime.ErrTransient); a check that cannot run is an error; a check that ran is a Result.
func (e *KubernetesExecutor) Poll(ctx context.Context, req Request) (Result, bool, error) {
	if req.Name == "" || req.UID == "" {
		return Result{}, false, errors.New("the kubernetes executor needs the CheckRun's name and UID")
	}
	if req.Commit == "" {
		return Result{}, false, errors.New("check has no candidate commit")
	}
	profile := req.Profile
	if profile.Env == nil {
		profile.Env = req.Env
	}
	if err := e.networkGranted(profile); err != nil {
		return Result{}, false, err
	}
	s := e.Site
	pod, err := s.GetPod(ctx, CheckPodName(req.Name))
	if err != nil {
		return Result{}, false, fmt.Errorf("read the check pod: %w (%w)", err, runtime.ErrTransient)
	}
	subject := CheckSubject(req.Name)
	f := e.follower(req.Name, req.UID)
	switch {
	case pod != nil && pod.Labels[LabelCheckUID] != backend.LabelValue(req.UID):
		_ = e.deleteObjects(ctx, req.Name)
		e.drop(req.Name)
		return Result{}, false, fmt.Errorf("a check pod of a previous CheckRun %q is being removed: %w", req.Name, runtime.ErrTransient)
	case pod == nil && e.Files.Started(subject, req.UID):
		e.finish(ctx, req.Name)
		return Result{}, false, errors.New("the check pod disappeared before the check finished")
	case pod == nil:
		eff, caches, err := e.create(ctx, req, profile)
		if err != nil {
			if !errors.Is(err, runtime.ErrTransient) {
				e.finish(ctx, req.Name)
			}
			return Result{}, false, err
		}
		f = e.attach(req, false)
		f.isolation, f.caches = eff, caches
		if f.live != nil {
			_, _ = io.WriteString(f.live, e.header(profile, eff, caches, req.Notes)+"\n")
		}
		return Result{}, false, nil
	case f == nil:
		// A pod this process did not start (or no longer follows): the manager restarted. Reattach.
		if err := s.AdoptToken(ctx, subject, CheckTokenName(req.Name)); err != nil {
			return Result{}, false, fmt.Errorf("adopt the check's token: %w (%w)", err, runtime.ErrTransient)
		}
		if e.egressed(profile) {
			if err := s.AdoptToken(ctx, EgressSubject(req.Name), EgressTokenName(req.Name)); err != nil {
				return Result{}, false, fmt.Errorf("adopt the check's egress token: %w (%w)", err, runtime.ErrTransient)
			}
			e.grant(req.Name, profile)
		}
		f = e.attach(req, true)
		f.isolation = backend.IsolationOf(pod)
		f.caches = cachesOf(profile, claimOf(pod), "")
		if f.live != nil {
			_, _ = io.WriteString(f.live, "[the factory restarted; following the check again]\n")
		}
	}

	res, done, err := e.observe(ctx, req, pod, f)
	if err != nil {
		e.finish(ctx, req.Name)
		return Result{}, false, err
	}
	if !done {
		return Result{}, false, nil
	}
	e.finish(ctx, req.Name)
	res.Log = clip(e.header(profile, f.isolation, f.caches, req.Notes) + "\n" + res.Log)
	res.ToolFailure = toolFailure(profile)
	res.IsolationClass, res.RuntimeClass, res.CanaryExempt = f.isolation.Class, f.isolation.RuntimeClass, f.isolation.CanaryExempt
	return res, true, nil
}

// observe reads the pod once: a failed start or fetch is an error; a terminal pod is the verdict. It never stalls.
func (e *KubernetesExecutor) observe(ctx context.Context, req Request, pod *corev1.Pod, f *follower) (Result, bool, error) {
	s := e.Site
	for _, st := range pod.Status.InitContainerStatuses {
		if t := st.State.Terminated; t != nil && t.ExitCode != 0 {
			return Result{}, false, fmt.Errorf("the check pod could not fetch the candidate commit (exit %d: %s)", t.ExitCode, strings.TrimSpace(t.Reason+" "+t.Message))
		}
		if t := st.State.Terminated; t != nil && t.ExitCode == 0 && !f.tokenSpent {
			// The fetch is done: the check token has no further use. Revoke it and drop its Secret, so a restart
			// cannot re-adopt it (ADR-0187 Resolved question 14).
			e.Tokens.Revoke(CheckSubject(req.Name))
			s.DeleteSecret(ctx, CheckTokenName(req.Name))
			f.tokenSpent = true
		}
		if w := st.State.Waiting; w != nil && pullFailures[w.Reason] {
			return Result{}, false, fmt.Errorf("the check pod cannot start: %s: %s", w.Reason, w.Message)
		}
	}
	main := containerStatus(pod)
	if main != nil {
		if w := main.State.Waiting; w != nil && pullFailures[w.Reason] {
			return Result{}, false, fmt.Errorf("the check pod cannot start: %s: %s", w.Reason, w.Message)
		}
		if main.State.Running != nil || main.State.Terminated != nil {
			e.stream(req.Name, f)
		}
	}
	switch pod.Status.Phase {
	case corev1.PodSucceeded, corev1.PodFailed:
		waitBounded(&f.streamed, 10*time.Second)
		f.mu.Lock()
		out := f.buf.String()
		f.mu.Unlock()
		if f.reattached {
			out = e.fullLog(ctx, req.Name)
		}
		if pod.Status.Reason == "DeadlineExceeded" {
			return Result{Passed: false, ExitCode: -1, Log: appendNote(out, fmt.Sprintf("check timed out after %ds", req.TimeoutSeconds))}, true, nil
		}
		if main == nil || main.State.Terminated == nil {
			return Result{}, false, fmt.Errorf("the check pod ended (%s %s) without an exit code", pod.Status.Phase, pod.Status.Reason)
		}
		code := int(main.State.Terminated.ExitCode)
		return Result{Passed: code == 0, ExitCode: code, Log: out}, true, nil
	}
	if main == nil || (main.State.Running == nil && main.State.Terminated == nil) {
		limit := e.StartTimeout
		if limit <= 0 {
			limit = DefaultStartTimeout
		}
		// Measured from the pod's creation, so the bound survives a manager restart.
		if s.Clock().Sub(pod.CreationTimestamp.Time) > limit && !pod.CreationTimestamp.IsZero() {
			return Result{}, false, fmt.Errorf("the check pod did not start within %s", limit)
		}
	}
	return Result{}, false, nil
}

// toolFailure says why a profile's declared tools are not there (ADR-0199): they come from the profile's own image;
// a profile without an image runs in the runner image, which carries none of them.
func toolFailure(profile backend.Profile) string {
	if len(profile.Tools) == 0 || profile.Image != "" {
		return ""
	}
	return fmt.Sprintf("tool %s could not be provisioned: on the kubernetes backend the tools come from the profile's image — declare an image that contains the tools in sandbox profile %q (ADR-0199)",
		toolNames(profile), profile.Name)
}

func toolNames(profile backend.Profile) string {
	names := make([]string, 0, len(profile.Tools))
	for _, t := range profile.Tools {
		names = append(names, t.Name)
	}
	return strings.Join(names, ", ")
}

func (e *KubernetesExecutor) follower(name, uid string) *follower {
	e.mu.Lock()
	defer e.mu.Unlock()
	f := e.followers[name]
	if f != nil && f.uid != uid {
		return nil
	}
	return f
}

func (e *KubernetesExecutor) attach(req Request, reattached bool) *follower {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.followers == nil {
		e.followers = map[string]*follower{}
	}
	f := &follower{uid: req.UID, reattached: reattached, attachedAt: e.Site.Clock(), live: req.Live}
	e.followers[req.Name] = f
	return f
}

func (e *KubernetesExecutor) drop(name string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if f := e.followers[name]; f != nil && f.cancel != nil {
		f.cancel()
	}
	delete(e.followers, name)
}

// stream starts following the check container's log once (from the reattach time after a restart).
func (e *KubernetesExecutor) stream(name string, f *follower) {
	f.mu.Lock()
	if f.streaming {
		f.mu.Unlock()
		return
	}
	f.streaming = true
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	f.mu.Unlock()
	var since *time.Time
	if f.reattached {
		t := f.attachedAt
		since = &t
	}
	f.streamed.Add(1)
	go func() {
		defer f.streamed.Done()
		rc, err := e.Logs.Stream(ctx, e.Site.Namespace, CheckPodName(name), checkContainer, since)
		if err != nil {
			return
		}
		defer rc.Close()
		_, _ = io.Copy(f, rc)
	}()
}

// create prepares the workspace bundle from the mirror holding the commit, the check-scoped token and the pod.
func (e *KubernetesExecutor) create(ctx context.Context, req Request, profile backend.Profile) (isolation.Effective, string, error) {
	s := e.Site
	// The isolation first: a class the cluster cannot serve is refused before anything is created (ADR-0198 §4).
	probe := corev1.Pod{}
	if _, err := s.Isolate(&probe, profile.IsolationClass, profile.RuntimeClassName, profile.AcceptWeakerIsolation); err != nil {
		return isolation.Effective{}, "", fmt.Errorf("the check's sandbox: %w", err)
	}
	mirror, err := ingest.Locate(ctx, e.MirrorRoot, req.Commit)
	if err != nil {
		return isolation.Effective{}, "", err
	}
	subject := CheckSubject(req.Name)
	if _, _, err := e.Files.Prepare(ctx, subject, req.UID, []runtime.Seed{{Repository: "candidate", Commit: req.Commit, Path: mirror}}); err != nil {
		return isolation.Effective{}, "", fmt.Errorf("prepare the check's workspace: %w", err)
	}
	deadline := int64(req.TimeoutSeconds)
	if deadline > 0 {
		deadline += startAllowance
	}
	lifetime := time.Hour
	if deadline > 0 {
		lifetime = time.Duration(deadline) * time.Second
	}
	token, err := e.Tokens.Issue(subject, tokens.Grant{TTL: lifetime, Audience: tokens.AudienceCheck})
	if err != nil {
		return isolation.Effective{}, "", err
	}
	labels := map[string]string{LabelCheck: req.Name, LabelCheckUID: req.UID, backend.LabelNamespace: req.Namespace}
	if err := s.CreateTokenSecret(ctx, s.Meta(CheckTokenName(req.Name), req.Name, labels), token, tokens.AudienceCheck, lifetime); err != nil {
		return isolation.Effective{}, "", fmt.Errorf("deliver the check token: %w (%w)", err, runtime.ErrTransient)
	}
	if e.egressed(profile) {
		et, err := e.Tokens.Issue(EgressSubject(req.Name), tokens.Grant{TTL: lifetime, Audience: tokens.AudienceEgress})
		if err != nil {
			return isolation.Effective{}, "", err
		}
		meta := s.Meta(EgressTokenName(req.Name), req.Name, labels)
		// The allowlist travels with the token, so a restarted manager rebuilds the grant before the check is polled.
		meta.Annotations[AnnotationEgressAllow] = strings.Join(profile.NetworkAllow, ",")
		if err := s.CreateTokenSecret(ctx, meta, et, tokens.AudienceEgress, lifetime); err != nil {
			return isolation.Effective{}, "", fmt.Errorf("deliver the check's egress token: %w (%w)", err, runtime.ErrTransient)
		}
		e.grant(req.Name, profile)
	}
	claim, why := e.cacheClaim(ctx, profile)
	pod, err := e.pod(s.Meta(CheckPodName(req.Name), req.Name, labels), req, profile, deadline, claim)
	if err != nil {
		return isolation.Effective{}, "", err
	}
	eff, err := s.Isolate(&pod, profile.IsolationClass, profile.RuntimeClassName, profile.AcceptWeakerIsolation)
	if err != nil {
		return isolation.Effective{}, "", err
	}
	if err := s.Client.Create(ctx, &pod); err != nil {
		return isolation.Effective{}, "", fmt.Errorf("create the check pod: %w (%w)", err, runtime.ErrTransient)
	}
	return eff, cachesOf(profile, claim, why), e.Files.MarkStarted(subject, req.UID)
}

// pod is the hardened check pod. Only the init container holds the token; the check container gets the checkout, the
// profile's env, the caches and the scope env (ADR-0155), unchanged, and the image's own PATH (ADR-0199).
func (e *KubernetesExecutor) pod(meta metav1.ObjectMeta, req Request, profile backend.Profile, deadline int64, claim string) (corev1.Pod, error) {
	s := e.Site
	env, mounts, volumes := s.Transport(CheckTokenName(req.Name))
	env = append(env,
		corev1.EnvVar{Name: "FACTORY_SESSION", Value: "/candidate"},
		corev1.EnvVar{Name: "FACTORY_BASE_COMMIT", Value: req.Commit},
		corev1.EnvVar{Name: "HOME", Value: "/tmp"})
	base := []corev1.VolumeMount{{Name: "candidate", MountPath: "/candidate"}, {Name: "tmp", MountPath: "/tmp"}}
	volumes = append(volumes,
		corev1.Volume{Name: "candidate", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
		corev1.Volume{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{Medium: corev1.StorageMediumMemory}}})
	egressed := e.egressed(profile)
	if egressed {
		// The canary also proves the proxy refuses a host off the allowlist (ADR-0202 §4).
		env = append(env, egressToken(req.Name), corev1.EnvVar{Name: "FACTORY_CANARY_EGRESS_PROXY", Value: e.Egress.proxyURL()})
	}
	init := s.WorkspaceInit(env, append(append([]corev1.VolumeMount{}, mounts...), base...), "/candidate")

	checkEnv := map[string]string{"HOME": "/tmp", "TMPDIR": "/tmp"}
	for k, v := range profile.Env {
		checkEnv[k] = v
	}
	checkMounts := append([]corev1.VolumeMount{}, base...)
	if claim != "" && len(profile.Caches) > 0 {
		// The profile's shared claim, whole at /cache: each cache is a directory the tool creates itself, so no
		// kubelet-created subPath with root ownership is in the way (ADR-0203).
		volumes = append(volumes, corev1.Volume{Name: cacheVolume, VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}})
		checkMounts = append(checkMounts, corev1.VolumeMount{Name: cacheVolume, MountPath: "/cache"})
	}
	for _, c := range profile.Caches {
		if err := validCache(c); err != nil {
			return corev1.Pod{}, fmt.Errorf("sandbox profile %q: %w", profile.Name, err)
		}
		if claim == "" {
			vol := "cache-" + c.Name
			volumes = append(volumes, corev1.Volume{Name: vol, VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}})
			checkMounts = append(checkMounts, corev1.VolumeMount{Name: vol, MountPath: "/cache/" + c.Name})
		}
		checkEnv[c.Env] = "/cache/" + c.Name
	}
	keys := make([]string, 0, len(checkEnv))
	for k := range checkEnv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var cenv []corev1.EnvVar
	if egressed {
		// The proxy settings override the profile's; the token comes first so the kubelet expands $(FACTORY_EGRESS_TOKEN).
		for k, v := range backend.ProxyEnv(e.Egress.proxyURL(), "localhost,127.0.0.1") {
			checkEnv[k] = v
		}
		keys = keys[:0]
		for k := range checkEnv {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		cenv = append(cenv, egressToken(req.Name))
	}
	for _, k := range keys {
		cenv = append(cenv, corev1.EnvVar{Name: k, Value: checkEnv[k]})
	}
	image := profile.Image
	if image == "" {
		image = s.Image
	}
	check := corev1.Container{Name: checkContainer, Image: image, Command: []string{"sh", "-c", "cd /candidate && " + req.Command},
		WorkingDir: "/candidate", Env: cenv, VolumeMounts: checkMounts}
	return corev1.Pod{ObjectMeta: meta, Spec: s.PodSpec([]corev1.Container{init}, []corev1.Container{check}, volumes, deadline)}, nil
}

func validCache(c backend.Cache) error {
	if c.Name == "" || c.Env == "" || strings.ContainsAny(c.Name, "/. ") {
		return fmt.Errorf("invalid cache %q (%s)", c.Name, c.Env)
	}
	return nil
}

// cacheVolume is the check pod's volume of the profile's shared cache claim.
const cacheVolume = "cache"

// cacheClaim is the profile's shared claim, or "" and why not: a check never fails because its cache cannot be shared.
func (e *KubernetesExecutor) cacheClaim(ctx context.Context, profile backend.Profile) (string, string) {
	if e.Caches == nil || len(profile.Caches) == 0 {
		return "", ""
	}
	for _, c := range profile.Caches {
		if validCache(c) != nil {
			return "", ""
		}
	}
	claim, err := e.Caches.Ensure(ctx, profile.Name)
	if err != nil {
		return "", "shared cache unavailable: " + err.Error()
	}
	return claim, ""
}

// claimOf is the shared cache claim a check pod mounts, if any.
func claimOf(pod *corev1.Pod) string {
	for _, v := range pod.Spec.Volumes {
		if v.Name == cacheVolume && v.PersistentVolumeClaim != nil {
			return v.PersistentVolumeClaim.ClaimName
		}
	}
	return ""
}

// cachesOf is the evidence header's caches: each on the shared claim or a per-pod emptyDir, with why it is not shared.
func cachesOf(profile backend.Profile, claim, why string) string {
	if len(profile.Caches) == 0 {
		return "none"
	}
	where := "(emptyDir, not shared)"
	if claim != "" {
		where = "(pvc " + claim + ", shared)"
	} else if why != "" {
		where = "(emptyDir, not shared: " + why + ")"
	}
	var parts []string
	for _, c := range profile.Caches {
		parts = append(parts, c.Name+"→"+c.Env+" "+where)
	}
	return strings.Join(parts, ", ")
}

// header is the evidence's effective sandbox (ADR-0151): the backend, the network, the caches and where the tools
// come from (ADR-0199).
func (e *KubernetesExecutor) header(profile backend.Profile, eff isolation.Effective, caches string, notes []string) string {
	if caches == "" {
		caches = cachesOf(profile, "", "")
	}
	network := "none"
	if e.egressed(profile) {
		network = "allowlist via the egress proxy (" + strings.Join(profile.NetworkAllow, ", ") + ")"
	}
	h := fmt.Sprintf("=== sandbox: backend=kubernetes; network=%s; caches=%s ===", network, caches)
	if eff.Class != "" {
		h += "\n=== sandbox isolation: " + eff.String() + " ==="
	}
	if len(profile.Tools) > 0 {
		if profile.Image != "" {
			h += fmt.Sprintf("\n=== toolchain: tools=image (%s from %s) ===", toolNames(profile), profile.Image)
		} else {
			h += fmt.Sprintf("\n=== toolchain: FAILED %s: the profile declares no image that contains them ===", toolNames(profile))
		}
	}
	for _, n := range notes {
		h += "\n" + n
	}
	return h
}

// fullLog re-reads a terminal check container's whole log (a reattached check's evidence).
func (e *KubernetesExecutor) fullLog(ctx context.Context, name string) string {
	rc, err := e.Logs.Stream(ctx, e.Site.Namespace, CheckPodName(name), checkContainer, nil)
	if err != nil {
		return ""
	}
	defer rc.Close()
	data, _ := io.ReadAll(io.LimitReader(rc, 4*maxLogBytes))
	return string(data)
}

func containerStatus(pod *corev1.Pod) *corev1.ContainerStatus {
	for i := range pod.Status.ContainerStatuses {
		if pod.Status.ContainerStatuses[i].Name == checkContainer {
			return &pod.Status.ContainerStatuses[i]
		}
	}
	return nil
}

func waitBounded(wg *sync.WaitGroup, d time.Duration) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// finish removes the check's pod and token Secret, revokes its token, drops its files and its follower.
func (e *KubernetesExecutor) finish(ctx context.Context, name string) {
	_ = e.deleteObjects(ctx, name)
	e.Tokens.Revoke(CheckSubject(name))
	e.ungrant(name)
	_ = e.Files.Reclaim(CheckSubject(name))
	e.drop(name)
}

func (e *KubernetesExecutor) deleteObjects(ctx context.Context, name string) error {
	return e.Site.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: CheckPodName(name)}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: CheckTokenName(name)}},
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: EgressTokenName(name)}})
}

// ReclaimCheck implements Reclaimer: a deleted CheckRun's pod, token and files go; an error until the pod is gone.
func (e *KubernetesExecutor) ReclaimCheck(ctx context.Context, name string) error {
	if err := e.deleteObjects(ctx, name); err != nil {
		return err
	}
	if err := e.Site.Gone(ctx, CheckPodName(name)); err != nil {
		return err
	}
	e.Tokens.Revoke(CheckSubject(name))
	e.ungrant(name)
	e.drop(name)
	return e.Files.Reclaim(CheckSubject(name))
}

// networkGranted refuses a network the kubernetes backend cannot enforce (ADR-0202 §3): allowlist only through a
// configured egress proxy and with at least one valid entry; open never (the proxy does not serve an unfiltered tunnel).
func (e *KubernetesExecutor) networkGranted(profile backend.Profile) error {
	switch mode := profile.NetworkMode; mode {
	case "", "none":
		return nil
	case "allowlist":
		if e.Egress == nil {
			return fmt.Errorf("sandbox profile %q asks for network allowlist: the kubernetes backend grants only network none unless the egress allowlist proxy is configured (--egress-proxy-url, ADR-0202)", profile.Name)
		}
		allow, err := egress.ParseAllow(profile.NetworkAllow)
		if err != nil {
			return fmt.Errorf("sandbox profile %q: %w", profile.Name, err)
		}
		if len(allow) == 0 {
			return fmt.Errorf("sandbox profile %q asks for network allowlist with an empty allow list", profile.Name)
		}
		return nil
	default:
		return fmt.Errorf("sandbox profile %q asks for network %q: the kubernetes backend grants only network none, or allowlist through the egress proxy (ADR-0202)", profile.Name, mode)
	}
}

// egressed reports whether the check's pod reaches the internet through the egress proxy.
func (e *KubernetesExecutor) egressed(profile backend.Profile) bool {
	return e.Egress != nil && profile.NetworkMode == "allowlist"
}

func (e *KubernetesExecutor) grant(name string, profile backend.Profile) {
	allow, _ := egress.ParseAllow(profile.NetworkAllow)
	e.Egress.Grants.Grant(EgressSubject(name), egress.Grant{Allow: allow, RecordKey: transcript.CheckLogKey(name)})
}

// ungrant revokes a check's egress token and grant (a no-op for a check without egress).
func (e *KubernetesExecutor) ungrant(name string) {
	e.Tokens.Revoke(EgressSubject(name))
	if e.Egress != nil {
		e.Egress.Grants.Revoke(EgressSubject(name))
	}
}

// RestoreEgress rebuilds the egress grants of the live checks after a manager restart (ADR-0202 §6): each egress token
// Secret still in the run namespace is re-adopted (for its remaining lifetime) and its recorded allowlist granted, so a
// running check is not refused between the restart and its next poll. With Owners set, a Secret whose CheckRun is gone
// or terminal is skipped: its check no longer runs (ADR-0214).
func (e *KubernetesExecutor) RestoreEgress(ctx context.Context) error {
	if e.Egress == nil {
		return nil
	}
	var list corev1.SecretList
	if err := e.Site.Client.List(ctx, &list, client.InNamespace(e.Site.Namespace), client.HasLabels{LabelCheck}); err != nil {
		return fmt.Errorf("list the checks' egress tokens: %w", err)
	}
	for _, sec := range list.Items {
		name, ok := strings.CutSuffix(sec.Name, "-check-egress")
		raw, annotated := sec.Annotations[AnnotationEgressAllow]
		if !ok || !annotated || sec.DeletionTimestamp != nil {
			continue
		}
		if e.Owners != nil {
			done, err := backend.OwnerDone(ctx, e.Owners, &sec)
			if err != nil {
				return fmt.Errorf("read the owner of check %q: %w", name, err)
			}
			if done {
				continue
			}
		}
		allow, err := egress.ParseAllow(strings.Split(raw, ","))
		if err != nil || len(allow) == 0 {
			continue
		}
		if err := e.Site.AdoptToken(ctx, EgressSubject(name), sec.Name); err != nil {
			return fmt.Errorf("adopt the egress token of check %q: %w", name, err)
		}
		e.Egress.Grants.Grant(EgressSubject(name), egress.Grant{Allow: allow, RecordKey: transcript.CheckLogKey(name)})
	}
	return nil
}

// Start runs RestoreEgress once (a manager runnable).
func (e *KubernetesExecutor) Start(ctx context.Context) error { return e.RestoreEgress(ctx) }

// NeedLeaderElection is false: every replica serves the authorize route, so every replica rebuilds its grants.
func (e *KubernetesExecutor) NeedLeaderElection() bool { return false }

func egressToken(check string) corev1.EnvVar {
	return corev1.EnvVar{Name: "FACTORY_EGRESS_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
		LocalObjectReference: corev1.LocalObjectReference{Name: EgressTokenName(check)}, Key: "token"}}}
}
