package discussion

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/event"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/contentcheck"
	"github.com/ron96g/beltwise/controlplane/internal/diagram"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// Defaults for the manager's bounds (ADR-0191 §1).
const (
	DefaultIdleTimeout = 15 * time.Minute
	DefaultMaxSessions = 4
	// warmTimeout bounds a host's warm-up.
	warmTimeout = 3 * time.Minute
	// turnTimeout bounds one turn.
	turnTimeout = 10 * time.Minute
)

// Manager is the in-process Sessions implementation: it launches hosts through a Launcher, issues the
// discussion-scoped token, bounds concurrency, closes idle sessions, records each turn in the transcript store, and
// tells the Discussion controller when a session changed (Changes).
type Manager struct {
	Launcher Launcher
	Tokens   tokens.Issuer
	// Recorder keeps the turns as reported entries under the Discussion's name (rule 14). Optional.
	Recorder transcript.Recorder
	// IdleTimeout closes a session with no turn for this long; zero means DefaultIdleTimeout.
	IdleTimeout time.Duration
	// MaxSessions bounds the sessions running at once; zero means DefaultMaxSessions.
	MaxSessions int
	// Now is the clock; nil means time.Now.
	Now func() time.Time
	// Events records Warnings (a recovery that failed). Optional.
	Events record.EventRecorder
	// Diagrams parses an answer's mermaid blocks with Mermaid's own parser; a refused one gets one factory repair turn
	// (ADR-0208). Nil skips the check.
	Diagrams diagram.Validator
	// HistoryBudget bounds the history a relaunched host is primed with, in bytes; zero means DefaultHistoryBudget.
	HistoryBudget int

	mu       sync.Mutex
	sessions map[Key]*session
	changes  chan event.GenericEvent
}

type session struct {
	spec   Spec
	token  string
	inTurn bool
	host   Host
	state  State
	seq    int
	turnMu sync.Mutex
	ready  chan struct{}
	// resume is the conversation's history the next turn primes the relaunched host with (ADR-0213); sent once.
	resume *History
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) idle() time.Duration {
	if m.IdleTimeout > 0 {
		return m.IdleTimeout
	}
	return DefaultIdleTimeout
}

func (m *Manager) max() int {
	if m.MaxSessions > 0 {
		return m.MaxSessions
	}
	return DefaultMaxSessions
}

// Changes is the channel the Discussion controller watches (a controller-runtime channel source): one notice per
// state change, so status follows the session without polling.
func (m *Manager) Changes() <-chan event.GenericEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changes == nil {
		m.changes = make(chan event.GenericEvent, 256)
	}
	return m.changes
}

func (m *Manager) notify(key Key) {
	m.mu.Lock()
	ch := m.changes
	m.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- event.GenericEvent{Object: &factoryv1.Discussion{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}}}:
	default:
	}
}

func (m *Manager) running() int {
	n := 0
	for _, s := range m.sessions {
		if s.state.Phase == Warming || s.state.Phase == Ready {
			n++
		}
	}
	return n
}

// Open implements Sessions.
func (m *Manager) Open(ctx context.Context, spec Spec) (State, error) {
	m.mu.Lock()
	if m.sessions == nil {
		m.sessions = map[Key]*session{}
	}
	prev := m.sessions[spec.Key]
	if prev != nil && (prev.state.Phase == Warming || prev.state.Phase == Ready) {
		st := prev.state
		m.mu.Unlock()
		return st, nil
	}
	if m.running() >= m.max() {
		m.mu.Unlock()
		return State{}, ErrBusy
	}
	s := &session{spec: spec, ready: make(chan struct{})}
	s.state = State{Known: true, Phase: Warming, StartedAt: m.now()}
	if prev != nil {
		s.state.Launches = prev.state.Launches
		s.seq = prev.seq
	}
	s.state.Launches++
	if s.seq == 0 {
		s.seq, s.state.Conversation = m.lastRecord(ctx, Subject(spec.Key))
	} else if prev != nil {
		s.state.Conversation = prev.state.Conversation
	}
	// A relaunched host continues the current conversation: only a reset starts a new one (ADR-0213). The record is
	// kept as it is; the host is primed with the conversation's history on the next turn.
	resumed := s.seq > 0
	m.sessions[spec.Key] = s
	st := s.state
	m.mu.Unlock()
	if resumed {
		m.failDanglingTurn(ctx, spec.Key, s)
	}
	m.resume(ctx, spec, s, st, resumed)

	token, err := m.Tokens.Issue(Subject(spec.Key), m.grant(spec))
	if err != nil {
		m.setFailed(spec.Key, s, err)
		return m.State(spec.Key), err
	}
	m.mu.Lock()
	s.token = token
	m.mu.Unlock()
	go m.warm(spec, s, token)
	m.notify(spec.Key)
	return st, nil
}

