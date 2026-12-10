// Acceptance tests for the outbox (AC-M5-2..AC-M5-4).
// Registry: acceptance/criteria.yaml (ADR-0100, ADR-0104).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	clocktesting "k8s.io/utils/clock/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

// recordingPublisher is a fake CommentPublisher that records every posted comment.
type recordingPublisher struct {
	mu    sync.Mutex
	posts []postedComment
}

type postedComment struct {
	externalID string
	body       string
}

func (p *recordingPublisher) PostComment(_ context.Context, _ source.Source, externalID, body string) (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.posts = append(p.posts, postedComment{externalID: externalID, body: body})
	return json.RawMessage(`{"id": 1}`), nil
}

func (p *recordingPublisher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.posts)
}

// failingPublisher always fails delivery.
type failingPublisher struct{ err error }

func (p *failingPublisher) PostComment(context.Context, source.Source, string, string) (json.RawMessage, error) {
	return nil, p.err
}

func listOutboxMessages(t *testing.T, c client.Client) []factoryv1.OutboxMessage {
	t.Helper()
	var list factoryv1.OutboxMessageList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func getOutboxMessage(t *testing.T, c client.Client, name string) *factoryv1.OutboxMessage {
	t.Helper()
	var got factoryv1.OutboxMessage
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

// commentHandlers builds the outbox handler registry with the `comment` handler over a publisher, for a bidirectional
// `github-issues` source.
func commentHandlers(pub source.CommentPublisher) *outbox.Registry {
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github", Sync: source.Sync{Bidirectional: true}},
	}}
	connectors := source.NewRegistry()
	connectors.Register("github", nil, pub)
	handlers := outbox.NewRegistry()
	handlers.Register(&source.CommentHandler{Sources: sources, Connectors: connectors})
	return handlers
}

// AC-M5-2: a comment is delivered exactly once through the outbox — a duplicate enqueue and a re-reconcile post it
// once, and the OutboxMessage reaches Delivered.
func TestAC_M5_2_CommentDeliveredExactlyOnce(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme)
	store := &outbox.StoreOutbox{Client: c}
	msg := outbox.Message{
		Key: "item-1-triage-r1-questions", Namespace: "default",
		Source: "github-issues", ExternalID: "42", Action: "comment",
		Payload: json.RawMessage(`{"body":"please answer"}`),
	}
	if err := store.Enqueue(context.Background(), msg); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if err := store.Enqueue(context.Background(), msg); err != nil {
		t.Fatalf("duplicate enqueue: %v", err)
	}
	if msgs := listOutboxMessages(t, c); len(msgs) != 1 {
		t.Fatalf("outbox messages = %d, want exactly 1 (the name is the idempotency key)", len(msgs))
	}

	pub := &recordingPublisher{}
	r := &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: commentHandlers(pub)}
	key := types.NamespacedName{Name: msg.Key, Namespace: "default"}
	for i := 0; i < 3; i++ {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
	}
	if pub.count() != 1 {
		t.Fatalf("posts = %d, want exactly 1 (a re-reconcile posts nothing new)", pub.count())
	}
	got := getOutboxMessage(t, c, msg.Key)
	if got.Status.Phase != factoryv1.OutboxDelivered {
		t.Fatalf("phase = %q, want Delivered", got.Status.Phase)
	}
	if got.Status.Attempts != 1 {
		t.Fatalf("attempts = %d, want 1", got.Status.Attempts)
	}
	if got.Status.Result == nil {
		t.Fatalf("result = nil, want the handler's result recorded")
	}
}

