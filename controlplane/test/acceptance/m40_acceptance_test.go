// Acceptance tests for M40 — discuss a work item with a live agent, ADR-0191. Registry: acceptance/criteria.yaml
// (ADR-0100).
package acceptance

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/findings"
	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/skill"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// m40Report is a schema-valid pr-review-report the discussion appends to.
const m40Report = `{"verdict":"partially-accepted","summary":"The change adds a cache to the resolver path.",` +
	`"rationale":"The cache is sound but the eviction is not bounded.","accepted":["the cache key"],` +
	`"requiredChanges":["bound the cache"],"findings":[{"severity":"blocking","path":"internal/cache/cache.go","line":12,"message":"The cache grows without bound."}]}`

type m40Rig struct {
	c        client.Client
	base     string
	launcher *discussion.FakeLauncher
	manager  *discussion.Manager
	issuer   tokens.Issuer
	recorder *transcript.Memory
	mcp      *mcp.Server
	rec      *controller.DiscussionReconciler
	now      time.Time
	mu       sync.Mutex
}

func discussionAgentCR() *factoryv1.Agent {
	return &factoryv1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "discussion", Namespace: "default"},
		Spec: factoryv1.AgentSpec{Role: "Discussion partner", Model: &factoryv1.AgentModel{Tier: "coding"},
			SkillRefs: []factoryv1.LocalRef{{Name: "review-discussion"}}, Tools: []string{"read", "grep", "glob", "edit", "propose_review_finding"},
			Prompt: "# Discussion partner"}}
}

// countingIssuer counts token renewals (Ensure) while issuing real tokens.
type countingIssuer struct {
	tokens.Issuer
	mu      sync.Mutex
	ensured int
}

func (c *countingIssuer) Ensure(run string, g tokens.Grant) (string, error) {
	c.mu.Lock()
	c.ensured++
	c.mu.Unlock()
	return c.Issuer.Ensure(run, g)
}

func renewals(i tokens.Issuer) int {
	c := i.(*countingIssuer)
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ensured
}

func newM40Rig(t *testing.T, objs ...client.Object) *m40Rig {
	t.Helper()
	base := []client.Object{
		artifactTypeResource(t, "pr-review-report"),
		discussionAgentCR(),
		&factoryv1.Skill{ObjectMeta: metav1.ObjectMeta{Name: "review-discussion", Namespace: "default"},
			Spec: factoryv1.SkillSpec{Description: "discuss", Instructions: "body"}},
		&factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "item-d", Namespace: "default", UID: "uid-item-d"},
			Spec: factoryv1.WorkItemSpec{Title: "Review PR 7", SourceRef: factoryv1.LocalRef{Name: "manual"}, Revision: "abc123"}},
		&factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: "item-d-analyze-r1-pr-review-report", Namespace: "default",
			CreationTimestamp: at(1), OwnerReferences: ownedByItem("item-d")},
			Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-d"}, Stage: "analyze",
				ArtifactTypeRef: factoryv1.LocalRef{Name: "pr-review-report"}, Content: m40Report,
				ProducedBy: &factoryv1.LocalRef{Name: "item-d-analyze-r1"}}},
	}
	c := testClient(t, testScheme(t), append(base, objs...)...)
	r := &m40Rig{c: c, launcher: &discussion.FakeLauncher{}, issuer: &countingIssuer{Issuer: tokens.NewIssuer()}, recorder: transcript.NewMemory(), now: at(10).Time}
	r.manager = &discussion.Manager{Launcher: r.launcher, Tokens: r.issuer, Recorder: r.recorder, IdleTimeout: time.Minute,
		Now: func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }}
	svc := &discussion.Service{Sessions: r.manager, Client: c, Agents: &agent.K8sResolver{Client: c, Namespace: "default"},
		Skills: &skill.K8sResolver{Client: c, Namespace: "default"}}
	surface := tools.NewSurface(r.recorder)
	surface.Register(tools.ProposeReviewFindingDescriptor(), (&tools.FindingProposer{Client: c, Registry: findings.Default()}).Tool())
	r.mcp = &mcp.Server{Verifier: r.issuer, Surface: surface}
	r.base = uiServer(t, &ui.Handler{Client: c, Recorder: r.recorder, Namespace: "default", Discussions: svc,
		Findings: &findings.Amender{Client: c, Types: artifactResolver(c), Registry: findings.Default()}})
	r.rec = &controller.DiscussionReconciler{Client: c, Scheme: c.Scheme(), Sessions: r.manager}
	return r
}

func (r *m40Rig) advance(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

func (r *m40Rig) open(t *testing.T, item string) (int, ui.DiscussionSummary) {
	t.Helper()
	code, out := uiPostJSON(t, r.base, "/api/v1/workitems/"+item+"/discussion", "")
	var s ui.DiscussionSummary
	_ = json.Unmarshal(out, &s)
	return code, s
}

func (r *m40Rig) reconcile(t *testing.T, name string) factoryv1.Discussion {
	t.Helper()
	if _, err := r.rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: name}}); err != nil {
		t.Fatal(err)
	}
	var d factoryv1.Discussion
	if err := r.c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: name}, &d); err != nil {
		t.Fatal(err)
	}
	return d
}

