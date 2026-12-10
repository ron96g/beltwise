package backend

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/isolation"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

// PodSite is where and how the kubernetes backend creates its pods — runner pods (ADR-0187 §2) and check pods (§6)
// alike: the run namespace, the data-plane image, the runtime listener the pods reach, the dedicated ServiceAccount,
// and the token handling. One place for the hardening and the token lifecycle, so both kinds of pod get the same.
type PodSite struct {
	// Client must be uncached for the run namespace (the manager's cache watches the factory's namespace only).
	Client client.Client
	// Tokens re-registers a reattached pod's delivered token after a manager restart; optional.
	Tokens tokens.Adopter
	// Namespace is the run namespace (--run-namespace).
	Namespace string
	// Image is the data-plane image, pinned by digest or tag (--runner-image).
	Image string
	// DataplaneDir is where the image holds the data plane (runner.ts and src/).
	DataplaneDir string
	// RuntimeURL is the runtime listener's URL as pods reach it (--runtime-url).
	RuntimeURL string
	// CASecret names a Secret in the run namespace holding the listener's CA as `ca.crt`; empty for a plain-HTTP dev
	// listener (--runtime-ca-secret).
	CASecret string
	// ServiceAccount is the pods' dedicated ServiceAccount, bound to no RBAC (--runner-service-account).
	ServiceAccount string
	// Now is the clock (tests); nil is time.Now.
	Now func() time.Time
	// HostAliases name the runtime listener for the pods (its Service's ClusterIP under the RuntimeURL's host), so the
	// pods need no DNS: the run namespace allows no egress but to the listener (ADR-0187 §5).
	HostAliases []corev1.HostAlias
	// Isolation resolves a profile's isolation class to the RuntimeClass the pods run under (ADR-0198). nil means no
	// isolation is configured (tests): pods get the cluster's default runtime and no isolation is recorded.
	Isolation *isolation.Resolver
	// CanaryExempt names canary probes the operator exempted for this cluster (apiserver, ipv6): a known gap of its CNI.
	CanaryExempt []string
	// CanaryBound bounds the network canary's wait for a CNI that programs policy late; zero is the data plane's 3 s.
	CanaryBound time.Duration
}

func (s *PodSite) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Clock returns the site's current time.
func (s *PodSite) Clock() time.Time { return s.now() }

func (s *PodSite) dataplaneDir() string {
	if s.DataplaneDir == "" {
		return "/opt/factory/dataplane"
	}
	return s.DataplaneDir
}

// LabelValue fits a name into a label value (63 characters), keeping it unique with a hash suffix.
func LabelValue(v string) string {
	if len(v) <= 63 {
		return v
	}
	sum := sha256.Sum256([]byte(v))
	return strings.TrimRight(v[:54], "-_.") + "-" + hex.EncodeToString(sum[:])[:8]
}

// Meta is the metadata of one of a subject's objects in the run namespace: the given labels, plus the managed-by label
// and the subject's full name as an annotation.
func (s *PodSite) Meta(name, subject string, labels map[string]string) metav1.ObjectMeta {
	l := map[string]string{LabelManagedBy: managedBy}
	for k, v := range labels {
		l[k] = LabelValue(v)
	}
	return metav1.ObjectMeta{Name: name, Namespace: s.Namespace, Labels: l, Annotations: map[string]string{AnnotationRun: subject}}
}

// AnnotationCanaryExempt records the network-canary probes exempted for a pod (kind only, ADR-0187 §5).
const AnnotationCanaryExempt = "factory.ai-dlc.io/canary-exempt"

// LabelIsolationClass records a pod's isolation class, so a reattached run or check reports it.
const LabelIsolationClass = "factory.ai-dlc.io/isolation-class"

// Isolate resolves a workload's isolation (the profile's class, its RuntimeClass override, whether it accepts weaker
// isolation) and puts it on the pod: runtimeClassName and the class label. A class the cluster cannot serve is refused
// (an error wrapping isolation.ErrRefused and runtime.ErrInfrastructure) — never downgraded.
func (s *PodSite) Isolate(pod *corev1.Pod, class, override string, acceptWeaker bool) (isolation.Effective, error) {
	if s.Isolation == nil {
		return isolation.Effective{}, nil
	}
	eff, err := s.Isolation.Resolve(class, override, acceptWeaker)
	if err != nil {
		return isolation.Effective{}, fmt.Errorf("%w (%w)", err, runtime.ErrInfrastructure)
	}
	// An exempted canary probe is part of the pod's isolation record: what it was not checked for.
	if len(s.CanaryExempt) > 0 {
		eff.CanaryExempt = append([]string(nil), s.CanaryExempt...)
		if pod.Annotations == nil {
			pod.Annotations = map[string]string{}
		}
		pod.Annotations[AnnotationCanaryExempt] = strings.Join(eff.CanaryExempt, ",")
	}
	if eff.RuntimeClass != "" {
		pod.Spec.RuntimeClassName = ptr.To(eff.RuntimeClass)
	}
	if pod.Labels == nil {
		pod.Labels = map[string]string{}
	}
	pod.Labels[LabelIsolationClass] = eff.Class
	return eff, nil
}