// resume records the launch (observed: the commit it is pinned to) and, for a relaunch of a conversation that has
// turns, prepares the history the next turn delivers and records an observed resume marker — never a conversation boundary, and
// the replayed turns are not recorded again (ADR-0213).
func (m *Manager) resume(ctx context.Context, spec Spec, s *session, st State, resumed bool) {
	if m.Recorder == nil {
		return
	}
	entries, err := m.Recorder.Entries(ctx, Subject(spec.Key))
	if err != nil {
		// The session still starts, visibly without its history.
		logf.FromContext(ctx).Error(err, "Could not read the discussion record to resume the conversation", "discussion", spec.Name)
		// Whether there were earlier turns is itself unknown then, so the note is recorded on every such launch.
		m.observe(ctx, spec.Key, RoleSessionStart, spec.Commit)
		m.observe(ctx, spec.Key, RoleHistoryUnavailable, "the earlier turns could not be read: "+err.Error())
		return
	}
	previous := lastCommit(entries)
	m.observe(ctx, spec.Key, RoleSessionStart, spec.Commit)
	if !resumed {
		return
	}
	h := BuildHistory(entries, spec.Decisions, m.HistoryBudget)
	if len(h.Entries) == 0 {
		return
	}
	h.Commit = spec.Commit
	if previous != "" && previous != spec.Commit {
		h.PreviousCommit = previous
	}
	m.mu.Lock()
	s.resume = &h
	m.mu.Unlock()
	m.observe(ctx, spec.Key, RoleResumed, ResumeMarker{Launch: st.Launches, Conversation: st.Conversation,
		Replayed: len(h.Entries), Omitted: h.Omitted, Shortened: h.Shortened, Commit: h.Commit, PreviousCommit: h.PreviousCommit}.json())
}

// RestartedReason is the error recorded for a turn a previous control plane never finished.
const RestartedReason = "control plane restarted"

// failDanglingTurn records an error for a last turn that has no answer (the control plane that sent it is gone), so
// the console never shows it pending forever.
func (m *Manager) failDanglingTurn(ctx context.Context, key Key, s *session) {
	if m.Recorder == nil {
		return
	}
	entries, err := m.Recorder.Entries(ctx, Subject(key))
	if err != nil {
		return
	}
	last := ""
	maxSeq := 0
	for _, e := range entries {
		if e.Source == transcript.Reported && e.Seq > maxSeq {
			maxSeq, last = e.Seq, e.Role
		}
	}
	if last == "user" {
		m.record(ctx, key, s, "error", RestartedReason)
	}
}

// RoleConversation marks a conversation boundary in the record; its content is the new conversation's number.
const RoleConversation = "conversation"

// lastRecord is the highest reported sequence already recorded and the last conversation number, so a new session (or
// a restarted control plane) continues the record. The store keys entries by source (observed sequences are its own),
// so only reported ones count.
func (m *Manager) lastRecord(ctx context.Context, name string) (int, int) {
	if m.Recorder == nil {
		return 0, 0
	}
	entries, err := m.Recorder.Entries(ctx, name)
	if err != nil {
		return 0, 0
	}
	maxSeq, conv := 0, 0
	for _, e := range entries {
		if e.Source != transcript.Reported {
			continue
		}
		if e.Seq > maxSeq {
			maxSeq = e.Seq
		}
		if e.Role == RoleConversation {
			if n, err := strconv.Atoi(e.Content); err == nil && n > conv {
				conv = n
			}
		}
	}
	return maxSeq, conv
}

