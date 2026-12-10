package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/services"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// k1DiscRig is a run namespace, the shared runtime mux (bundle + discussion routes) and a kubernetes discussion
// launcher behind a discussion manager.
type k1DiscRig struct {
	c       client.Client
	ns      string
	repo    string
	commit  string
	issuer  tokens.Issuer
	files   *backend.RunFiles
	relays  *discussion.Relays
	base    string
	record  *transcript.Memory
	manager *discussion.Manager
}

func k1Discussions(t *testing.T) *k1DiscRig {
	t.Helper()
	c := definitionClient(t)
	r := &k1DiscRig{c: c, ns: k1RunNamespace(t, c), files: &backend.RunFiles{Root: t.TempDir()}, record: transcript.NewMemory()}
	r.repo, r.commit, _ = candidateRepo(t)
	r.restart(t)
	return r
}

// restart is a new control plane: a new issuer, relays, listener, launcher and manager over the same cluster and files.
func (r *k1DiscRig) restart(t *testing.T) {
	t.Helper()
	r.issuer = tokens.NewIssuer()
	r.relays = &discussion.Relays{}
	mux := services.NewMux(services.Handlers{ModelProxy: k1Marker("proxy"), MCP: k1Marker("mcp"), Outputs: k1Marker("outputs"),
		Workspace:        &services.WorkspaceHandler{Verifier: r.issuer, Bundles: r.files},
		DiscussionTurns:  &services.DiscussionTurnsHandler{Verifier: r.issuer, Turns: r.relays, Wait: 200 * time.Millisecond},
		DiscussionEvents: &services.DiscussionEventsHandler{Verifier: r.issuer, Turns: r.relays},
		Audiences:        r.issuer.(tokens.AudienceVerifier)})
	r.base, _ = k1Serve(t, services.RuntimeListener{Insecure: true}, mux, nil)
	site := k1Site(r.c, r.ns, r.issuer)
	launcher := &backend.KubernetesDiscussions{Site: &site, Files: r.files, Relays: r.relays, PollInterval: 20 * time.Millisecond}
	r.manager = &discussion.Manager{Launcher: launcher, Tokens: r.issuer, Recorder: r.record}
}

func (r *k1DiscRig) spec(name string) discussion.Spec {
	return discussion.Spec{Key: discussion.Key{Namespace: "default", Name: name}, WorkItem: "item-1", Model: "tier:fast",
		Agent: runtimepkg.Agent{ID: "discussion", System: "you discuss"},
		Seeds: []runtimepkg.Seed{{Repository: "app", Commit: r.commit, Path: r.repo}}}
}

// podToken is the token the discussion's pod got, read from its Secret.
func (r *k1DiscRig) podToken(t *testing.T, name string) string {
	t.Helper()
	var s corev1.Secret
	k1Get(t, r.c, r.ns, name+"-discussion-token", &s)
	return string(s.Data["token"])
}

// k1Pod plays a discussion pod's runner: it pulls control lines and posts protocol messages over the routes.
type k1Pod struct {
	t     *testing.T
	base  string
	token string
	after int
	sent  int
}

func (p *k1Pod) post(msgs ...string) int {
	p.t.Helper()
	body := fmt.Sprintf(`{"from":%d,"messages":[%s]}`, p.sent+1, strings.Join(msgs, ","))
	code, _ := k1Do(p.t, http.MethodPost, p.base+services.DiscussionEventsPath, p.token, []byte(body))
	if code == http.StatusNoContent {
		p.sent += len(msgs)
	}
	return code
}

// next long-polls until a control line arrives (or a non-204 answer).
func (p *k1Pod) next() (int, map[string]any) {
	p.t.Helper()
	for i := 0; i < 50; i++ {
		code, body := k1Do(p.t, http.MethodGet, fmt.Sprintf("%s%s?after=%d", p.base, services.DiscussionTurnsPath, p.after), p.token, nil)
		if code == http.StatusNoContent {
			continue
		}
		if code != http.StatusOK {
			return code, nil
		}
		var line struct {
			Seq     int            `json:"seq"`
			Message map[string]any `json:"message"`
		}
		if err := json.Unmarshal(body, &line); err != nil {
			p.t.Fatal(err)
		}
		p.after = line.Seq
		return code, line.Message
	}
	p.t.Fatal("no control line arrived")
	return 0, nil
}

