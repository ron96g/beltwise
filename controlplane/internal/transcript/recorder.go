// Package transcript records what the factory observed (model and tool calls) separately from what the runtime
// reported (ADR-0080 §8). The factory's observed record is authoritative; reported entries are untrusted. The record is
// durable (ADR-0145): a Store adapter (memory for tests, sqlite on a volume) is chosen by name from a registry.
package transcript

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"
)

// Source distinguishes the factory's own record from the runtime's report.
type Source string

const (
	Observed Source = "observed"
	Reported Source = "reported"
)

// Entry is one recorded interaction.
type Entry struct {
	Seq     int
	Source  Source
	Role    string
	Content string
	// At is when the entry was recorded (ADR-0152: what is happening now). Zero when unknown.
	At time.Time
}

// Writer appends to a run's record. Observed entries get a store-assigned sequence; reported entries are deduplicated
// by the runtime's own sequence number. The record is append-only.
type Writer interface {
	Observe(ctx context.Context, run, role, content string) error
	Report(ctx context.Context, run string, seq int, role, content string) error
}

// Reader reads a run's record: observed first then reported, each in sequence order.
type Reader interface {
	Entries(ctx context.Context, run string) ([]Entry, error)
}

// Recorder is a Writer and a Reader — what a store adapter provides. Consumers depend on the narrower role they need.
type Recorder interface {
	Writer
	Reader
}

// Store is a durable Recorder that is closed on shutdown.
type Store interface {
	Recorder
	Close() error
}

// MaxContent bounds one entry's content; a longer one is truncated with a marker (the record stays bounded).
const MaxContent = 64 << 10

// clip truncates content to MaxContent with a visible marker.
func clip(content string) string {
	if len(content) <= MaxContent {
		return content
	}
	marker := fmt.Sprintf("\n…[truncated %d bytes]", len(content)-MaxContent)
	return content[:MaxContent-len(marker)] + marker
}

// Config configures a store adapter.
type Config struct {
	// Namespace keys the entries (the manager's namespace); runs are unique within it.
	Namespace string
	// Path is the database file of a file-backed adapter.
	Path string
}

// Factory opens a store adapter.
type Factory func(cfg Config) (Store, error)

var (
	registryMu sync.Mutex
	registry   = map[string]Factory{}
)

// Register adds a store adapter by name (rule 4). `postgres` is a documented seam, not implemented (ADR-0145).
func Register(name string, f Factory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	registry[name] = f
}

// Open opens the named store adapter.
func Open(name string, cfg Config) (Store, error) {
	registryMu.Lock()
	f := registry[name]
	registryMu.Unlock()
	if f == nil {
		return nil, fmt.Errorf("unknown transcript store %q", name)
	}
	return f(cfg)
}

func init() {
	Register("memory", func(Config) (Store, error) { return NewMemory(), nil })
}

// Memory is the in-memory adapter (tests and throwaway runs): the record is lost on restart.
type Memory struct {
	mu       sync.Mutex
	entries  map[string][]Entry
	observed map[string]int
	reported map[string]map[int]bool
}

// NewMemory returns an empty recorder.
func NewMemory() *Memory {
	return &Memory{entries: map[string][]Entry{}, observed: map[string]int{}, reported: map[string]map[int]bool{}}
}

func (m *Memory) Observe(_ context.Context, run, role, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.observed[run]++
	m.entries[run] = append(m.entries[run], Entry{Seq: m.observed[run], Source: Observed, Role: role, Content: clip(content), At: time.Now()})
	return nil
}

func (m *Memory) Report(_ context.Context, run string, seq int, role, content string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.reported[run] == nil {
		m.reported[run] = map[int]bool{}
	}
	if m.reported[run][seq] {
		return nil
	}
	m.reported[run][seq] = true
	m.entries[run] = append(m.entries[run], Entry{Seq: seq, Source: Reported, Role: role, Content: clip(content), At: time.Now()})
	return nil
}

func (m *Memory) Entries(_ context.Context, run string) ([]Entry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]Entry(nil), m.entries[run]...)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		return out[i].Seq < out[j].Seq
	})
	return out, nil
}

func (m *Memory) Close() error { return nil }

// Snapshot returns a run's entries (a test convenience over Entries).
func (m *Memory) Snapshot(run string) []Entry {
	out, _ := m.Entries(context.Background(), run)
	return out
}

// CheckLogKey is the record key a CheckRun's live output is stored under (ADR-0152): the same store and ports as a
// run's transcript, a distinct key space.
func CheckLogKey(name string) string { return "checkrun:" + name }