// Reset implements Sessions: a new conversation in the same host (no relaunch, same checkout and token).
func (m *Manager) Reset(ctx context.Context, key Key) (int, error) {
	m.mu.Lock()
	if m.sessions == nil {
		m.sessions = map[Key]*session{}
	}
	s := m.sessions[key]
	m.mu.Unlock()
	if s == nil {
		// No session in this process: the record still gets its boundary, so the console starts afresh.
		seq, conv := m.lastRecord(ctx, Subject(key))
		s = &session{spec: Spec{Key: key}, seq: seq, ready: make(chan struct{})}
		s.state = State{Known: true, Phase: Idle, Conversation: conv}
		close(s.ready)
		m.mu.Lock()
		if cur := m.sessions[key]; cur != nil {
			s = cur
		} else {
			m.sessions[key] = s
		}
		m.mu.Unlock()
	}
	// Wait for a turn in flight to end, so the boundary falls between turns.
	s.turnMu.Lock()
	defer s.turnMu.Unlock()
	m.mu.Lock()
	s.state.Conversation++
	conv := s.state.Conversation
	s.resume = nil
	m.mu.Unlock()
	m.record(ctx, key, s, RoleConversation, strconv.Itoa(conv))
	m.notify(key)
	return conv, nil
}

func (m *Manager) warm(spec Spec, s *session, token string) {
	ctx, cancel := context.WithTimeout(context.Background(), warmTimeout)
	defer cancel()
	host, err := m.Launcher.Launch(ctx, spec, token)
	if err == nil {
		// The launched host is the session's while it warms up, so closing a stuck warm-up (the idle timeout) stops it.
		m.mu.Lock()
		if s.state.Phase == Warming {
			s.host = host
		}
		m.mu.Unlock()
		err = host.Ready(ctx)
		if err != nil {
			_ = host.Close()
		}
	}
	m.mu.Lock()
	if m.sessions[spec.Key] != s || s.state.Phase != Warming {
		m.mu.Unlock()
		if host != nil {
			_ = host.Close()
		}
		return
	}
	if err != nil {
		s.state.Phase, s.state.Message = Failed, "the session did not start: "+err.Error()
		m.mu.Unlock()
		m.Tokens.Revoke(Subject(spec.Key))
	} else {
		s.host = host
		s.state.Phase, s.state.Message = Ready, ""
		m.mu.Unlock()
		m.watch(spec.Key, s, host)
	}
	close(s.ready)
	m.notify(spec.Key)
}

// watch fails the session when its host ends on its own (a pod that ended or vanished), with the host's reason.
func (m *Manager) watch(key Key, s *session, host Host) {
	ender, ok := host.(Ender)
	if !ok {
		return
	}
	go func() {
		err, open := <-ender.Ended()
		if !open || err == nil {
			return
		}
		m.mu.Lock()
		if m.sessions[key] != s || (s.state.Phase != Ready && s.state.Phase != Warming) {
			m.mu.Unlock()
			return
		}
		s.host = nil
		s.state.Phase, s.state.Message = Failed, err.Error()
		m.mu.Unlock()
		m.Tokens.Revoke(Subject(key))
		_ = host.Close()
		m.notify(key)
	}()
}

// warn records a Warning event on the Discussion (when an event recorder is wired).
func (m *Manager) warn(key Key, reason, message string) {
	if m.Events == nil {
		return
	}
	m.Events.Event(&factoryv1.Discussion{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}},
		"Warning", reason, message)
}