func (r *m40Rig) waitPhase(t *testing.T, name string, want discussion.Phase) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.manager.State(discussion.Key{Namespace: "default", Name: name}).Phase != want {
		if time.Now().After(deadline) {
			t.Fatalf("phase = %q, want %q", r.manager.State(discussion.Key{Namespace: "default", Name: name}).Phase, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// turn posts one turn and returns the streamed events.
func (r *m40Rig) turn(t *testing.T, name, text string) (int, []discussion.Event) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"text": text})
	resp, err := http.Post(r.base+"/api/v1/discussions/"+name+"/turns", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var events []discussion.Event
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line, ok := strings.CutPrefix(sc.Text(), "data: ")
		if !ok {
			continue
		}
		var e discussion.Event
		if json.Unmarshal([]byte(line), &e) == nil {
			events = append(events, e)
		}
	}
	return resp.StatusCode, events
}

// AC-M40-1: opening records one Discussion per item (owned, agent, code state, principal); the controller writes
// Warming then Ready; a repeated open returns the same Discussion.
func TestAC_M40_1_OpenReachesReady(t *testing.T) {
	r := newM40Rig(t)
	r.launcher.Gate = make(chan struct{})
	code, s := r.open(t, "item-d")
	if code != http.StatusOK || s.Name != "item-d-discussion" {
		t.Fatalf("open = %d %+v", code, s)
	}
	d := r.reconcile(t, s.Name)
	if len(d.OwnerReferences) != 1 || d.OwnerReferences[0].Name != "item-d" || d.Spec.AgentRef.Name != "discussion" ||
		d.Spec.Commit != "abc123" || d.Spec.OpenedBy != ui.ConsolePrincipal {
		t.Fatalf("discussion = %+v %+v", d.ObjectMeta.OwnerReferences, d.Spec)
	}
	if d.Status.Phase != factoryv1.DiscussionWarming {
		t.Fatalf("phase while warming = %q", d.Status.Phase)
	}
	close(r.launcher.Gate)
	r.waitPhase(t, s.Name, discussion.Ready)
	if d = r.reconcile(t, s.Name); d.Status.Phase != factoryv1.DiscussionReady || d.Status.StartedAt == nil {
		t.Fatalf("status = %+v", d.Status)
	}
	if code, again := r.open(t, "item-d"); code != http.StatusOK || again.Name != s.Name || r.launcher.Launches() != 1 {
		t.Fatalf("re-open = %d %q, launches %d", code, again.Name, r.launcher.Launches())
	}
	if code, _ := r.open(t, "nope"); code != http.StatusNotFound {
		t.Fatalf("unknown item = %d", code)
	}
	if code, _ := uiGet(t, r.base, "/api/v1/workitems/item-d/discussion"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET on the open route = %d", code)
	}
}

