// Acceptance tests for approval policies (A1, ADR-0180): low-impact human gates auto-approve by an explicit policy
// evaluated in the control plane from its own records. Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/approvalpolicy"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

const a1Commit = "c0ffee"

type a1Changes struct {
	c   ingest.Change
	err error
}

func (f a1Changes) Summarize(context.Context, string, string) (ingest.Change, error) {
	return f.c, f.err
}

func i32(v int32) *int32 { return &v }

func a1Policy(name string, mode factoryv1.ApprovalPolicyMode, rules ...factoryv1.ApprovalPolicyRule) *factoryv1.ApprovalPolicy {
	return &factoryv1.ApprovalPolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Generation: 1},
		Spec: factoryv1.ApprovalPolicySpec{Mode: mode, Rules: rules,
			Selector: factoryv1.ApprovalPolicySelector{GateTypes: []string{"human-approval"}}},
	}
}

func docsRule() factoryv1.ApprovalPolicyRule {
	return factoryv1.ApprovalPolicyRule{Signal: "changed-paths", Allow: []string{"docs/**", "**/*.md"}, Deny: []string{"terraform/**"}}
}

// a1World is an item at a human-approval "ship" gate referencing policies, with one repository whose workspace is
// pinned, a candidate commit and the given change.
type a1World struct {
	c        client.Client
	wi       *controller.WorkItemReconciler
	ar       *controller.AgentRunReconciler
	ap       *controller.ApprovalReconciler
	events   *record.FakeRecorder
	approval string
}

func newA1World(t *testing.T, gateRefs, repoRefs []string, change a1Changes, objs ...client.Object) *a1World {
	t.Helper()
	repo := repository.Repository{Name: "repo", NarrowsApprovalPolicies: repoRefs != nil, ApprovalPolicyRefs: repoRefs}
	return newA1WorldWith(t, gateRefs, &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo": repo}}, change, objs...)
}

func newA1WorldWith(t *testing.T, gateRefs []string, repos repository.Resolver, change a1Changes, objs ...client.Object) *a1World {
	t.Helper()
	scheme := testScheme(t)
	wf := workflowOf("deliver",
		stage("ship", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", PolicyRefs: gateRefs}
		}),
		stage("after"),
	)
	item := itemOf("item-1", "deliver")
	item.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "repo"}}
	item.Status.CandidateCommit = a1Commit
	ws := &factoryv1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-repo", Namespace: "default"},
		Spec:       factoryv1.WorkspaceSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo"}},
		Status:     factoryv1.WorkspaceStatus{Phase: factoryv1.WorkspaceReady, BaseCommit: "base"},
	}
	c := testClient(t, scheme, append([]client.Object{wf, item, ws}, objs...)...)
	wi, ar := reconcilers(scheme, c, doneFake())
	wi.Repositories = repos
	events := record.NewFakeRecorder(20)
	ap := &controller.ApprovalReconciler{Client: c, Scheme: scheme, Events: events, Policies: &approvalpolicy.Engine{
		Policies: &approvalpolicy.K8sResolver{Client: c},
		Signals:  approvalpolicy.DefaultRegistry(),
		Facts:    &controller.ApprovalFacts{Client: c, Changes: change},
	}}
	w := &a1World{c: c, wi: wi, ar: ar, ap: ap, events: events}
	got := drive(t, wi, ar, c, "item-1", reached("AwaitingApproval"))
	if got.Status.Phase != "AwaitingApproval" {
		t.Fatalf("phase = %q, want AwaitingApproval", got.Status.Phase)
	}
	as := listApprovals(t, c)
	if len(as) != 1 {
		t.Fatalf("approvals = %d, want 1", len(as))
	}
	w.approval = as[0].Name
	return w
}

func (w *a1World) reconcileApproval(t *testing.T) *factoryv1.Approval {
	t.Helper()
	for i := 0; i < 4; i++ {
		if _, err := w.ap.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: w.approval}}); err != nil {
			t.Fatalf("approval reconcile: %v", err)
		}
	}
	return w.get(t)
}

func (w *a1World) get(t *testing.T) *factoryv1.Approval {
	t.Helper()
	var a factoryv1.Approval
	if err := w.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: w.approval}, &a); err != nil {
		t.Fatal(err)
	}
	return &a
}

