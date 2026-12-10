package acceptance

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/util/yaml"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/egress"
	"github.com/ron96g/beltwise/controlplane/internal/services"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// AC-K3-1: an allowlist entry is an exact host or a `*.suffix` wildcard (subdomains only, never the apex), matched
// case-insensitively, permitting 443 only unless it names a port (port 80 only when named); an IP literal, a bare `*` or an invalid port is
// refused when the allowlist is parsed.
func TestAC_K3_1_AllowlistMatcher(t *testing.T) {
	allow, err := egress.ParseAllow([]string{"proxy.golang.org", "*.githubusercontent.com", "registry.example.com:8443", "plain.example.com:80"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host string
		port int
		want bool
	}{
		{"proxy.golang.org", 443, true}, {"PROXY.golang.org", 443, true}, {"proxy.golang.org", 80, false},
		{"plain.example.com", 80, true}, {"plain.example.com", 443, false}, {"proxy.golang.org", 22, false},
		{"evil-proxy.golang.org", 443, false}, {"proxy.golang.org.evil.com", 443, false},
		{"raw.githubusercontent.com", 443, true}, {"a.b.githubusercontent.com", 443, true}, {"githubusercontent.com", 443, false},
		{"registry.example.com", 8443, true}, {"registry.example.com", 443, false}, {"sum.golang.org", 443, false},
	} {
		if got := allow.Permits(tc.host, tc.port); got != tc.want {
			t.Errorf("Permits(%s, %d) = %v, want %v", tc.host, tc.port, got, tc.want)
		}
	}
	for _, bad := range []string{"10.0.0.1", "*", "*.", "host:0", "host:http", "::1", "a/b"} {
		if _, err := egress.ParseAllow([]string{bad}); err == nil {
			t.Errorf("ParseAllow(%q) accepted an invalid entry", bad)
		}
	}
}

// AC-K3-2: the decision refuses an IP-literal target, a host off the allowlist, an unresolved host, and an allowlisted
// host any of whose resolved addresses is private, loopback, link-local (the metadata endpoint), CGNAT, unique-local or
// in an extra cluster range; only an allowlisted host resolving to public addresses is allowed.
func TestAC_K3_2_DecisionRefusesSSRF(t *testing.T) {
	allow, _ := egress.ParseAllow([]string{"proxy.golang.org", "*.example.com"})
	cluster, _ := egress.ParseCIDRs("203.0.113.0/24")
	for _, tc := range []struct {
		req  egress.Request
		want bool
		why  string
	}{
		{egress.Request{Host: "proxy.golang.org", Port: 443, Addrs: []string{"142.250.1.1", "2607:f8b0::1"}}, true, ""},
		{egress.Request{Host: "169.254.169.254", Port: 80, Addrs: []string{"169.254.169.254"}}, false, "IP-literal"},
		{egress.Request{Host: "[::1]", Port: 443}, false, "IP-literal"},
		{egress.Request{Host: "github.com", Port: 443, Addrs: []string{"140.82.1.1"}}, false, "not on the sandbox profile's allowlist"},
		{egress.Request{Host: "proxy.golang.org", Port: 443}, false, "did not resolve"},
		{egress.Request{Host: "meta.example.com", Port: 443, Addrs: []string{"169.254.169.254"}}, false, "private, link-local or cluster"},
		{egress.Request{Host: "api.example.com", Port: 443, Addrs: []string{"142.250.1.1", "10.96.0.1"}}, false, "private"},
		{egress.Request{Host: "a.example.com", Port: 443, Addrs: []string{"100.64.1.1"}}, false, "private"},
		{egress.Request{Host: "a.example.com", Port: 443, Addrs: []string{"fd00:ec2::254"}}, false, "private"},
		{egress.Request{Host: "a.example.com", Port: 443, Addrs: []string{"::ffff:127.0.0.1"}}, false, "private"},
		{egress.Request{Host: "a.example.com", Port: 443, Addrs: []string{"203.0.113.9"}}, false, "cluster"},
	} {
		d := egress.Decide(allow, tc.req, cluster)
		if d.Allowed != tc.want || !strings.Contains(d.Reason, tc.why) {
			t.Errorf("Decide(%+v) = %+v, want allowed=%v with %q", tc.req, d, tc.want, tc.why)
		}
	}
}

// k3Runtime serves the runtime mux with the egress authorize route over the given grants and record.
func k3Runtime(t *testing.T, issuer tokens.Issuer, grants *egress.Grants, rec transcript.Writer) string {
	t.Helper()
	mux := services.NewMux(services.Handlers{EgressAuthorize: &egress.Handler{Subjects: issuer, Grants: grants, Recorder: rec},
		Audiences: issuer.(tokens.AudienceVerifier)})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func k3Authorize(t *testing.T, url, token string, req egress.Request) (int, egress.Decision) {
	t.Helper()
	body, _ := json.Marshal(req)
	hr, _ := http.NewRequest(http.MethodPost, url+egress.AuthorizePath, strings.NewReader(string(body)))
	hr.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var d egress.Decision
	_ = json.NewDecoder(resp.Body).Decode(&d)
	return resp.StatusCode, d
}

// AC-K3-3: the egress authorize route is on the runtime allowlist only (never the UI listener) and accepts only an
// egress token (a run or check token 403, an unknown one 401); it decides against the token's subject's grant (none →
// refused) and records every allowed and refused decision in the subject's observed record, bounded.
func TestAC_K3_3_AuthorizeRouteDecidesAndRecords(t *testing.T) {
	if !k3Has(services.Routes, egress.AuthorizePath) || len(services.RouteAudiences[egress.AuthorizePath]) != 1 ||
		services.RouteAudiences[egress.AuthorizePath][0] != tokens.AudienceEgress {
		t.Fatalf("the authorize route is not on the runtime allowlist for egress tokens only: %v", services.RouteAudiences[egress.AuthorizePath])
	}
	issuer := tokens.NewIssuer()
	grants := &egress.Grants{}
	rec := transcript.NewMemory()
	url := k3Runtime(t, issuer, grants, rec)
	allow, _ := egress.ParseAllow([]string{"proxy.golang.org"})
	grants.Grant(checks.EgressSubject("cr-1"), egress.Grant{Allow: allow, RecordKey: transcript.CheckLogKey("cr-1")})
	tok, _ := issuer.Issue(checks.EgressSubject("cr-1"), tokens.Grant{Audience: tokens.AudienceEgress})
	run, _ := issuer.Issue("run-1", tokens.Grant{Audience: tokens.AudienceRun})
	check, _ := issuer.Issue(checks.CheckSubject("cr-1"), tokens.Grant{Audience: tokens.AudienceCheck})
	ungranted, _ := issuer.Issue(checks.EgressSubject("cr-2"), tokens.Grant{Audience: tokens.AudienceEgress})
	req := egress.Request{Host: "proxy.golang.org", Port: 443, Addrs: []string{"142.250.1.1"}}

	for name, tk := range map[string]string{"run": run, "check": check} {
		if code, _ := k3Authorize(t, url, tk, req); code != http.StatusForbidden {
			t.Fatalf("a %s token asks the egress route: %d, want 403", name, code)
		}
	}
	if code, _ := k3Authorize(t, url, "nope", req); code != http.StatusUnauthorized {
		t.Fatalf("unknown token: %d, want 401", code)
	}
	if code, d := k3Authorize(t, url, tok, req); code != http.StatusOK || !d.Allowed {
		t.Fatalf("allowlisted host: %d %+v", code, d)
	}
	if _, d := k3Authorize(t, url, tok, egress.Request{Host: "github.com", Port: 443, Addrs: []string{"140.82.1.1"}}); d.Allowed {
		t.Fatal("a host off the allowlist was allowed")
	}
	if _, d := k3Authorize(t, url, ungranted, req); d.Allowed || !strings.Contains(d.Reason, "no egress is granted") {
		t.Fatalf("a token without a grant: %+v", d)
	}
	var log string
	for _, e := range rec.Snapshot(transcript.CheckLogKey("cr-1")) {
		if e.Source != transcript.Observed || e.Role != "egress" {
			t.Fatalf("entry %+v is not an observed egress record", e)
		}
		log += e.Content
	}
	if !strings.Contains(log, "[egress] allowed proxy.golang.org:443") || !strings.Contains(log, "[egress] refused github.com:443") ||
		strings.Contains(log, tok) {
		t.Fatalf("record = %q", log)
	}
	// Bounded: past MaxRecorded one line says the rest is not recorded.
	for i := 0; i < egress.MaxRecorded+5; i++ {
		k3Authorize(t, url, tok, req)
	}
	if n := len(rec.Snapshot(transcript.CheckLogKey("cr-1"))); n != egress.MaxRecorded+1 {
		t.Fatalf("recorded %d entries, want %d", n, egress.MaxRecorded+1)
	}
	// The UI listener never serves it: the UI routes are a different mux (the runtime allowlist is the only home).
	if k3Has(k1ForbiddenRoutes, egress.AuthorizePath) {
		t.Fatal("the authorize route is listed as a UI route")
	}
}

func k3Has(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// AC-K3-4: the egress proxy tunnels only CONNECT: without credentials 407, a plain HTTP request 405, a host the control
// plane refuses (off the allowlist, an IP literal, resolving to a private address) 403 with nothing dialled; an allowed
// host is tunnelled to exactly the address it resolved and asked about, end to end with the pod's egress token.
func TestAC_K3_4_ProxyTunnelsOnlyAllowedConnections(t *testing.T) {
	issuer := tokens.NewIssuer()
	grants := &egress.Grants{}
	rec := transcript.NewMemory()
	runtimeURL := k3Runtime(t, issuer, grants, rec)
	allow, _ := egress.ParseAllow([]string{"proxy.golang.org", "internal.example.com"})
	grants.Grant(checks.EgressSubject("cr-1"), egress.Grant{Allow: allow, RecordKey: transcript.CheckLogKey("cr-1")})
	tok, _ := issuer.Issue(checks.EgressSubject("cr-1"), tokens.Grant{Audience: tokens.AudienceEgress})

	// The "internet": an echo server the dialler reaches for the public address proxy.golang.org resolves to.
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); c.Close() }()
		}
	}()
	var dialled []string
	p := &egress.Proxy{
		Authorizer: egress.RuntimeAuthorizer{URL: runtimeURL},
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			switch host {
			case "proxy.golang.org":
				return []netip.Addr{netip.MustParseAddr("142.250.1.1")}, nil
			case "internal.example.com":
				return []netip.Addr{netip.MustParseAddr("10.0.0.5")}, nil
			}
			return []netip.Addr{netip.MustParseAddr("140.82.1.1")}, nil
		},
		Dial: func(ctx context.Context, addr string) (net.Conn, error) {
			dialled = append(dialled, addr)
			var d net.Dialer
			return d.DialContext(ctx, "tcp", up.Addr().String())
		},
	}
	px := httptest.NewServer(p)
	defer px.Close()
	connect := func(target, token string) (int, net.Conn) {
		c, err := net.Dial("tcp", strings.TrimPrefix(px.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		hdr := ""
		if token != "" {
			hdr = "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("egress:"+token)) + "\r\n"
		}
		_, _ = io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n"+hdr+"\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, c
	}
	if code, c := connect("proxy.golang.org:443", ""); code != http.StatusProxyAuthRequired {
		t.Fatalf("no credentials: %d", code)
	} else {
		c.Close()
	}
	if code, c := connect("proxy.golang.org:443", "forged"); code != http.StatusProxyAuthRequired {
		t.Fatalf("unknown credentials: %d", code)
	} else {
		c.Close()
	}
	if resp, err := http.Get(px.URL + "/"); err != nil || resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("plain HTTP: %v %v", resp, err)
	}
	for _, target := range []string{"github.com:443", "169.254.169.254:80", "internal.example.com:443", "proxy.golang.org:22"} {
		code, c := connect(target, tok)
		c.Close()
		if code != http.StatusForbidden {
			t.Fatalf("%s: %d, want 403", target, code)
		}
	}
	if len(dialled) != 0 {
		t.Fatalf("a refused connection was dialled: %v", dialled)
	}
	code, c := connect("proxy.golang.org:443", tok)
	if code != http.StatusOK {
		t.Fatalf("allowed host: %d", code)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "ping")
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
		t.Fatalf("tunnel echo = %q %v", buf, err)
	}
	c.Close()
	if len(dialled) != 1 || dialled[0] != "142.250.1.1:443" {
		t.Fatalf("dialled %v, want exactly the resolved address", dialled)
	}
}