func k1WaitPhase(t *testing.T, m *discussion.Manager, key discussion.Key, phase discussion.Phase) discussion.State {
	t.Helper()
	for i := 0; i < 400; i++ {
		if st := m.State(key); st.Phase == phase {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("discussion %s never reached %s (state %+v)", key.Name, phase, m.State(key))
	return discussion.State{}
}

// k1Converse sends one turn through the manager while the pod answers it, and returns what the manager streamed.
func k1Converse(t *testing.T, r *k1DiscRig, key discussion.Key, pod *k1Pod, text string) []discussion.Event {
	t.Helper()
	out, err := r.manager.Send(context.Background(), key, discussion.Message{Text: text})
	if err != nil {
		t.Fatal(err)
	}
	code, msg := pod.next()
	if code != http.StatusOK || msg["type"] != "turn" || msg["text"] != text {
		t.Fatalf("the pod got %d %v, want the turn %q", code, msg, text)
	}
	turn := msg["turn"].(string)
	if c := pod.post(fmt.Sprintf(`{"type":"event","turn":%q,"event":{"kind":"text","text":"because "}}`, turn),
		fmt.Sprintf(`{"type":"turn-end","turn":%q,"text":"because %s"}`, turn, text)); c != http.StatusNoContent {
		t.Fatalf("posting the answer: %d", c)
	}
	var events []discussion.Event
	for e := range out {
		events = append(events, e)
	}
	return events
}

// AC-K1-29: on the kubernetes backend a discussion is one warm, hardened pod (`<discussion>-discussion`) in the run
// namespace with a discussion-audience token Secret: the init container clones the item's code from the bundle route;
// a second init step writes the discussion's OpenCode config; the runner (serve-turns mode, turns over HTTP) mounts the
// session read-only with only OpenCode's state directory (and /tmp) writable; the discussion token reaches only the proxy, /mcp, its bundle and the turn routes.
func TestAC_K1_29_DiscussionPodPerDiscussion(t *testing.T) {
	r := k1Discussions(t)
	key := discussion.Key{Namespace: "default", Name: "disc-a"}
	if _, err := r.manager.Open(context.Background(), r.spec("disc-a")); err != nil {
		t.Fatal(err)
	}
	pod := k1WaitPod(t, r.c, r.ns, "disc-a-discussion")
	if pod.Labels["factory.ai-dlc.io/component"] != "discussion" || pod.Labels[backend.LabelNamespace] != "default" {
		t.Fatalf("labels = %v", pod.Labels)
	}
	s := pod.Spec
	if s.AutomountServiceAccountToken == nil || *s.AutomountServiceAccountToken || s.ServiceAccountName != "factory-runner" {
		t.Fatal("the discussion pod is not hardened like a runner pod")
	}
	for _, ctr := range append(append([]corev1.Container{}, s.InitContainers...), s.Containers...) {
		if sc := ctr.SecurityContext; sc == nil || !*sc.ReadOnlyRootFilesystem || sc.Capabilities.Drop[0] != "ALL" {
			t.Fatalf("container %s is not hardened", ctr.Name)
		}
	}
	env := map[string]string{}
	for _, e := range s.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["FACTORY_MODE"] != "discuss" || env["FACTORY_TURNS"] != "http" || env["FACTORY_MODEL"] != "tier:fast" {
		t.Fatalf("runner env = %v", env)
	}
	writable := map[string]bool{}
	for _, m := range s.Containers[0].VolumeMounts {
		if m.MountPath == "/session" && !m.ReadOnly {
			t.Fatal("the runner's checkout is writable")
		}
		if strings.HasPrefix(m.MountPath, "/session/") && !m.ReadOnly {
			writable[m.MountPath] = true
		}
	}
	// Only OpenCode's state directory (and /tmp) is writable: the agent, skills and inputs are read-only config.
	if len(writable) != 1 || !writable["/session/.opencode-state"] {
		t.Fatalf("writable mounts under the session = %v, want only .opencode-state", writable)
	}
	if len(s.InitContainers) != 2 || s.InitContainers[1].Name != "configure" {
		t.Fatalf("init containers = %d, want the code fetch and the config writer", len(s.InitContainers))
	}
	cenv := map[string]string{}
	for _, e := range s.InitContainers[1].Env {
		cenv[e.Name] = e.Value
	}
	if cenv["FACTORY_MODE"] != "materialize-discussion" || env["FACTORY_PREMATERIALIZED"] != "1" {
		t.Fatalf("the config is not written before the runner starts: init %v, runner %v", cenv, env)
	}
	for _, ic := range s.InitContainers {
		for _, m := range ic.VolumeMounts {
			if m.MountPath == "/session" && m.ReadOnly {
				t.Fatalf("init container %s cannot write the session", ic.Name)
			}
		}
	}

	tok := r.podToken(t, "disc-a")
	if subject, audience, ok := r.issuer.(tokens.AudienceVerifier).VerifyAudience(tok); !ok || audience != tokens.AudienceDiscussion ||
		subject != discussion.Subject(key) {
		t.Fatalf("pod token = %q %q %v", subject, audience, ok)
	}
	if code, body := k1Do(t, http.MethodGet, r.base+services.WorkspacePath, tok, nil); code != http.StatusOK || len(body) == 0 {
		t.Fatalf("the discussion's bundle: %d", code)
	}
	for _, path := range []string{"/v1/chat/completions", "/mcp"} {
		if code, _ := k1Do(t, http.MethodPost, r.base+path, tok, []byte("{}")); code != http.StatusOK {
			t.Errorf("discussion token on %s: %d, want the handler", path, code)
		}
	}
	for _, path := range []string{tools0OutputsPath, services.ExportPath, services.EventsPath, services.ResultPath} {
		if code, _ := k1Do(t, http.MethodPost, r.base+path, tok, []byte("{}")); code != http.StatusForbidden {
			t.Errorf("discussion token on %s: %d, want 403", path, code)
		}
	}
	runTok, _ := r.issuer.Issue("run-a", tokens.Grant{Audience: tokens.AudienceRun})
	if code, _ := k1Do(t, http.MethodGet, r.base+services.DiscussionTurnsPath+"?after=0", runTok, nil); code != http.StatusForbidden {
		t.Fatalf("a run token pulls discussion turns: %d, want 403", code)
	}
	_ = r.manager.Close(context.Background(), key)
	time.Sleep(100 * time.Millisecond)
}

const tools0OutputsPath = "/run/outputs"

// AC-K1-30: a discussion on a pod answers through the unchanged Sessions port: the pod announces readiness and pulls
// the turn over the runtime listener, its streamed text and its turn end reach the caller, the turns are recorded as
// reported entries only (rule 14); closing it revokes its token and deletes its pod and token Secret, so the pod's next
// poll is refused.
func TestAC_K1_30_DiscussionTurnsOverTheRuntimeListener(t *testing.T) {
	r := k1Discussions(t)
	key := discussion.Key{Namespace: "default", Name: "disc-b"}
	ctx := context.Background()
	if _, err := r.manager.Open(ctx, r.spec("disc-b")); err != nil {
		t.Fatal(err)
	}
	k1WaitPod(t, r.c, r.ns, "disc-b-discussion")
	pod := &k1Pod{t: t, base: r.base, token: r.podToken(t, "disc-b")}
	if c := pod.post(`{"type":"ready"}`); c != http.StatusNoContent {
		t.Fatalf("ready: %d", c)
	}
	// A retried batch is idempotent: the same ready again changes nothing.
	pod.sent = 0
	if c := pod.post(`{"type":"ready"}`); c != http.StatusNoContent {
		t.Fatalf("retried ready: %d", c)
	}
	k1WaitPhase(t, r.manager, key, discussion.Ready)
	events := k1Converse(t, r, key, pod, "why does it return early?")
	if len(events) < 2 || events[0].Text != "because " || events[len(events)-1].Kind != discussion.EventEnd ||
		events[len(events)-1].Text != "because why does it return early?" {
		t.Fatalf("streamed = %+v", events)
	}
	entries, _ := r.record.Entries(ctx, discussion.Subject(key))
	roles := map[string]bool{}
	for _, e := range entries {
		if e.Source != transcript.Reported && e.Role != discussion.RoleSessionStart { // the launch is the factory's own record (ADR-0213)
			t.Fatalf("a discussion turn was recorded as %s", e.Source)
		}
		roles[e.Role] = true
	}
	if !roles["user"] || !roles["assistant"] {
		t.Fatalf("recorded roles = %v", roles)
	}

	if err := r.manager.Close(ctx, key); err != nil {
		t.Fatal(err)
	}
	if !k1Gone(t, r.c, r.ns, "disc-b-discussion", &corev1.Pod{}) || !k1Gone(t, r.c, r.ns, "disc-b-discussion-token", &corev1.Secret{}) {
		t.Fatal("closing the discussion left its pod or token Secret")
	}
	if code, _ := pod.next(); code != http.StatusUnauthorized && code != http.StatusGone {
		t.Fatalf("the pod's poll after close: %d, want 401 or 410", code)
	}
}

// AC-K1-31 is the data plane's (dataplane/test/acceptance/k1-runtime-transport.test.ts).

// AC-K1-32: a restarted control plane recovers a running discussion pod: the session is Ready again, the pod's token
// is re-adopted with its audience, the pod's next poll gets the new turn — never the turn it already took — and the
// idle timeout closes the recovered session (its pod deleted).
func TestAC_K1_32_DiscussionReattachesAfterRestart(t *testing.T) {
	r := k1Discussions(t)
	key := discussion.Key{Namespace: "default", Name: "disc-c"}
	ctx := context.Background()
	if _, err := r.manager.Open(ctx, r.spec("disc-c")); err != nil {
		t.Fatal(err)
	}
	k1WaitPod(t, r.c, r.ns, "disc-c-discussion")
	pod := &k1Pod{t: t, base: r.base, token: r.podToken(t, "disc-c")}
	pod.post(`{"type":"ready"}`)
	k1WaitPhase(t, r.manager, key, discussion.Ready)
	k1Converse(t, r, key, pod, "first")
	k1PodPhase(t, r.c, r.ns, "disc-c-discussion", corev1.PodRunning, "", k1Exited(0), &corev1.ContainerState{Running: &corev1.ContainerStateRunning{}})

	// The control plane restarts (no graceful close of pod hosts); the pod keeps polling the new one.
	r.restart(t)
	pod.base = r.base
	now := time.Now()
	r.manager.Now = func() time.Time { return now }
	r.manager.IdleTimeout = time.Minute
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = r.manager.Start(stop) }()
	st := k1WaitPhase(t, r.manager, key, discussion.Ready)
	if st.Turns != 0 || !st.Known {
		t.Fatalf("recovered state = %+v", st)
	}
	if subject, audience, ok := r.issuer.(tokens.AudienceVerifier).VerifyAudience(pod.token); !ok || audience != tokens.AudienceDiscussion ||
		subject != discussion.Subject(key) {
		t.Fatalf("the pod's token after the restart: %q %q %v", subject, audience, ok)
	}
	events := k1Converse(t, r, key, pod, "second") // k1Converse fails if the pod sees anything but this turn
	if events[len(events)-1].Text != "because second" {
		t.Fatalf("after the restart: %+v", events)
	}

	now = now.Add(2 * time.Minute)
	r.manager.Sweep()
	if st := r.manager.State(key); st.Phase != discussion.Idle {
		t.Fatalf("idle recovered session: %+v", st)
	}
	if !k1Gone(t, r.c, r.ns, "disc-c-discussion", &corev1.Pod{}) {
		t.Fatal("the idle timeout left the recovered pod")
	}
}

// AC-K1-33: a discussion whose pod ended or vanished fails with a readable reason, without a turn having to time out;
// the concurrency bound applies to pod sessions (beyond it Open is refused).
func TestAC_K1_33_DiscussionPodEndIsAFailure(t *testing.T) {
	r := k1Discussions(t)
	ctx := context.Background()
	for _, tc := range []struct{ name, want string }{{"disc-end", "the discussion pod ended (Failed, OOMKilled)"}, {"disc-gone", "the discussion pod disappeared"}} {
		key := discussion.Key{Namespace: "default", Name: tc.name}
		if _, err := r.manager.Open(ctx, r.spec(tc.name)); err != nil {
			t.Fatal(err)
		}
		k1WaitPod(t, r.c, r.ns, tc.name+"-discussion")
		pod := &k1Pod{t: t, base: r.base, token: r.podToken(t, tc.name)}
		pod.post(`{"type":"ready"}`)
		k1WaitPhase(t, r.manager, key, discussion.Ready)
		if tc.name == "disc-end" {
			k1PodPhase(t, r.c, r.ns, tc.name+"-discussion", corev1.PodFailed, "OOMKilled", k1Exited(0), nil)
		} else if err := r.c.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: tc.name + "-discussion", Namespace: r.ns}}, client.GracePeriodSeconds(0)); err != nil {
			t.Fatal(err)
		}
		st := k1WaitPhase(t, r.manager, key, discussion.Failed)
		if st.Message != tc.want {
			t.Fatalf("%s: message %q, want %q", tc.name, st.Message, tc.want)
		}
	}
	r.manager.MaxSessions = 1
	if _, err := r.manager.Open(ctx, r.spec("disc-x")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.manager.Open(ctx, r.spec("disc-y")); err != discussion.ErrBusy {
		t.Fatalf("beyond --max-discussions: %v, want ErrBusy", err)
	}
	k1WaitPod(t, r.c, r.ns, "disc-x-discussion")
	_ = r.manager.Close(ctx, discussion.Key{Namespace: "default", Name: "disc-x"})
	time.Sleep(100 * time.Millisecond) // let the hosts' watchers see their pods go
}