// AC-A1-1: ApprovalPolicy is a fully typed definition CRD applied from approval-policies/*.yaml.
func TestAC_A1_1_ApprovalPolicyIsATypedDefinitionCRD(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()
	applyDefinitionFile(t, c, filepath.Join(definitionsRoot, "approval-policies", "docs-only.yaml"))
	var ap factoryv1.ApprovalPolicy
	if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "docs-only"}, &ap); err != nil {
		t.Fatal(err)
	}
	p := approvalpolicy.FromResource(&ap)
	if p.Mode != "dry-run" || len(p.Rules) != 3 || p.Rules[0].Signal != "changed-paths" || len(p.Rules[0].Deny) == 0 ||
		p.Rules[1].MaxLinesChanged == nil || *p.Rules[1].MaxLinesChanged != 200 {
		t.Fatalf("resolved policy = %+v, want the authored docs-only", p)
	}
	// The sample denies the build, test and CI definitions its checks rule would otherwise trust.
	for _, path := range []string{"Makefile", "controlplane/Makefile", "internal/x_test.go", "ui/a.test.ts", ".github/workflows/ci.yml", ".gitlab-ci.yml", "go.mod", "ui/package.json"} {
		if r := a1Eval(t, a1Gate(), a1Changes{c: ingest.Change{Files: 1, Paths: []string{"docs/a.md", path}}}, p.Rules[:1]); r.Passed || !strings.Contains(r.Reason, "deny") {
			t.Fatalf("docs-only on %s = %+v, want denied", path, r)
		}
	}
	bad := func(name string, spec map[string]any) {
		u := &unstructured.Unstructured{Object: map[string]any{
			"apiVersion": "factory.ai-dlc.io/v1alpha1", "kind": "ApprovalPolicy",
			"metadata": map[string]any{"name": name, "namespace": "default"}, "spec": spec,
		}}
		if err := c.Create(ctx, u, client.FieldValidation(metav1.FieldValidationStrict)); err == nil {
			t.Fatalf("policy %s should be refused", name)
		}
	}
	// The engine-written gate context on an Approval is frozen.
	frozen := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "a1-frozen", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "i"}, Stage: "ship", GateType: "human-approval",
			Commit: "abc", PolicyRefs: []string{"docs-only"}}}
	if err := c.Create(ctx, frozen); err != nil {
		t.Fatal(err)
	}
	frozen.Spec.PolicyRefs = []string{"docs-only", "widened"}
	if err := c.Update(ctx, frozen); err == nil || !strings.Contains(err.Error(), "frozen") {
		t.Fatalf("changing policyRefs = %v, want refused", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(frozen), frozen); err != nil {
		t.Fatal(err)
	}
	frozen.Spec.Commit = "def"
	if err := c.Update(ctx, frozen); err == nil {
		t.Fatal("changing the commit must be refused")
	}
	// Nor can a gate-context field be added or removed after creation.
	for _, mutate := range []func(*factoryv1.ApprovalSpec){
		func(s *factoryv1.ApprovalSpec) { s.Workflow = "added-later" },
		func(s *factoryv1.ApprovalSpec) { s.Commit = "" },
		func(s *factoryv1.ApprovalSpec) { s.PolicyRefs = nil },
	} {
		if err := c.Get(ctx, client.ObjectKeyFromObject(frozen), frozen); err != nil {
			t.Fatal(err)
		}
		mutate(&frozen.Spec)
		if err := c.Update(ctx, frozen); err == nil || !strings.Contains(err.Error(), "frozen") {
			t.Fatalf("adding/removing a gate-context field = %v, want refused", err)
		}
	}
	// The human-written fields stay writable.
	if err := c.Get(ctx, client.ObjectKeyFromObject(frozen), frozen); err != nil {
		t.Fatal(err)
	}
	frozen.Spec.Decision, frozen.Spec.DecidedBy = "approve", "console (unauthenticated)"
	if err := c.Update(ctx, frozen); err != nil {
		t.Fatalf("deciding = %v", err)
	}
	rule := map[string]any{"signal": "diff-size", "maxFiles": 1}
	bad("unknown-field", map[string]any{"mode": "enforce", "rules": []any{rule}, "bogus": true})
	bad("unknown-signal", map[string]any{"mode": "enforce", "rules": []any{map[string]any{"signal": "agent-says-ok"}}})
	bad("unknown-mode", map[string]any{"mode": "always", "rules": []any{rule}})
}

type warnings struct {
	mu   sync.Mutex
	msgs []string
}

func (w *warnings) HandleWarningHeader(_ int, _ string, msg string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.msgs = append(w.msgs, msg)
}

func (w *warnings) take() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := w.msgs
	w.msgs = nil
	return out
}