// AC-K3-5: with the egress proxy configured, a check whose profile asks for network allowlist runs: the pod gets its own
// egress token Secret (audience egress, kept for the check's life); the check container gets HTTPS_PROXY/HTTP_PROXY (both
// spellings) pointing at the proxy with that token expanded from the Secret, and NO_PROXY; the init container's canary
// gets the proxy; the profile's allowlist is granted to the token; the evidence names the allowlist; a restarted manager
// re-adopts the token and re-grants; at the end the token is revoked, the grant dropped and the Secret gone.
func TestAC_K3_5_AllowlistCheckRunsThroughTheProxy(t *testing.T) {
	r := k1Checks(t)
	grants := &egress.Grants{}
	r.exec.Egress = &checks.EgressSite{ProxyURL: "http://factory-egress:3128", Grants: grants}
	profile := backend.Profile{Name: "go-build", Image: "golang:1.26", NetworkMode: "allowlist",
		NetworkAllow: []string{"proxy.golang.org", "sum.golang.org"}, Env: map[string]string{"HTTPS_PROXY": "http://elsewhere"}}
	done := r.start(context.Background(), checks.Request{Name: "cr-net", UID: "uid-net", Commit: r.commit, Command: "go test ./...", Profile: profile})
	pod := k1WaitPod(t, r.c, r.ns, "cr-net-check")

	var secret corev1.Secret
	k1Get(t, r.c, r.ns, checks.EgressTokenName("cr-net"), &secret)
	tok := string(secret.Data["token"])
	if subject, audience, ok := r.issuer.(tokens.AudienceVerifier).VerifyAudience(tok); !ok || subject != checks.EgressSubject("cr-net") || audience != tokens.AudienceEgress {
		t.Fatalf("egress token = %q %q %v", subject, audience, ok)
	}
	g, ok := grants.Lookup(checks.EgressSubject("cr-net"))
	if !ok || !g.Allow.Permits("sum.golang.org", 443) || g.Allow.Permits("github.com", 443) || g.RecordKey != transcript.CheckLogKey("cr-net") {
		t.Fatalf("grant = %+v %v", g, ok)
	}
	main := pod.Spec.Containers[0]
	if main.Env[0].Name != "FACTORY_EGRESS_TOKEN" || main.Env[0].ValueFrom.SecretKeyRef.Name != checks.EgressTokenName("cr-net") {
		t.Fatalf("the egress token is not the check container's first env var: %+v", main.Env[0])
	}
	env := map[string]string{}
	for _, e := range main.Env {
		env[e.Name] = e.Value
	}
	want := "http://egress:$(FACTORY_EGRESS_TOKEN)@factory-egress:3128"
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if env[k] != want {
			t.Fatalf("%s = %q, want %q", k, env[k], want)
		}
	}
	if env["NO_PROXY"] == "" || env["ALL_PROXY"] != "" {
		t.Fatalf("NO_PROXY/ALL_PROXY = %q/%q", env["NO_PROXY"], env["ALL_PROXY"])
	}
	init := map[string]string{}
	for _, e := range pod.Spec.InitContainers[0].Env {
		init[e.Name] = e.Value
	}
	if init["FACTORY_CANARY_EGRESS_PROXY"] != want || init["FACTORY_CANARY"] != "1" {
		t.Fatalf("init env = %v", init)
	}

	// A restarted manager: a new executor with an empty grant table re-adopts the token and re-grants.
	grants2 := &egress.Grants{}
	issuer2 := tokens.NewIssuer()
	site2 := k1Site(r.c, r.ns, issuer2)
	exec2 := &checks.KubernetesExecutor{Site: &site2, Files: r.files, Tokens: issuer2, Logs: r.logs, MirrorRoot: r.exec.MirrorRoot,
		Egress: &checks.EgressSite{ProxyURL: "http://factory-egress:3128", Grants: grants2}}
	if _, _, err := exec2.Poll(context.Background(), checks.Request{Name: "cr-net", UID: "uid-net", Commit: r.commit, Command: "go test ./...", Profile: profile}); err != nil {
		t.Fatal(err)
	}
	if _, ok := grants2.Lookup(checks.EgressSubject("cr-net")); !ok {
		t.Fatal("the reattached check's grant was not restored")
	}
	if s, ok := issuer2.Verify(tok); !ok || s != checks.EgressSubject("cr-net") {
		t.Fatal("the reattached check's egress token was not adopted")
	}

	r.logs.set("cr-net-check", "ok\n", "")
	k1PodPhase(t, r.c, r.ns, "cr-net-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	out := k1Wait(t, done)
	if out.err != nil || !out.res.Passed ||
		!strings.HasPrefix(out.res.Log, "=== sandbox: backend=kubernetes; network=allowlist via the egress proxy (proxy.golang.org, sum.golang.org)") {
		t.Fatalf("result %+v err %v", out.res, out.err)
	}
	if _, ok := grants.Lookup(checks.EgressSubject("cr-net")); ok {
		t.Fatal("the grant outlived the check")
	}
	if _, ok := r.issuer.Verify(tok); ok {
		t.Fatal("the egress token outlived the check")
	}
	if !k1Gone(t, r.c, r.ns, checks.EgressTokenName("cr-net"), &corev1.Secret{}) {
		t.Fatal("the egress token Secret outlived the check")
	}
}

