package source

import "testing"

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"github-issues-42": "github-issues-42",
		"Jira Main/DHEI-7": "jira-main-dhei-7",
		"a..b":             "a-b",
		"---":              "item",
		"owner/repo#42":    "owner-repo-42",
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Fatalf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := workItemName("github-issues", "42"); got != "github-issues-42" {
		t.Fatalf("workItemName = %q, want github-issues-42", got)
	}
}