// AC-A1-2: a policy covering every human gate is accepted with an admission warning; a narrower one has none.
func TestAC_A1_2_CoverEveryHumanGateWarns(t *testing.T) {
	base := definitionClient(t)
	ctx := context.Background()
	// Apply the shipped admission policy (cluster-scoped) verbatim.
	data, err := os.ReadFile(filepath.Join("..", "..", "config", "admission", "approvalpolicy-coverage.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		obj := map[string]any{}
		if err := dec.Decode(&obj); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		if err := base.Create(ctx, &unstructured.Unstructured{Object: obj}); err != nil {
			t.Fatalf("apply admission policy: %v", err)
		}
	}
	w := &warnings{}
	cfg := rest.CopyConfig(defEnv.Config)
	cfg.WarningHandler = w
	c, err := client.New(cfg, client.Options{Scheme: base.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	all := []string{"human-approval", "verification-plan-review", "verification-candidate-review", "ticket-publication", "retrospective-review"}
	create := func(name string, gateTypes []string) []string {
		p := a1Policy(name, factoryv1.ApprovalPolicyDryRun, docsRule())
		p.Generation = 0
		p.Spec.Selector.GateTypes = gateTypes
		if err := c.Create(ctx, p); err != nil {
			t.Fatalf("create %s: %v (it must be accepted)", name, err)
		}
		return w.take()
	}
	// The admission policy becomes active asynchronously: retry until an every-gate policy warns.
	var got []string
	for i := 0; i < 60 && len(got) == 0; i++ {
		got = create("everything-"+string(rune('a'+i%26))+strings.Repeat("x", i/26), nil)
		if len(got) == 0 {
			time.Sleep(500 * time.Millisecond)
		}
	}
	if len(got) == 0 || !strings.Contains(strings.Join(got, " "), "covers every human gate") {
		t.Fatalf("warnings = %v, want 'covers every human gate'", got)
	}
	if got := create("all-human", all); len(got) == 0 {
		t.Fatal("a policy listing every human gate type must warn")
	}
	if got := create("narrow", []string{"human-approval"}); len(got) != 0 {
		t.Fatalf("a narrow policy warned: %v", got)
	}
	agentOnly := a1Policy("agent-only", factoryv1.ApprovalPolicyEnforce, factoryv1.ApprovalPolicyRule{Signal: "review-verdict", Allow: []string{"approve"}})
	agentOnly.Generation = 0
	if err := c.Create(ctx, agentOnly); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.take(), " "); !strings.Contains(got, "no rule computed by the control plane") {
		t.Fatalf("agent-only warnings = %q", got)
	}
	checksOnly := a1Policy("checks-only", factoryv1.ApprovalPolicyEnforce, factoryv1.ApprovalPolicyRule{Signal: "checks", Require: "passed"})
	checksOnly.Generation = 0
	if err := c.Create(ctx, checksOnly); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.take(), " "); !strings.Contains(got, "uses checks without a changed-paths rule") {
		t.Fatalf("checks-only warnings = %q", got)
	}
	// The admission policy's lists are the registries' (no drift).
	lists := regexp.MustCompile(`\[('[a-z-]+'(?:,\s*'[a-z-]+')*)\]`).FindAllStringSubmatch(string(data), -1)
	norm := func(l string) string {
		parts := strings.Split(strings.Join(strings.Fields(strings.ReplaceAll(l, "'", "")), ""), ",")
		sort.Strings(parts)
		return strings.Join(parts, ",")
	}
	if len(lists) != 2 || norm(lists[0][1]) != strings.Join(gate.Default().TypesWith(gate.Approval), ",") ||
		norm(lists[1][1]) != strings.Join(approvalpolicy.DefaultRegistry().NamesWith(approvalpolicy.ControlPlane), ",") {
		t.Fatalf("admission lists %v drift from the gate and signal registries", lists)
	}
	all = gate.Default().TypesWith(gate.Approval)
	if !approvalpolicy.CoversEveryHumanGate(nil, all) || approvalpolicy.CoversEveryHumanGate([]string{"human-approval"}, all) {
		t.Fatal("CoversEveryHumanGate disagrees with the admission policy")
	}
}

// AC-A1-3: policyRefs reach the always-created Approval, narrowed by the repository; never on a non-human gate.
func TestAC_A1_3_PolicyRefsNarrowedOntoTheApproval(t *testing.T) {
	w := newA1World(t, []string{"docs-only", "small"}, []string{"small", "other"}, a1Changes{})
	a := w.get(t)
	if strings.Join(a.Spec.PolicyRefs, ",") != "small" {
		t.Fatalf("effective policyRefs = %v, want the intersection [small]", a.Spec.PolicyRefs)
	}
	if a.Spec.GateType != "human-approval" || a.Spec.Workflow != "deliver" || a.Spec.Commit != a1Commit ||
		strings.Join(a.Spec.Repositories, ",") != "repo" {
		t.Fatalf("approval gate context = %+v", a.Spec)
	}
	// No narrowing when the repository says nothing; never widened.
	if a := newA1World(t, []string{"docs-only"}, nil, a1Changes{}).get(t); strings.Join(a.Spec.PolicyRefs, ",") != "docs-only" {
		t.Fatalf("policyRefs = %v, want the gate's", a.Spec.PolicyRefs)
	}
	if a := newA1World(t, []string{"docs-only"}, []string{"docs-only", "widen"}, a1Changes{}).get(t); strings.Join(a.Spec.PolicyRefs, ",") != "docs-only" {
		t.Fatalf("policyRefs = %v, a repository must not widen", a.Spec.PolicyRefs)
	}
	// A Repository applied with approvalPolicyRefs: [] narrows to no policy (fail closed), read from the API server.
	ec := definitionClient(t)
	repoCR := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1", "kind": "Repository",
		"metadata": map[string]any{"name": "a1-no-policies", "namespace": "default"},
		"spec":     map[string]any{"local": map[string]any{"path": "/tmp/a1"}, "approvalPolicyRefs": []any{}},
	}}
	if err := ec.Create(context.Background(), repoCR); err != nil {
		t.Fatal(err)
	}
	k8sRepos := &repository.K8sResolver{Client: ec, Namespace: "default"}
	if r, err := k8sRepos.Resolve(context.Background(), "a1-no-policies"); err != nil || !r.NarrowsApprovalPolicies || len(r.ApprovalPolicyRefs) != 0 {
		t.Fatalf("resolved [] = %+v, %v", r, err)
	}
	empty := newA1WorldWith(t, []string{"docs-only"}, renamedRepo{k8sRepos, "a1-no-policies"}, a1Changes{})
	if a := empty.get(t); len(a.Spec.PolicyRefs) != 0 {
		t.Fatalf("policyRefs = %v, want none for approvalPolicyRefs: []", a.Spec.PolicyRefs)
	}
	// A gate without policyRefs waits for a human with nothing evaluated.
	plain := newA1World(t, nil, nil, a1Changes{})
	if a := plain.reconcileApproval(t); a.Status.PolicyEvaluated || a.Spec.Decision != "" || a.Status.Phase != "Pending" {
		t.Fatalf("approval without policies = %+v / %+v", a.Spec, a.Status)
	}
	// The compiler refuses policyRefs on a gate a human does not decide.
	wf := workflowOf("bad", stage("a", func(s *factoryv1.StageSpec) {
		s.Gate = &factoryv1.GateSpec{Type: "automated", PolicyRefs: []string{"docs-only"}}
	}))
	if _, err := workflow.Compile(wf); err == nil || !strings.Contains(err.Error(), "policyRefs") {
		t.Fatalf("compile err = %v, want a policyRefs refusal", err)
	}
}

