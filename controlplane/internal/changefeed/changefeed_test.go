package changefeed

import (
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

func TestBroadcasterIsNamespaceScoped(t *testing.T) {
	b := NewBroadcaster("team-a")
	ch, cancel := b.Subscribe()
	defer cancel()
	b.Publish(ui.ChangeEvent{Kind: "WorkItem", Name: "x", Namespace: "team-b"})
	b.Publish(ui.ChangeEvent{Kind: "WorkItem", Name: "y", Namespace: "team-a"})
	if ev := <-ch; ev.Name != "y" {
		t.Fatalf("got %+v, want only the team-a notice", ev)
	}
	select {
	case ev := <-ch:
		t.Fatalf("unexpected notice %+v", ev)
	default:
	}
}