// AC-M40-2: a turn streams text deltas, tool calls/results and the end with the full answer; the runtime's events are
// recorded as reported entries under the Discussion, apart from the observed record.
func TestAC_M40_2_TurnStreamsAndIsRecorded(t *testing.T) {
	r := newM40Rig(t)
	r.launcher.Reply = func(_ discussion.Spec, turn, text string) ([]discussion.Event, string) {
		return []discussion.Event{
			{Kind: discussion.EventToolCall, Tool: "read", Input: json.RawMessage(`{"filePath":"internal/cache/cache.go","offset":60,"limit":10}`)},
			{Kind: discussion.EventToolResult, Tool: "read", Text: "ok"},
			{Kind: discussion.EventText, Text: "`internal/cache/cache.go:67` "},
			{Kind: discussion.EventText, Text: "returns early."},
		}, "`internal/cache/cache.go:67` returns early."
	}
	_, s := r.open(t, "item-d")
	code, events := r.turn(t, s.Name, "check internal/cache/cache.go line 67")
	if code != http.StatusOK || len(events) < 5 {
		t.Fatalf("turn = %d %+v", code, events)
	}
	kinds := []string{}
	for _, e := range events {
		kinds = append(kinds, e.Kind)
	}
	if got := strings.Join(kinds, ","); !strings.HasSuffix(got, "tool-call,tool-result,text,text,end") {
		t.Fatalf("event kinds = %s", got)
	}
	if end := events[len(events)-1]; end.Text != "`internal/cache/cache.go:67` returns early." || end.Turn == "" {
		t.Fatalf("end = %+v", end)
	}
	subject := discussion.Subject(discussion.Key{Namespace: "default", Name: s.Name})
	entries, _ := r.recorder.Entries(context.Background(), subject)
	roles := map[string]bool{}
	for _, e := range entries {
		if e.Source != transcript.Reported && e.Role != discussion.RoleSessionStart { // the launch is the factory's own record (ADR-0213)
			t.Fatalf("a turn wrote an observed entry: %+v", e)
		}
		roles[e.Role] = true
	}
	if !roles["user"] || !roles["tool-call"] || !roles["assistant"] {
		t.Fatalf("recorded roles = %v", roles)
	}
	// A restarted control plane (a new manager over the same store) continues the record: nothing is dropped as a
	// duplicate sequence. The store keys entries by source, so the reported sequence continues from the reported ones.
	restarted := &discussion.Manager{Launcher: r.launcher, Tokens: r.issuer, Recorder: r.recorder}
	key := discussion.Key{Namespace: "default", Name: s.Name}
	d := factoryv1.Discussion{}
	_ = r.c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: s.Name}, &d)
	spec, err := (&discussion.Service{Client: r.c, Agents: &agent.K8sResolver{Client: r.c, Namespace: "default"},
		Skills: &skill.K8sResolver{Client: r.c, Namespace: "default"}}).Spec(context.Background(), &d)
	if err != nil {
		t.Fatal(err)
	}
	before := len(entries)
	if _, err := restarted.Open(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	for restarted.State(key).Phase != discussion.Ready {
		time.Sleep(5 * time.Millisecond)
	}
	ch, _ := restarted.Send(context.Background(), key, discussion.Message{Text: "after a restart"})
	for range ch {
	}
	if after, _ := r.recorder.Entries(context.Background(), subject); len(after) < before+2 {
		t.Fatalf("entries after a restart = %d, want at least %d", len(after), before+2)
	}

	code, out := uiGet(t, r.base, "/api/v1/discussions/"+s.Name)
	var got ui.DiscussionSummary
	_ = json.Unmarshal(out, &got)
	if code != http.StatusOK || len(got.Turns) < 3 || got.Turns[0].Role != "user" {
		t.Fatalf("history = %d %+v", code, got.Turns)
	}
	if code, _ := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/turns", `{"text":""}`); code != http.StatusBadRequest {
		t.Fatalf("empty turn = %d", code)
	}
	if code, _ := uiPostJSON(t, r.base, "/api/v1/discussions/nope/turns", `{"text":"x"}`); code != http.StatusNotFound {
		t.Fatalf("unknown discussion = %d", code)
	}
}

// AC-M40-3: a later turn goes to the running session — no second launch.
func TestAC_M40_3_LaterTurnReusesTheWarmSession(t *testing.T) {
	r := newM40Rig(t)
	_, s := r.open(t, "item-d")
	for i := 0; i < 3; i++ {
		if code, events := r.turn(t, s.Name, "question "+strconv.Itoa(i)); code != http.StatusOK || events[len(events)-1].Kind != discussion.EventEnd {
			t.Fatalf("turn %d = %d %+v", i, code, events)
		}
	}
	if n := r.launcher.Launches(); n != 1 {
		t.Fatalf("launches = %d, want 1", n)
	}
	if st := r.manager.State(discussion.Key{Namespace: "default", Name: s.Name}); st.Turns != 3 {
		t.Fatalf("turns = %d", st.Turns)
	}
}

// AC-M40-4: an idle session is closed and its token revoked, the Discussion reads Idle and the next turn starts a new
// session; beyond the limit an open is refused with 429.
func TestAC_M40_4_IdleTimeoutAndLimit(t *testing.T) {
	r := newM40Rig(t, &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "item-e", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "other", SourceRef: factoryv1.LocalRef{Name: "manual"}}})
	r.manager.MaxSessions = 1
	_, s := r.open(t, "item-d")
	r.turn(t, s.Name, "hello")
	token := r.launcher.Tokens()[0]
	if _, ok := r.issuer.Verify(token); !ok {
		t.Fatal("the discussion token is not valid while the session runs")
	}
	// The token slides: each turn renews the same token, so a long discussion keeps its access.
	if r.launcher.Tokens()[0] != token || renewals(r.issuer) < 2 {
		t.Fatalf("renewals = %d", renewals(r.issuer))
	}
	if code, _ := r.open(t, "item-e"); code != http.StatusTooManyRequests {
		t.Fatalf("open beyond the limit = %d", code)
	}
	r.advance(30 * time.Second)
	r.manager.Sweep()
	if st := r.manager.State(discussion.Key{Namespace: "default", Name: s.Name}); st.Phase != discussion.Ready {
		t.Fatalf("closed before the idle timeout: %+v", st)
	}
	// A turn longer than the idle timeout is never cut off by the sweep.
	release := make(chan struct{})
	r.launcher.Reply = func(_ discussion.Spec, _, text string) ([]discussion.Event, string) {
		<-release
		return nil, "slow: " + text
	}
	done := make(chan []discussion.Event)
	go func() { _, ev := r.turn(t, s.Name, "a long question"); done <- ev }()
	for r.manager.State(discussion.Key{Namespace: "default", Name: s.Name}).Turns < 2 {
		time.Sleep(5 * time.Millisecond)
	}
	r.advance(5 * time.Minute)
	r.manager.Sweep()
	if st := r.manager.State(discussion.Key{Namespace: "default", Name: s.Name}); st.Phase != discussion.Ready {
		t.Fatalf("a session in a turn was closed: %+v", st)
	}
	close(release)
	if ev := <-done; ev[len(ev)-1].Kind != discussion.EventEnd {
		t.Fatalf("long turn = %+v", ev)
	}
	r.launcher.Reply = nil
	r.advance(2 * time.Minute)
	r.manager.Sweep()
	if d := r.reconcile(t, s.Name); d.Status.Phase != factoryv1.DiscussionIdle || d.Status.Message == "" {
		t.Fatalf("status after idle = %+v", d.Status)
	}
	if _, ok := r.issuer.Verify(token); ok {
		t.Fatal("the token survived the idle close")
	}
	if r.launcher.Closed() != 1 {
		t.Fatalf("closed hosts = %d", r.launcher.Closed())
	}
	if code, events := r.turn(t, s.Name, "again"); code != http.StatusOK || events[len(events)-1].Kind != discussion.EventEnd {
		t.Fatalf("turn after idle = %d %+v", code, events)
	}
	if r.launcher.Launches() != 2 {
		t.Fatalf("launches = %d, want 2", r.launcher.Launches())
	}
}