// AC-A1-4: an enforcing policy that passes approves as policy:<name>, records signals, emits an event, resumes.
func TestAC_A1_4_EnforcingPolicyApproves(t *testing.T) {
	change := a1Changes{c: ingest.Change{Files: 2, Added: 10, Deleted: 2, Paths: []string{"docs/guide.md", "README.md"}}}
	pol := a1Policy("docs-only", factoryv1.ApprovalPolicyEnforce, docsRule(),
		factoryv1.ApprovalPolicyRule{Signal: "diff-size", MaxLinesChanged: i32(200), MaxFiles: i32(20)})
	pol.Generation = 3
	w := newA1World(t, []string{"docs-only"}, nil, change, pol)
	a := w.reconcileApproval(t)
	if a.Spec.Decision != "approve" || a.Spec.DecidedBy != "policy:docs-only" || a.Status.Phase != "Approved" {
		t.Fatalf("approval = %+v / %+v, want approved by policy:docs-only", a.Spec, a.Status)
	}
	p := a.Status.Policy
	if p == nil || p.Name != "docs-only" || p.Generation != 3 || p.Mode != "enforce" || len(p.Signals) != 2 ||
		p.Signals[0].Result != "pass" || p.Signals[1].Name != "diff-size" {
		t.Fatalf("status.policy = %+v", p)
	}
	select {
	case e := <-w.events.Events:
		if !strings.Contains(e, "PolicyApproved") {
			t.Fatalf("event = %q", e)
		}
	default:
		t.Fatal("no PolicyApproved event")
	}
	if got := drive(t, w.wi, w.ar, w.c, "item-1", reached("Done")); got.Status.Phase != "Done" {
		t.Fatalf("item phase = %q, want it to resume through approve", got.Status.Phase)
	}
}

// AC-A1-5: dry-run records wouldApprove and stays open; failing policies stay open with reasons; never reject.
func TestAC_A1_5_DryRunAndFailingPoliciesLeaveItToAHuman(t *testing.T) {
	docs := a1Changes{c: ingest.Change{Files: 1, Added: 1, Paths: []string{"docs/a.md"}}}
	dry := newA1World(t, []string{"docs-only"}, nil, docs, a1Policy("docs-only", factoryv1.ApprovalPolicyDryRun, docsRule()))
	a := dry.reconcileApproval(t)
	if a.Spec.Decision != "" || a.Status.Phase != "Pending" || a.Status.Policy == nil || !a.Status.Policy.WouldApprove {
		t.Fatalf("dry-run approval = %+v / %+v", a.Spec, a.Status)
	}
	if got := getItem(t, dry.c, "item-1"); got.Status.Phase != "AwaitingApproval" {
		t.Fatalf("item phase = %q, want AwaitingApproval", got.Status.Phase)
	}

	code := a1Changes{c: ingest.Change{Files: 1, Added: 400, Paths: []string{"src/main.go"}}}
	fail := newA1World(t, []string{"a-docs", "b-small"}, nil, code,
		a1Policy("a-docs", factoryv1.ApprovalPolicyEnforce, docsRule()),
		a1Policy("b-small", factoryv1.ApprovalPolicyEnforce, factoryv1.ApprovalPolicyRule{Signal: "diff-size", MaxLinesChanged: i32(50)}))
	a = fail.reconcileApproval(t)
	if a.Spec.Decision != "" || a.Status.Policy != nil || len(a.Status.Policies) != 2 {
		t.Fatalf("failing approval = %+v / %+v", a.Spec, a.Status)
	}
	if !strings.Contains(a.Status.Policies[0].Reason, "src/main.go matches no allow glob") ||
		!strings.Contains(a.Status.Policies[1].Reason, "400 lines changed > 50") {
		t.Fatalf("reasons = %q / %q", a.Status.Policies[0].Reason, a.Status.Policies[1].Reason)
	}
}

// a1Facts evaluates one policy through the public Engine against the control plane's records in a fake client.
func a1Eval(t *testing.T, gate approvalpolicy.Gate, change a1Changes, rules []approvalpolicy.Rule, objs ...client.Object) approvalpolicy.Result {
	t.Helper()
	scheme := testScheme(t)
	ws := &factoryv1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "item-1-repo", Namespace: "default"},
		Status: factoryv1.WorkspaceStatus{BaseCommit: "base"}}
	c := testClient(t, scheme, append([]client.Object{ws, a1Run("run-at-candidate", a1Commit)}, objs...)...)
	e := &approvalpolicy.Engine{
		Policies: approvalpolicy.MemoryResolver{"p": {Name: "p", Mode: "enforce", Rules: rules}},
		Signals:  approvalpolicy.DefaultRegistry(),
		Facts:    &controller.ApprovalFacts{Client: c, Changes: change},
	}
	gate.PolicyRefs = []string{"p"}
	d := e.Evaluate(context.Background(), gate)
	return d.Results[0]
}

func a1Gate() approvalpolicy.Gate {
	return approvalpolicy.Gate{Namespace: "default", Item: "item-1", GateType: "human-approval", Repositories: []string{"repo"}, Commit: a1Commit}
}

func resultOf(t *testing.T, r approvalpolicy.Result) string {
	t.Helper()
	return r.Signals[len(r.Signals)-1].Result
}

