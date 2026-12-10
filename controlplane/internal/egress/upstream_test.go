package egress

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// fakeUpstream is an HTTP CONNECT proxy that records each request and answers with status.
func fakeUpstream(t *testing.T, status int, seen chan<- *http.Request) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				seen <- req
				_, _ = fmt.Fprintf(c, "HTTP/1.1 %d %s\r\n\r\n", status, http.StatusText(status))
				if status == http.StatusOK {
					_, _ = io.WriteString(c, "hello")
				}
			}(c)
		}
	}()
	return ln.Addr().String()
}

func TestUpstreamDialerConnectsToThePinnedAddress(t *testing.T) {
	seen := make(chan *http.Request, 1)
	addr := fakeUpstream(t, http.StatusOK, seen)
	dial, err := UpstreamDialer(&url.URL{Scheme: "http", Host: addr, User: url.UserPassword("u", "p")})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := dial(context.Background(), "142.251.110.141:443")
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := <-seen
	if req.Method != http.MethodConnect || req.Host != "142.251.110.141:443" {
		t.Fatalf("upstream got %s %s, want CONNECT to the pinned address", req.Method, req.Host)
	}
	if !strings.HasPrefix(req.Header.Get("Proxy-Authorization"), "Basic ") || req.Header.Get("Authorization") != "" {
		t.Fatalf("credentials must go in Proxy-Authorization only: %v", req.Header)
	}
	b := make([]byte, 5)
	if _, err := io.ReadFull(conn, b); err != nil || string(b) != "hello" {
		t.Fatalf("tunnel did not carry the upstream's bytes: %q %v", b, err)
	}
}

func TestUpstreamDialerRefusals(t *testing.T) {
	seen := make(chan *http.Request, 1)
	addr := fakeUpstream(t, http.StatusForbidden, seen)
	dial, _ := UpstreamDialer(&url.URL{Scheme: "http", Host: addr})
	if _, err := dial(context.Background(), "1.2.3.4:443"); err == nil {
		t.Fatal("a refused upstream CONNECT must fail the dial")
	}
	for _, u := range []*url.URL{nil, {Scheme: "https", Host: "x:1"}, {Scheme: "http"}} {
		if _, err := UpstreamDialer(u); err == nil {
			t.Fatalf("UpstreamDialer(%v) must be refused", u)
		}
	}
}
