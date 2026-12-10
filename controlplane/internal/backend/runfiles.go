package backend

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/pathseg"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// RunFiles is the control plane's per-run file exchange for a backend without a shared filesystem (ADR-0187 §3/§4,
// Resolved question 10): the workspace bundle a runner pod clones, and what the runner sends back — its export, its
// reported events and its result — under the data root. It is keyed by the run name, the identity a run-scoped token
// carries; the runtime listener serves it, the provider fills and reads it. Order is enforced here: the export (when
// the run produced code) before the result, and nothing after the result.
type RunFiles struct {
	Root string

	mu    sync.Mutex
	locks map[string]*sync.Mutex
}

const (
	workspaceBundle = "workspace.bundle"
	exportBundle    = "export.bundle"
	resultFile      = "result.json"
	resultExport    = "result.export"
	eventsFile      = "events.jsonl"
	eventsSeqFile   = "events.seq"
	runUIDFile      = "uid"
	startedFile     = "started"
	terminalFile    = "terminal-seen"

	// MaxEvents and MaxEventBytes bound a run's reported events in total.
	MaxEvents     = 20000
	MaxEventBytes = 32 << 20
)

func (f *RunFiles) dir(run string) string { return filepath.Join(f.Root, pathseg.Sanitize(run)) }

// lock serializes the uploads of one run (events, export, result), so ordering checks and stores are atomic.
func (f *RunFiles) lock(run string) func() {
	f.mu.Lock()
	if f.locks == nil {
		f.locks = map[string]*sync.Mutex{}
	}
	l, ok := f.locks[run]
	if !ok {
		l = &sync.Mutex{}
		f.locks[run] = l
	}
	f.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (f *RunFiles) exists(run, name string) bool {
	_, err := os.Stat(filepath.Join(f.dir(run), name))
	return err == nil
}

// Prepare writes the workspace bundle of the run's primary seed at its pinned commit and records the run's UID. It
// returns the repository and the base commit ("" when the run has no code state; no bundle is written then). A
// directory of a previous AgentRun with the same name is discarded first.
func (f *RunFiles) Prepare(ctx context.Context, run, uid string, seeds []runtime.Seed) (string, string, error) {
	defer f.lock(run)()
	dir := f.dir(run)
	if data, err := os.ReadFile(filepath.Join(dir, runUIDFile)); err == nil && string(data) != uid {
		if err := os.RemoveAll(dir); err != nil {
			return "", "", err
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(filepath.Join(dir, runUIDFile), []byte(uid), 0o600); err != nil {
		return "", "", err
	}
	staging := filepath.Join(dir, "checkout")
	_ = os.RemoveAll(staging)
	defer func() { _ = os.RemoveAll(staging) }()
	repository, base, err := prepareCheckout(ctx, staging, seeds)
	if err != nil || repository == "" {
		return repository, base, err
	}
	// The checkout is detached at the pinned commit; a bundle of HEAD carries exactly that history and no remote.
	tmp := filepath.Join(dir, workspaceBundle+".tmp")
	if _, err := gitx.Run(ctx, staging, "bundle", "create", tmp, "HEAD"); err != nil {
		return "", "", fmt.Errorf("bundle the run's workspace: %w", err)
	}
	return repository, base, os.Rename(tmp, filepath.Join(dir, workspaceBundle))
}

// MarkStarted records that the run's pod was created, so a pod that later disappears is never silently re-created.
func (f *RunFiles) MarkStarted(run, uid string) error {
	return os.WriteFile(filepath.Join(f.dir(run), startedFile), []byte(uid), 0o600)
}

// Started reports whether the run (of this UID) had its pod created.
func (f *RunFiles) Started(run, uid string) bool {
	data, err := os.ReadFile(filepath.Join(f.dir(run), startedFile))
	return err == nil && string(data) == uid
}

// TerminalSince records (once) and returns when the run's pod was first seen in a terminal phase without a result.
func (f *RunFiles) TerminalSince(run string, now time.Time) time.Time {
	path := filepath.Join(f.dir(run), terminalFile)
	if data, err := os.ReadFile(path); err == nil {
		if t, err := time.Parse(time.RFC3339Nano, string(data)); err == nil {
			return t
		}
	}
	_ = os.WriteFile(path, []byte(now.UTC().Format(time.RFC3339Nano)), 0o600)
	return now
}

// WorkspaceBundle opens the run's workspace bundle; os.ErrNotExist when the run has no code state.
func (f *RunFiles) WorkspaceBundle(run string) (*os.File, error) {
	return os.Open(filepath.Join(f.dir(run), workspaceBundle))
}

// storeOnce writes r (bounded by max) as name in the run's directory exactly once: the final file is linked from a
// temporary one, so of two concurrent stores only one creates it. It reports whether this call stored it; the same
// bytes again are not an error, different bytes are conflict.
func (f *RunFiles) storeOnce(run, name string, r io.Reader, max int64, conflict error) (bool, error) {
	dir := f.dir(run)
	tmp, err := os.CreateTemp(dir, name+".*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, io.LimitReader(r, max+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	if n > max {
		return false, runtime.ErrTooLarge
	}
	final := filepath.Join(dir, name)
	if err := os.Link(tmp.Name(), final); err == nil {
		return true, nil
	} else if !errors.Is(err, os.ErrExist) {
		return false, err
	}
	same, err := sameFile(tmp.Name(), final)
	if err != nil {
		return false, err
	}
	if !same {
		return false, conflict
	}
	return false, nil
}

func sameFile(a, b string) (bool, error) {
	da, err := os.ReadFile(a)
	if err != nil {
		return false, err
	}
	db, err := os.ReadFile(b)
	if err != nil {
		return false, err
	}
	return bytes.Equal(da, db), nil
}

func (f *RunFiles) prepared(run string) error {
	if !f.exists(run, runUIDFile) {
		return fmt.Errorf("no prepared run %q: %w", run, os.ErrNotExist)
	}
	return nil
}

// StoreExport stores a run's uploaded export, bounded by max bytes, once: the same bytes again succeed, different bytes
// are runtime.ErrExportConflict; after the result it is runtime.ErrRunEnded. It reports whether this call stored it.
func (f *RunFiles) StoreExport(run string, r io.Reader, max int64) (bool, error) {
	defer f.lock(run)()
	if err := f.prepared(run); err != nil {
		return false, err
	}
	// The result seals the export: nothing is uploaded after it, not even the same bytes again.
	if f.exists(run, resultFile) {
		return false, runtime.ErrRunEnded
	}
	return f.storeOnce(run, exportBundle, r, max, runtime.ErrExportConflict)
}

// StoreResult stores a run's reported result (untrusted bytes), bounded, once. exported says the run produced code and
// uploaded it: the result is then accepted only once the export is stored (runtime.ErrExportPending before).
func (f *RunFiles) StoreResult(run string, exported bool, r io.Reader, max int64) (bool, error) {
	defer f.lock(run)()
	if err := f.prepared(run); err != nil {
		return false, err
	}
	if exported && !f.exists(run, exportBundle) {
		return false, runtime.ErrExportPending
	}
	stored, err := f.storeOnce(run, resultFile, r, max, runtime.ErrResultConflict)
	if stored {
		// The result's export statement is part of the seal: a result that says "none" has no export, whatever exists.
		statement := "none"
		if exported {
			statement = "uploaded"
		}
		if werr := os.WriteFile(filepath.Join(f.dir(run), resultExport), []byte(statement), 0o600); werr != nil {
			return stored, werr
		}
	}
	return stored, err
}

// AppendEvents appends a batch of reported events. It is append-only and idempotent by sequence: an event whose seq is
// not above the last stored one is skipped (a retried batch), so the record never rewrites itself. Bounded in total.
// After the result it is runtime.ErrRunEnded.
func (f *RunFiles) AppendEvents(run string, events []runtime.Event) (int, error) {
	defer f.lock(run)()
	if err := f.prepared(run); err != nil {
		return 0, err
	}
	if f.exists(run, resultFile) {
		return 0, runtime.ErrRunEnded
	}
	dir := f.dir(run)
	last, count, size := 0, 0, int64(0)
	if data, err := os.ReadFile(filepath.Join(dir, eventsSeqFile)); err == nil {
		parts := strings.Fields(string(data))
		if len(parts) == 3 {
			last, _ = strconv.Atoi(parts[0])
			count, _ = strconv.Atoi(parts[1])
			size, _ = strconv.ParseInt(parts[2], 10, 64)
		}
	}
	var buf bytes.Buffer
	added := 0
	for _, e := range events {
		if e.Seq <= last {
			continue
		}
		line, err := json.Marshal(e)
		if err != nil {
			return 0, err
		}
		if count+added+1 > MaxEvents || size+int64(buf.Len()+len(line)+1) > MaxEventBytes {
			return 0, runtime.ErrTooLarge
		}
		buf.Write(line)
		buf.WriteByte('\n')
		last = e.Seq
		added++
	}
	if added == 0 {
		return 0, nil
	}
	file, err := os.OpenFile(filepath.Join(dir, eventsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	if _, err := file.Write(buf.Bytes()); err != nil {
		_ = file.Close()
		return 0, err
	}
	if err := file.Close(); err != nil {
		return 0, err
	}
	state := fmt.Sprintf("%d %d %d", last, count+added, size+int64(buf.Len()))
	return added, os.WriteFile(filepath.Join(dir, eventsSeqFile), []byte(state), 0o600)
}

// Events returns the run's reported events after afterSeq.
func (f *RunFiles) Events(run string, afterSeq int) []runtime.Event {
	file, err := os.Open(filepath.Join(f.dir(run), eventsFile))
	if err != nil {
		return nil
	}
	defer file.Close()
	var out []runtime.Event
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 0, 64<<10), MaxEventBytes)
	for sc.Scan() {
		var e runtime.Event
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Seq > afterSeq {
			out = append(out, e)
		}
	}
	return out
}

// Result returns the run's stored result bytes, or nil when it reported none yet.
func (f *RunFiles) Result(run string) []byte {
	data, err := os.ReadFile(filepath.Join(f.dir(run), resultFile))
	if err != nil {
		return nil
	}
	return data
}

// Export returns the run's uploaded export, or an empty export when it uploaded none — or when its result states it
// exported nothing (the result seals the export).
func (f *RunFiles) Export(run string) runtime.Export {
	if data, err := os.ReadFile(filepath.Join(f.dir(run), resultExport)); err == nil && string(data) == "none" {
		return runtime.Export{}
	}
	path := filepath.Join(f.dir(run), exportBundle)
	if _, err := os.Stat(path); err != nil {
		return runtime.Export{}
	}
	return runtime.Export{Path: path, Ref: "HEAD"}
}

// DropWorkspace removes the run's workspace bundle once the run ended (the export stays until the run is reclaimed).
func (f *RunFiles) DropWorkspace(run string) {
	_ = os.Remove(filepath.Join(f.dir(run), workspaceBundle))
}

// Reclaim removes everything of the run.
func (f *RunFiles) Reclaim(run string) error {
	defer f.lock(run)()
	return os.RemoveAll(f.dir(run))
}