// AC-A1-6: changed-paths (deny wins, allow, fail closed) and diff-size.
func TestAC_A1_6_ChangedPathsAndDiffSize(t *testing.T) {
	rule := []approvalpolicy.Rule{{Signal: "changed-paths", Allow: []string{"docs/**", "**/*.md"}, Deny: []string{"terraform/**"}}}
	ch := func(paths ...string) a1Changes { return a1Changes{c: ingest.Change{Files: len(paths), Paths: paths}} }
	if r := a1Eval(t, a1Gate(), ch("docs/a.md", "x/README.md"), rule); !r.Passed {
		t.Fatalf("docs change = %+v, want pass", r)
	}
	// terraform/README.md matches both allow (**/*.md) and deny: deny wins.
	r := a1Eval(t, a1Gate(), ch("docs/a.md", "terraform/README.md"), rule)
	if r.Passed || !strings.Contains(r.Reason, "terraform/README.md matches deny terraform/**") {
		t.Fatalf("deny = %+v", r)
	}
	if r := a1Eval(t, a1Gate(), ch("main.go"), rule); r.Passed || resultOf(t, r) != "fail" {
		t.Fatalf("outside allow = %+v", r)
	}
	g := a1Gate()
	g.Commit = ""
	if r := a1Eval(t, g, ch("docs/a.md"), rule); r.Passed || resultOf(t, r) != "unknown" {
		t.Fatalf("no candidate = %+v, want unknown (fail closed)", r)
	}
	if r := a1Eval(t, a1Gate(), a1Changes{c: ingest.Change{Paths: []string{"docs/a.md"}, Truncated: true}}, rule); r.Passed || resultOf(t, r) != "unknown" {
		t.Fatalf("truncated = %+v, want unknown", r)
	}
	if r := a1Eval(t, a1Gate(), a1Changes{err: errors.New("no mirror")}, rule); r.Passed || resultOf(t, r) != "unknown" {
		t.Fatalf("error = %+v, want unknown", r)
	}
	ten, two := 10, 2
	size := []approvalpolicy.Rule{{Signal: "diff-size", MaxLinesChanged: &ten, MaxFiles: &two}}
	if r := a1Eval(t, a1Gate(), a1Changes{c: ingest.Change{Files: 2, Added: 6, Deleted: 4}}, size); !r.Passed {
		t.Fatalf("small diff = %+v", r)
	}
	if r := a1Eval(t, a1Gate(), a1Changes{c: ingest.Change{Files: 3, Added: 1}}, size); r.Passed || !strings.Contains(r.Reason, "3 files changed > 2") {
		t.Fatalf("too many files = %+v", r)
	}
	if r := a1Eval(t, a1Gate(), a1Changes{c: ingest.Change{Files: 1, Added: 11}}, size); r.Passed {
		t.Fatalf("too many lines = %+v", r)
	}
}

func a1Artifact(name, typ, content string, labels map[string]string) *factoryv1.Artifact {
	return &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", Labels: labels},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "s",
			ArtifactTypeRef: factoryv1.LocalRef{Name: typ}, Content: content, ProducedBy: &factoryv1.LocalRef{Name: "run-at-candidate"}},
	}
}

// a1Run is the run that produced an artifact, started at commit.
func a1Run(name, commit string) *factoryv1.AgentRun {
	return &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Status: factoryv1.AgentRunStatus{BaseCommit: commit}}
}

func a1Check(name string, phase factoryv1.CheckRunPhase, result factoryv1.CheckResult) *factoryv1.CheckRun {
	return &factoryv1.CheckRun{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo"},
			Check: "test", Commit: a1Commit},
		Status: factoryv1.CheckRunStatus{Phase: phase, Result: result},
	}
}

// AC-A1-7: the remaining registered signals, from the control plane's records; an unregistered signal fails.
func TestAC_A1_7_RegisteredSignals(t *testing.T) {
	g, none := a1Gate(), a1Changes{}
	is := func(name string, r approvalpolicy.Result, want string) {
		t.Helper()
		if got := resultOf(t, r); got != want {
			t.Fatalf("%s = %s (%s), want %s", name, got, r.Reason, want)
		}
	}
	checks := []approvalpolicy.Rule{{Signal: "checks", Require: "passed"}}
	is("checks none", a1Eval(t, g, none, checks), "unknown")
	is("checks newest passed", a1Eval(t, g, none, checks,
		a1Check("item-1-test-r1", factoryv1.CheckRunFailed, factoryv1.CheckFail),
		a1Check("item-1-test-r2", factoryv1.CheckRunSucceeded, factoryv1.CheckPass)), "pass")
	is("checks failed", a1Eval(t, g, none, checks, a1Check("item-1-test-r2", factoryv1.CheckRunFailed, factoryv1.CheckFail)), "fail")
	is("checks running", a1Eval(t, g, none, checks,
		a1Check("item-1-test-r2", factoryv1.CheckRunSucceeded, factoryv1.CheckPass), a1Check("item-1-lint-r2", "Running", "")), "unknown")

	verdict := []approvalpolicy.Rule{{Signal: "review-verdict", Allow: []string{"approve"}}}
	is("verdict none", a1Eval(t, g, none, verdict), "unknown")
	is("verdict approve", a1Eval(t, g, none, verdict, a1Artifact("r1", "code-review-report", `{"verdict":"approve"}`, nil)), "pass")
	is("verdict changes", a1Eval(t, g, none, verdict, a1Artifact("r1", "code-review-report", `{"verdict":"changes-requested"}`, nil)), "fail")
	// A superseded report is history, never evidence.
	is("verdict superseded", a1Eval(t, g, none, verdict, a1Artifact("r1", "code-review-report", `{"verdict":"approve"}`,
		map[string]string{factoryv1.ArtifactSupersededLabel: "true"})), "unknown")

	vo := []approvalpolicy.Rule{{Signal: "verification-outcome"}}
	is("verification pass", a1Eval(t, g, none, vo, a1Artifact("v", "verification-report", `{"outcome":"pass","criteria":[{"id":"a","status":"verified"}]}`, nil)), "pass")
	is("verification manual", a1Eval(t, g, none, vo, a1Artifact("v", "verification-report", `{"outcome":"pass","criteria":[{"id":"a","status":"manual-review-pending"}]}`, nil)), "fail")
	is("verification partial", a1Eval(t, g, none, vo, a1Artifact("v", "verification-report", `{"outcome":"partial"}`, nil)), "fail")

	od := []approvalpolicy.Rule{{Signal: "open-decisions"}}
	plan := `{"decisions":[{"id":"d1","question":"Which?","required":true}]}`
	is("decisions open", a1Eval(t, g, none, od, a1Artifact("p", "implementation-plan", plan, nil)), "fail")
	answered := &factoryv1.Clarification{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-plan-decisions-r1", Namespace: "default"},
		Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "plan", Questions: []string{"Which?"},
			Decisions:       []factoryv1.DecisionQuestion{{ID: "d1", Question: "Which?", Required: true}},
			DecisionAnswers: []factoryv1.DecisionAnswer{{DecisionID: "d1", Choice: "a"}}},
	}
	is("decisions decided", a1Eval(t, g, none, od, a1Artifact("p", "implementation-plan", plan, nil), answered), "pass")
	is("decisions no plan", a1Eval(t, g, none, od), "unknown")

	manifest := func(manual bool) string {
		ob := `{"id":"o1","description":"d","checks":["repo/test"]}`
		if manual {
			ob = `{"id":"o1","description":"d","manual":{"reviewFocus":"look","review":"m1"}}`
		}
		return `{"units":[{"id":"u1","title":"U1","dependsOn":[],"criteria":["c1"],"obligations":[` + ob + `]},` +
			`{"id":"u2","title":"U2","dependsOn":["u1"],"criteria":["c1"],"obligations":[{"id":"o2","description":"d","checks":["repo/test"]}]}]}`
	}
	mo := []approvalpolicy.Rule{{Signal: "manual-obligations"}}
	is("manual none", a1Eval(t, g, none, mo, a1Artifact("u", "units-of-work", manifest(false), nil)), "pass")
	is("manual some", a1Eval(t, g, none, mo, a1Artifact("u", "units-of-work", manifest(true), nil)), "fail")
	one, two := 1, 2
	is("units ≤ 2", a1Eval(t, g, none, []approvalpolicy.Rule{{Signal: "unit-count", MaxUnits: &two}}, a1Artifact("u", "units-of-work", manifest(false), nil)), "pass")
	is("units > 1", a1Eval(t, g, none, []approvalpolicy.Rule{{Signal: "unit-count", MaxUnits: &one}}, a1Artifact("u", "units-of-work", manifest(false), nil)), "fail")

	is("unregistered", a1Eval(t, g, none, []approvalpolicy.Rule{{Signal: "agent-says-ok"}}), "unknown")
}

