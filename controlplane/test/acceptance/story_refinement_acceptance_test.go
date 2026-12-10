// Acceptance tests for the publish-effect foundation and the story-refinement workflow (M21, ADR-0129 §1/§5): a stage's
// publish is a list of registered effects, the `issue` effect publishes only after its review stage approved, and
// story-refinement applies as a v2 Workflow CR and flows end to end. Registry: acceptance/criteria.yaml (ADR-0100).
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
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// recordingIssuePublisher is a fake IssuePublisher that records every created issue.
type recordingIssuePublisher struct {
	mu   sync.Mutex
	reqs []source.IssueRequest
}

func (p *recordingIssuePublisher) CreateIssue(_ context.Context, _ source.Source, req source.IssueRequest) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, req)
	return json.RawMessage(`{"key":"DHEI-1","id":"1001"}`), nil
}

func (p *recordingIssuePublisher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.reqs)
}

func reconcileKey(name string) ctrl.Request {
	return ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}}
}

// AC-M21-1: a stage's `publish` is a list of registered effects. An effect type with no registered implementation is
// rejected at compile time, exactly like a gate type, and the real factory-plan workflow's ship stage still opens a
// draft pull request from the item's exported commit.
func TestAC_M21_1_PublishIsAListOfRegisteredEffects(t *testing.T) {
	// A publish effect type with no registered implementation is rejected at compile time.
	bad := workflowOf("bad-effect", stage("ship", func(s *factoryv1.StageSpec) {
		s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "not-an-effect"}}}
	}))
	if _, err := workflow.Compile(bad); err == nil {
		t.Fatal("an unregistered publish effect type must be rejected at compile time")
	}
	// A registered effect type compiles.
	good := workflowOf("good-effect", stage("ship", func(s *factoryv1.StageSpec) {
		s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "pullRequest", Draft: true}}}
	}))
	if _, err := workflow.Compile(good); err != nil {
		t.Fatalf("a registered publish effect type did not compile: %v", err)
	}

	// The real factory-plan workflow's ship stage (now a `pullRequest` effect) still opens a draft PR from the candidate.
	rig, got, head := drivePlanEndToEnd(t)
	if !doneOrPublishing(got) || got.Status.Stage != "await-feedback" {
		t.Fatalf("phase/stage = %q/%q, want Done/await-feedback: message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	msgs := listOutboxMessages(t, rig.c)
	if len(msgs) != 1 || msgs[0].Spec.Action != "publish-pr" {
		t.Fatalf("outbox messages = %+v, want one publish-pr", msgs)
	}
	var payload struct {
		Head  string `json:"head"`
		Draft bool   `json:"draft"`
	}
	if err := json.Unmarshal(msgs[0].Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("publish payload: %v", err)
	}
	if payload.Head != head || !payload.Draft {
		t.Fatalf("publish payload = %+v, want head=%q draft=true (opened from the exported commit)", payload, head)
	}
}

// AC-M21-2: the `issue` effect enqueues a `publish-issue` OutboxMessage (a deterministic key, the effect's target
// source and the draft's payload) only after its `reviewStage` approved, and the handler delivers it through a
// connector's IssuePublisher (a fake connector here).
func TestAC_M21_2_IssueEffectPublishesAfterReviewApproval(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("issue-publish",
		stage("review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:   "human-approval",
				Routes: map[string]factoryv1.GateRoute{"approve": {Next: "publish"}},
			}
		}),
		stage("publish", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{
				Type:        "issue",
				ArtifactRef: "ticket-draft",
				ReviewStage: "review",
				TargetRef:   &factoryv1.LocalRef{Name: "jira-main"},
			}}}
		}),
	)
	item := itemOf("item-1", "issue-publish")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	// The approved draft the product owner wrote (a schema-valid ticket-draft).
	draft := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-ticket-draft", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1", Namespace: "default"},
			Stage:           "refine",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "ticket-draft", Namespace: "default"},
			Content:         `{"title":"Add a health endpoint","body":"As an operator I want a health endpoint so I can check the service is up."}`,
		},
	}
	c := testClient(t, scheme, workflow, item, draft)

	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github"},
		"jira-main":     {Name: "jira-main", Type: "jira"},
	}}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: &outbox.StoreOutbox{Client: c}, Sources: sources}
	ap := &controller.ApprovalReconciler{Client: c, Scheme: scheme}

	// The item reaches the review gate; the issue effect is NOT enqueued yet (the human has not approved).
	got := drive(t, wi, nil, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review", got.Status.Stage)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d before the decision, want 0 (the issue effect waits for its review stage)", len(msgs))
	}

	// The human approves the review; the item advances to publish and the issue effect is enqueued.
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
	for i := 0; i < 20; i++ {
		if _, err := wi.Reconcile(context.Background(), reconcileKey("item-1")); err != nil {
			t.Fatal(err)
		}
		if doneOrPublishing(getItem(t, c, "item-1")) {
			break
		}
	}
	if got = getItem(t, c, "item-1"); !doneOrPublishing(got) || got.Status.Stage != "publish" {
		t.Fatalf("phase/stage = %q/%q, want Done/publish: message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// Exactly one publish-issue message, with the deterministic key, targeting the effect's targetRef (not the item's
	// source) and carrying the draft's title and body.
	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 {
		t.Fatalf("outbox messages = %d, want 1", len(msgs))
	}
	msg := msgs[0]
	if msg.Spec.Action != "publish-issue" {
		t.Fatalf("action = %q, want publish-issue", msg.Spec.Action)
	}
	if !strings.Contains(msg.Name, "item-1-publish-issue") {
		t.Fatalf("message name = %q, want the deterministic key item-1-publish-issue-...", msg.Name)
	}
	if msg.Spec.SourceRef == nil || msg.Spec.SourceRef.Name != "jira-main" {
		t.Fatalf("sourceRef = %+v, want jira-main (the effect's targetRef, not the item's source)", msg.Spec.SourceRef)
	}
	var payload struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal(msg.Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.Title != "Add a health endpoint" || payload.Body == "" {
		t.Fatalf("payload = %+v, want the draft's title and body", payload)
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

	// The outbox delivers it through the source type's IssuePublisher (the fake connector).
	pub := &recordingIssuePublisher{}
	connectors := source.NewRegistry()
	connectors.Register("jira", nil, nil)
	connectors.RegisterIssues("jira", pub)
	handlers := outbox.NewRegistry()
	handlers.Register(&source.IssueHandler{Sources: sources, Connectors: connectors})
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: handlers}
	if _, err := orr.Reconcile(context.Background(), reconcileKey(msg.Name)); err != nil {
		t.Fatal(err)
	}
	if pub.count() != 1 {
		t.Fatalf("issues created = %d, want 1", pub.count())
	}
	if pub.reqs[0].Title != "Add a health endpoint" {
		t.Fatalf("issue = %+v, want the draft's title", pub.reqs[0])
	}
	if got := getOutboxMessage(t, c, msg.Name); got.Status.Phase != factoryv1.OutboxDelivered {
		t.Fatalf("outbox phase = %q, want Delivered", got.Status.Phase)
	}
}

// storyTicketDraft is a schema-valid ticket-draft (the ticket-draft JSON Schema requires a title and a body).
const storyTicketDraft = `{"title":"Add a health endpoint","body":"As an operator I want a health endpoint so I can ` +
	`check the service is up.\n\nAcceptance criteria:\n- Given a running service, when I call /healthz, then it returns 200."}`

// AC-M21-3: workflows/story-refinement.yaml applies as a v2 Workflow CR and an item flows research → refine →
// story-review (human gate) → publish-ticket end to end: the research run writes research-notes, the product owner
// writes a schema-valid ticket-draft, the human approves at story-review, and the publish-ticket stage enqueues the
// issue effect.
func TestAC_M21_3_StoryRefinementRunsEndToEnd(t *testing.T) {
	// (a) The definition applies as a v2 Workflow CR: it decodes strictly to the v2 schema (no v1-shaped field) and a
	// real API server (envtest) admits it with strict field validation.
	path := filepath.Join(definitionsRoot, "workflows", "story-refinement.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var strict factoryv1.Workflow
	if err := yaml.UnmarshalStrict(data, &strict); err != nil {
		t.Fatalf("story-refinement.yaml does not decode strictly to the v2 Workflow schema: %v", err)
	}
	var order []string
	stages := map[string]factoryv1.StageSpec{}
	for _, phase := range strict.Spec.Phases {
		for _, st := range phase.Stages {
			order = append(order, st.Name)
			stages[st.Name] = st
		}
	}
	want := []string{"research", "refine", "story-review", "publish-ticket"}
	if len(order) != len(want) {
		t.Fatalf("stages = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("stage %d = %q, want %q (order = %v)", i, order[i], want[i], order)
		}
	}
	if sr := stages["story-review"]; sr.Gate == nil || sr.Gate.Type != "human-approval" ||
		sr.Gate.Routes["approve"].Next != "publish-ticket" || sr.Gate.OnReject == nil || sr.Gate.OnReject.Next != "refine" {
		t.Fatalf("story-review gate = %+v, want a human-approval gate approving to publish-ticket and rejecting to refine", sr.Gate)
	}
	pub := stages["publish-ticket"].Publish
	if pub == nil || len(pub.Effects) != 1 || pub.Effects[0].Type != "issue" ||
		pub.Effects[0].ArtifactRef != "ticket-draft" || pub.Effects[0].ReviewStage != "story-review" ||
		pub.Effects[0].TargetRef == nil || pub.Effects[0].TargetRef.Name != "jira-main" {
		t.Fatalf("publish-ticket publish = %+v, want the issue effect", pub)
	}
	c := definitionClient(t)
	applyWorkflowStrict(t, c, path)

	// (b) The item flows end to end against the real workflow definition and a fake data plane.
	rig := newStoryRefinementRig(t, path)
	// Drive to the human gate: research and refine run, then the item suspends at story-review.
	got := rig.drive(t, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "story-review" {
		t.Fatalf("stage = %q, want story-review (the human gate): message=%q", got.Status.Stage, got.Status.Message)
	}
	if msgs := listOutboxMessages(t, rig.c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d at the gate, want 0 (nothing publishes before the human approves)", len(msgs))
	}
	// The research run wrote research-notes and the product owner wrote a schema-valid ticket-draft.
	for _, typ := range []string{"research-notes", "ticket-draft"} {
		if !hasArtifact(t, rig.c, typ) {
			t.Fatalf("the item produced no %q artifact", typ)
		}
	}

	// The human approves story-review; the item advances to publish-ticket and the issue effect is enqueued.
	approvals := listApprovals(t, rig.c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1 (story-review)", len(approvals))
	}
	approvals[0].Spec.Decision = "approve"
	if err := rig.c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.ap.Reconcile(context.Background(), reconcileKey(approvals[0].Name)); err != nil {
		t.Fatal(err)
	}
	got = rig.drive(t, "item-1", func(i *factoryv1.WorkItem) bool {
		return doneOrPublishing(i) || i.Status.Phase == factoryv1.WorkItemPhase("Failed")
	})
	if !doneOrPublishing(got) || got.Status.Stage != "publish-ticket" {
		t.Fatalf("phase/stage = %q/%q, want Done/publish-ticket: message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	msgs := listOutboxMessages(t, rig.c)
	if len(msgs) != 1 || msgs[0].Spec.Action != "publish-issue" {
		t.Fatalf("outbox messages = %+v, want one publish-issue", msgs)
	}
	if msgs[0].Spec.SourceRef == nil || msgs[0].Spec.SourceRef.Name != "jira-main" {
		t.Fatalf("sourceRef = %+v, want jira-main", msgs[0].Spec.SourceRef)
	}
}

// storyRefinementRig wires the controllers story-refinement needs (the item engine, the run controller and the
// approval controller) over one fake client and a scripted fake data plane.
type storyRefinementRig struct {
	wi *controller.WorkItemReconciler
	ar *controller.AgentRunReconciler
	ap *controller.ApprovalReconciler
	c  client.Client
}

// newStoryRefinementRig builds the real story-refinement workflow with its agents and artifact types over a scripted
// fake data plane. The research run writes research-notes; the product owner's run writes a schema-valid ticket-draft.
func newStoryRefinementRig(t *testing.T, path string) *storyRefinementRig {
	t.Helper()
	workflow := workflowFromFile(t, filepath.Base(path))
	objs := []client.Object{
		workflow,
		itemOf("item-1", "story-refinement"),
		stepAgent("code-researcher", "researcher system prompt", "coding"),
		stepAgent("product-owner", "product owner system prompt", "coding"),
		artifactTypeResource(t, "signal"),
		artifactTypeResource(t, "research-notes"),
		artifactTypeResource(t, "ticket-draft"),
	}
	scheme := testScheme(t)
	c := testClient(t, scheme, objs...)

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-research-research-idea-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown",
				Content: "# Research\n\nAffected: none. The idea is a new endpoint.\n"}}},
		"item-1-refine-write-story-r2": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "ticket-draft", Format: "json", Content: storyTicketDraft}}},
	}
	mirrors := &ingest.GitBundleIngest{Root: t.TempDir()}
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"manual":    {Name: "manual", Type: "manual"},
		"jira-main": {Name: "jira-main", Type: "jira"},
	}}
	return &storyRefinementRig{
		wi: &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: &outbox.StoreOutbox{Client: c}, Sources: sources},
		ar: &controller.AgentRunReconciler{
			Client: c, Scheme: scheme,
			Provider:      dp,
			Ingestor:      mirrors,
			Mirror:        mirrors,
			Agents:        &agent.K8sResolver{Client: c, Namespace: "default"},
			ArtifactTypes: artifactResolver(c),
		},
		ap: &controller.ApprovalReconciler{Client: c, Scheme: scheme},
		c:  c,
	}
}

// drive reconciles the item and every run until stop holds (or the budget is spent). It never decides a gate, so a
// caller can inspect the item at a human gate before approving it.
func (r *storyRefinementRig) drive(t *testing.T, name string, stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	t.Helper()
	ctx := context.Background()
	for i := 0; i < 100; i++ {
		if _, err := r.wi.Reconcile(ctx, reconcileKey(name)); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, run := range listAgentRuns(t, r.c) {
			if _, err := r.ar.Reconcile(ctx, reconcileKey(run.Name)); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		if got := getItem(t, r.c, name); stop(got) {
			return got
		}
	}
	got := getItem(t, r.c, name)
	t.Fatalf("the item did not converge: stage=%q phase=%q message=%q", got.Status.Stage, got.Status.Phase, got.Status.Message)
	return nil
}