// recover adopts the hosts a previous control plane left running as Ready sessions (ADR-0187 Q7); beyond the
// concurrency bound they are closed.
func (m *Manager) recover(ctx context.Context) {
	r, ok := m.Launcher.(Recoverer)
	if !ok {
		return
	}
	found, err := r.Recover(ctx)
	if err != nil {
		// The hosts stay where they are; the general reaper removes what nothing owns (ADR-0187 Q7).
		logf.FromContext(ctx).Error(err, "Could not recover the discussion hosts a previous control plane left running")
		return
	}
	for _, f := range found {
		if f.Reaped != "" {
			m.warn(f.Key, "HostReaped", "a discussion host left by a previous control plane was removed: "+f.Reaped)
			continue
		}
		m.mu.Lock()
		if m.sessions == nil {
			m.sessions = map[Key]*session{}
		}
		if m.sessions[f.Key] != nil || m.running() >= m.max() {
			m.mu.Unlock()
			_ = f.Host.Close()
			m.Tokens.Revoke(Subject(f.Key))
			continue
		}
		s := &session{spec: Spec{Key: f.Key, Model: f.Model}, host: f.Host, ready: make(chan struct{})}
		close(s.ready)
		now := m.now()
		s.state = State{Known: true, Phase: Ready, StartedAt: now, LastTurnAt: now, Launches: 1}
		m.sessions[f.Key] = s
		m.mu.Unlock()
		// The pod keeps its agent conversation: the record continues where it stopped.
		seq, conv := m.lastRecord(ctx, Subject(f.Key))
		m.mu.Lock()
		s.seq, s.state.Conversation = seq, conv
		m.mu.Unlock()
		m.failDanglingTurn(ctx, f.Key, s)
		m.watch(f.Key, s, f.Host)
		m.notify(f.Key)
	}
}

// grant is the discussion token's grant. Its TTL outlasts a turn and the idle timeout; it slides: every turn renews it
// (Ensure), so a busy discussion never loses model or tool access, and closing the session revokes it.
func (m *Manager) grant(spec Spec) tokens.Grant {
	ttl := m.idle()
	if turnTimeout > ttl {
		ttl = turnTimeout
	}
	return tokens.Grant{Models: []string{spec.Model}, TTL: ttl + 5*time.Minute, Audience: tokens.AudienceDiscussion}
}

// renew slides the session's token; the host keeps the same token (Ensure renews a live one).
func (m *Manager) renew(s *session) {
	if t, err := m.Tokens.Ensure(Subject(s.spec.Key), m.grant(s.spec)); err == nil {
		m.mu.Lock()
		s.token = t
		m.mu.Unlock()
	}
}

func (m *Manager) setFailed(key Key, s *session, err error) {
	m.mu.Lock()
	s.state.Phase, s.state.Message = Failed, err.Error()
	m.mu.Unlock()
	close(s.ready)
	m.notify(key)
}

