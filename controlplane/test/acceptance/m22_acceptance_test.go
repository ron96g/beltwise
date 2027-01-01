// Acceptance tests for the console increment (M22, ADR-0130): the stable list order, the read-only resource browser and
// the New item create route. Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// uiServer starts the UI API on its own listener and returns its base URL; it is closed with the test.
func uiServer(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

// at returns a creation timestamp offset from a fixed base, so the tests pin an explicit order.
func at(minutes int) metav1.Time {
	return metav1.NewTime(time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC).Add(time.Duration(minutes) * time.Minute))
}

func workItem(name string, created metav1.Time) *factoryv1.WorkItem {
	return &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: created},
		Spec:       factoryv1.WorkItemSpec{Title: name, SourceRef: factoryv1.LocalRef{Name: "manual"}},
	}
}

// AC-M22-1: the UI API's lists are in a deterministic total order — work items newest-first, ties by name — so a
// polling console does not reshuffle its rows (the API server's list order is a cache map walk and is unspecified).
func TestAC_M22_1_StableListOrder(t *testing.T) {
	// Three items with the SAME creation time (a tie, broken by name) and two with distinct times, inserted shuffled.
	// "b-tie" is added before "a-tie", so a name-only sort would be needed to order them.
	objs := []client.Object{
		workItem("b-tie", at(0)),
		workItem("oldest", at(-10)),
		workItem("a-tie", at(0)),
		workItem("newest", at(20)),
	}
	c := testClient(t, testScheme(t), objs...)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}

	order := func() []string {
		code, body := uiGet(t, uiServer(t, h), "/api/v1/workitems")
		if code != http.StatusOK {
			t.Fatalf("GET /api/v1/workitems = %d, want 200", code)
		}
		var items []ui.ItemSummary
		if err := json.Unmarshal(body, &items); err != nil {
			t.Fatalf("list body: %v: %s", err, body)
		}
		names := make([]string, 0, len(items))
		for _, it := range items {
			names = append(names, it.Name)
		}
		return names
	}

	want := []string{"newest", "a-tie", "b-tie", "oldest"}
	first := order()
	if len(first) != len(want) {
		t.Fatalf("items = %v, want %v", first, want)
	}
	for i := range want {
		if first[i] != want[i] {
			t.Fatalf("order = %v, want %v (newest-first, ties by name)", first, want)
		}
	}
	// A second call returns the identical order (deterministic), whatever the client's internal order.
	second := order()
	for i := range first {
		if second[i] != first[i] {
			t.Fatalf("order changed between calls: %v then %v", first, second)
		}
	}
}

// AC-M22-1: an item's children are returned chronological (oldest first, ties by name), so the console's lists are
// stable in every direction.
func TestAC_M22_1_ChildrenAreChronological(t *testing.T) {
	item := workItem("item-1", at(-30))
	runs := []client.Object{
		runOf("item-1", "run-c", at(5)),
		runOf("item-1", "run-a", at(-5)),
		runOf("item-1", "run-b", at(-5)),
	}
	c := testClient(t, testScheme(t), append([]client.Object{item}, runs...)...)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}

	code, body := uiGet(t, uiServer(t, h), "/api/v1/workitems/item-1")
	if code != http.StatusOK {
		t.Fatalf("GET detail = %d, want 200", code)
	}
	var detail ui.ItemDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("detail body: %v: %s", err, body)
	}
	want := []string{"run-a", "run-b", "run-c"}
	if len(detail.Runs) != len(want) {
		t.Fatalf("runs = %+v, want %v", detail.Runs, want)
	}
	for i := range want {
		if detail.Runs[i].Name != want[i] {
			t.Fatalf("run order = %v, want %v (chronological, ties by name)", detail.Runs, want)
		}
	}
}

func runOf(item, name string, created metav1.Time) *factoryv1.AgentRun {
	return &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", CreationTimestamp: created, OwnerReferences: ownedByItem(item)},
		Spec:       factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: item}},
	}
}

// agentObject builds an Agent definition with an authored prompt and managed fields, so the browser test can assert the
// body is exposed and managedFields are stripped.
func agentObject(name string) *factoryv1.Agent {
	return &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name: name, Namespace: "default", CreationTimestamp: at(0),
			ManagedFields: []metav1.ManagedFieldsEntry{{Manager: "kubectl", Operation: metav1.ManagedFieldsOperationApply, APIVersion: factoryv1.GroupVersion.String(), FieldsType: "FieldsV1"}},
		},
		Spec: factoryv1.AgentSpec{Prompt: "You are the " + name + "."},
	}
}

