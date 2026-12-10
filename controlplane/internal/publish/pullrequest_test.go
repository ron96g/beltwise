package publish

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

func request(content string) Request {
	item := &factoryv1.WorkItem{}
	item.Name = "item-1"
	item.Spec.Title = "Item title"
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "src"}
	item.Status.CandidateCommit = "abc"
	req := Request{Item: item, Stage: "ship", Checklist: "## Reviewer checklist"}
	if content != "" {
		req.Artifact = &factoryv1.Artifact{Spec: factoryv1.ArtifactSpec{ArtifactTypeRef: factoryv1.LocalRef{Name: PRDescriptionType}, Content: content}}
	}
	return req
}

func payload(t *testing.T, req Request) map[string]any {
	t.Helper()
	msg, err := PullRequest{}.Build(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(msg.Payload, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBodyRendersSectionsInOrderThenFactorySections(t *testing.T) {
	p := payload(t, request(`{"title":" T ","what":"w","why":"y","how":"h","tests":"t","risk":"r"}`))
	if p["title"] != "T" {
		t.Fatalf("title = %v", p["title"])
	}
	want := "## What\n\nw\n\n## Why\n\ny\n\n## How\n\nh\n\n## Tests\n\nt\n\n## Risk\n\nr\n\n---\n\n## Reviewer checklist\n\n_Opened by the software factory for work item item-1._"
	if p["body"] != want {
		t.Fatalf("body = %q", p["body"])
	}
}

func TestAdditionalContextComesLast(t *testing.T) {
	body := payload(t, request(`{"title":"T","what":"w","why":"y","how":"h","tests":"t","risk":"r","additionalContext":"c"}`))["body"].(string)
	if i, j := strings.Index(body, "## Risk"), strings.Index(body, "## Additional context\n\nc"); i < 0 || j < i || j > strings.Index(body, "---") {
		t.Fatalf("body = %q", body)
	}
}

func TestFallbackWithoutOrWithInvalidDescription(t *testing.T) {
	for _, content := range []string{"", "not json", `{"title":"T"}`} {
		p := payload(t, request(content))
		if p["body"] != "Opened by the software factory for work item item-1.\n\n## Reviewer checklist" || p["title"] != "Item title" {
			t.Fatalf("%q: %v", content, p)
		}
	}
	req := request("")
	req.Checklist = ""
	if b := payload(t, req)["body"]; b != "Opened by the software factory for work item item-1." {
		t.Fatalf("body = %q", b)
	}
}