func (r *m40Rig) propose(t *testing.T, caller, args string) map[string]any {
	t.Helper()
	if !strings.Contains(caller, "/") && strings.HasSuffix(caller, "-discussion") {
		caller = discussion.Subject(discussion.Key{Namespace: "default", Name: caller})
	}
	out, _ := callTool(t, r.mcp, r.issuer, caller, tools.ProposeReviewFindingTool, args)
	return out
}

func (r *m40Rig) summary(t *testing.T, name string) ui.DiscussionSummary {
	t.Helper()
	_, out := uiGet(t, r.base, "/api/v1/discussions/"+name)
	var s ui.DiscussionSummary
	if err := json.Unmarshal(out, &s); err != nil {
		t.Fatalf("summary: %v %s", err, out)
	}
	return s
}

// AC-M40-6: propose_review_finding is a Discussion's tool, validated against the live report type (ADR-0136 paths); a
// bad finding is a repair error and nothing is proposed; a good one is listed by the read route.
func TestAC_M40_6_ProposeValidatesAgainstTheReport(t *testing.T) {
	r := newM40Rig(t)
	_, s := r.open(t, "item-d")
	if out := r.propose(t, "item-d-analyze-r1", `{"severity":"blocking","message":"something is wrong here"}`); out["accepted"] != false {
		t.Fatalf("a run's token proposed: %v", out)
	}
	// Namespace-scoped (rule 9): the subject names the namespace; the same name in another namespace is not this one.
	other := discussion.Subject(discussion.Key{Namespace: "team-b", Name: s.Name})
	if out := r.propose(t, other, `{"severity":"non-blocking","message":"something is wrong here"}`); out["accepted"] != false {
		t.Fatalf("a discussion of another namespace proposed here: %v", out)
	}
	bad := r.propose(t, s.Name, `{"path":"internal/cache/cache.go:67","severity":"blocking","message":"the loop never ends"}`)
	if bad["accepted"] != false || !strings.Contains(fmtJSON(bad["violations"]), "line") {
		t.Fatalf("bad path = %v", bad)
	}
	if bad := r.propose(t, s.Name, `{"path":"/abs.go","severity":"urgent","message":"x"}`); bad["accepted"] != false {
		t.Fatalf("bad severity/message accepted: %v", bad)
	}
	if got := r.summary(t, s.Name); len(got.Proposals) != 0 {
		t.Fatalf("a refused finding was proposed: %+v", got.Proposals)
	}
	good := r.propose(t, s.Name, `{"path":"internal/cache/cache.go","line":67,"severity":"non-blocking","message":"The early return skips the eviction."}`)
	if good["accepted"] != true {
		t.Fatalf("good = %v", good)
	}
	id := good["proposal"].(map[string]any)["id"].(string)
	got := r.summary(t, s.Name)
	if len(got.Proposals) != 1 || got.Proposals[0].ID != id || got.Proposals[0].State != "proposed" ||
		got.Proposals[0].ArtifactType != "pr-review-report" || got.Proposals[0].Finding.Line != 67 {
		t.Fatalf("proposals = %+v", got.Proposals)
	}
}

func fmtJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func listItemArtifacts(t *testing.T, c client.Client) (live, superseded []factoryv1.Artifact) {
	t.Helper()
	var list factoryv1.ArtifactList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	for _, a := range list.Items {
		if factoryv1.IsSuperseded(a.Labels) {
			superseded = append(superseded, a)
		} else {
			live = append(live, a)
		}
	}
	return live, superseded
}

// AC-M40-7: confirm appends the (edited) finding as a new, schema-valid report version attributed to the discussion,
// superseding the old one and recording the decision; discard records only the decision; one decision per proposal.
func TestAC_M40_7_ConfirmAppendsANewReportVersion(t *testing.T) {
	r := newM40Rig(t)
	_, s := r.open(t, "item-d")
	p1 := r.propose(t, s.Name, `{"path":"internal/cache/cache.go","line":67,"severity":"non-blocking","message":"The early return skips the eviction."}`)["proposal"].(map[string]any)["id"].(string)
	p2 := r.propose(t, s.Name, `{"severity":"non-blocking","message":"Consider a benchmark for the cache."}`)["proposal"].(map[string]any)["id"].(string)

	code, out := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+p1+"/confirm", `{"message":"The early return at line 67 skips the eviction."}`)
	if code != http.StatusOK {
		t.Fatalf("confirm = %d %s", code, out)
	}
	live, superseded := listItemArtifacts(t, r.c)
	if len(live) != 1 || len(superseded) != 1 || superseded[0].Name != "item-d-analyze-r1-pr-review-report" {
		t.Fatalf("live %d superseded %d", len(live), len(superseded))
	}
	next := live[0]
	if next.Spec.Stage != "analyze" || next.Spec.ProducedBy.Name != "item-d-analyze-r1" || next.Annotations[findings.AnnotationDiscussion] != s.Name ||
		next.Annotations[findings.AnnotationProposal] != p1 || next.Annotations[findings.AnnotationConfirmedBy] != ui.ConsolePrincipal {
		t.Fatalf("new version = %+v %+v", next.ObjectMeta, next.Spec)
	}
	var doc struct {
		Findings []struct {
			Path     string `json:"path"`
			Line     int    `json:"line"`
			Message  string `json:"message"`
			RaisedBy []struct {
				Branch, FindingID string
			} `json:"raisedBy"`
		} `json:"findings"`
	}
	_ = json.Unmarshal([]byte(next.Spec.Content), &doc)
	last := doc.Findings[len(doc.Findings)-1]
	if len(doc.Findings) != 2 || last.Line != 67 || last.Message != "The early return at line 67 skips the eviction." ||
		len(last.RaisedBy) != 1 || last.RaisedBy[0].Branch != findings.DiscussionBranch || last.RaisedBy[0].FindingID != p1 {
		t.Fatalf("findings = %+v", doc.Findings)
	}
	typ, _ := artifactResolver(r.c).Resolve(context.Background(), "pr-review-report")
	if v, _ := typ.Schema.ValidateContent(next.Spec.Content); len(v) > 0 {
		t.Fatalf("the new version violates the schema: %v", v)
	}
	if code, _ := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+p1+"/confirm", ""); code != http.StatusConflict {
		t.Fatalf("second decision = %d", code)
	}
	if code, out := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+p2+"/discard", ""); code != http.StatusOK {
		t.Fatalf("discard = %d %s", code, out)
	}
	if live, _ := listItemArtifacts(t, r.c); len(live) != 1 || live[0].Name != next.Name {
		t.Fatal("a discard changed the report")
	}
	got := r.summary(t, s.Name)
	states := map[string]string{}
	for _, p := range got.Proposals {
		states[p.ID] = p.State
	}
	if states[p1] != "confirmed" || states[p2] != "discarded" || len(got.Decisions) != 2 {
		t.Fatalf("decisions = %+v proposals = %+v", got.Decisions, got.Proposals)
	}
	if code, _ := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/p-unknown/confirm", ""); code != http.StatusNotFound {
		t.Fatalf("unknown proposal = %d", code)
	}
	if code, _ := uiGet(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+p1+"/confirm"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET confirm = %d", code)
	}
}

// AC-M40-8: once the report's gate was decided (or its publication enqueued) after the report, a confirm is refused
// with 409 and nothing is appended.
func TestAC_M40_8_RefusedAfterTheGate(t *testing.T) {
	approval := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "item-d-analyze-gate", Namespace: "default", CreationTimestamp: at(2)},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-d"}, Stage: "analyze"}}
	r := newM40Rig(t, approval)
	_, s := r.open(t, "item-d")
	id := r.propose(t, s.Name, `{"severity":"non-blocking","message":"Consider a benchmark for the cache."}`)["proposal"].(map[string]any)["id"].(string)

	var ap factoryv1.Approval
	_ = r.c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: approval.Name}, &ap)
	ap.Spec.Decision = "approved"
	if err := r.c.Update(context.Background(), &ap); err != nil {
		t.Fatal(err)
	}
	code, out := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+id+"/confirm", "")
	if code != http.StatusConflict || !strings.Contains(string(out), "later round") {
		t.Fatalf("confirm after the gate = %d %s", code, out)
	}
	if live, superseded := listItemArtifacts(t, r.c); len(live) != 1 || len(superseded) != 0 {
		t.Fatal("a refused confirm changed the report")
	}
	if out := r.propose(t, s.Name, `{"severity":"non-blocking","message":"Consider another benchmark."}`); out["accepted"] != false {
		t.Fatalf("a proposal after the gate was accepted: %v", out)
	}
}

