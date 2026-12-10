// Acceptance tests for the `reply` publish effect, the `ticket-publication` gate and the servicedesk workflow (M21,
// ADR-0070, ADR-0129 §1/§2/§5): a registered `reply` effect posts the item's approved `customer-response` through the
// `publish-reply` outbox action only after its review stage approved, and workflows/servicedesk.yaml applies as a v2
// Workflow CR and flows classify → investigate → respond → response-review (human gate) → publish-response
// (ticket-publication gate) end to end. Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

// customerResponseMarkdown is the reply the support engineer drafted and a human approved.
const customerResponseMarkdown = "# Re: 404 on /healthz\n\n" +
	"The demo service returns 404 because `/healthz` is not a route; the liveness endpoint is `/healthz/live`.\n"

// recordingReplyPublisher is a fake ReplyPublisher that records every posted reply.
type recordingReplyPublisher struct {
	mu      sync.Mutex
	replies []source.ReplyRequest
}

func (p *recordingReplyPublisher) PostReply(_ context.Context, _ source.Source, _ string, reply source.ReplyRequest) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replies = append(p.replies, reply)
	return json.RawMessage(`{"id":"10001"}`), nil
}

// AC-M21-6: the `reply` effect enqueues a `publish-reply` OutboxMessage (a deterministic DNS-safe key, the effect's
// target source and the `{body, visibility}` payload) only after its `reviewStage` approved, and the handler delivers it
// through the source type's `ReplyPublisher` (a fake connector here), rejecting a visibility the source does not permit.
func TestAC_M21_6_ReplyEffectPublishesAfterApprovalAndTheHandlerDeliversIt(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("reply-publish",
		stage("review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:   "human-approval",
				Routes: map[string]factoryv1.GateRoute{"approve": {Next: "publish"}},
			}
		}),
		stage("publish", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{
				Type:        "reply",
				ArtifactRef: "customer-response",
				ReviewStage: "review",
				TargetRef:   &factoryv1.LocalRef{Name: "servicedesk"},
			}}}
		}),
	)
	item := itemOf("item-1", "reply-publish")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "manual"}
	// The approved reply the support engineer wrote.
	response := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-customer-response", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1", Namespace: "default"},
			Stage:           "respond",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "customer-response", Namespace: "default"},
			Content:         customerResponseMarkdown,
		},
	}
	c := testClient(t, scheme, workflow, item, response)

	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"manual":      {Name: "manual", Type: "manual"},
		"servicedesk": {Name: "servicedesk", Type: "jira", WriteBack: source.WriteBack{ReplyVisibilities: []string{"public", "internal"}}},
	}}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: &outbox.StoreOutbox{Client: c}, Sources: sources}
	ap := &controller.ApprovalReconciler{Client: c, Scheme: scheme}

	// The item reaches the review gate; the reply effect is NOT enqueued yet (the human has not approved).
	got := drive(t, wi, nil, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review", got.Status.Stage)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d before the decision, want 0 (the reply effect waits for its review stage)", len(msgs))
	}

	// The human approves the review; the item advances to publish and the reply effect is enqueued.
	approvals := listApprovals(t, c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1 (the review gate)", len(approvals))
	}
	approvals[0].Spec.Decision = "approve"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := ap.Reconcile(context.Background(), reconcileKey(approvals[0].Name)); err != nil {
		t.Fatal(err)
	}
	// AC-M37-16: not Done before the reply is delivered (ADR-0162): the item waits for its publication.
	got = drive(t, wi, nil, c, "item-1", reached(factoryv1.WorkItemPhase("Waiting")))
	if got.Status.Stage != "publish" || !strings.HasPrefix(got.Status.Message, "waiting for publication item-1-publish-reply") {
		t.Fatalf("phase/stage = %q/%q, want Waiting/publish: message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// Exactly one publish-reply message, with the deterministic DNS-safe key, targeting the effect's targetRef (not the
	// item's source) and carrying the reply's body and visibility.
	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 {
		t.Fatalf("outbox messages = %d, want 1", len(msgs))
	}
	msg := msgs[0]
	if msg.Spec.Action != "publish-reply" {
		t.Fatalf("action = %q, want publish-reply", msg.Spec.Action)
	}
	if !strings.Contains(msg.Name, "item-1-publish-reply") {
		t.Fatalf("message name = %q, want the deterministic key item-1-publish-reply-...", msg.Name)
	}
	if errs := validation.IsDNS1123Subdomain(msg.Name); len(errs) > 0 {
		t.Fatalf("outbox message name %q is not a valid resource name: %v", msg.Name, errs)
	}
	if msg.Spec.SourceRef == nil || msg.Spec.SourceRef.Name != "servicedesk" {
		t.Fatalf("sourceRef = %+v, want servicedesk (the effect's targetRef, not the item's source)", msg.Spec.SourceRef)
	}
	var payload struct {
		Body       string `json:"body"`
		Visibility string `json:"visibility"`
	}
	if err := json.Unmarshal(msg.Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if !strings.Contains(payload.Body, "404") || payload.Visibility != "public" {
		t.Fatalf("payload = %+v, want the reply body and a public visibility", payload)
	}

	// Idempotent: re-reconciling the item enqueues no second publish effect.
	for i := 0; i < 3; i++ {
		if _, err := wi.Reconcile(context.Background(), reconcileKey("item-1")); err != nil {
			t.Fatal(err)
		}
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 1 {
		t.Fatalf("outbox messages = %d after re-reconciling, want exactly 1", len(msgs))
	}

	// The outbox delivers it through the source type's ReplyPublisher (the fake connector).
	pub := &recordingReplyPublisher{}
	connectors := source.NewRegistry()
	connectors.Register("jira", nil, nil)
	connectors.RegisterReplies("jira", pub)
	handlers := outbox.NewRegistry()
	handlers.Register(&source.ReplyHandler{Sources: sources, Connectors: connectors})
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: handlers}
	if _, err := orr.Reconcile(context.Background(), reconcileKey(msg.Name)); err != nil {
		t.Fatal(err)
	}
	if len(pub.replies) != 1 {
		t.Fatalf("replies posted = %d, want 1", len(pub.replies))
	}
	if !strings.Contains(pub.replies[0].Body, "404") || pub.replies[0].Visibility != "public" {
		t.Fatalf("reply = %+v, want the body and a public visibility", pub.replies[0])
	}
	if got := getOutboxMessage(t, c, msg.Name); got.Status.Phase != factoryv1.OutboxDelivered {
		t.Fatalf("outbox phase = %q, want Delivered", got.Status.Phase)
	}
	// Delivered: the item is Done.
	if got := drive(t, wi, nil, c, "item-1", reached(factoryv1.WorkItemPhase("Done"))); got.Status.Stage != "publish" {
		t.Fatalf("stage = %q, want publish", got.Status.Stage)
	}

	// A visibility the source does not permit is rejected: a `public`-only source refuses an `internal` reply.
	publicOnly := &source.MemoryResolver{Sources: map[string]source.Source{
		"public-only": {Name: "public-only", Type: "jira", WriteBack: source.WriteBack{ReplyVisibilities: []string{"public"}}},
	}}
	handler := &source.ReplyHandler{Sources: publicOnly, Connectors: connectors}
	if _, err := handler.Deliver(context.Background(), outbox.Delivery{
		SourceRef: "public-only", ExternalID: "SD-1", Action: "publish-reply",
		Payload: json.RawMessage(`{"body":"hi","visibility":"internal"}`),
	}); err == nil {
		t.Fatal("the handler must reject a visibility the source's writeBack.replyVisibilities does not permit")
	}
}

// AC-M21-7: workflows/servicedesk.yaml applies as a v2 Workflow CR (strict decode + a real API server) and an item flows
// classify → investigate → respond → response-review (human gate) → publish-response (ticket-publication gate) end to
// end: the runs write research-notes, support-analysis and customer-response, the human approves at response-review,
// then approves the ticket-publication review, and the reply effect is enqueued on the way to Done.
func TestAC_M21_7_ServiceDeskAppliesAndRunsEndToEnd(t *testing.T) {
	path := filepath.Join(definitionsRoot, "workflows", "servicedesk.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var strict factoryv1.Workflow
	if err := yaml.UnmarshalStrict(data, &strict); err != nil {
		t.Fatalf("servicedesk.yaml does not decode strictly to the v2 Workflow schema: %v", err)
	}
	var order []string
	stages := map[string]factoryv1.StageSpec{}
	for _, phase := range strict.Spec.Phases {
		for _, st := range phase.Stages {
			order = append(order, st.Name)
			stages[st.Name] = st
		}
	}
	want := []string{"classify", "investigate", "respond", "response-review", "publish-response"}
	if len(order) != len(want) {
		t.Fatalf("stages = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("stage %d = %q, want %q (order = %v)", i, order[i], want[i], order)
		}
	}
	if inv := stages["investigate"]; inv.Gate == nil || inv.Gate.Type != "decision" || len(inv.Gate.Routes) != 4 {
		t.Fatalf("investigate gate = %+v, want a decision gate routing the four outcomes", inv.Gate)
	}
	if rr := stages["response-review"]; rr.Gate == nil || rr.Gate.Type != "human-approval" ||
		rr.Gate.Routes["approve"].Next != "publish-response" || rr.Gate.OnReject == nil || rr.Gate.OnReject.Next != "respond" {
		t.Fatalf("response-review gate = %+v, want a human-approval gate approving to publish-response and rejecting to respond", rr.Gate)
	}
	pr := stages["publish-response"]
	if pr.Gate == nil || pr.Gate.Type != "ticket-publication" || !pr.Gate.Routes["approve"].End ||
		pr.Gate.OnReject == nil || pr.Gate.OnReject.Next != "respond" {
		t.Fatalf("publish-response gate = %+v, want a ticket-publication gate approving to the end and rejecting to respond", pr.Gate)
	}
	pub := pr.Publish
	if pub == nil || len(pub.Effects) != 1 || pub.Effects[0].Type != "reply" ||
		pub.Effects[0].ArtifactRef != "customer-response" || pub.Effects[0].ReviewStage != "response-review" {
		t.Fatalf("publish-response publish = %+v, want the reply effect", pub)
	}
	// A real API server (envtest) admits it with strict field validation.
	applyWorkflowStrict(t, definitionClient(t), path)

	// The item flows end to end against the real workflow definition and a fake data plane.
	workflow := workflowFromFile(t, filepath.Base(path))
	c := testClient(t, testScheme(t), workflow,
		itemOf("item-1", "servicedesk"),
		stepAgent("triager", "triager system prompt", "fast"),
		stepAgent("code-researcher", "researcher system prompt", "coding"),
		stepAgent("support-engineer", "support engineer system prompt", "coding"),
		artifactTypeResource(t, "signal"),
		artifactTypeResource(t, "classification"),
		artifactTypeResource(t, "research-notes"),
		artifactTypeResource(t, "support-analysis"),
		artifactTypeResource(t, "customer-response"),
	)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-classify-auto-classify-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "classification", Format: "json",
				Content: `{"type":"question","priority":"P2","labels":["servicedesk"],"confidence":0.9}`}}},
		"item-1-investigate-research-request-r2": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown",
				Content: "# Research\n\nThe route `/healthz` is not defined; `/healthz/live` is.\n"}}},
		"item-1-investigate-analyze-request-r2": {Status: runtimepkg.RunSucceeded, Outcome: "resolvable",
			Artifacts: []runtimepkg.Artifact{{Type: "support-analysis", Format: "markdown",
				Content: "# Analysis\n\nOutcome: resolvable. The customer used the wrong path.\n"}}},
		"item-1-respond-draft-response-r3": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "customer-response", Format: "markdown",
				Content: customerResponseMarkdown}}},
	}
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"manual":      {Name: "manual", Type: "manual"},
		"servicedesk": {Name: "servicedesk", Type: "jira", WriteBack: source.WriteBack{ReplyVisibilities: []string{"public", "internal"}}},
	}}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: testScheme(t), Outbox: &outbox.StoreOutbox{Client: c}, Sources: sources}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: testScheme(t), Provider: dp,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"}, ArtifactTypes: artifactResolver(c)}
	ap := &controller.ApprovalReconciler{Client: c, Scheme: testScheme(t)}

	// Drive to the first human gate: classify, investigate and respond run, then the item suspends at response-review.
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "response-review" {
		t.Fatalf("stage = %q, want response-review (the human gate): message=%q", got.Status.Stage, got.Status.Message)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d at the gate, want 0 (nothing publishes before the human approves)", len(msgs))
	}
	// The investigate and respond runs produced their real, typed outputs.
	for _, typ := range []string{"research-notes", "support-analysis", "customer-response"} {
		if !hasArtifact(t, c, typ) {
			t.Fatalf("the item produced no %q artifact", typ)
		}
	}

	// The human approves response-review; the item advances to publish-response and suspends at the publication gate.
	approveApproval(t, c, ap, "response-review")
	got = drive(t, wi, ar, c, "item-1", func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "publish-response" && i.Status.Phase == factoryv1.WorkItemPhase("AwaitingApproval")
	})
	if got.Status.Stage != "publish-response" || got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("stage/phase = %q/%q, want publish-response/AwaitingApproval: message=%q", got.Status.Stage, got.Status.Phase, got.Status.Message)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d at the publication gate, want 0 (the reply waits for the ticket-publication gate)", len(msgs))
	}

	// The human approves the ticket-publication gate; the item reaches Done and the reply effect is enqueued.
	approveApproval(t, c, ap, "publish-response")
	// AC-M37-16 / ADR-0162: no connector registers a ReplyPublisher (as in the composition root; the reply targets the item's manual source): the reply can never be delivered,
	// so it fails at once and the item is Blocked with the reason — never Done, never silently Waiting (ADR-0162).
	handlers := outbox.NewRegistry()
	noReplies := source.NewRegistry()
	noReplies.Register("jira", nil, nil)
	handlers.Register(&source.ReplyHandler{Sources: sources, Connectors: noReplies})
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: testScheme(t), Handlers: handlers}
	for i := 0; i < 20; i++ {
		for _, m := range listOutboxMessages(t, c) {
			if _, err := orr.Reconcile(context.Background(), reconcileKey(m.Name)); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := wi.Reconcile(context.Background(), reconcileKey("item-1")); err != nil {
			t.Fatal(err)
		}
	}
	got = getItem(t, c, "item-1")
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") || got.Status.Stage != "publish-response" ||
		!strings.Contains(got.Status.Message, "no reply publisher for source type manual") {
		t.Fatalf("phase/stage = %q/%q, want Blocked/publish-response naming the missing reply publisher: message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 || msgs[0].Spec.Action != "publish-reply" {
		t.Fatalf("outbox messages = %+v, want one publish-reply", msgs)
	}
	var payload struct {
		Body       string `json:"body"`
		Visibility string `json:"visibility"`
	}
	if err := json.Unmarshal(msgs[0].Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if !strings.Contains(payload.Body, "404") || payload.Visibility != "public" {
		t.Fatalf("payload = %+v, want the customer response body and a public visibility", payload)
	}
}

// approveApproval approves the item's Approval at the named stage (the human's decision) and reconciles it, so the
// engine advances the item past the gate.
func approveApproval(t *testing.T, c client.Client, ap *controller.ApprovalReconciler, stage string) {
	t.Helper()
	for _, a := range listApprovals(t, c) {
		if a.Spec.Stage != stage {
			continue
		}
		a.Spec.Decision = "approve"
		if err := c.Update(context.Background(), &a); err != nil {
			t.Fatal(err)
		}
		if _, err := ap.Reconcile(context.Background(), reconcileKey(a.Name)); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatalf("no Approval at stage %q to approve", stage)
}
