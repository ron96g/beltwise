// Acceptance tests for the `prReview` publish effect and the pr-review workflow (M21, ADR-0094, ADR-0129 §1/§3/§5): a
// registered `prReview` effect posts the item's approved `pr-review-report` through the `publish-pr-review` outbox action
// only after its review stage approved; `WorkItem.spec.revision` pins the item's runs to that revision; and
// workflows/pr-review.yaml applies as a v2 Workflow CR and flows analyze → review-verdict (human gate) → publish-review
// end to end. Registry: acceptance/criteria.yaml (ADR-0100).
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
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

// prReviewReportJSON is a schema-valid `pr-review-report` (verdict, summary, rationale, accepted, requiredChanges and a
// finding with a line) — the shape the reviewer writes and the effect reads.
const prReviewReportJSON = `{"verdict":"partially-accepted",` +
	`"summary":"Adds a health endpoint answering on /healthz.",` +
	`"rationale":"The change is sound but it has no test yet.",` +
	`"accepted":["The route and the handler are clear."],` +
	`"requiredChanges":["Add a test for the endpoint."],` +
	`"findings":[{"severity":"non-blocking","path":"src/server.js","line":12,"message":"Consider extracting the handler."}]}`

// recordingReviewPublisher is a fake ReviewPublisher that records every posted review.
type recordingReviewPublisher struct {
	mu          sync.Mutex
	reviews     []source.ReviewRequest
	externalIDs []string
}

func (p *recordingReviewPublisher) PostReview(_ context.Context, _ source.Source, externalID string, review source.ReviewRequest) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reviews = append(p.reviews, review)
	p.externalIDs = append(p.externalIDs, externalID)
	return json.RawMessage(`{"id":42,"state":"CHANGES_REQUESTED"}`), nil
}

