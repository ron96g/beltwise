package egress

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"
)

// UpstreamDialer returns a Proxy.Dial that reaches each approved address through an operator-configured HTTP proxy
// (a network that has no direct internet route). It CONNECTs to the address the proxy resolved and the control plane
// approved — never the hostname — so the upstream cannot resolve it to anything else.
func UpstreamDialer(upstream *url.URL) (func(ctx context.Context, addr string) (net.Conn, error), error) {
	if upstream == nil || upstream.Host == "" || upstream.Scheme != "http" {
		return nil, fmt.Errorf("egress: the upstream proxy must be an http:// URL with a host")
	}
	proxyAddr := upstream.Host
	if upstream.Port() == "" {
		proxyAddr = net.JoinHostPort(upstream.Hostname(), "80")
	}
	return func(ctx context.Context, addr string) (net.Conn, error) {
		var d net.Dialer
		conn, err := d.DialContext(ctx, "tcp", proxyAddr)
		if err != nil {
			return nil, err
		}
		if dl, ok := ctx.Deadline(); ok {
			_ = conn.SetDeadline(dl)
		} else {
			_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		}
		req := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: addr}, Host: addr, Header: http.Header{}}
		if u := upstream.User; u != nil {
			pw, _ := u.Password()
			req.SetBasicAuth(u.Username(), pw)
			req.Header.Set("Proxy-Authorization", req.Header.Get("Authorization"))
			req.Header.Del("Authorization")
		}
		if err := req.Write(conn); err != nil {
			conn.Close()
			return nil, err
		}
		br := bufio.NewReader(conn)
		resp, err := http.ReadResponse(br, req)
		if err != nil {
			conn.Close()
			return nil, err
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			conn.Close()
			return nil, fmt.Errorf("upstream proxy refused CONNECT %s: %s", addr, resp.Status)
		}
		_ = conn.SetDeadline(time.Time{})
		if br.Buffered() > 0 {
			return bufferedConn{Conn: conn, r: br}, nil
		}
		return conn, nil
	}, nil
}

// bufferedConn keeps the tunnel bytes the upstream sent right after its CONNECT answer.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }
