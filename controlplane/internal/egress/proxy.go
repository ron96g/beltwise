package egress

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Proxy is the egress allowlist forward proxy (ADR-0202): HTTP CONNECT only. It authenticates the caller by the
// pod's egress token in Proxy-Authorization, resolves the target itself, asks the control plane (Authorizer) and dials
// exactly an address it asked about. A plain-HTTP request is refused: every toolchain it serves fetches over TLS.
type Proxy struct {
	Authorizer Authorizer
	// Resolve looks up a host; nil is the system resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Dial opens the tunnel's upstream connection; nil is a plain TCP dial.
	Dial func(ctx context.Context, addr string) (net.Conn, error)
	// Blocked are extra ranges never dialled (defence in depth beside the control plane's decision).
	Blocked []netip.Prefix
	// Timeout bounds resolving, authorizing and dialling; zero is 10 s.
	Timeout time.Duration
	// IdleTimeout closes a tunnel with no traffic in either direction for this long; zero is DefaultIdleTimeout.
	IdleTimeout time.Duration
	// MaxLifetime closes a tunnel this long after it opened, busy or not; zero is DefaultMaxLifetime.
	MaxLifetime time.Duration
	// MaxPerSubject bounds the open tunnels per proxy credential (one check); zero is DefaultMaxPerSubject.
	MaxPerSubject int
	// Logf records a refusal the control plane never sees (a tunnel cap); nil is log.Printf.
	Logf func(format string, args ...any)

	mu   sync.Mutex
	open map[[32]byte]int
}

// Tunnel bounds (ADR-0202 §2): a stalled or endless tunnel never outlives its use, and one check cannot exhaust the
// proxy.
const (
	DefaultIdleTimeout   = 5 * time.Minute
	DefaultMaxLifetime   = time.Hour
	DefaultMaxPerSubject = 64
)

// OpenTunnels is the number of tunnels open for token (tests).
func (p *Proxy) OpenTunnels(token string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.open[sha256.Sum256([]byte(token))]
}

// acquire reserves a tunnel slot for the credential; false beyond the cap.
func (p *Proxy) acquire(token string) (func(), bool) {
	max := p.MaxPerSubject
	if max <= 0 {
		max = DefaultMaxPerSubject
	}
	k := sha256.Sum256([]byte(token))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.open == nil {
		p.open = map[[32]byte]int{}
	}
	if p.open[k] >= max {
		return nil, false
	}
	p.open[k]++
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.open[k]--; p.open[k] <= 0 {
			delete(p.open, k)
		}
	}, true
}