// AC-M22-2: the UI API exposes a read-only resource browser — the browsable-kind registry with counts, a kind's sorted
// list and one resource (managedFields stripped) — GET-only (a non-GET is 405) and 404 for an unknown plural or name.
func TestAC_M22_2_ResourceBrowser(t *testing.T) {
	item := workItem("item-1", at(0))
	agent := agentObject("planner")
	skill := &factoryv1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: "code-review", Namespace: "default", CreationTimestamp: at(0)},
		Spec:       factoryv1.SkillSpec{Instructions: "Review the diff."},
	}
	// A Source that references a secret by NAME only (rule 16): the browser must never resolve or expose a value.
	source := &factoryv1.Source{
		ObjectMeta: metav1.ObjectMeta{Name: "github", Namespace: "default", CreationTimestamp: at(0)},
		Spec:       factoryv1.SourceSpec{Type: "github", Connection: &factoryv1.SourceConnection{SecretRef: &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"}}},
	}
	c := testClient(t, testScheme(t), item, agent, skill, source)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	base := uiServer(t, h)

	// The registry: every kind with its plural, scope and count.
	code, body := uiGet(t, base, "/api/v1/resources")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/resources = %d, want 200", code)
	}
	var kinds []ui.BrowsableKind
	if err := json.Unmarshal(body, &kinds); err != nil {
		t.Fatalf("kinds body: %v: %s", err, body)
	}
	byKind := map[string]ui.BrowsableKind{}
	for _, k := range kinds {
		byKind[k.Kind] = k
	}
	for _, want := range []struct {
		kind, plural, scope string
		count               int
	}{
		{"WorkItem", "workitems", "runtime", 1},
		{"Agent", "agents", "definition", 1},
		{"Skill", "skills", "definition", 1},
		{"RoleMapping", "rolemappings", "definition", 0},
		{"Source", "sources", "integration", 1},
		{"Artifact", "artifacts", "runtime", 0},
	} {
		got, ok := byKind[want.kind]
		if !ok {
			t.Fatalf("kind %s missing from the registry: %+v", want.kind, kinds)
		}
		if got.Plural != want.plural || got.Scope != want.scope || got.Count != want.count {
			t.Fatalf("kind %s = %+v, want %+v", want.kind, got, want)
		}
	}

	// A kind's list, sorted (runtime newest-first).
	code, body = uiGet(t, base, "/api/v1/resources/workitems")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/resources/workitems = %d, want 200", code)
	}
	var list []map[string]any
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("list body: %v: %s", err, body)
	}
	if len(list) != 1 || list[0]["kind"] != "WorkItem" {
		t.Fatalf("workitems = %+v, want one WorkItem", list)
	}

	// One resource: the Agent's authored prompt is exposed and metadata.managedFields is stripped.
	code, body = uiGet(t, base, "/api/v1/resources/agents/planner")
	if code != http.StatusOK {
		t.Fatalf("GET agent detail = %d, want 200", code)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("agent body: %v: %s", err, body)
	}
	if doc["kind"] != "Agent" {
		t.Fatalf("agent kind = %v", doc["kind"])
	}
	spec, _ := doc["spec"].(map[string]any)
	if spec["prompt"] != "You are the planner." {
		t.Fatalf("agent prompt = %v, want the authored body", spec["prompt"])
	}
	metadata, _ := doc["metadata"].(map[string]any)
	if _, present := metadata["managedFields"]; present {
		t.Fatalf("managedFields must be stripped: %+v", metadata)
	}

	// The Source exposes only the secret NAME (never a value); the browser never reads a Secret.
	code, body = uiGet(t, base, "/api/v1/resources/sources/github")
	if code != http.StatusOK {
		t.Fatalf("GET source detail = %d, want 200", code)
	}
	if !strings.Contains(string(body), `"name":"github-token"`) {
		t.Fatalf("source body = %s, want the secretRef name only", body)
	}

	// Unknown plural and unknown name are 404.
	if code, _ := uiGet(t, base, "/api/v1/resources/nope"); code != http.StatusNotFound {
		t.Fatalf("GET unknown plural = %d, want 404", code)
	}
	if code, _ := uiGet(t, base, "/api/v1/resources/agents/nope"); code != http.StatusNotFound {
		t.Fatalf("GET unknown name = %d, want 404", code)
	}

	// The browser routes are GET-only: a non-GET is 405 (like the other console routes).
	req, _ := http.NewRequest(http.MethodPost, base+"/api/v1/resources", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v1/resources = %d, want 405", resp.StatusCode)
	}
}