// AC-M40-5: the real OpenCode host serves turns inside bwrap (FACTORY_MODE=discuss): a turn that asks to check a file
// reads it with the native read tool (recorded) and answers from it; the next turn is answered by the same process;
// the model is offered no write or shell tool, the sandbox gets no provider key and the checkout stays unchanged.
func TestAC_M40_5_RealDiscussionHostInBwrap(t *testing.T) {
	requireBwrap(t)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available")
	}
	nodePath, _ = filepath.Abs(nodePath)
	t.Setenv("OPENAI_API_KEY", "sk-secret-should-not-leak")

	repo := gitRepo(t)
	const fileBody = "package foo\n\n// Answer is the discussed value.\nconst Answer = 42\n"
	if err := os.WriteFile(filepath.Join(repo, "foo.go"), []byte(fileBody), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "foo.go"}, {"-c", "user.email=t@t", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "foo"}} {
		if _, err := gitx.Run(context.Background(), repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	head, err := gitx.Run(context.Background(), repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	binDir, _ := filepath.Abs(filepath.Join("..", "..", "bin"))
	_ = os.MkdirAll(binDir, 0o755)
	socketPath := filepath.Join(binDir, "m40.sock")
	_ = os.Remove(socketPath)
	recorder := transcript.NewMemory()
	issuer := tokens.NewIssuer()
	upstream := &scriptedUpstream{script: []scriptedCall{{name: "read", args: `{"path":"foo.go"}`}}}
	mux := http.NewServeMux()
	mux.Handle("/v1/chat/completions", &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder})
	mux.Handle("/mcp", &mcp.Server{Verifier: issuer, Surface: tools.NewSurface(recorder)})
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = http.Serve(listener, mux) }()
	t.Cleanup(func() { _ = listener.Close() })

	runner, _ := filepath.Abs(filepath.Join("..", "..", "..", "dataplane", "runner.ts"))
	provider := backend.NewBwrapProvider(t.TempDir(), runner, nodePath, socketPath,
		[]string{filepath.Dir(nodePath), filepath.Dir(filepath.Dir(nodePath))})
	manager := &discussion.Manager{Launcher: &backend.BwrapDiscussions{Provider: provider}, Tokens: issuer, Recorder: recorder}
	key := discussion.Key{Namespace: "default", Name: "item-d-discussion"}
	spec := discussion.Spec{Key: key, WorkItem: "item-d", Model: "tier:coding",
		Agent:  runtime.Agent{ID: "discussion", System: "# Discussion partner", Mode: "primary", Steps: 10, Tools: []string{"read", "grep", "glob", "propose_review_finding"}},
		Inputs: []runtime.Input{{Type: "pr-review-report", Content: m40Report}},
		Seeds:  []runtime.Seed{{Repository: "demo", Commit: strings.TrimSpace(head), Path: repo}}}
	if _, err := manager.Open(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Close(context.Background(), key) })
	deadline := time.Now().Add(120 * time.Second)
	for manager.State(key).Phase != discussion.Ready {
		if st := manager.State(key); st.Phase == discussion.Failed || time.Now().After(deadline) {
			t.Fatalf("session did not become ready: %+v", st)
		}
		time.Sleep(200 * time.Millisecond)
	}

	send := func(text string) []discussion.Event {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		ch, err := manager.Send(ctx, key, discussion.Message{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		var out []discussion.Event
		for e := range ch {
			out = append(out, e)
		}
		return out
	}
	first := send("check foo.go")
	var read bool
	for _, e := range first {
		if e.Kind == discussion.EventToolCall && e.Tool == "read" {
			read = true
		}
	}
	if end := first[len(first)-1]; !read || end.Kind != discussion.EventEnd || end.Text == "" {
		t.Fatalf("first turn = %+v", first)
	}
	// The answer was produced from the file: the model call after the read carried its content.
	reqs := upstream.requests()
	if !strings.Contains(reqs[len(reqs)-1], "const Answer = 42") {
		t.Fatalf("the model never saw the file's content: %s", reqs[len(reqs)-1])
	}
	for _, r := range reqs {
		var body struct {
			Tools []struct {
				Function struct{ Name string } `json:"function"`
			} `json:"tools"`
		}
		_ = json.Unmarshal([]byte(r), &body)
		for _, tool := range body.Tools {
			switch tool.Function.Name {
			case "edit", "write", "bash", "patch", "apply_patch", "multiedit":
				t.Fatalf("the model was offered a write tool: %s", tool.Function.Name)
			}
		}
		if strings.Contains(r, "sk-secret-should-not-leak") {
			t.Fatal("the provider key reached the sandbox")
		}
	}
	second := send("and why 42?")
	if end := second[len(second)-1]; end.Kind != discussion.EventEnd {
		t.Fatalf("second turn = %+v", second)
	}
	if st := manager.State(key); st.Launches != 1 || st.Turns != 2 {
		t.Fatalf("state = %+v", st)
	}
	// AC-M40-13: New conversation in the same host — the agent's next model call no longer carries earlier turns.
	if _, err := manager.Reset(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	third := send("a fresh question")
	if end := third[len(third)-1]; end.Kind != discussion.EventEnd {
		t.Fatalf("turn after reset = %+v", third)
	}
	reqs = upstream.requests()
	if last := reqs[len(reqs)-1]; strings.Contains(last, "and why 42?") || !strings.Contains(last, "a fresh question") {
		t.Fatalf("the fresh conversation saw earlier turns: %s", last)
	}
	if st := manager.State(key); st.Launches != 1 {
		t.Fatalf("the reset relaunched the host: %+v", st)
	}
	entries, _ := recorder.Entries(context.Background(), discussion.Subject(key))
	var observedModel, reportedRead bool
	for _, e := range entries {
		observedModel = observedModel || (e.Source == transcript.Observed && e.Role == "model")
		reportedRead = reportedRead || (e.Source == transcript.Reported && e.Role == "tool-call" && strings.Contains(e.Content, "read"))
	}
	if !observedModel || !reportedRead {
		t.Fatalf("record: observed model %v, reported read %v", observedModel, reportedRead)
	}
	if got, _ := os.ReadFile(filepath.Join(repo, "foo.go")); string(got) != fileBody {
		t.Fatal("the seed changed")
	}
}

// AC-M40-7: a confirm interrupted between creating its version and superseding the old one heals on the next confirm:
// exactly one live version remains, the newest, carrying both findings.
func TestAC_M40_7_InterruptedConfirmHeals(t *testing.T) {
	const old = "item-d-analyze-r1-pr-review-report"
	var withFirst map[string]any
	_ = json.Unmarshal([]byte(m40Report), &withFirst)
	withFirst["findings"] = append(withFirst["findings"].([]any), map[string]any{"severity": "non-blocking", "message": "An earlier confirmed point.",
		"raisedBy": []any{map[string]any{"branch": "discussion", "findingId": "p-0"}}})
	content, _ := json.Marshal(withFirst)
	interrupted := &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: old + "-amend-p-0", Namespace: "default", OwnerReferences: ownedByItem("item-d"),
		Annotations: map[string]string{findings.AnnotationAmends: old, findings.AnnotationProposal: "p-0"}},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-d"}, Stage: "analyze",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "pr-review-report"}, Content: string(content), ProducedBy: &factoryv1.LocalRef{Name: "item-d-analyze-r1"}}}
	r := newM40Rig(t, interrupted)
	_, s := r.open(t, "item-d")
	id := r.propose(t, s.Name, `{"severity":"non-blocking","message":"Consider a benchmark for the cache."}`)["proposal"].(map[string]any)["id"].(string)
	if code, out := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+id+"/confirm", ""); code != http.StatusOK {
		t.Fatalf("confirm = %d %s", code, out)
	}
	live, superseded := listItemArtifacts(t, r.c)
	if len(live) != 1 || len(superseded) != 2 || live[0].Annotations[findings.AnnotationAmends] != interrupted.Name {
		t.Fatalf("live %v superseded %d", live, len(superseded))
	}
	if !strings.Contains(live[0].Spec.Content, "An earlier confirmed point.") || !strings.Contains(live[0].Spec.Content, "Consider a benchmark") {
		t.Fatalf("content = %s", live[0].Spec.Content)
	}
}

