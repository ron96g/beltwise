// Package discussion runs an item's warm, read-only discussion session (ADR-0191): one long-lived agent host per
// Discussion, turns sent to the running host so an answer starts in seconds. The control plane owns the lifecycle
// (open, idle timeout, concurrency, token); the data plane only answers turns (rule 19).
package discussion

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// Key names a discussion: its namespace and its Discussion resource name.
type Key struct {
	Namespace string
	Name      string
}

// subjectPrefix marks a discussion's token subject, so it can never be taken for an AgentRun's name.
const subjectPrefix = "discussion/"

// Subject is the discussion's token subject and transcript key: namespace-scoped (rule 9), never an AgentRun name.
func Subject(k Key) string { return subjectPrefix + k.Namespace + "/" + k.Name }

// ParseSubject returns the discussion a token subject names; ok is false for any other subject (a run's).
func ParseSubject(s string) (Key, bool) {
	rest, ok := strings.CutPrefix(s, subjectPrefix)
	if !ok {
		return Key{}, false
	}
	ns, name, ok := strings.Cut(rest, "/")
	if !ok || ns == "" || name == "" || strings.Contains(name, "/") {
		return Key{}, false
	}
	return Key{Namespace: ns, Name: name}, true
}

// Spec is what a session needs to start: the agent, its skills, the item's artifacts as inputs and the code state.
type Spec struct {
	Key
	WorkItem     string
	Agent        runtime.Agent
	Skills       []runtime.Skill
	Inputs       []runtime.Input
	Repositories []string
	Seeds        []runtime.Seed
	Profile      runtime.SandboxProfile
	// Model is the requested tier (`tier:<tier>`), resolved by the proxy (rule 17).
	Model string
	// Commit is the code state the session is pinned to (the Discussion's spec.commit).
	Commit string
	// Decisions are the human's decisions on proposals (proposal id → confirmed/discarded), replayed to a relaunched
	// host with its conversation's history (ADR-0213).
	Decisions map[string]string
}

// Event kinds a turn streams.
const (
	EventText       = "text"        // a delta of the answer
	EventToolCall   = "tool-call"   // the agent called a tool (Tool, Input)
	EventToolResult = "tool-result" // the tool answered (Tool, Text)
	EventNote       = "note"        // a harness note
	EventEnd        = "end"         // the turn ended; Text is the full answer
	EventError      = "error"       // the turn failed; Text says why
	EventStatus     = "status"      // the session's phase (Text), e.g. warming
)

// Event is one streamed part of a turn. Reported, untrusted data (rule 19).
type Event struct {
	Turn  string          `json:"turn,omitempty"`
	Kind  string          `json:"kind"`
	Text  string          `json:"text,omitempty"`
	Tool  string          `json:"tool,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

// Phase is a session's lifecycle state.
type Phase string

const (
	Warming Phase = "Warming"
	Ready   Phase = "Ready"
	Idle    Phase = "Idle"
	Failed  Phase = "Failed"
)

// State is what the manager knows of a discussion's session. Known is false when this process never opened it.
type State struct {
	Known      bool
	Phase      Phase
	StartedAt  time.Time
	LastTurnAt time.Time
	Turns      int
	Message    string
	// Launches counts the sessions this process started for the discussion.
	Launches int
	// Conversation is the current conversation's number: only a reset starts the next one (ADR-0191 §9); a relaunched
	// host continues it, primed with its history (ADR-0213).
	Conversation int
}

// Quote is a passage the human cited in a turn, with where it came from (an artifact, or a discussion answer).
type Quote struct {
	Text   string `json:"text"`
	Source string `json:"source,omitempty"`
}

// Message is one human turn: the text and the passages it cites.
type Message struct {
	Text   string
	Quotes []Quote
}

// Compose renders a message as the agent reads it and the record keeps it: each quote as a Markdown blockquote with
// its source, then the text.
func Compose(m Message) string {
	var b strings.Builder
	for _, q := range m.Quotes {
		for _, line := range strings.Split(strings.TrimSpace(q.Text), "\n") {
			b.WriteString("> " + line + "\n")
		}
		if q.Source != "" {
			b.WriteString(">\n> — *" + q.Source + "*\n")
		}
		b.WriteString("\n")
	}
	b.WriteString(m.Text)
	return b.String()
}

// TurnRequest is one turn sent to a host: its id, the conversation it belongs to and the composed text. A host that
// sees a new conversation number starts a fresh agent conversation in the same process (ADR-0191 §9).
// History, when set, primes a relaunched host with the conversation's earlier turns before this one (ADR-0213).
type TurnRequest struct {
	ID           string
	Conversation int
	Text         string
	History      *History
}

// Errors the manager returns.
var (
	// ErrBusy is returned when the concurrency limit is reached.
	ErrBusy = errors.New("too many discussions are open; try again when one has gone idle")
	// ErrNotOpen is returned when a turn is sent to a discussion with no session.
	ErrNotOpen = errors.New("the discussion has no session; open it first")
)

// Sessions is the port the UI routes and the Discussion controller use (ISP: the routes open and send, the controller
// reads the state).
type Sessions interface {
	// Open starts the discussion's session, or returns the running one. It never waits for warm-up.
	Open(ctx context.Context, spec Spec) (State, error)
	// Send sends one turn and streams its events; the channel closes after the end or error event.
	Send(ctx context.Context, key Key, msg Message) (<-chan Event, error)
	// Reset starts a new conversation: the running host (if any) keeps its process, checkout and token; the record
	// keeps every earlier turn behind a boundary. It returns the new conversation's number.
	Reset(ctx context.Context, key Key) (int, error)
	// Close stops the session and revokes its token. Idempotent.
	Close(ctx context.Context, key Key) error
	// State reports the session's state.
	State(key Key) State
}

// Launcher starts a discussion host (bwrap in production, a fake in tests). The token is the discussion-scoped token
// the host reaches the model proxy and the tool surface with.
type Launcher interface {
	Launch(ctx context.Context, spec Spec, token string) (Host, error)
}

// Host is one running discussion host.
type Host interface {
	// Ready blocks until the host is ready to answer, or fails.
	Ready(ctx context.Context) error
	// Turn sends one turn and calls emit for each event until the turn ends; it returns the full answer.
	Turn(ctx context.Context, t TurnRequest, emit func(Event)) (string, error)
	// Close stops the host. Idempotent.
	Close() error
}

// Ender is a Host that can end on its own (a pod that ended or vanished): Ended yields once with the reason, so the
// session fails with it rather than waiting for the next turn (ADR-0178: never stall). Optional (ISP).
type Ender interface {
	Ended() <-chan error
}

// Recovered is a host that outlived a previous control plane, found again at startup.
type Recovered struct {
	Key   Key
	Model string
	Host  Host
	// Reaped is why the host was not taken over but removed (it had ended, or its token had expired); Host is nil then.
	Reaped string
}

// Recoverer is a Launcher whose hosts outlive the control plane (pods): at startup the manager adopts them as Ready
// sessions, so the idle timeout and the concurrency bound apply and nothing is left running unowned. Optional (ISP).
type Recoverer interface {
	Recover(ctx context.Context) ([]Recovered, error)
}