// IsolationOf is the isolation a pod was created with (a reattached run or check).
func IsolationOf(pod *corev1.Pod) isolation.Effective {
	eff := isolation.Effective{Class: pod.Labels[LabelIsolationClass]}
	if v := pod.Annotations[AnnotationCanaryExempt]; v != "" {
		eff.CanaryExempt = strings.Split(v, ",")
	}
	if pod.Spec.RuntimeClassName != nil {
		eff.RuntimeClass = *pod.Spec.RuntimeClassName
	}
	return eff
}

// HardenedSecurityContext is every container's security context (ADR-0187 §5, the pod-spec part).
func HardenedSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: ptr.To(false),
		ReadOnlyRootFilesystem:   ptr.To(true),
		RunAsNonRoot:             ptr.To(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile:           &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

// PodSpec is a hardened, run-once pod: no ServiceAccount token, the dedicated ServiceAccount, non-root, RuntimeDefault
// seccomp, no service links, bounded by deadline (seconds; 0 = none). Containers get the hardened security context.
func (s *PodSite) PodSpec(init, main []corev1.Container, volumes []corev1.Volume, deadline int64) corev1.PodSpec {
	for i := range init {
		init[i].SecurityContext = HardenedSecurityContext()
		init[i].Env = safeCheckout(init[i])
	}
	for i := range main {
		main[i].SecurityContext = HardenedSecurityContext()
		main[i].Env = safeCheckout(main[i])
	}
	spec := corev1.PodSpec{
		RestartPolicy:                corev1.RestartPolicyNever,
		ServiceAccountName:           s.ServiceAccount,
		AutomountServiceAccountToken: ptr.To(false),
		EnableServiceLinks:           ptr.To(false),
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot:   ptr.To(true),
			RunAsUser:      ptr.To(int64(65532)),
			RunAsGroup:     ptr.To(int64(65532)),
			FSGroup:        ptr.To(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
		},
		InitContainers: init,
		Containers:     main,
		Volumes:        volumes,
		HostAliases:    s.HostAliases,
	}
	if deadline > 0 {
		spec.ActiveDeadlineSeconds = ptr.To(deadline)
	}
	return spec
}

// safeCheckout marks the container's working directory (the checkout it clones or works in) as a safe git directory:
// the emptyDir's root belongs to root (the pod's fsGroup owns its contents), so git would refuse it as of dubious
// ownership. Command-scope config (GIT_CONFIG_*) is protected configuration, so a repository cannot set it itself.
func safeCheckout(c corev1.Container) []corev1.EnvVar {
	if c.WorkingDir == "" {
		return c.Env
	}
	for _, e := range c.Env {
		if e.Name == "GIT_CONFIG_COUNT" {
			return c.Env
		}
	}
	return append(c.Env,
		corev1.EnvVar{Name: "GIT_CONFIG_COUNT", Value: "1"},
		corev1.EnvVar{Name: "GIT_CONFIG_KEY_0", Value: "safe.directory"},
		corev1.EnvVar{Name: "GIT_CONFIG_VALUE_0", Value: c.WorkingDir})
}

// Transport is how a pod container reaches the runtime listener: the URL, the token from its Secret and the CA.
func (s *PodSite) Transport(tokenSecret string) ([]corev1.EnvVar, []corev1.VolumeMount, []corev1.Volume) {
	env := []corev1.EnvVar{
		{Name: "FACTORY_TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: tokenSecret}, Key: tokenKey}}},
		{Name: "FACTORY_RUNTIME_URL", Value: s.RuntimeURL},
	}
	if s.CASecret == "" {
		return env, nil, nil
	}
	env = append(env, corev1.EnvVar{Name: "FACTORY_RUNTIME_CA", Value: "/var/run/factory/ca/" + caKey})
	return env,
		[]corev1.VolumeMount{{Name: "ca", MountPath: "/var/run/factory/ca", ReadOnly: true}},
		[]corev1.Volume{{Name: "ca", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{
			SecretName: s.CASecret, Items: []corev1.KeyToPath{{Key: caKey, Path: caKey}}}}}}
}

// WorkspaceInit is the init container that clones the workspace bundle from the runtime listener (ADR-0187 §3).
// It first runs the network canary (ADR-0187 §5): before any agent or check code starts, the pod proves it can reach
// neither an address outside the allow-list nor DNS, or it fails with the reason (an infrastructure failure).
func (s *PodSite) WorkspaceInit(env []corev1.EnvVar, mounts []corev1.VolumeMount, workdir string) corev1.Container {
	env = append(append([]corev1.EnvVar{}, env...), corev1.EnvVar{Name: "FACTORY_CANARY", Value: "1"})
	if len(s.CanaryExempt) > 0 {
		env = append(env, corev1.EnvVar{Name: "FACTORY_CANARY_EXEMPT", Value: strings.Join(s.CanaryExempt, ",")})
	}
	if s.CanaryBound > 0 {
		env = append(env, corev1.EnvVar{Name: "FACTORY_CANARY_BOUND_MS", Value: strconv.FormatInt(s.CanaryBound.Milliseconds(), 10)})
	}
	return corev1.Container{Name: "workspace", Image: s.Image, Command: []string{"node", s.dataplaneDir() + "/src/runner/fetch-workspace.mjs"},
		WorkingDir: workdir, Env: env, VolumeMounts: mounts, TerminationMessagePolicy: corev1.TerminationMessageFallbackToLogsOnError}
}

// InitFailure is why a pod's init step failed (its termination message), or "" while none did.
func InitFailure(pod *corev1.Pod) string {
	for _, st := range pod.Status.InitContainerStatuses {
		if t := st.State.Terminated; t != nil && t.ExitCode != 0 {
			msg := strings.TrimSpace(t.Message)
			if msg == "" {
				msg = t.Reason
			}
			return fmt.Sprintf("%s exited %d: %s", st.Name, t.ExitCode, msg)
		}
	}
	return ""
}

// CreateTokenSecret delivers a pod's token as a Secret annotated with its lifetime (ADR-0187 Resolved question 11).
func (s *PodSite) CreateTokenSecret(ctx context.Context, meta metav1.ObjectMeta, token string, audience tokens.Audience, lifetime time.Duration) error {
	issued := s.now().UTC()
	meta.Annotations[AnnotationTokenAudience] = string(audience)
	meta.Annotations[AnnotationTokenIssued] = issued.Format(time.RFC3339)
	meta.Annotations[AnnotationTokenExpires] = issued.Add(lifetime).Format(time.RFC3339)
	return createOrKeep(ctx, s.Client, &corev1.Secret{ObjectMeta: meta, Type: corev1.SecretTypeOpaque,
		Data: map[string][]byte{tokenKey: []byte(token)}})
}

// AdoptToken re-registers the token delivered in secret for subject, for its remaining lifetime only: a token that
// expired, or whose Secret is gone (the subject ended), is not adopted.
func (s *PodSite) AdoptToken(ctx context.Context, subject, secret string) error {
	if s.Tokens == nil {
		return nil
	}
	var sec corev1.Secret
	if err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: secret}, &sec); err != nil {
		return client.IgnoreNotFound(err)
	}
	t := string(sec.Data[tokenKey])
	expires, err := time.Parse(time.RFC3339, sec.Annotations[AnnotationTokenExpires])
	if t == "" || err != nil {
		return nil
	}
	remaining := expires.Sub(s.now())
	if remaining <= 0 {
		return nil
	}
	// The token keeps its audience across the restart: a check token stays a check token.
	return s.Tokens.Adopt(subject, t, tokens.Grant{TTL: remaining, Audience: tokens.Audience(sec.Annotations[AnnotationTokenAudience])})
}