// AC-M40-8: a gate decided while the confirm is recording its version is caught by the re-check: the new version is
// rolled back, the old one stays live, and the confirm is refused.
func TestAC_M40_8_GateDecidedDuringConfirmRollsBack(t *testing.T) {
	approval := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "item-d-analyze-gate", Namespace: "default", CreationTimestamp: at(2)},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-d"}, Stage: "analyze"}}
	r := newM40Rig(t, approval)
	_, s := r.open(t, "item-d")
	id := r.propose(t, s.Name, `{"severity":"non-blocking","message":"Consider a benchmark for the cache."}`)["proposal"].(map[string]any)["id"].(string)
	racing := &racingClient{Client: r.c, approval: approval.Name}
	r.base = uiServer(t, &ui.Handler{Client: r.c, Recorder: r.recorder, Namespace: "default",
		Discussions: &discussion.Service{Sessions: r.manager, Client: r.c},
		Findings:    &findings.Amender{Client: racing, Types: artifactResolver(r.c), Registry: findings.Default()}})
	code, out := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+id+"/confirm", "")
	if code != http.StatusConflict || !racing.raced {
		t.Fatalf("confirm during a decision = %d %s (raced %v)", code, out, racing.raced)
	}
	if live, superseded := listItemArtifacts(t, r.c); len(live) != 1 || len(superseded) != 0 || live[0].Name != "item-d-analyze-r1-pr-review-report" {
		t.Fatalf("not rolled back: live %d superseded %d", len(live), len(superseded))
	}
}

// racingClient decides the gate right after the confirm creates its version (the race the re-check closes).
type racingClient struct {
	client.Client
	approval string
	raced    bool
}

