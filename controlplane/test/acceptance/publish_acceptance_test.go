// Acceptance test for the publish stage effect (M18, ADR-0117 §5): a `publish` stage opens a draft pull request from
// the item's exported commit, through the outbox (rule 7) and the source's connector. Registry: acceptance/criteria.yaml
// (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

// recordingPRPublisher is a fake PullRequestPublisher that records every opened pull request.
type recordingPRPublisher struct {
	mu   sync.Mutex
	reqs []source.PRRequest
}

func (p *recordingPRPublisher) OpenDraftPR(_ context.Context, _ source.Source, req source.PRRequest) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reqs = append(p.reqs, req)
	return json.RawMessage(`{"number":7,"draft":true,"html_url":"https://gh/pr/7"}`), nil
}

func (p *recordingPRPublisher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.reqs)
}

// prHandlers builds the outbox handler registry with the `publish-pr` handler over a PR publisher, for a `github` source.
func prHandlers(pub source.PullRequestPublisher) *outbox.Registry {
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github"},
	}}
	connectors := source.NewRegistry()
	connectors.Register("github", nil, nil)
	connectors.RegisterPullRequests("github", pub)
	handlers := outbox.NewRegistry()
	handlers.Register(&source.PullRequestHandler{Sources: sources, Connectors: connectors})
	return handlers
}

// AC-M18-3: a `publish` stage effect opens a draft pull request from the item's exported commit — the engine enqueues
// the outbound effect (rule 7) and the outbox delivers it through the source's connector.
func TestAC_M18_3_PublishOpensADraftPullRequest(t *testing.T) {
	bundle, head := m4Bundle(t)
	scheme := testScheme(t)
	workflow := workflowOf("publish",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("ship", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "pullRequest", Draft: true}}}
		}),
	)
	item := itemOf("item-1", "publish")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "42", URL: "https://gh/42"}
	c := testClient(t, scheme, workflow, item)

	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github"},
	}}
	store := &outbox.StoreOutbox{Client: c}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: store, Sources: sources}
	ar := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider: fakeWithExport(bundle),
		Ingestor: &ingest.GitBundleIngest{Root: t.TempDir()},
	}

	// The item flows through the implement stage (its run exports a commit) and the ship stage (it publishes).
	got := drive(t, wi, ar, c, "item-1", doneOrPublishing)
	if got.Status.CandidateCommit != head {
		t.Fatalf("candidateCommit = %q, want the exported commit %q", got.Status.CandidateCommit, head)
	}

	// The engine enqueued exactly one publish effect, targeting the item's source and the exported commit.
	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 {
		t.Fatalf("outbox messages = %d, want 1", len(msgs))
	}
	msg := msgs[0]
	if msg.Spec.Action != "publish-pr" {
		t.Fatalf("action = %q, want publish-pr", msg.Spec.Action)
	}
	if msg.Spec.SourceRef == nil || msg.Spec.SourceRef.Name != "github-issues" {
		t.Fatalf("sourceRef = %+v, want github-issues", msg.Spec.SourceRef)
	}
	var payload struct {
		Head  string `json:"head"`
		Draft bool   `json:"draft"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(msg.Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("payload: %v", err)
	}
	if payload.Head != head || !payload.Draft {
		t.Fatalf("payload = %+v, want head=%q draft=true", payload, head)
	}

	// The outbox opens the pull request through the source's connector, from the exported commit, as a draft.
	pub := &recordingPRPublisher{}
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: prHandlers(pub)}
	if _, err := orr.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: msg.Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	if pub.count() != 1 {
		t.Fatalf("pull requests = %d, want 1", pub.count())
	}
	if pub.reqs[0].Head != head || !pub.reqs[0].Draft {
		t.Fatalf("pull request = %+v, want head=%q draft=true (opened from the exported commit)", pub.reqs[0], head)
	}
	if got := getOutboxMessage(t, c, msg.Name); got.Status.Phase != factoryv1.OutboxDelivered {
		t.Fatalf("outbox phase = %q, want Delivered", got.Status.Phase)
	}

	// Idempotent: re-reconciling the item enqueues no second publish effect.
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	for i := 0; i < 3; i++ {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 1 {
		t.Fatalf("outbox messages = %d after re-reconciling, want exactly 1", len(msgs))
	}
}

// AC-M18-3: a publish stage behind a human-approval gate opens no pull request until the human approves — and a
// rejected ship leaves no stray draft PR (ADR-0117 §5).
func TestAC_M18_3_RejectedPublishStageOpensNoPullRequest(t *testing.T) {
	bundle, _ := m4Bundle(t)
	scheme := testScheme(t)
	workflow := workflowOf("publish-approval",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("ship", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "pullRequest", Draft: true}}}
			s.Gate = &factoryv1.GateSpec{Type: "human-approval"}
		}),
	)
	item := itemOf("item-1", "publish-approval")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "42", URL: "https://gh/42"}
	c := testClient(t, scheme, workflow, item)

	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github"},
	}}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: &outbox.StoreOutbox{Client: c}, Sources: sources}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: fakeWithExport(bundle), Ingestor: &ingest.GitBundleIngest{Root: t.TempDir()}}
	ap := &controller.ApprovalReconciler{Client: c, Scheme: scheme}

	// The item reaches the ship approval gate: the publish effect has NOT fired yet — it waits for the human's decision.
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "ship" || got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("stage = %q phase = %q, want ship/AwaitingApproval", got.Status.Stage, got.Status.Phase)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d before the decision, want 0 (publish waits for approval)", len(msgs))
	}

	// The human rejects the ship: the item leaves the stage without ever opening a pull request.
	approvals := listApprovals(t, c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1 (ship)", len(approvals))
	}
	approvals[0].Spec.Decision = "reject"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := ap.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: approvals[0].Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 0 {
		t.Fatalf("outbox messages = %d after a rejected ship, want 0 (no stray PR)", len(msgs))
	}
}

// AC-M18-3: a publish stage with no outbox wired is a visible failure, never a silent no-op.
func TestAC_M18_3_PublishWithoutAnOutboxFailsTheItem(t *testing.T) {
	bundle, _ := m4Bundle(t)
	scheme := testScheme(t)
	workflow := workflowOf("publish-nooutbox",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("ship", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "pullRequest", Draft: true}}}
		}),
	)
	item := itemOf("item-1", "publish-nooutbox")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	c := testClient(t, scheme, workflow, item)

	// No Outbox on the reconciler.
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: fakeWithExport(bundle), Ingestor: &ingest.GitBundleIngest{Root: t.TempDir()}}

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Failed")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Failed") {
		t.Fatalf("phase = %q, want Failed (a publish stage needs an outbox)", got.Status.Phase)
	}
}