// uiPost performs a POST with a JSON body and returns the status code and body.
func uiPostJSON(t *testing.T, base, path, body string) (int, []byte) {
	t.Helper()
	resp, err := http.Post(base+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// AC-M22-4: the UI API offers the New item options (the offered workflows excluding internal ones, the repositories and
// the manual source's defaults) and creates a WorkItem spec only, validating the input.
func TestAC_M22_4_NewItem(t *testing.T) {
	offered := &factoryv1.Workflow{
		ObjectMeta: metav1.ObjectMeta{Name: "factory-plan", Namespace: "default", CreationTimestamp: at(0)},
	}
	internal := &factoryv1.Workflow{
		ObjectMeta: metav1.ObjectMeta{
			Name: "factory-plan-bolt", Namespace: "default", CreationTimestamp: at(1),
			Labels: map[string]string{"factory.ai-dlc.io/internal": "true"},
		},
	}
	repo := &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: "repo-a", Namespace: "default", CreationTimestamp: at(0)}}
	manual := &factoryv1.Source{
		ObjectMeta: metav1.ObjectMeta{Name: "manual", Namespace: "default", CreationTimestamp: at(0)},
		Spec: factoryv1.SourceSpec{
			Type:     "manual",
			Defaults: &factoryv1.SourceDefaults{WorkflowRef: &factoryv1.LocalRef{Name: "factory-plan"}, RepositoryRefs: []factoryv1.LocalRef{{Name: "repo-a"}}},
		},
	}
	c := testClient(t, testScheme(t), offered, internal, repo, manual)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	base := uiServer(t, h)

	// The options: only the non-internal workflow, the repository and the manual defaults.
	code, body := uiGet(t, base, "/api/v1/new-item-options")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/new-item-options = %d, want 200", code)
	}
	var opts ui.NewItemOptions
	if err := json.Unmarshal(body, &opts); err != nil {
		t.Fatalf("options body: %v: %s", err, body)
	}
	if len(opts.Workflows) != 1 || opts.Workflows[0].Name != "factory-plan" {
		t.Fatalf("workflows = %+v, want only factory-plan (internal excluded)", opts.Workflows)
	}
	if len(opts.Repositories) != 1 || opts.Repositories[0].Name != "repo-a" {
		t.Fatalf("repositories = %+v", opts.Repositories)
	}
	if opts.Defaults.Workflow != "factory-plan" || len(opts.Defaults.Repositories) != 1 || opts.Defaults.Repositories[0] != "repo-a" {
		t.Fatalf("defaults = %+v, want the manual source's", opts.Defaults)
	}

	// A valid create: 201, a spec-only WorkItem with sourceRef manual and the picked workflow/repository.
	code, body = uiPostJSON(t, base, "/api/v1/workitems", `{"title":"Show transcript tokens","description":"d","context":"c","workflowRef":"factory-plan","repositoryRefs":["repo-a"]}`)
	if code != http.StatusCreated {
		t.Fatalf("POST /api/v1/workitems = %d, want 201: %s", code, body)
	}
	var created ui.ItemSummary
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("create body: %v: %s", err, body)
	}
	var item factoryv1.WorkItem
	if err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: created.Name}, &item); err != nil {
		t.Fatalf("the created item is missing: %v", err)
	}
	if item.Spec.Title != "Show transcript tokens" || item.Spec.SourceRef.Name != "manual" {
		t.Fatalf("created spec = %+v, want sourceRef manual", item.Spec)
	}
	if item.Spec.WorkflowRef == nil || item.Spec.WorkflowRef.Name != "factory-plan" {
		t.Fatalf("workflowRef = %+v", item.Spec.WorkflowRef)
	}
	if len(item.Spec.RepositoryRefs) != 1 || item.Spec.RepositoryRefs[0].Name != "repo-a" {
		t.Fatalf("repositoryRefs = %+v", item.Spec.RepositoryRefs)
	}
	// The route writes spec only: the created item carries no status (no controller has run).
	if item.Status.Phase != "" {
		t.Fatalf("status.phase = %q, want empty (the console writes spec only)", item.Status.Phase)
	}

	// Bad input is a 400 with a message: no title, an unknown workflow, an unknown repository.
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems", `{"description":"no title"}`); code != http.StatusBadRequest {
		t.Fatalf("no title = %d, want 400", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems", `{"title":"x","workflowRef":"factory-plan-bolt"}`); code != http.StatusBadRequest {
		t.Fatalf("internal workflow = %d, want 400", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems", `{"title":"x","repositoryRefs":["nope"]}`); code != http.StatusBadRequest {
		t.Fatalf("unknown repository = %d, want 400", code)
	}

	// The options route is GET-only: a non-GET is 405 (like the other console routes).
	req, _ := http.NewRequest(http.MethodPut, base+"/api/v1/new-item-options", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("PUT /api/v1/new-item-options = %d, want 405", resp.StatusCode)
	}
}