// AC-M5-3: a failed delivery is retried with backoff and recorded (attempts, lastError), then fails after the attempt
// cap.
func TestAC_M5_3_FailedDeliveryRetriesThenFails(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme)
	store := &outbox.StoreOutbox{Client: c}
	msg := outbox.Message{
		Key: "item-1-triage-r1-questions", Namespace: "default",
		Source: "github-issues", ExternalID: "42", Action: "comment",
		Payload: json.RawMessage(`{"body":"please answer"}`),
	}
	if err := store.Enqueue(context.Background(), msg); err != nil {
		t.Fatal(err)
	}

	clock := clocktesting.NewFakeClock(time.Now())
	r := &controller.OutboxMessageReconciler{
		Client: c, Scheme: scheme,
		Handlers: commentHandlers(&failingPublisher{err: errors.New("github 502")}),
		Clock:    clock,
	}
	key := types.NamespacedName{Name: msg.Key, Namespace: "default"}

	// The first attempt fails: Pending, with the attempt, error and next attempt recorded.
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	got := getOutboxMessage(t, c, msg.Key)
	if got.Status.Phase != factoryv1.OutboxPending || got.Status.Attempts != 1 {
		t.Fatalf("after 1 attempt: phase=%q attempts=%d, want Pending/1", got.Status.Phase, got.Status.Attempts)
	}
	if got.Status.LastError == "" || got.Status.NextAttemptAt == nil {
		t.Fatalf("after 1 attempt: lastError=%q nextAttemptAt=%v, want both recorded", got.Status.LastError, got.Status.NextAttemptAt)
	}

	// A reconcile before the backoff elapses does not attempt again.
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if got := getOutboxMessage(t, c, msg.Key); got.Status.Attempts != 1 {
		t.Fatalf("attempts before the backoff elapsed = %d, want 1", got.Status.Attempts)
	}

	// Advance past the backoff each round until the attempt cap makes the message terminal.
	for i := 0; i < 20; i++ {
		if got := getOutboxMessage(t, c, msg.Key); got.Status.Phase == factoryv1.OutboxFailed {
			break
		}
		clock.Step(20 * time.Minute)
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	got = getOutboxMessage(t, c, msg.Key)
	if got.Status.Phase != factoryv1.OutboxFailed {
		t.Fatalf("phase = %q, want Failed after the attempt cap", got.Status.Phase)
	}
	if got.Status.Attempts != 8 {
		t.Fatalf("attempts = %d, want the 8-attempt cap", got.Status.Attempts)
	}
	if got.Status.NextAttemptAt != nil {
		t.Fatalf("nextAttemptAt = %v, want nil once terminal", got.Status.NextAttemptAt)
	}
}

// AC-M5-4: outbound effects go through the outbox (rule 7) — a Clarification on a synced bidirectional item enqueues a
// comment OutboxMessage that the outbox delivers through the source's connector.
func TestAC_M5_4_ClarificationQuestionsGoThroughTheOutbox(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("m5-ask", stage("triage", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	item := itemOf("item-1", "m5-ask")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "42", URL: "https://gh/42"}

	c := testClient(t, scheme, workflow, item)
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github", Sync: source.Sync{Bidirectional: true}},
	}}
	store := &outbox.StoreOutbox{Client: c}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: store, Sources: sources}

	dataPlane := runtimepkg.NewFake()
	dataPlane.Done = true
	dataPlane.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Questions: []string{"which environment?"}}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dataPlane}

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") {
		t.Fatalf("phase = %q, want Blocked", got.Status.Phase)
	}
	clarifications := listClarifications(t, c)
	if len(clarifications) != 1 {
		t.Fatalf("clarifications = %d, want 1", len(clarifications))
	}
	clarification := clarifications[0]

	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 {
		t.Fatalf("outbox messages = %d, want 1 (the questions comment)", len(msgs))
	}
	msg := msgs[0]
	if wantKey := clarification.Name + "-questions"; msg.Name != wantKey {
		t.Fatalf("outbox message name = %q, want %q", msg.Name, wantKey)
	}
	if msg.Spec.Action != "comment" || msg.Spec.ExternalID != "42" {
		t.Fatalf("outbox spec = %+v, want a comment on #42", msg.Spec)
	}
	if msg.Spec.SourceRef == nil || msg.Spec.SourceRef.Name != "github-issues" {
		t.Fatalf("outbox sourceRef = %+v, want github-issues", msg.Spec.SourceRef)
	}

	// The outbox delivers the questions through the source's connector.
	pub := &recordingPublisher{}
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: commentHandlers(pub)}
	if _, err := orr.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: msg.Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	if pub.count() != 1 {
		t.Fatalf("posts = %d, want 1", pub.count())
	}
	if body := pub.posts[0].body; !strings.Contains(body, "which environment?") {
		t.Fatalf("comment body = %q, want it to carry the questions", body)
	}
	if got := getOutboxMessage(t, c, msg.Name); got.Status.Phase != factoryv1.OutboxDelivered {
		t.Fatalf("outbox phase = %q, want Delivered", got.Status.Phase)
	}
}