// AC-A1-8: once per Approval, name order, first passing decides; edits are not retroactive; a human's decision stands.
func TestAC_A1_8_EvaluatedOnceInNameOrder(t *testing.T) {
	docs := a1Changes{c: ingest.Change{Files: 1, Paths: []string{"docs/a.md"}}}
	w := newA1World(t, []string{"z-enforce", "a-dry"}, nil, docs,
		a1Policy("z-enforce", factoryv1.ApprovalPolicyEnforce, docsRule()),
		a1Policy("a-dry", factoryv1.ApprovalPolicyDryRun, docsRule()))
	a := w.reconcileApproval(t)
	if a.Status.Policy == nil || a.Status.Policy.Name != "a-dry" || a.Spec.Decision != "" || a.Status.Policies[0].Name != "a-dry" {
		t.Fatalf("first passing (a-dry) must decide: %+v / %+v", a.Spec, a.Status)
	}
	// A later edit of a-dry to enforce does not change the evaluated Approval.
	var p factoryv1.ApprovalPolicy
	if err := w.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "a-dry"}, &p); err != nil {
		t.Fatal(err)
	}
	p.Spec.Mode = factoryv1.ApprovalPolicyEnforce
	if err := w.c.Update(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
	if a := w.reconcileApproval(t); a.Spec.Decision != "" || a.Status.Policy.Mode != "dry-run" {
		t.Fatalf("edit applied retroactively: %+v / %+v", a.Spec, a.Status)
	}

	// A human's rejection made before evaluation is never overwritten by an enforcing policy.
	h := newA1World(t, []string{"docs-only"}, nil, docs, a1Policy("docs-only", factoryv1.ApprovalPolicyEnforce, docsRule()))
	a = h.get(t)
	a.Spec.Decision, a.Spec.DecidedBy = "reject", "console (unauthenticated)"
	if err := h.c.Update(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if a := h.reconcileApproval(t); a.Spec.Decision != "reject" || a.Status.PolicyEvaluated || a.Status.Phase != "Rejected" {
		t.Fatalf("human decision overwritten: %+v / %+v", a.Spec, a.Status)
	}
}

// AC-A1-9 (control-plane half): the UI API and the pull request's reviewer checklist state the auto-approval.
func TestAC_A1_9_AutoApprovalIsStated(t *testing.T) {
	change := a1Changes{c: ingest.Change{Files: 1, Paths: []string{"docs/a.md"}}}
	w := newA1World(t, []string{"docs-only"}, nil, change, a1Policy("docs-only", factoryv1.ApprovalPolicyEnforce, docsRule()))
	a := w.reconcileApproval(t)
	note := controller.AutoApprovalNote("item-1", []factoryv1.Approval{*a})
	if !strings.Contains(note, "Gate **ship** was auto-approved by approval policy `docs-only`") || !strings.Contains(note, "changed-paths: pass") {
		t.Fatalf("checklist note = %q", note)
	}
	if controller.AutoApprovalNote("other", []factoryv1.Approval{*a}) != "" {
		t.Fatal("another item's approval must not be stated")
	}
	code, body := a1UIDetail(t, w.c)
	if code != 200 || !strings.Contains(body, `"decidedBy":"policy:docs-only"`) || !strings.Contains(body, `"policyRefs":["docs-only"]`) ||
		!strings.Contains(body, `"signals":[{"name":"changed-paths","result":"pass"`) {
		t.Fatalf("UI detail = %d %s", code, body)
	}
}

func a1UIDetail(t *testing.T, c client.Client) (int, string) {
	t.Helper()
	srv := httptest.NewServer(&ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	defer srv.Close()
	code, body := uiGet(t, srv.URL, "/api/v1/workitems/item-1")
	return code, string(body)
}

// AC-A1-10: no agent output approves anything — a policy whose passing rules are all agent-derived never approves;
// one control-plane rule is required.
func TestAC_A1_10_AgentDerivedSignalsNeverApproveAlone(t *testing.T) {
	g, none := a1Gate(), a1Changes{}
	reg := approvalpolicy.DefaultRegistry()
	if got := strings.Join(reg.NamesWith(approvalpolicy.ControlPlane), ","); got != "changed-paths,checks,diff-size" {
		t.Fatalf("control-plane signals = %s", got)
	}
	report := a1Artifact("r", "code-review-report", `{"verdict":"approve"}`, nil)
	ver := a1Artifact("v", "verification-report", `{"outcome":"pass"}`, nil)
	agentOnly := []approvalpolicy.Rule{{Signal: "review-verdict", Allow: []string{"approve"}}, {Signal: "verification-outcome"}}
	r := a1Eval(t, g, none, agentOnly, report, ver)
	if r.Passed || r.Signals[0].Result != "pass" || r.Signals[1].Result != "pass" || !strings.Contains(r.Reason, "no rule computed by the control plane") {
		t.Fatalf("agent-only policy = %+v, want refused", r)
	}
	mixed := append([]approvalpolicy.Rule{{Signal: "changed-paths", Allow: []string{"docs/**"}}}, agentOnly...)
	if r := a1Eval(t, g, a1Changes{c: ingest.Change{Files: 1, Paths: []string{"docs/a.md"}}}, mixed, report, ver); !r.Passed {
		t.Fatalf("mixed policy = %+v, want pass", r)
	}
	// open-decisions reads the agent-written plan's decision sheet: an agent that omits decisions makes it pass, so it
	// cannot carry a policy either.
	plan := a1Artifact("p", "implementation-plan", `{"decisions":[]}`, nil)
	decisionsOnly := []approvalpolicy.Rule{{Signal: "open-decisions"}, {Signal: "review-verdict", Allow: []string{"approve"}}}
	if r := a1Eval(t, g, none, decisionsOnly, plan, report); r.Passed || r.Signals[0].Result != "pass" || !strings.Contains(r.Reason, "no rule computed by the control plane") {
		t.Fatalf("open-decisions + restrictive policy = %+v, want refused", r)
	}
	// Through the controller: an enforcing agent-only policy leaves the gate to a human.
	w := newA1World(t, []string{"agent-only"}, nil, none,
		a1Policy("agent-only", factoryv1.ApprovalPolicyEnforce, factoryv1.ApprovalPolicyRule{Signal: "review-verdict", Allow: []string{"approve"}}))
	if a := w.reconcileApproval(t); a.Spec.Decision != "" || a.Status.Policy != nil {
		t.Fatalf("agent-only approval = %+v / %+v", a.Spec, a.Status)
	}
}

// AC-A1-11: a gate whose only open question is a running check of the candidate is decided once the check is terminal;
// a definite fail is final at once.
func TestAC_A1_11_RunningChecksAreAwaitedThenDecidedOnce(t *testing.T) {
	docs := a1Changes{c: ingest.Change{Files: 1, Paths: []string{"docs/a.md"}}}
	pol := a1Policy("docs-checked", factoryv1.ApprovalPolicyEnforce, docsRule(), factoryv1.ApprovalPolicyRule{Signal: "checks", Require: "passed"})
	running := a1Check("item-1-test-r1", "Running", "")
	w := newA1World(t, []string{"docs-checked"}, nil, docs, pol, running)
	res, err := w.ap.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: w.approval}})
	if err != nil || res.RequeueAfter <= 0 {
		t.Fatalf("reconcile = %+v, %v; want a requeue while the check runs", res, err)
	}
	if a := w.get(t); a.Status.PolicyEvaluated || a.Spec.Decision != "" || !strings.Contains(a.Status.PolicyWaiting, "still running") {
		t.Fatalf("evaluated while a check runs: %+v", a.Status)
	}
	var cr factoryv1.CheckRun
	if err := w.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "item-1-test-r1"}, &cr); err != nil {
		t.Fatal(err)
	}
	cr.Status.Phase, cr.Status.Result = factoryv1.CheckRunSucceeded, factoryv1.CheckPass
	if err := w.c.Status().Update(context.Background(), &cr); err != nil {
		t.Fatal(err)
	}
	if a := w.reconcileApproval(t); a.Spec.DecidedBy != "policy:docs-checked" {
		t.Fatalf("after the check passed: %+v / %+v", a.Spec, a.Status)
	}

	if a := w.get(t); a.Status.PolicyWaiting != "" {
		t.Fatalf("waiting reason kept after the decision: %q", a.Status.PolicyWaiting)
	}

	// No check ran yet but the repository declares checks: pending, not a final unknown.
	declared := &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: "repo", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{Checks: map[string]factoryv1.RepositoryCheck{"test": {Command: "make test"}}}}
	n := newA1World(t, []string{"docs-checked"}, nil, docs, pol, declared)
	if a := n.reconcileApproval(t); a.Status.PolicyEvaluated || !strings.Contains(a.Status.PolicyWaiting, "waiting for the declared checks") {
		t.Fatalf("no check yet, checks declared = %+v", a.Status)
	}
	// A human decides while the policies wait: the waiting reason is cleared.
	a := n.get(t)
	a.Spec.Decision, a.Spec.DecidedBy = "reject", "console (unauthenticated)"
	if err := n.c.Update(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if a := n.reconcileApproval(t); a.Status.PolicyWaiting != "" || a.Status.Phase != "Rejected" {
		t.Fatalf("decided while waiting = %+v", a.Status)
	}
	// No candidate commit (a plan gate): checks is a final unknown, never pending, even with declared checks.
	g := a1Gate()
	g.Commit = ""
	if r := a1Eval(t, g, a1Changes{}, []approvalpolicy.Rule{{Signal: "checks"}}, declared.DeepCopy()); r.Pending || resultOf(t, r) != "unknown" || !strings.Contains(r.Reason, "no candidate commit") {
		t.Fatalf("checks without a candidate = %+v, want a final unknown", r)
	}
	// No check ran and none is declared: a final unknown, the gate goes to a human.
	undeclared := &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: "repo", Namespace: "default"}}
	u := newA1World(t, []string{"docs-checked"}, nil, docs, pol, undeclared)
	if a := u.reconcileApproval(t); !a.Status.PolicyEvaluated || a.Spec.Decision != "" || !strings.Contains(a.Status.Policies[0].Reason, "none is declared") {
		t.Fatalf("no check, none declared = %+v", a.Status)
	}

	// A definite fail (a denied path) is final even while a check still runs.
	code := a1Changes{c: ingest.Change{Files: 1, Paths: []string{"terraform/main.tf"}}}
	f := newA1World(t, []string{"docs-checked"}, nil, code, pol, a1Check("item-1-test-r1", "Running", ""))
	if a := f.reconcileApproval(t); !a.Status.PolicyEvaluated || a.Spec.Decision != "" || !strings.Contains(a.Status.Policies[0].Reason, "deny") {
		t.Fatalf("definite fail = %+v", a.Status)
	}
}

