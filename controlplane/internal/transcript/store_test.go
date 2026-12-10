package transcript

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// AC-C10-3: the store contract (ADR-0145) — every adapter passes the same suite: sequencing, dedupe, order, bounded
// content with a marker, content stored verbatim (redaction is the writer's and is kept), concurrent appends, reopen.
func adapters(t *testing.T) map[string]func() Store {
	dir := t.TempDir()
	return map[string]func() Store{
		"memory": func() Store { return NewMemory() },
		"sqlite": func() Store {
			s, err := OpenSQLite(filepath.Join(dir, fmt.Sprintf("t-%s.db", strings.ReplaceAll(t.Name(), "/", "_"))), "default")
			if err != nil {
				t.Fatal(err)
			}
			return s
		},
	}
}

func TestStoreContract(t *testing.T) {
	ctx := context.Background()
	for name, open := range adapters(t) {
		t.Run(name, func(t *testing.T) {
			s := open()
			defer s.Close()
			_ = s.Observe(ctx, "r1", "model", "first")
			_ = s.Observe(ctx, "r1", "tool:x", "second")
			_ = s.Report(ctx, "r1", 7, "assistant", "reported")
			_ = s.Report(ctx, "r1", 7, "assistant", "duplicate ignored")
			_ = s.Observe(ctx, "r2", "model", "other run")
			secret := "Authorization: [REDACTED]"
			_ = s.Observe(ctx, "r1", "model", secret)
			got, err := s.Entries(ctx, "r1")
			if err != nil {
				t.Fatal(err)
			}
			want := []Entry{{Seq: 1, Source: Observed, Role: "model", Content: "first"}, {Seq: 2, Source: Observed, Role: "tool:x", Content: "second"},
				{Seq: 3, Source: Observed, Role: "model", Content: secret}, {Seq: 7, Source: Reported, Role: "assistant", Content: "reported"}}
			for i := range got {
				if got[i].At.IsZero() {
					t.Fatalf("entry %d has no time", i)
				}
				got[i].At = time.Time{}
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Fatalf("entries = %v\nwant %v", got, want)
			}
			big := strings.Repeat("x", MaxContent+100)
			_ = s.Observe(ctx, "r3", "model", big)
			e, _ := s.Entries(ctx, "r3")
			if len(e[0].Content) != MaxContent || !strings.HasSuffix(e[0].Content, "…[truncated 100 bytes]") {
				t.Fatalf("not truncated with a marker: len=%d", len(e[0].Content))
			}
		})
	}
}

func TestStoreConcurrentAppends(t *testing.T) {
	ctx := context.Background()
	for name, open := range adapters(t) {
		t.Run(name, func(t *testing.T) {
			s := open()
			defer s.Close()
			var wg sync.WaitGroup
			for i := 0; i < 40; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					if err := s.Observe(ctx, "r", "model", fmt.Sprint(i)); err != nil {
						t.Error(err)
					}
				}(i)
			}
			wg.Wait()
			got, _ := s.Entries(ctx, "r")
			if len(got) != 40 || got[0].Seq != 1 || got[39].Seq != 40 {
				t.Fatalf("got %d entries, seqs %d..%d", len(got), got[0].Seq, got[len(got)-1].Seq)
			}
		})
	}
}

func TestSQLiteSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sub", "transcripts.db")
	s, err := OpenSQLite(path, "default")
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Observe(ctx, "r", "model", "before restart")
	_ = s.Close()
	s, err = OpenSQLite(path, "default")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_ = s.Observe(ctx, "r", "model", "after restart")
	got, _ := s.Entries(ctx, "r")
	if len(got) != 2 || got[0].Content != "before restart" || got[1].Seq != 2 {
		t.Fatalf("after reopen = %v", got)
	}
	other, _ := OpenSQLite(path, "other-ns")
	defer other.Close()
	if e, _ := other.Entries(ctx, "r"); len(e) != 0 {
		t.Fatalf("another namespace sees %v", e)
	}
}

func TestRegistry(t *testing.T) {
	if _, err := Open("postgres", Config{}); err == nil {
		t.Fatal("postgres is a seam, not an adapter yet")
	}
	if s, err := Open("memory", Config{}); err != nil || s == nil {
		t.Fatal(err)
	}
	if _, err := Open("sqlite", Config{}); err == nil {
		t.Fatal("sqlite without a path must fail")
	}
}