// Send implements Sessions. The channel first carries a status event while the session warms up.
func (m *Manager) Send(ctx context.Context, key Key, msg Message) (<-chan Event, error) {
	text := Compose(msg)
	m.mu.Lock()
	s := m.sessions[key]
	m.mu.Unlock()
	if s == nil || (s.state.Phase != Warming && s.state.Phase != Ready) {
		return nil, ErrNotOpen
	}
	out := make(chan Event, 64)
	go func() {
		defer close(out)
		m.mu.Lock()
		warming := s.state.Phase == Warming
		m.mu.Unlock()
		if warming {
			out <- Event{Kind: EventStatus, Text: "warming"}
		}
		select {
		case <-s.ready:
		case <-ctx.Done():
			out <- Event{Kind: EventError, Text: ctx.Err().Error()}
			return
		}
		m.mu.Lock()
		host, phase, msg := s.host, s.state.Phase, s.state.Message
		m.mu.Unlock()
		if phase != Ready || host == nil {
			out <- Event{Kind: EventError, Text: fmt.Sprintf("the session is %s: %s", phase, msg)}
			return
		}
		s.turnMu.Lock()
		defer s.turnMu.Unlock()
		m.mu.Lock()
		s.state.Turns++
		s.state.LastTurnAt = m.now()
		s.inTurn = true
		turn := "t" + strconv.Itoa(s.state.Turns)
		conv := s.state.Conversation
		history := s.resume
		m.mu.Unlock()
		m.notify(key)
		m.renew(s)
		defer func() {
			m.mu.Lock()
			s.inTurn = false
			m.mu.Unlock()
			m.renew(s)
		}()
		m.record(ctx, key, s, "user", text)
		tctx, cancel := context.WithTimeout(ctx, turnTimeout)
		defer cancel()
		answer, err := host.Turn(tctx, TurnRequest{ID: turn, Conversation: conv, Text: text, History: history}, func(e Event) {
			switch e.Kind {
			case EventToolCall:
				m.record(ctx, key, s, "tool-call", e.Tool+" "+string(e.Input))
			case EventToolResult:
				m.record(ctx, key, s, "tool-result", e.Tool+" "+e.Text)
			case EventNote:
				m.record(ctx, key, s, "note", e.Text)
			}
			out <- e
		})
		m.mu.Lock()
		s.state.LastTurnAt = m.now()
		// The history is delivered once — when a turn carrying it succeeded; a failed one keeps it for the next.
		if err == nil && history != nil && s.resume == history {
			s.resume = nil
		}
		m.mu.Unlock()
		if err != nil {
			m.record(ctx, key, s, "error", err.Error())
			out <- Event{Turn: turn, Kind: EventError, Text: err.Error()}
			return
		}
		answer = m.checkAnswer(tctx, key, s, host, TurnRequest{ID: turn, Conversation: conv}, answer, out)
		m.record(ctx, key, s, "assistant", answer)
		out <- Event{Turn: turn, Kind: EventEnd, Text: answer}
	}()
	return out, nil
}

// checkAnswer parses the answer's diagrams and, when Mermaid refuses one, sends the host one factory repair turn
// (bounded: never a second); it returns what the console shows — the answer with the repaired blocks, or with a
// visible note when a diagram is still broken or could not be checked (ADR-0208).
func (m *Manager) checkAnswer(ctx context.Context, key Key, s *session, host Host, t TurnRequest, answer string, out chan<- Event) string {
	if m.Diagrams == nil {
		return answer
	}
	ds := contentcheck.Diagrams(answer)
	if len(ds) == 0 {
		return answer
	}
	errs, unavailable := checkDiagrams(ctx, m.Diagrams, ds)
	m.observe(ctx, key, RoleDiagramCheck, DiagramCheck{Phase: "answer", Count: len(ds), Errors: errs, Unavailable: unavailable}.json())
	if unavailable != "" {
		m.record(ctx, key, s, RoleOriginal, answer)
		return answer + note(NoteUnvalidated, []string{unavailable + "."})
	}
	if len(errs) == 0 {
		return answer
	}
	m.record(ctx, key, s, RoleOriginal, answer)
	out <- Event{Turn: t.ID, Kind: EventStatus, Text: "repairing diagram"}
	msg := RepairMessage(ds, errs)
	m.record(ctx, key, s, RoleRepairRequest, msg)
	reply, err := host.Turn(ctx, TurnRequest{ID: t.ID + "-repair", Conversation: t.Conversation, Text: msg}, func(e Event) {
		// The repair's text is folded into the end event; its tool use is shown and recorded like any turn's.
		switch e.Kind {
		case EventToolCall:
			m.record(ctx, key, s, "tool-call", e.Tool+" "+string(e.Input))
			out <- e
		case EventToolResult:
			m.record(ctx, key, s, "tool-result", e.Tool+" "+e.Text)
			out <- e
		}
	})
	if err != nil {
		m.record(ctx, key, s, "error", "diagram repair: "+err.Error())
		var still []string
		for _, e := range errs {
			still = append(still, describe(e))
		}
		return answer + note(NoteUnrepaired, append([]string{"The repair turn failed: " + err.Error() + "."}, still...))
	}
	m.record(ctx, key, s, RoleRepairReply, reply)
	fixed := contentcheck.Diagrams(reply)
	bodies := make([]string, 0, len(fixed))
	for i, d := range fixed {
		if i < len(errs) {
			bodies = append(bodies, d.Body)
		}
	}
	var reparse []diagram.Error
	unavailable = ""
	if len(bodies) > 0 {
		reparse, unavailable = checkDiagrams(ctx, m.Diagrams, fixedDiagrams(bodies))
		m.observe(ctx, key, RoleDiagramCheck, DiagramCheck{Phase: "repair", Count: len(bodies), Errors: reparse, Unavailable: unavailable}.json())
	}
	return ApplyRepair(answer, ds, errs, bodies, reparse, unavailable)
}

