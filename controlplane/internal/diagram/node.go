package diagram

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Node runs the mermaid-check helper (controlplane/mermaid-check/check.mjs) as one long-lived process, started lazily
// and restarted after a failure or timeout. A long-lived process pays Mermaid's ~2s cold start once instead of per
// publish; requests are serialized (publishes are rare and a parse takes milliseconds).
type Node struct {
	Node    string        // the node binary
	Script  string        // the helper's check.mjs
	Timeout time.Duration // per request, including a cold start; 0 → 30s

	mu     sync.Mutex
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	out    *bufio.Reader
	stderr *tail
	nextID int
}

type response struct {
	ID      int    `json:"id"`
	Ready   bool   `json:"ready"`
	Version string `json:"version"`
	Error   string `json:"error"`
	Results []struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
		Line    int    `json:"line"`
	} `json:"results"`
}

// Version runs the helper once with --version and returns its mermaid version.
func (n *Node) Version(ctx context.Context) (string, error) {
	cmd := n.command("--version")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("mermaid-check --version: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func (n *Node) Validate(ctx context.Context, diagrams []string) ([]Error, error) {
	if len(diagrams) == 0 {
		return nil, nil
	}
	timeout := n.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	type result struct {
		resp response
		err  error
	}
	done := make(chan result, 1)
	if err := n.start(); err != nil {
		return nil, err
	}
	n.nextID++
	id := n.nextID
	out, stdin := n.out, n.stdin
	go func() {
		req, _ := json.Marshal(map[string]any{"id": id, "diagrams": diagrams})
		if _, err := stdin.Write(append(req, '\n')); err != nil {
			done <- result{err: err}
			return
		}
		for {
			line, err := out.ReadBytes('\n')
			if err != nil {
				done <- result{err: err}
				return
			}
			var r response
			if err := json.Unmarshal(line, &r); err != nil {
				done <- result{err: fmt.Errorf("unreadable helper output: %w", err)}
				return
			}
			if r.Ready {
				continue
			}
			done <- result{resp: r}
			return
		}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var res result
	select {
	case res = <-done:
	case <-timer.C:
		res.err = fmt.Errorf("timed out after %s", timeout)
	case <-ctx.Done():
		res.err = ctx.Err()
	}
	if res.err == nil && (res.resp.ID != id || res.resp.Error != "" || len(res.resp.Results) != len(diagrams)) {
		res.err = fmt.Errorf("unexpected helper response (id %d, error %q, %d results)", res.resp.ID, res.resp.Error, len(res.resp.Results))
	}
	if res.err != nil {
		if s := n.stderr.String(); s != "" {
			res.err = fmt.Errorf("%w (helper stderr: %s)", res.err, s)
		}
		n.stop() // the reader goroutine ends when the pipe closes
		return nil, fmt.Errorf("mermaid validation unavailable: %w", res.err)
	}
	var errs []Error
	for i, r := range res.resp.Results {
		if !r.OK {
			errs = append(errs, Error{Diagram: i + 1, Line: r.Line, Message: r.Message})
		}
	}
	return errs, nil
}

func (n *Node) start() error {
	if n.cmd != nil {
		return nil
	}
	if n.Node == "" || n.Script == "" {
		return errors.New("mermaid validation unavailable: no node binary or helper script configured")
	}
	cmd := n.command()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	n.stderr = &tail{max: 4096}
	cmd.Stderr = n.stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("mermaid validation unavailable: start helper: %w", err)
	}
	n.cmd, n.stdin, n.out = cmd, stdin, bufio.NewReader(stdout)
	return nil
}

// command builds the helper's process. It parses untrusted agent output, so it gets a minimal environment (never the
// manager's secrets or service-account settings) and a capped heap (ADR-0160 §3).
func (n *Node) command(args ...string) *exec.Cmd {
	cmd := exec.Command(n.Node, append([]string{"--max-old-space-size=" + strconv.Itoa(heapMB), n.Script}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + os.TempDir(), "TMPDIR=" + os.TempDir(), "NODE_ENV=production"}
	return cmd
}

// heapMB caps the helper's V8 heap; a pathological input fails fast instead of growing until the timeout.
const heapMB = 256

// tail keeps the last max bytes written (the helper's stderr), for the error when the helper fails.
type tail struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tail) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(string(t.b))
}

func (n *Node) stop() {
	if n.cmd == nil {
		return
	}
	_ = n.stdin.Close()
	_ = n.cmd.Process.Kill()
	_ = n.cmd.Wait()
	n.cmd, n.stdin, n.out = nil, nil, nil
}

// Close stops the helper.
func (n *Node) Close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.stop()
}