// AC-K1-34: on recovery the control plane reaps a discussion pod that is not running (pod, Secret and ConfigMap) with a
// Warning on its Discussion, and a turn a previous control plane sent but never got answered is recorded as failed
// ("control plane restarted"), so the console never shows it pending forever.
func TestAC_K1_34_RecoveryReapsAndFailsTheDanglingTurn(t *testing.T) {
	r := k1Discussions(t)
	ctx := context.Background()
	key := discussion.Key{Namespace: "default", Name: "disc-d"}
	if _, err := r.manager.Open(ctx, r.spec("disc-d")); err != nil {
		t.Fatal(err)
	}
	k1WaitPod(t, r.c, r.ns, "disc-d-discussion")
	pod := &k1Pod{t: t, base: r.base, token: r.podToken(t, "disc-d")}
	pod.post(`{"type":"ready"}`)
	k1WaitPhase(t, r.manager, key, discussion.Ready)
	if _, err := r.manager.Send(ctx, key, discussion.Message{Text: "never answered"}); err != nil {
		t.Fatal(err)
	}
	if code, msg := pod.next(); code != http.StatusOK || msg["type"] != "turn" {
		t.Fatalf("the pod got %d %v", code, msg)
	}
	k1PodPhase(t, r.c, r.ns, "disc-d-discussion", corev1.PodRunning, "", k1Exited(0), &corev1.ContainerState{Running: &corev1.ContainerStateRunning{}})

	dead := discussion.Key{Namespace: "default", Name: "disc-dead"}
	if _, err := r.manager.Open(ctx, r.spec("disc-dead")); err != nil {
		t.Fatal(err)
	}
	k1WaitPod(t, r.c, r.ns, "disc-dead-discussion")
	time.Sleep(50 * time.Millisecond)

	r.restart(t)
	// The dead pod ended while no control plane watched it.
	k1PodPhase(t, r.c, r.ns, "disc-dead-discussion", corev1.PodFailed, "Error", k1Exited(0), nil)
	events := record.NewFakeRecorder(8)
	r.manager.Events = events
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _ = r.manager.Start(stop) }()
	k1WaitPhase(t, r.manager, key, discussion.Ready)
	for i := 0; i < 200 && !k1Gone(t, r.c, r.ns, "disc-dead-discussion", &corev1.Pod{}); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !k1Gone(t, r.c, r.ns, "disc-dead-discussion", &corev1.Pod{}) || !k1Gone(t, r.c, r.ns, "disc-dead-discussion-token", &corev1.Secret{}) ||
		!k1Gone(t, r.c, r.ns, "disc-dead-discussion-job", &corev1.ConfigMap{}) {
		t.Fatal("the not-running discussion pod was not reaped with its Secret and ConfigMap")
	}
	select {
	case e := <-events.Events:
		if !strings.Contains(e, "HostReaped") {
			t.Fatalf("event = %q", e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no Warning for the reaped host")
	}
	if st := r.manager.State(dead); st.Known {
		t.Fatalf("the reaped discussion has a session: %+v", st)
	}
	entries, _ := r.record.Entries(ctx, discussion.Subject(key))
	last := entries[len(entries)-1]
	if last.Role != "error" || last.Content != discussion.RestartedReason {
		t.Fatalf("last recorded entry = %s %q, want the dangling turn failed", last.Role, last.Content)
	}
	_ = r.manager.Close(ctx, key)
	time.Sleep(100 * time.Millisecond)
}

// AC-K1-44: a discussion pod that never gets going (stuck retrying refused calls, never ready) does not live forever:
// the idle timeout closes its session and deletes the pod, its Secret and its ConfigMap.
func TestAC_K1_44_IdleTimeoutClosesAStuckDiscussionPod(t *testing.T) {
	r := k1Discussions(t)
	now := time.Now()
	r.manager.Now = func() time.Time { return now }
	r.manager.IdleTimeout = time.Minute
	key := discussion.Key{Namespace: "default", Name: "disc-stuck"}
	if _, err := r.manager.Open(context.Background(), r.spec("disc-stuck")); err != nil {
		t.Fatal(err)
	}
	k1WaitPod(t, r.c, r.ns, "disc-stuck-discussion")
	// The pod keeps being refused (its token unknown): it never posts ready.
	if code, _ := k1Do(t, http.MethodGet, r.base+services.DiscussionTurnsPath+"?after=0", "revoked", nil); code != http.StatusUnauthorized {
		t.Fatalf("a refused poll: %d", code)
	}
	now = now.Add(2 * time.Minute)
	r.manager.Sweep()
	if st := r.manager.State(key); st.Phase != discussion.Idle {
		t.Fatalf("stuck session after the idle timeout: %+v", st)
	}
	for i := 0; i < 200 && !k1Gone(t, r.c, r.ns, "disc-stuck-discussion", &corev1.Pod{}); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !k1Gone(t, r.c, r.ns, "disc-stuck-discussion", &corev1.Pod{}) || !k1Gone(t, r.c, r.ns, "disc-stuck-discussion-token", &corev1.Secret{}) ||
		!k1Gone(t, r.c, r.ns, "disc-stuck-discussion-job", &corev1.ConfigMap{}) {
		t.Fatal("the idle timeout left the stuck discussion's pod, Secret or ConfigMap")
	}
}