func (p *Proxy) logf(format string, args ...any) {
	if p.Logf != nil {
		p.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

// Token reads the egress token from Proxy-Authorization (Basic with the token as password, or Bearer).
func Token(r *http.Request) string {
	h := r.Header.Get("Proxy-Authorization")
	if t, ok := strings.CutPrefix(h, "Bearer "); ok {
		return t
	}
	if b, ok := strings.CutPrefix(h, "Basic "); ok {
		raw, err := base64.StdEncoding.DecodeString(b)
		if err != nil {
			return ""
		}
		if _, pw, ok := strings.Cut(string(raw), ":"); ok {
			return pw
		}
	}
	return ""
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "the egress proxy tunnels HTTPS only (CONNECT)", http.StatusMethodNotAllowed)
		return
	}
	token := Token(r)
	if token == "" {
		w.Header().Set("Proxy-Authenticate", `Basic realm="factory-egress"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	host, portStr, err := net.SplitHostPort(r.Host)
	port, perr := strconv.Atoi(portStr)
	if err != nil || perr != nil {
		http.Error(w, "CONNECT needs host:port", http.StatusBadRequest)
		return
	}
	release, ok := p.acquire(token)
	if !ok {
		p.logf("egress: refused CONNECT %s: the credential already holds the maximum of open tunnels", clipHost(r.Host))
		http.Error(w, "refused by the factory's egress proxy: too many open tunnels for this sandbox", http.StatusTooManyRequests)
		return
	}
	defer release()
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	var addrs []netip.Addr
	if _, err := netip.ParseAddr(host); err != nil { // an IP literal is never resolved; the control plane refuses it
		addrs, _ = p.resolve(ctx, host)
	}
	req := Request{Host: host, Port: port}
	for _, a := range addrs {
		req.Addrs = append(req.Addrs, a.Unmap().String())
	}
	d, err := p.Authorizer.Authorize(ctx, token, req)
	switch {
	case errors.Is(err, ErrUnauthorized):
		w.Header().Set("Proxy-Authenticate", `Basic realm="factory-egress"`)
		http.Error(w, "proxy authentication required", http.StatusProxyAuthRequired)
		return
	case err != nil:
		http.Error(w, "the factory could not authorize the connection", http.StatusBadGateway)
		return
	case !d.Allowed:
		http.Error(w, "refused by the factory's egress allowlist: "+d.Reason, http.StatusForbidden)
		return
	}
	var upstream net.Conn
	for _, a := range addrs {
		if Blocked(a, p.Blocked) {
			continue
		}
		if upstream, err = p.dial(ctx, net.JoinHostPort(a.Unmap().String(), portStr)); err == nil {
			break
		}
		p.logf("egress: could not reach %s at %s: %v", clipHost(r.Host), a.Unmap(), err)
	}
	if upstream == nil {
		http.Error(w, fmt.Sprintf("could not reach %s", r.Host), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		upstream.Close()
		http.Error(w, "tunnelling unsupported", http.StatusInternalServerError)
		return
	}
	client, buf, err := hj.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection established\r\n\r\n"))
	if n := buf.Reader.Buffered(); n > 0 {
		b, _ := buf.Reader.Peek(n)
		_, _ = upstream.Write(b)
	}
	p.pipe(client, upstream)
}

// pipe copies both ways until either side ends, the tunnel idles for IdleTimeout, or MaxLifetime passes.
func (p *Proxy) pipe(client, upstream net.Conn) {
	idle, life := p.IdleTimeout, p.MaxLifetime
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	if life <= 0 {
		life = DefaultMaxLifetime
	}
	end := time.Now().Add(life)
	var last atomic.Int64
	last.Store(time.Now().UnixNano())
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		b := make([]byte, 32<<10)
		for {
			// The idle deadline is shared: traffic either way keeps both directions alive.
			dl := time.Unix(0, last.Load()).Add(idle)
			if dl.After(end) {
				dl = end
			}
			_ = src.SetReadDeadline(dl)
			n, err := src.Read(b)
			if n > 0 {
				last.Store(time.Now().UnixNano())
				if _, werr := dst.Write(b[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() && time.Now().Before(end) &&
					time.Since(time.Unix(0, last.Load())) < idle {
					continue // the other direction was active: not idle
				}
				break
			}
		}
		done <- struct{}{}
	}
	go cp(upstream, client)
	go cp(client, upstream)
	<-done
	client.Close()
	upstream.Close()
	<-done
}

func (p *Proxy) resolve(ctx context.Context, host string) ([]netip.Addr, error) {
	if p.Resolve != nil {
		return p.Resolve(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

func (p *Proxy) dial(ctx context.Context, addr string) (net.Conn, error) {
	if p.Dial != nil {
		return p.Dial(ctx, addr)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}

// RuntimeAuthorizer asks the control plane's runtime listener (AuthorizePath) with the caller's own token, so the
// proxy holds no credential of its own.
type RuntimeAuthorizer struct {
	URL    string
	Client *http.Client
}

func (a RuntimeAuthorizer) Authorize(ctx context.Context, token string, req Request) (Decision, error) {
	body, _ := json.Marshal(req)
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.URL, "/")+AuthorizePath, bytes.NewReader(body))
	if err != nil {
		return Decision{}, err
	}
	hr.Header.Set("Authorization", "Bearer "+token)
	hr.Header.Set("Content-Type", "application/json")
	c := a.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(hr)
	if err != nil {
		return Decision{}, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		var d Decision
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&d); err != nil {
			return Decision{}, err
		}
		return d, nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return Decision{}, ErrUnauthorized
	default:
		return Decision{}, fmt.Errorf("authorize: %s", resp.Status)
	}
}