// AC-M21-4: the `prReview` effect enqueues a `publish-pr-review` OutboxMessage (a deterministic key, the effect's target
// source, the verdict-derived event, the reviewed revision, the rendered body and the structured findings) only after
// its `reviewStage` approved, and the handler delivers it through the source type's `ReviewPublisher` (a fake connector
// here).
func TestAC_M21_4_PrReviewEffectPublishesAfterApprovalAndTheHandlerDeliversIt(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("prreview-publish",
		stage("review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:   "human-approval",
				Routes: map[string]factoryv1.GateRoute{"approve": {Next: "publish"}},
			}
		}),
		stage("publish", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{
				Type:        "prReview",
				ArtifactRef: "pr-review-report",
				ReviewStage: "review",
				TargetRef:   &factoryv1.LocalRef{Name: "review-source"},
			}}}
		}),
	)
	item := itemOf("item-1", "prreview-publish")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "manual"}
	item.Spec.Revision = "deadbeef"
	// The approved report the reviewer wrote (a schema-valid pr-review-report).
	report := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-pr-review-report", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1", Namespace: "default"},
			Stage:           "analyze",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "pr-review-report", Namespace: "default"},
			Content:         prReviewReportJSON,
		},
	}
	c := testClient(t, scheme, workflow, item, report)

	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"manual":        {Name: "manual", Type: "manual"},
		"review-source": {Name: "review-source", Type: "github-pr"},
	}}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: &outbox.StoreOutbox{Client: c}, Sources: sources}
	ap := &controller.ApprovalReconciler{Client: c, Scheme: scheme}

	// The item reaches the review gate; the prReview effect is NOT enqueued yet (the human has not approved).
	got := drive(t, wi, nil, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review", got.Status.Stage)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d before the decision, want 0 (the prReview effect waits for its review stage)", len(msgs))
	}

	// The human approves the review; the item advances to publish and the prReview effect is enqueued.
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
	got = drive(t, wi, nil, c, "item-1", doneOrPublishing)
	if !doneOrPublishing(got) || got.Status.Stage != "publish" {
		t.Fatalf("phase/stage = %q/%q, want Done/publish: message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// Exactly one publish-pr-review message, with the deterministic key, targeting the effect's targetRef (not the
	// item's source) and carrying the verdict, the event, the reviewed revision, the body and the findings.
	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 {
		t.Fatalf("outbox messages = %d, want 1", len(msgs))
	}
	msg := msgs[0]
	if msg.Spec.Action != "publish-pr-review" {
		t.Fatalf("action = %q, want publish-pr-review", msg.Spec.Action)
	}
	if !strings.Contains(msg.Name, "item-1-publish-prreview") {
		t.Fatalf("message name = %q, want the deterministic key item-1-publish-prreview-... (the effect type is DNS-sanitized)", msg.Name)
	}
	// The key is a valid Kubernetes resource name even though the effect type is camelCase (prReview): the API server
	// rejects an uppercase name, so the type is sanitized (the live bug the prReview effect exposed).
	if errs := validation.IsDNS1123Subdomain(msg.Name); len(errs) > 0 {
		t.Fatalf("outbox message name %q is not a valid resource name: %v", msg.Name, errs)
	}
	if msg.Spec.SourceRef == nil || msg.Spec.SourceRef.Name != "review-source" {
		t.Fatalf("sourceRef = %+v, want review-source (the effect's targetRef, not the item's source)", msg.Spec.SourceRef)
	}
	var payload struct {
		Verdict  string `json:"verdict"`
		Event    string `json:"event"`
		CommitID string `json:"commitId"`
		Body     string `json:"body"`
		Findings []struct {
			Path    string `json:"path"`
			Line    int    `json:"line"`
			Message string `json:"message"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(msg.Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.Verdict != "partially-accepted" || payload.Event != "request-changes" {
		t.Fatalf("verdict/event = %q/%q, want partially-accepted/request-changes", payload.Verdict, payload.Event)
	}
	if payload.CommitID != "deadbeef" {
		t.Fatalf("commitId = %q, want the item's pinned revision deadbeef", payload.CommitID)
	}
	if !strings.Contains(payload.Body, "Review verdict") {
		t.Fatalf("body = %q, want it to state the verdict", payload.Body)
	}
	if len(payload.Findings) != 1 || payload.Findings[0].Path != "src/server.js" || payload.Findings[0].Line != 12 {
		t.Fatalf("findings = %+v, want the report's finding at src/server.js:12", payload.Findings)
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

	// The outbox delivers it through the source type's ReviewPublisher (the fake connector).
	pub := &recordingReviewPublisher{}
	connectors := source.NewRegistry()
	connectors.Register("github-pr", nil, nil)
	connectors.RegisterReviews("github-pr", pub)
	handlers := outbox.NewRegistry()
	handlers.Register(&source.ReviewHandler{Sources: sources, Connectors: connectors})
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: handlers}
	if _, err := orr.Reconcile(context.Background(), reconcileKey(msg.Name)); err != nil {
		t.Fatal(err)
	}
	if len(pub.reviews) != 1 {
		t.Fatalf("reviews posted = %d, want 1", len(pub.reviews))
	}
	if pub.reviews[0].Event != "request-changes" || pub.reviews[0].CommitID != "deadbeef" {
		t.Fatalf("review = %+v, want event request-changes pinned to deadbeef", pub.reviews[0])
	}
	if len(pub.reviews[0].Findings) != 1 || pub.reviews[0].Findings[0].Path != "src/server.js" {
		t.Fatalf("review findings = %+v, want the report's finding", pub.reviews[0].Findings)
	}
	if got := getOutboxMessage(t, c, msg.Name); got.Status.Phase != factoryv1.OutboxDelivered {
		t.Fatalf("outbox phase = %q, want Delivered", got.Status.Phase)
	}
}

// AC-M21-5: `WorkItem.spec.revision` pins the item's runs to that revision — the per-item Workspace's baseRef is the
// revision and a run's seed commit (and status.baseCommit) is the revision's commit (ADR-0129 §3).
func TestAC_M21_5_RevisionPinsTheWorkspaceAndRunBase(t *testing.T) {
	src, _ := sourceRepo(t)
	// A feature branch carrying a change: the revision the item reviews.
	gitRun(t, src, "checkout", "-q", "-b", "feature/healthz")
	if err := os.WriteFile(filepath.Join(src, "healthz.js"), []byte("module.exports = () => 'ok'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, src, "add", "-A")
	gitRun(t, src, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "add healthz")
	revCommit := trim(gitRun(t, src, "rev-parse", "HEAD"))
	gitRun(t, src, "checkout", "-q", "main")

	scheme := testScheme(t)
	workflow := workflowOf("rev-wf", stage("implement", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	item := itemWithRepos("item-1", "rev-wf", "repo-a")
	item.Spec.Revision = "feature/healthz"
	c := testClient(t, scheme, workflow, item, stepAgent("developer", "You implement the change.", "coding"))

	ws := &controller.WorkspaceReconciler{
		Client: c, Scheme: scheme,
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{
			"repo-a": {Name: "repo-a", LocalPath: src, DefaultBranch: "main"},
		}},
		Preparer: &workspace.GitPreparer{Root: t.TempDir()},
	}
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	ar := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme, Provider: dp,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"},
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}

	got := driveEngine(t, c, wi, ws, ar, "item-1")
	if !doneOrPublishing(got) {
		t.Fatalf("phase = %q, want Done: stage=%q message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// The workspace's baseRef is the item's revision, and its pinned commit is the revision's commit — not main.
	workspaces := listWorkspaces(t, c)
	if len(workspaces) != 1 {
		t.Fatalf("workspaces = %d, want 1", len(workspaces))
	}
	if workspaces[0].Spec.BaseRef != "feature/healthz" {
		t.Fatalf("workspace baseRef = %q, want feature/healthz (the item's spec.revision)", workspaces[0].Spec.BaseRef)
	}
	if workspaces[0].Status.BaseCommit != revCommit {
		t.Fatalf("workspace baseCommit = %q, want the revision's commit %q", workspaces[0].Status.BaseCommit, revCommit)
	}

	// The run's seed commit is the revision, so the agent checks out the revision the item reviews.
	spec := recordedRunSpec(t, dp, "item-1-implement-r1")
	if len(spec.Seeds) != 1 || spec.Seeds[0].Commit != revCommit {
		t.Fatalf("run seed = %+v, want the revision's commit %q", spec.Seeds, revCommit)
	}
	if run := getRun(t, c, "item-1-implement-r1"); run.Status.BaseCommit != revCommit {
		t.Fatalf("run status.baseCommit = %q, want the revision's commit %q", run.Status.BaseCommit, revCommit)
	}
}

// AC-M21-5: workflows/pr-review.yaml applies as a v2 Workflow CR (strict decode + a real API server) and an item flows
// analyze → review-verdict (human gate) → publish-review end to end: the three analyze steps write research-notes,
// pr-explanation and a schema-valid pr-review-report, the human approves at review-verdict, and the publish-review
// stage enqueues the prReview effect.
func TestAC_M21_5_PrReviewAppliesAndRunsEndToEnd(t *testing.T) {
	path := filepath.Join(definitionsRoot, "workflows", "pr-review.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var strict factoryv1.Workflow
	if err := yaml.UnmarshalStrict(data, &strict); err != nil {
		t.Fatalf("pr-review.yaml does not decode strictly to the v2 Workflow schema: %v", err)
	}
	var order []string
	stages := map[string]factoryv1.StageSpec{}
	for _, phase := range strict.Spec.Phases {
		for _, st := range phase.Stages {
			order = append(order, st.Name)
			stages[st.Name] = st
		}
	}
	// The first review; the follow-up phase after it is proven by AC-P2-10.
	want := []string{"analyze", "review-verdict", "publish-review"}
	if len(order) < len(want) {
		t.Fatalf("stages = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("stage %d = %q, want %q (order = %v)", i, order[i], want[i], order)
		}
	}
	if v := stages["review-verdict"]; v.Gate == nil || v.Gate.Type != "human-approval" ||
		v.Gate.Routes["approve"].Next != "publish-review" || v.Gate.OnReject == nil || v.Gate.OnReject.Next != "analyze" {
		t.Fatalf("review-verdict gate = %+v, want a human-approval gate approving to publish-review and rejecting to analyze", v.Gate)
	}
	pub := stages["publish-review"].Publish
	if pub == nil || len(pub.Effects) != 1 || pub.Effects[0].Type != "prReview" ||
		pub.Effects[0].ArtifactRef != "pr-review-report" || pub.Effects[0].ReviewStage != "review-verdict" {
		t.Fatalf("publish-review publish = %+v, want the prReview effect", pub)
	}
	// A real API server (envtest) admits it with strict field validation.
	applyWorkflowStrict(t, definitionClient(t), path)

	// The item flows end to end against the real workflow definition and a fake data plane.
	workflow := workflowFromFile(t, filepath.Base(path))
	item := itemOf("item-1", "pr-review")
	item.Spec.Revision = "feature/healthz"
	c := testClient(t, testScheme(t), withReviewAgents(workflow, item,
		stepAgent("code-researcher", "researcher system prompt", "coding"),
		stepAgent("reviewer", "reviewer system prompt", "coding"),
		artifactTypeResource(t, "signal"),
		artifactTypeResource(t, "research-notes"),
		artifactTypeResource(t, "pr-explanation"),
		artifactTypeResource(t, "pr-review-report"),
	)...)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-analyze-research-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown",
				Content: "# Research\n\nAffected: src/server.js.\n"}}},
		"item-1-analyze-explain-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-explanation", Format: "markdown",
				Content: "# Change\n\n```mermaid\nflowchart LR\n  a --> b\n```\n"}}},
		"item-1-analyze-review-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "partially-accepted",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-review-report", Format: "json", Content: prReviewReportJSON}}},
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: testScheme(t), Outbox: &outbox.StoreOutbox{Client: c},
		Sources: &source.MemoryResolver{Sources: map[string]source.Source{"manual": {Name: "manual", Type: "manual"}}}, Watchers: followUpStub("")}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: testScheme(t), Provider: dp,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"}, ArtifactTypes: artifactResolver(c)}
	ap := &controller.ApprovalReconciler{Client: c, Scheme: testScheme(t)}

	// Drive to the human gate: the three analyze steps run, then the item suspends at review-verdict.
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "review-verdict" {
		t.Fatalf("stage = %q, want review-verdict (the human gate): message=%q", got.Status.Stage, got.Status.Message)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d at the gate, want 0 (nothing publishes before the human approves)", len(msgs))
	}
	// The analyze steps produced their real, typed outputs.
	for _, typ := range []string{"research-notes", "pr-explanation", "pr-review-report"} {
		if !hasArtifact(t, c, typ) {
			t.Fatalf("the item produced no %q artifact", typ)
		}
	}

	// The human approves review-verdict; the item advances to publish-review and the prReview effect is enqueued.
	approvals := listApprovals(t, c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1 (review-verdict)", len(approvals))
	}
	approvals[0].Spec.Decision = "approve"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := ap.Reconcile(context.Background(), reconcileKey(approvals[0].Name)); err != nil {
		t.Fatal(err)
	}
	got = drive(t, wi, ar, c, "item-1", func(i *factoryv1.WorkItem) bool {
		return doneOrPublishing(i) || (i.Status.Stage == "await-replies" && i.Status.Phase == "Waiting") || i.Status.Phase == factoryv1.WorkItemPhase("Failed")
	})
	if !doneOrPublishing(got) && !(got.Status.Stage == "await-replies" && got.Status.Phase == "Waiting") {
		t.Fatalf("phase/stage = %q/%q, want Done/publish-review: message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 || msgs[0].Spec.Action != "publish-pr-review" {
		t.Fatalf("outbox messages = %+v, want one publish-pr-review", msgs)
	}
	var payload struct {
		Verdict  string `json:"verdict"`
		Event    string `json:"event"`
		CommitID string `json:"commitId"`
	}
	if err := json.Unmarshal(msgs[0].Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.Verdict != "partially-accepted" || payload.Event != "request-changes" || payload.CommitID != "feature/healthz" {
		t.Fatalf("payload = %+v, want the report's verdict/event pinned to the item's revision", payload)
	}
}