// AC-K3-6: without the egress proxy a profile asking for network allowlist is refused with a readable reason naming
// --egress-proxy-url, and no pod is created; open is refused even with the proxy (it serves no unfiltered tunnel); an
// empty or invalid allow list is refused; a `none` profile gets no proxy settings and no egress token.
func TestAC_K3_6_NetworkModesOnKubernetes(t *testing.T) {
	r := k1Checks(t)
	run := func(name string, p backend.Profile) error {
		_, err := r.exec.Execute(context.Background(), checks.Request{Name: name, UID: "u", Commit: r.commit, Command: "true", Profile: p})
		return err
	}
	if err := run("cr-a", backend.Profile{Name: "net", NetworkMode: "allowlist", NetworkAllow: []string{"proxy.golang.org"}}); err == nil ||
		!strings.Contains(err.Error(), "--egress-proxy-url") {
		t.Fatalf("allowlist without the proxy: %v", err)
	}
	r.exec.Egress = &checks.EgressSite{ProxyURL: "http://factory-egress:3128", Grants: &egress.Grants{}}
	for name, p := range map[string]backend.Profile{
		"cr-open":  {Name: "net", NetworkMode: "open", AcceptWeakerIsolation: true},
		"cr-empty": {Name: "net", NetworkMode: "allowlist"},
		"cr-ip":    {Name: "net", NetworkMode: "allowlist", NetworkAllow: []string{"10.0.0.1"}},
	} {
		if err := run(name, p); err == nil {
			t.Fatalf("%s was granted", name)
		}
	}
	for _, name := range []string{"cr-a", "cr-open", "cr-empty", "cr-ip"} {
		if !k1Gone(t, r.c, r.ns, name+"-check", &corev1.Pod{}) {
			t.Fatalf("%s: a pod was created", name)
		}
	}
	done := r.start(context.Background(), checks.Request{Name: "cr-none", UID: "u", Commit: r.commit, Command: "true", Profile: backend.Profile{Name: "none"}})
	pod := k1WaitPod(t, r.c, r.ns, "cr-none-check")
	for _, e := range append(append([]corev1.EnvVar{}, pod.Spec.Containers[0].Env...), pod.Spec.InitContainers[0].Env...) {
		if strings.Contains(strings.ToUpper(e.Name), "PROXY") || e.Name == "FACTORY_EGRESS_TOKEN" {
			t.Fatalf("a network none pod got %s", e.Name)
		}
	}
	if !k1Gone(t, r.c, r.ns, checks.EgressTokenName("cr-none"), &corev1.Secret{}) {
		t.Fatal("a network none check got an egress token")
	}
	k1PodPhase(t, r.c, r.ns, "cr-none-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	k1Wait(t, done)
}

func k3Policies(t *testing.T, path string) []networkingv1.NetworkPolicy {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []networkingv1.NetworkPolicy
	dec := yaml.NewYAMLOrJSONDecoder(f, 4096)
	for {
		var np networkingv1.NetworkPolicy
		if err := dec.Decode(&np); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if np.Kind == "NetworkPolicy" {
			out = append(out, np)
		}
	}
	return out
}

// AC-K3-8: the deployment ships the proxy as its own Deployment and Service (component config/egress, wiring the
// manager's --egress-proxy-url/--egress-proxy-service); only the proxy's pods get internet egress — 443/80, every
// private, link-local and metadata range excepted — and only the run namespace reaches it; the run namespace's one
// added allow is egress to the proxy's pods on 3128 (the default deny is kept).
func TestAC_K3_8_EgressManifests(t *testing.T) {
	root := filepath.Join("..", "..", "config")
	kz, err := os.ReadFile(filepath.Join(root, "egress", "kustomization.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"deployment.yaml", "service.yaml", "network_policy.yaml", "manager_patch.yaml"} {
		if !strings.Contains(string(kz), f) {
			t.Fatalf("config/egress does not use %s", f)
		}
	}
	patch, _ := os.ReadFile(filepath.Join(root, "egress", "manager_patch.yaml"))
	if !strings.Contains(string(patch), "--egress-proxy-url=") || !strings.Contains(string(patch), "--egress-proxy-service=") {
		t.Fatal("the manager is not wired to the proxy")
	}
	dep, _ := os.ReadFile(filepath.Join(root, "egress", "deployment.yaml"))
	if !strings.Contains(string(dep), "/egress") || !strings.Contains(string(dep), "automountServiceAccountToken: false") {
		t.Fatal("the proxy Deployment does not run the egress binary hardened")
	}
	proxy := k3Policies(t, filepath.Join(root, "egress", "network_policy.yaml"))
	if len(proxy) != 1 {
		t.Fatalf("proxy policies = %d", len(proxy))
	}
	np := proxy[0]
	if np.Spec.PodSelector.MatchLabels["app.kubernetes.io/name"] != "factory-egress" || len(np.Spec.Ingress) != 1 ||
		np.Spec.Ingress[0].From[0].NamespaceSelector.MatchLabels["kubernetes.io/metadata.name"] != "factory-runs" {
		t.Fatalf("proxy ingress = %+v", np.Spec.Ingress)
	}
	var internet bool
	for _, rule := range np.Spec.Egress {
		for _, peer := range rule.To {
			if peer.IPBlock == nil || peer.IPBlock.CIDR != "0.0.0.0/0" {
				continue
			}
			internet = true
			for _, must := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10", "127.0.0.0/8",
				"192.0.0.0/24", "198.18.0.0/15", "224.0.0.0/3"} {
				if !k3Has(peer.IPBlock.Except, must) {
					t.Fatalf("the proxy's internet egress does not except %s", must)
				}
			}
			for _, p := range rule.Ports {
				if p.Port.IntValue() != 443 && p.Port.IntValue() != 80 {
					t.Fatalf("the proxy's internet egress opens port %d", p.Port.IntValue())
				}
			}
		}
	}
	if !internet {
		t.Fatal("the proxy has no internet egress")
	}
	runs := k3Policies(t, filepath.Join(root, "runs", "network_policy.yaml"))
	names := map[string]networkingv1.NetworkPolicy{}
	for _, p := range runs {
		names[p.Name] = p
	}
	if _, ok := names["default-deny"]; !ok {
		t.Fatal("the run namespace's default deny is gone")
	}
	toEgress, ok := names["factory-pods-to-egress"]
	if !ok || len(toEgress.Spec.Egress) != 1 || len(toEgress.Spec.Egress[0].Ports) != 1 || toEgress.Spec.Egress[0].Ports[0].Port.IntValue() != 3128 ||
		toEgress.Spec.Egress[0].To[0].PodSelector.MatchLabels["app.kubernetes.io/name"] != "factory-egress" || toEgress.Spec.Egress[0].To[0].IPBlock != nil {
		t.Fatalf("run namespace → proxy policy = %+v", toEgress.Spec)
	}
}

// AC-K3-9: a restarted manager rebuilds the egress grants of the running checks at startup, before any poll: the
// egress token Secret carries the granted allowlist, and RestoreEgress (a manager runnable) re-adopts each live token
// and re-grants it, so a running check is not refused between the restart and its next poll.
func TestAC_K3_9_GrantsRestoredAtStartup(t *testing.T) {
	r := k1Checks(t)
	r.exec.Egress = &checks.EgressSite{ProxyURL: "http://factory-egress:3128", Grants: &egress.Grants{}}
	profile := backend.Profile{Name: "go-build", Image: "golang:1.26", NetworkMode: "allowlist", NetworkAllow: []string{"proxy.golang.org"}}
	done := r.start(context.Background(), checks.Request{Name: "cr-rs", UID: "uid-rs", Commit: r.commit, Command: "true", Profile: profile})
	k1WaitPod(t, r.c, r.ns, "cr-rs-check")
	var secret corev1.Secret
	k1Get(t, r.c, r.ns, checks.EgressTokenName("cr-rs"), &secret)
	tok := string(secret.Data["token"])

	grants2 := &egress.Grants{}
	issuer2 := tokens.NewIssuer()
	site2 := k1Site(r.c, r.ns, issuer2)
	exec2 := &checks.KubernetesExecutor{Site: &site2, Files: r.files, Tokens: issuer2, Logs: r.logs,
		Egress: &checks.EgressSite{ProxyURL: "http://factory-egress:3128", Grants: grants2}}
	if err := exec2.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	g, ok := grants2.Lookup(checks.EgressSubject("cr-rs"))
	if !ok || !g.Allow.Permits("proxy.golang.org", 443) || g.Allow.Permits("github.com", 443) || g.RecordKey != transcript.CheckLogKey("cr-rs") {
		t.Fatalf("restored grant = %+v %v", g, ok)
	}
	if s, ok := issuer2.Verify(tok); !ok || s != checks.EgressSubject("cr-rs") {
		t.Fatal("the running check's egress token was not adopted at startup")
	}
	k1PodPhase(t, r.c, r.ns, "cr-rs-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	k1Wait(t, done)
}

// k3AllowAll authorizes every connection (the tunnel bounds are the proxy's own).
type k3AllowAll struct{}

func (k3AllowAll) Authorize(context.Context, string, egress.Request) (egress.Decision, error) {
	return egress.Decision{Allowed: true}, nil
}

// AC-K3-10: the proxy bounds its tunnels: a tunnel idle in both directions is closed after the idle timeout, a busy
// tunnel is closed at its total-lifetime cap, and a credential holding the maximum of open tunnels is refused (429)
// with a reason, the refusal logged; a closed tunnel frees its slot.
func TestAC_K3_10_TunnelBounds(t *testing.T) {
	up, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	go func() {
		for {
			c, err := up.Accept()
			if err != nil {
				return
			}
			go func() { _, _ = io.Copy(c, c); c.Close() }()
		}
	}()
	var logged []string
	var mu sync.Mutex
	p := &egress.Proxy{Authorizer: k3AllowAll{}, IdleTimeout: 300 * time.Millisecond, MaxLifetime: 1500 * time.Millisecond, MaxPerSubject: 1,
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("142.250.1.1")}, nil
		},
		Dial: func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "tcp", up.Addr().String())
		},
		Logf: func(f string, a ...any) { mu.Lock(); logged = append(logged, fmt.Sprintf(f, a...)); mu.Unlock() }}
	px := httptest.NewServer(p)
	defer px.Close()
	connect := func() (int, string, net.Conn) {
		c, err := net.Dial("tcp", strings.TrimPrefix(px.URL, "http://"))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(c, "CONNECT proxy.golang.org:443 HTTP/1.1\r\nHost: proxy.golang.org:443\r\nProxy-Authorization: Bearer tok\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(c), nil)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusOK {
			return resp.StatusCode, "", c
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return resp.StatusCode, string(body), c
	}
	closedWithin := func(c net.Conn, d time.Duration) bool {
		_ = c.SetReadDeadline(time.Now().Add(d))
		_, err := c.Read(make([]byte, 1))
		var ne net.Error
		return err != nil && !(errors.As(err, &ne) && ne.Timeout())
	}

	code, _, idle := connect()
	if code != http.StatusOK {
		t.Fatalf("first tunnel: %d", code)
	}
	if code, body, c := connect(); code != http.StatusTooManyRequests || !strings.Contains(body, "too many open tunnels") {
		t.Fatalf("over the cap: %d %q", code, body)
	} else {
		c.Close()
	}
	mu.Lock()
	if len(logged) != 1 || !strings.Contains(logged[0], "maximum of open tunnels") {
		t.Fatalf("logged %v", logged)
	}
	mu.Unlock()
	if !closedWithin(idle, 3*time.Second) {
		t.Fatal("an idle tunnel was not closed")
	}
	idle.Close()
	k3Eventually(t, func() bool { return p.OpenTunnels("tok") == 0 })

	code, _, busy := connect()
	if code != http.StatusOK {
		t.Fatalf("tunnel after the slot freed: %d", code)
	}
	start := time.Now()
	buf := make([]byte, 4)
	for {
		_ = busy.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := io.WriteString(busy, "ping"); err != nil {
			break
		}
		if _, err := io.ReadFull(busy, buf); err != nil {
			break
		}
		if time.Since(start) > 5*time.Second {
			t.Fatal("a busy tunnel outlived its lifetime cap")
		}
		time.Sleep(100 * time.Millisecond)
	}
	if el := time.Since(start); el < time.Second {
		t.Fatalf("a busy tunnel was closed after %v, before its lifetime cap (and the idle timeout kept it)", el)
	}
	busy.Close()
}

func k3Eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}
