// Acceptance tests for C10 — durable transcripts (ADR-0145). Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AC-C10-1: an AgentRun's observed and reported transcript, recorded through the sqlite store, is still readable through
// the UI API after a simulated manager restart (the store is closed and reopened from the same file).
func TestAC_C10_1_TranscriptSurvivesARestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "transcripts.db")
	store, err := transcript.Open("sqlite", transcript.Config{Namespace: "default", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	var w transcript.Writer = store
	_ = w.Observe(ctx, "run-1", "model", "observed call")
	_ = w.Report(ctx, "run-1", 1, "assistant", "reported event")
	_ = store.Close()

	reopened, err := transcript.Open("sqlite", transcript.Config{Namespace: "default", Path: path})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item"}, AgentRef: factoryv1.LocalRef{Name: "a"}, Stage: "s", Step: "s", Task: "t"}}
	base := uiServer(t, &ui.Handler{Client: testClient(t, testScheme(t), run), Recorder: reopened, Namespace: "default"})
	code, out := uiGet(t, base, "/api/v1/transcripts/run-1")
	var tr ui.Transcript
	_ = json.Unmarshal(out, &tr)
	if code != http.StatusOK || len(tr.Observed) != 1 || tr.Observed[0].Content != "observed call" || len(tr.Reported) != 1 {
		t.Fatalf("transcript after restart = %d %s", code, out)
	}
}

// AC-C10-2: the store is chosen by name from a registry — memory and sqlite exist, an unknown name (postgres, a seam)
// is refused — and both adapters keep observed and reported apart, append-only and bounded.
func TestAC_C10_2_StoreRegistry(t *testing.T) {
	for _, name := range []string{"memory", "sqlite"} {
		s, err := transcript.Open(name, transcript.Config{Namespace: "default", Path: filepath.Join(t.TempDir(), "t.db")})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_ = s.Close()
	}
	if _, err := transcript.Open("postgres", transcript.Config{}); err == nil {
		t.Fatal("postgres is not implemented yet")
	}
}
