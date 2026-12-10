package egress

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

func TestWildcardWithPort(t *testing.T) {
	a, err := ParseAllow([]string{"*.example.com:443", "*.plain.org:80"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host string
		port int
		want bool
	}{
		{"a.example.com", 443, true}, {"a.b.example.com", 443, true}, {"example.com", 443, false},
		{"a.example.com", 80, false}, {"x.plain.org", 80, true}, {"x.plain.org", 443, false},
	} {
		if got := a.Permits(tc.host, tc.port); got != tc.want {
			t.Errorf("Permits(%s,%d)=%v", tc.host, tc.port, got)
		}
	}
}

func TestDefaultPortIsHTTPSOnly(t *testing.T) {
	a, _ := ParseAllow([]string{"proxy.golang.org"})
	if !a.Permits("proxy.golang.org", 443) || a.Permits("proxy.golang.org", 80) {
		t.Fatal("a port-less entry must permit 443 only")
	}
}

func TestTrailingDot(t *testing.T) {
	a, _ := ParseAllow([]string{"proxy.golang.org", "*.example.com"})
	if !a.Permits("proxy.golang.org.", 443) || !a.Permits("A.example.com.", 443) {
		t.Fatal("a fully-qualified host with a trailing dot must match")
	}
	if _, err := ParseAllow([]string{"proxy.golang.org."}); err == nil {
		t.Fatal("an entry with a trailing dot must be refused")
	}
	d := Decide(a, Request{Host: "proxy.golang.org.", Port: 443, Addrs: []string{"142.250.1.1"}}, nil)
	if !d.Allowed {
		t.Fatalf("trailing-dot decision = %+v", d)
	}
}

func TestBlockedRanges(t *testing.T) {
	for _, s := range []string{"0.1.2.3", "10.1.1.1", "100.64.0.1", "127.0.0.1", "169.254.169.254", "172.16.0.1",
		"192.0.0.1", "192.168.1.1", "198.18.0.1", "198.19.255.255", "224.0.0.1", "239.1.1.1", "255.255.255.255",
		"::", "::1", "::ffff:10.0.0.1", "64:ff9b::a00:1", "fc00::1", "fd00:ec2::254", "fe80::1", "ff02::1"} {
		if !Blocked(netip.MustParseAddr(s), nil) {
			t.Errorf("%s is not blocked", s)
		}
	}
	for _, s := range []string{"142.250.1.1", "2607:f8b0::1", "198.20.0.1", "8.8.8.8"} {
		if Blocked(netip.MustParseAddr(s), nil) {
			t.Errorf("%s is blocked", s)
		}
	}
	extra, _ := ParseCIDRs(" 203.0.113.0/24 ,")
	if !Blocked(netip.MustParseAddr("203.0.113.7"), extra) {
		t.Fatal("an extra range is not blocked")
	}
	if _, err := ParseCIDRs("nope"); err == nil {
		t.Fatal("an invalid range was accepted")
	}
}

func TestTokenMalformedHeaders(t *testing.T) {
	enc := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	for h, want := range map[string]string{
		"":                           "",
		"Basic":                      "",
		"Basic !!!notbase64":         "",
		"Basic " + enc("nocolon"):    "",
		"Basic " + enc("egress:tok"): "tok",
		"Basic " + enc("egress:"):    "",
		"Bearer tok":                 "tok",
		"bearer tok":                 "",
		"Digest abc":                 "",
	} {
		r := httptest.NewRequest(http.MethodConnect, "http://x", nil)
		if h != "" {
			r.Header.Set("Proxy-Authorization", h)
		}
		if got := Token(r); got != want {
			t.Errorf("Token(%q) = %q, want %q", h, got, want)
		}
	}
}

type subjects map[string]string

func (s subjects) Verify(t string) (string, bool) { v, ok := s[t]; return v, ok }

type nopRecorder struct{}

func (nopRecorder) Observe(context.Context, string, string, string) error { return nil }

func TestHandlerMalformedAuthorization(t *testing.T) {
	h := &Handler{Subjects: subjects{"tok": "s"}, Grants: &Grants{}}
	for _, a := range []string{"", "Bearer", "Bearer ", "Basic dG9r", "bearer tok", "Bearer other"} {
		r := httptest.NewRequest(http.MethodPost, AuthorizePath, bytes.NewReader([]byte(`{}`)))
		if a != "" {
			r.Header.Set("Authorization", a)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("Authorization %q: %d", a, w.Code)
		}
	}
}

func TestCountsClearedOnRevoke(t *testing.T) {
	grants := &Grants{}
	h := &Handler{Subjects: subjects{"tok": "s"}, Grants: grants, Recorder: nopRecorder{}}
	grants.OnRevoke = h.Forget
	allow, _ := ParseAllow([]string{"proxy.golang.org"})
	grants.Grant("s", Grant{Allow: allow, RecordKey: "check/cr-1"})
	body, _ := json.Marshal(Request{Host: "proxy.golang.org", Port: 443, Addrs: []string{"142.250.1.1"}})
	r := httptest.NewRequest(http.MethodPost, AuthorizePath, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer tok")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if h.Tracked() != 1 {
		t.Fatalf("tracked = %d", h.Tracked())
	}
	grants.Revoke("s")
	if h.Tracked() != 0 {
		t.Fatalf("the counter outlived the grant: %d", h.Tracked())
	}
	grants.Revoke("s") // idempotent, no callback for an absent grant
}

func TestTunnelSlots(t *testing.T) {
	p := &Proxy{MaxPerSubject: 2}
	r1, ok1 := p.acquire("a")
	_, ok2 := p.acquire("a")
	_, ok3 := p.acquire("a")
	_, okB := p.acquire("b")
	if !ok1 || !ok2 || ok3 || !okB {
		t.Fatalf("slots = %v %v %v %v", ok1, ok2, ok3, okB)
	}
	r1()
	if p.OpenTunnels("a") != 1 {
		t.Fatalf("open = %d", p.OpenTunnels("a"))
	}
	if _, ok := p.acquire("a"); !ok {
		t.Fatal("a freed slot was not reusable")
	}
	if DefaultMaxPerSubject <= 0 || DefaultIdleTimeout <= 0 || DefaultMaxLifetime <= 0 {
		t.Fatal("defaults must bound tunnels")
	}
}