// GetPod reads a pod of the run namespace; (nil, nil) when it does not exist.
func (s *PodSite) GetPod(ctx context.Context, name string) (*corev1.Pod, error) {
	var pod corev1.Pod
	err := s.Client.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: name}, &pod)
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pod, nil
}

// Delete removes the named objects of the run namespace (absent ones are fine).
func (s *PodSite) Delete(ctx context.Context, objs ...client.Object) error {
	var errs []error
	for _, o := range objs {
		o.SetNamespace(s.Namespace)
		if err := s.Client.Delete(ctx, o, client.GracePeriodSeconds(0)); client.IgnoreNotFound(err) != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// DeleteSecret removes one Secret of the run namespace.
func (s *PodSite) DeleteSecret(ctx context.Context, name string) {
	_ = s.Delete(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name}})
}

// Gone returns an error while the pod still exists, so a finalizer outlives it.
func (s *PodSite) Gone(ctx context.Context, name string) error {
	pod, err := s.GetPod(ctx, name)
	if err != nil {
		return err
	}
	if pod != nil {
		return fmt.Errorf("pod %s/%s is still terminating", s.Namespace, name)
	}
	return nil
}

func createOrKeep(ctx context.Context, c client.Client, obj client.Object) error {
	if err := c.Create(ctx, obj); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}
