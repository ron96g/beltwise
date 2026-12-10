package discussion

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// Relay bounds (ADR-0187 Resolved question 7): one protocol line, and what may wait unread in either direction.
const (
	MaxRelayLine     = 4 << 20
	maxRelayBuffered = 16 << 20
)

// Relays is the registry of the relays a pod-backed discussion host speaks through (ADR-0187 Q7: the pod pulls its
// turns and pushes its answer over the runtime listener, egress only). It is keyed by the discussion's token subject,
// the identity the runtime routes resolve a discussion token to.
type Relays struct {
	mu sync.Mutex
	m  map[string]*Relay
}

// Open registers a fresh relay for subject (a previous one is closed).
func (r *Relays) Open(subject string) *Relay {
	rel := &Relay{signal: make(chan struct{})}
	r.mu.Lock()
	if r.m == nil {
		r.m = map[string]*Relay{}
	}
	old := r.m[subject]
	r.m[subject] = rel
	r.mu.Unlock()
	if old != nil {
		old.Close(errors.New("replaced"))
	}
	return rel
}

// Remove unregisters rel if it is still subject's relay.
func (r *Relays) Remove(subject string, rel *Relay) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.m[subject] == rel {
		delete(r.m, subject)
	}
}

func (r *Relays) get(subject string) *Relay {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m[subject]
}

// NextTurn returns the first control line after `after` for subject's host, waiting up to wait; (0, nil, nil) when
// none came. runtime.ErrSessionClosed when the discussion has no open relay.
func (r *Relays) NextTurn(ctx context.Context, subject string, after int, wait time.Duration) (int, []byte, error) {
	rel := r.get(subject)
	if rel == nil {
		return 0, nil, runtime.ErrSessionClosed
	}
	return rel.next(ctx, after, wait)
}

// PostEvents appends the host's protocol lines numbered from `from`; lines already received are skipped, so a retried
// batch is idempotent.
func (r *Relays) PostEvents(subject string, from int, lines [][]byte) error {
	rel := r.get(subject)
	if rel == nil {
		return runtime.ErrSessionClosed
	}
	return rel.post(from, lines)
}

type seqLine struct {
	seq  int
	line []byte
}

// Relay is one discussion host's two directions: control lines (turns, close) the pod pulls in sequence, and the
// host's protocol lines the pod posts, read by a StreamHost as if they were the host's stdout.
type Relay struct {
	mu       sync.Mutex
	signal   chan struct{}
	in       []seqLine
	lastIn   int
	synced   bool
	inBuf    []byte
	inClosed bool
	out      bytes.Buffer
	lastOut  int
	outErr   error
}

func (rel *Relay) wake() {
	close(rel.signal)
	rel.signal = make(chan struct{})
}

// In is where the StreamHost writes its control lines.
func (rel *Relay) In() io.WriteCloser { return relayIn{rel} }

// Out is where the StreamHost reads the host's lines.
func (rel *Relay) Out() io.Reader { return relayOut{rel} }

// InjectReady makes a reattached host ready: its pod announced readiness to a previous control plane.
func (rel *Relay) InjectReady() {
	rel.mu.Lock()
	defer rel.mu.Unlock()
	rel.out.WriteString(`{"type":"ready"}` + "\n")
	rel.wake()
}

// Close ends both directions: the pod's next poll learns the session is closed; the reader sees the end.
func (rel *Relay) Close(err error) {
	rel.mu.Lock()
	defer rel.mu.Unlock()
	rel.inClosed = true
	if rel.outErr == nil {
		if err == nil {
			err = io.EOF
		}
		rel.outErr = err
	}
	rel.wake()
}

func (rel *Relay) next(ctx context.Context, after int, wait time.Duration) (int, []byte, error) {
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		rel.mu.Lock()
		// A pod that outlived a previous control plane continues its own numbering: on its first poll the relay adopts
		// it — queued lines are renumbered after it — so a line it already took is never handed out again, and a new
		// one is never mistaken for an old one.
		if !rel.synced {
			rel.synced = true
			if after > 0 {
				shift := after - rel.lastIn
				if len(rel.in) > 0 {
					shift = after + 1 - rel.in[0].seq
				}
				if shift > 0 {
					for i := range rel.in {
						rel.in[i].seq += shift
					}
					rel.lastIn += shift
				}
			}
		}
		// Lines the pod acknowledged (by asking for later ones) are dropped.
		for len(rel.in) > 0 && rel.in[0].seq <= after {
			rel.in = rel.in[1:]
		}
		if len(rel.in) > 0 {
			l := rel.in[0]
			rel.mu.Unlock()
			return l.seq, l.line, nil
		}
		if rel.inClosed {
			rel.mu.Unlock()
			return 0, nil, runtime.ErrSessionClosed
		}
		signal := rel.signal
		rel.mu.Unlock()
		select {
		case <-signal:
		case <-deadline.C:
			return 0, nil, nil
		case <-ctx.Done():
			return 0, nil, nil
		}
	}
}

func (rel *Relay) post(from int, lines [][]byte) error {
	rel.mu.Lock()
	defer rel.mu.Unlock()
	if rel.outErr != nil {
		return runtime.ErrSessionClosed
	}
	if rel.lastOut == 0 && from > 1 {
		rel.lastOut = from - 1
	}
	for i, line := range lines {
		seq := from + i
		if seq <= rel.lastOut {
			continue
		}
		if len(line) > MaxRelayLine || rel.out.Len()+len(line) > maxRelayBuffered {
			return runtime.ErrTooLarge
		}
		rel.out.Write(bytes.TrimRight(line, "\n"))
		rel.out.WriteByte('\n')
		rel.lastOut = seq
	}
	rel.wake()
	return nil
}

type relayIn struct{ rel *Relay }

func (w relayIn) Write(p []byte) (int, error) {
	rel := w.rel
	rel.mu.Lock()
	defer rel.mu.Unlock()
	if rel.inClosed {
		return 0, runtime.ErrSessionClosed
	}
	rel.inBuf = append(rel.inBuf, p...)
	for {
		i := bytes.IndexByte(rel.inBuf, '\n')
		if i < 0 {
			break
		}
		line := append([]byte(nil), rel.inBuf[:i]...)
		rel.inBuf = rel.inBuf[i+1:]
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		rel.lastIn++
		rel.in = append(rel.in, seqLine{seq: rel.lastIn, line: line})
	}
	rel.wake()
	return len(p), nil
}

// Close of the control direction: the pod reads the close line it was sent, then learns the session is closed.
func (w relayIn) Close() error {
	rel := w.rel
	rel.mu.Lock()
	defer rel.mu.Unlock()
	rel.inClosed = true
	rel.wake()
	return nil
}

type relayOut struct{ rel *Relay }

func (r relayOut) Read(p []byte) (int, error) {
	rel := r.rel
	for {
		rel.mu.Lock()
		if rel.out.Len() > 0 {
			n, _ := rel.out.Read(p)
			rel.mu.Unlock()
			return n, nil
		}
		if rel.outErr != nil {
			err := rel.outErr
			rel.mu.Unlock()
			return 0, err
		}
		signal := rel.signal
		rel.mu.Unlock()
		<-signal
	}
}