// AC-A1-12: review-verdict and verification-outcome read only artifacts of runs at the Approval's candidate commit.
func TestAC_A1_12_AgentArtifactsMustBeOfTheCandidate(t *testing.T) {
	g, none := a1Gate(), a1Changes{}
	old := a1Artifact("r-old", "code-review-report", `{"verdict":"approve"}`, nil)
	old.Spec.ProducedBy = &factoryv1.LocalRef{Name: "run-old"}
	rule := []approvalpolicy.Rule{{Signal: "review-verdict", Allow: []string{"approve"}}}
	if r := a1Eval(t, g, none, rule, old, a1Run("run-old", "older")); resultOf(t, r) != "unknown" {
		t.Fatalf("a verdict on another commit = %+v, want unknown", r)
	}
	orphan := a1Artifact("r-orphan", "code-review-report", `{"verdict":"approve"}`, nil)
	orphan.Spec.ProducedBy = nil
	if r := a1Eval(t, g, none, rule, orphan); resultOf(t, r) != "unknown" {
		t.Fatalf("a verdict without a producing run = %+v, want unknown", r)
	}
	ver := a1Artifact("v-old", "verification-report", `{"outcome":"pass"}`, nil)
	ver.Spec.ProducedBy = &factoryv1.LocalRef{Name: "run-old"}
	if r := a1Eval(t, g, none, []approvalpolicy.Rule{{Signal: "verification-outcome"}}, ver, a1Run("run-old", "older")); resultOf(t, r) != "unknown" {
		t.Fatalf("a verification of another commit = %+v, want unknown", r)
	}
	if r := a1Eval(t, g, none, rule, a1Artifact("r-now", "code-review-report", `{"verdict":"approve"}`, nil)); resultOf(t, r) != "pass" {
		t.Fatalf("a verdict at the candidate = %+v, want pass", r)
	}
}

