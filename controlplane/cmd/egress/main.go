// Command egress is the factory's egress allowlist proxy (ADR-0202): an HTTP CONNECT proxy check pods reach the
// internet through. It is a composition root only: the decision is the control plane's, asked over the runtime listener
// with the calling pod's own egress token; the proxy resolves DNS, refuses private destinations and tunnels.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"flag"
	"log"
	"net/http"
	"net/url"
	"os"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/egress"
)

func main() {
	listen := flag.String("listen", ":3128", "Address the proxy listens on.")
	runtimeURL := flag.String("runtime-url", os.Getenv("FACTORY_RUNTIME_URL"), "The control plane's runtime listener, e.g. https://factory-runtime:9443.")
	runtimeCA := flag.String("runtime-ca", os.Getenv("FACTORY_RUNTIME_CA"), "PEM file of the runtime listener's CA; empty uses the system roots.")
	serverName := flag.String("runtime-server-name", os.Getenv("FACTORY_RUNTIME_SERVER_NAME"), "The name the runtime listener's certificate carries, when --runtime-url reaches it by another (e.g. factory-runtime).")
	blockedCIDRs := flag.String("blocked-cidrs", os.Getenv("FACTORY_EGRESS_BLOCKED_CIDRS"), "Extra ranges never dialled (the cluster's pod and service CIDRs).")
	idle := flag.Duration("idle-timeout", egress.DefaultIdleTimeout, "Close a tunnel idle this long in both directions.")
	lifetime := flag.Duration("max-tunnel-lifetime", egress.DefaultMaxLifetime, "Close a tunnel this long after it opened.")
	perSubject := flag.Int("max-tunnels-per-subject", egress.DefaultMaxPerSubject, "Open tunnels one check's credential may hold; more are refused (429).")
	upstreamProxy := flag.String("upstream-proxy", os.Getenv("FACTORY_EGRESS_UPSTREAM_PROXY"),
		"An http:// proxy the approved tunnels go through, for a network without a direct internet route (never read from HTTPS_PROXY).")
	flag.Parse()
	if *runtimeURL == "" {
		log.Fatal("egress: --runtime-url is required")
	}
	blocked, err := egress.ParseCIDRs(*blockedCIDRs)
	if err != nil {
		log.Fatal(err)
	}
	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: *serverName}
	if *runtimeCA != "" {
		pem, err := os.ReadFile(*runtimeCA)
		if err != nil {
			log.Fatal(err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			log.Fatal("egress: no certificate in --runtime-ca")
		}
		tlsCfg.RootCAs = pool
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: tlsCfg}}
	p := &egress.Proxy{Authorizer: egress.RuntimeAuthorizer{URL: *runtimeURL, Client: client}, Blocked: blocked,
		IdleTimeout: *idle, MaxLifetime: *lifetime, MaxPerSubject: *perSubject}
	if *upstreamProxy != "" {
		u, err := url.Parse(*upstreamProxy)
		if err != nil {
			log.Fatalf("egress: --upstream-proxy: %v", err)
		}
		if p.Dial, err = egress.UpstreamDialer(u); err != nil {
			log.Fatal(err)
		}
		log.Printf("egress: tunnelling through the upstream proxy %s", u.Redacted())
	}
	srv := &http.Server{Addr: *listen, Handler: p, ReadHeaderTimeout: 10 * time.Second}
	log.Printf("egress: listening on %s, authorizing at %s", *listen, *runtimeURL)
	log.Fatal(srv.ListenAndServe())
}
