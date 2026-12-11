package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	utilyaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/ron96g/beltwise/controlplane/internal/credential"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// sourceTypesWithoutFetcher are the authored Source types that deliberately have no connector: `manual` (items made
// in the console) and `internal` (items the factory emits). `jira` is authored but not yet ported to v2.
var sourceTypesWithoutFetcher = map[string]string{
	"manual":   "items are created in the console",
	"internal": "items are emitted by the factory",
	"jira":     "the Jira connector is not ported to v2 yet",
}

// AC-C8-7: the composition root's connector registry has a fetcher for every supported Source type, read from the
// fixture testdata/sources.yaml (a regression guard: `github-pr` was once authored but never registered, so its sync
// failed only at runtime). The authored Sources live in the manifests repository, whose definition tests check their
// types against the same supported list (ADR-0195).
func TestAC_C8_7_ConnectorRegistryCoversAuthoredSourceTypes(t *testing.T) {
	reg := newConnectorRegistry("https://api.github.com", "https://gitlab.com/api/v4", credential.NewStatic(secret.Memory{}))
	files, err := filepath.Glob(filepath.Join("testdata", "sources.yaml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no authored sources: %v", err)
	}
	seen := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
		for {
			var doc struct {
				Kind     string
				Metadata struct{ Name string }
				Spec     struct{ Type string }
			}
			if err := dec.Decode(&doc); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				t.Fatalf("decode %s: %v", f, err)
			}
			if doc.Kind != "Source" {
				continue
			}
			seen++
			if _, exempt := sourceTypesWithoutFetcher[doc.Spec.Type]; exempt {
				continue
			}
			if _, ok := reg.Fetcher(doc.Spec.Type); !ok {
				t.Errorf("Source %s: type %q has no registered fetcher", doc.Metadata.Name, doc.Spec.Type)
			}
		}
	}
	if seen == 0 {
		t.Fatal("no Source definitions found")
	}
	if _, ok := reg.Fetcher("github-pr"); !ok {
		t.Fatal("github-pr has no fetcher")
	}
	if _, ok := reg.PullRequestContextGetter("github-pr"); !ok {
		t.Fatal("github-pr has no pull request context getter")
	}
}

// AC-F2-9: the composition root registers the GitLab capabilities per type; the issue type opens no merge requests.
func TestAC_F2_9_ConnectorRegistryRegistersGitLab(t *testing.T) {
	reg := newConnectorRegistry("https://api.github.com", "https://gitlab.com/api/v4", credential.NewStatic(secret.Memory{}))
	if _, ok := reg.Fetcher("gitlab"); !ok {
		t.Fatal("gitlab: no fetcher")
	}
	if _, ok := reg.CommentPublisher("gitlab"); !ok {
		t.Fatal("gitlab: no comment publisher")
	}
	if _, ok := reg.IssuePublisher("gitlab"); !ok {
		t.Fatal("gitlab: no issue publisher")
	}
	if _, ok := reg.ReplyPublisher("gitlab"); !ok {
		t.Fatal("gitlab: no reply publisher")
	}
	if _, ok := reg.PullRequestPublisher("gitlab"); ok {
		t.Fatal("gitlab (issues) must not open merge requests itself")
	}
	checks := map[string]bool{}
	_, checks["fetcher"] = reg.Fetcher("gitlab-mr")
	_, checks["comments"] = reg.CommentPublisher("gitlab-mr")
	_, checks["pullRequests"] = reg.PullRequestPublisher("gitlab-mr")
	_, checks["updates"] = reg.PullRequestUpdater("gitlab-mr")
	_, checks["reviews"] = reg.ReviewPublisher("gitlab-mr")
	_, checks["context"] = reg.PullRequestContextGetter("gitlab-mr")
	_, checks["status"] = reg.PullRequestStatusGetter("gitlab-mr")
	_, checks["replies"] = reg.ReviewReplyPublisher("gitlab-mr")
	_, checks["acks"] = reg.ThreadAcknowledger("gitlab-mr")
	_, checks["comparer"] = reg.RevisionComparer("gitlab-mr")
	for k, ok := range checks {
		if !ok {
			t.Errorf("gitlab-mr: no %s", k)
		}
	}
}