// AC-A1-13: a restart leaves the auto-approval as a record and the next round's Approval is evaluated afresh.
func TestAC_A1_13_RestartSupersedesAndReevaluates(t *testing.T) {
	docs := a1Changes{c: ingest.Change{Files: 1, Paths: []string{"docs/a.md"}}}
	w := newA1World(t, []string{"docs-only"}, nil, docs, a1Policy("docs-only", factoryv1.ApprovalPolicyEnforce, docsRule()))
	first := w.reconcileApproval(t)
	if first.Spec.DecidedBy != "policy:docs-only" {
		t.Fatalf("first = %+v", first.Spec)
	}
	drive(t, w.wi, w.ar, w.c, "item-1", reached("Done"))
	// The policy is recalibrated to dry-run, then a human restarts from ship.
	var p factoryv1.ApprovalPolicy
	if err := w.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "docs-only"}, &p); err != nil {
		t.Fatal(err)
	}
	p.Spec.Mode, p.Generation = factoryv1.ApprovalPolicyDryRun, 2
	if err := w.c.Update(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
	item := getItem(t, w.c, "item-1")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "again", Stage: "ship"}
	if err := w.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	drive(t, w.wi, w.ar, w.c, "item-1", reached("AwaitingApproval"))
	var fresh *factoryv1.Approval
	for _, a := range listApprovals(t, w.c) {
		if a.Name == first.Name {
			// A decided Approval is a record and stays as history (M24 supersedes only open ones); the engine reads
			// only the new round's Approval.
			if a.Spec.DecidedBy != "policy:docs-only" {
				t.Fatalf("the auto-approval record changed: %+v", a.Spec)
			}
			continue
		}
		fresh = &a
	}
	if fresh == nil || fresh.Status.PolicyEvaluated {
		t.Fatalf("next round approval = %+v", fresh)
	}
	w.approval = fresh.Name
	// Fresh: the recalibrated generation is read, and the restart reset the candidate, so nothing is approved.
	if a := w.reconcileApproval(t); a.Spec.Decision != "" || !a.Status.PolicyEvaluated || len(a.Status.Policies) != 1 ||
		a.Status.Policies[0].Generation != 2 || a.Status.Policies[0].Mode != "dry-run" {
		t.Fatalf("fresh evaluation = %+v / %+v", a.Spec, a.Status)
	}
}

// renamedRepo resolves the world's "repo" as another Repository CR.
type renamedRepo struct {
	r    repository.Resolver
	name string
}

func (r renamedRepo) Resolve(ctx context.Context, _ string) (repository.Repository, error) {
	return r.r.Resolve(ctx, r.name)
}