func fixedDiagrams(bodies []string) []contentcheck.Diagram {
	out := make([]contentcheck.Diagram, len(bodies))
	for i, b := range bodies {
		out[i] = contentcheck.Diagram{Body: b}
	}
	return out
}

// observe records the factory's own finding (observed, apart from the runtime's reported events, rule 14).
func (m *Manager) observe(ctx context.Context, key Key, role, content string) {
	if m.Recorder == nil {
		return
	}
	_ = m.Recorder.Observe(context.WithoutCancel(ctx), Subject(key), role, content)
}

func (m *Manager) record(ctx context.Context, key Key, s *session, role, content string) {
	if m.Recorder == nil {
		return
	}
	m.mu.Lock()
	s.seq++
	seq := s.seq
	m.mu.Unlock()
	_ = m.Recorder.Report(context.WithoutCancel(ctx), Subject(key), seq, role, content)
}

// Close implements Sessions.
func (m *Manager) Close(_ context.Context, key Key) error {
	return m.closeWith(key, "closed")
}

func (m *Manager) closeWith(key Key, reason string) error {
	m.mu.Lock()
	s := m.sessions[key]
	if s == nil || (s.state.Phase != Warming && s.state.Phase != Ready) {
		m.mu.Unlock()
		return nil
	}
	host := s.host
	s.host = nil
	s.state.Phase, s.state.Message = Idle, reason
	m.mu.Unlock()
	m.Tokens.Revoke(Subject(key))
	var err error
	if host != nil {
		err = host.Close()
	}
	m.notify(key)
	return err
}

// State implements Sessions.
func (m *Manager) State(key Key) State {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.sessions[key]; s != nil {
		return s.state
	}
	return State{}
}

// Sweep closes every Ready session idle longer than the idle timeout (and a warm-up stuck past it).
func (m *Manager) Sweep() {
	now := m.now()
	var idle []Key
	m.mu.Lock()
	for k, s := range m.sessions {
		last := s.state.LastTurnAt
		if last.IsZero() {
			last = s.state.StartedAt
		}
		// A session answering a turn is never idle, however long the turn takes.
		if (s.state.Phase == Ready || s.state.Phase == Warming) && !s.inTurn && now.Sub(last) > m.idle() {
			idle = append(idle, k)
		}
	}
	m.mu.Unlock()
	for _, k := range idle {
		_ = m.closeWith(k, fmt.Sprintf("closed after %s without a turn", m.idle()))
	}
}

// Start sweeps idle sessions until ctx ends, then closes every session (a controller-runtime Runnable).
func (m *Manager) Start(ctx context.Context) error {
	m.recover(ctx)
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			// Hosts that outlive the control plane (pods) are left running: the next control plane recovers them.
			if _, outlives := m.Launcher.(Recoverer); outlives {
				return nil
			}
			m.mu.Lock()
			keys := make([]Key, 0, len(m.sessions))
			for k := range m.sessions {
				keys = append(keys, k)
			}
			m.mu.Unlock()
			for _, k := range keys {
				_ = m.closeWith(k, "the control plane stopped")
			}
			return nil
		case <-tick.C:
			m.Sweep()
		}
	}
}
