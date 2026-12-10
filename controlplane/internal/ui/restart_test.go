package ui

import "testing"

func TestRestartItemPath(t *testing.T) {
	cases := map[string]string{
		"/api/v1/workitems/a/restart":   "a",
		"/api/v1/workitems//restart":    "",
		"/api/v1/workitems/a/b/restart": "",
		"/api/v1/workitems/a/feedback":  "",
	}
	for path, want := range cases {
		if got := restartItem(path); got != want {
			t.Errorf("restartItem(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestEventMatches(t *testing.T) {
	ev := ChangeEvent{Kind: "AgentRun", Name: "r", Namespace: "ns", Item: "i"}
	if !matches(ev, "ns", "") || !matches(ev, "ns", "i") {
		t.Fatal("expected a match")
	}
	if matches(ev, "other", "") || matches(ev, "ns", "j") {
		t.Fatal("expected no match")
	}
}