func (c *racingClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if err := c.Client.Create(ctx, obj, opts...); err != nil {
		return err
	}
	if _, ok := obj.(*factoryv1.Artifact); ok && !c.raced {
		var ap factoryv1.Approval
		if err := c.Get(ctx, client.ObjectKey{Namespace: "default", Name: c.approval}, &ap); err != nil {
			return err
		}
		ap.Spec.Decision = "approved"
		c.raced = true
		return c.Update(ctx, &ap)
	}
	return nil
}

// AC-M40-12: a turn carries cited passages with their source; the agent reads them as quoted context before the
// message, and the record keeps the composed turn.
func TestAC_M40_12_TurnCarriesQuotes(t *testing.T) {
	r := newM40Rig(t)
	_, s := r.open(t, "item-d")
	body := `{"text":"Why is this blocking?","quotes":[{"text":"The cache grows without bound.","source":"item-d-analyze-r1-pr-review-report (pr-review-report)"},{"text":"returns early","source":"discussion answer"}]}`
	resp, err := http.Post(r.base+"/api/v1/discussions/"+s.Name+"/turns", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = bufio.NewReader(resp.Body).WriteTo(&strings.Builder{})
	resp.Body.Close()
	want := "> The cache grows without bound.\n>\n> — *item-d-analyze-r1-pr-review-report (pr-review-report)*\n\n> returns early\n>\n> — *discussion answer*\n\nWhy is this blocking?"
	if ctx := r.launcher.Context(); len(ctx) != 1 || ctx[0] != want {
		t.Fatalf("the agent read %q", ctx)
	}
	if got := r.summary(t, s.Name); len(got.Turns) == 0 || got.Turns[0].Role != "user" || got.Turns[0].Content != want {
		t.Fatalf("recorded = %+v", got.Turns)
	}
	if code, _ := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/turns", `{"text":"x","quotes":[{"text":"  "}]}`); code != http.StatusBadRequest {
		t.Fatalf("an empty quote = %d", code)
	}
}

// AC-M40-13: New conversation starts a fresh agent context in the same running host (no relaunch, same token); the
// record keeps the earlier turns behind a boundary and the read route shows only the current conversation; a pending
// proposal of the earlier conversation stays listed and confirmable.
func TestAC_M40_13_ResetKeepsTheWarmHost(t *testing.T) {
	r := newM40Rig(t)
	_, s := r.open(t, "item-d")
	r.turn(t, s.Name, "first question")
	r.turn(t, s.Name, "second question")
	id := r.propose(t, s.Name, `{"severity":"non-blocking","message":"Consider a benchmark for the cache."}`)["proposal"].(map[string]any)["id"].(string)
	if ctx := r.launcher.Context(); len(ctx) != 2 {
		t.Fatalf("context before reset = %q", ctx)
	}
	token := r.launcher.Tokens()[0]
	code, out := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/reset", "")
	var got ui.DiscussionSummary
	_ = json.Unmarshal(out, &got)
	if code != http.StatusOK || got.Conversation != 1 || len(got.Turns) != 0 || got.EarlierTurns < 4 {
		t.Fatalf("reset = %d %+v", code, got)
	}
	r.turn(t, s.Name, "a fresh question")
	if ctx := r.launcher.Context(); len(ctx) != 1 || ctx[0] != "a fresh question" {
		t.Fatalf("the agent still sees earlier turns: %q", ctx)
	}
	if r.launcher.Launches() != 1 || r.launcher.Closed() != 0 {
		t.Fatalf("launches %d closed %d — the sandbox was relaunched", r.launcher.Launches(), r.launcher.Closed())
	}
	if _, ok := r.issuer.Verify(token); !ok {
		t.Fatal("the reset revoked the token")
	}
	got = r.summary(t, s.Name)
	if len(got.Turns) != 2 || got.Turns[0].Content != "a fresh question" {
		t.Fatalf("current conversation = %+v", got.Turns)
	}
	entries, _ := r.recorder.Entries(context.Background(), discussion.Subject(discussion.Key{Namespace: "default", Name: s.Name}))
	var kept bool
	for _, e := range entries {
		kept = kept || e.Content == "first question"
	}
	if !kept {
		t.Fatal("the reset deleted history")
	}
	if len(got.Proposals) != 1 || got.Proposals[0].ID != id || got.Proposals[0].Conversation != 0 || got.Proposals[0].State != "proposed" {
		t.Fatalf("proposals = %+v", got.Proposals)
	}
	if code, _ := uiPostJSON(t, r.base, "/api/v1/discussions/"+s.Name+"/proposals/"+id+"/confirm", ""); code != http.StatusOK {
		t.Fatalf("confirm an earlier conversation's proposal = %d", code)
	}
	if code, _ := uiPostJSON(t, r.base, "/api/v1/discussions/nope/reset", ""); code != http.StatusNotFound {
		t.Fatalf("unknown = %d", code)
	}
	if code, _ := uiGet(t, r.base, "/api/v1/discussions/"+s.Name+"/reset"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET reset = %d", code)
	}
}
