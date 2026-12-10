// Package egress is the egress allowlist proxy's core (ADR-0202): the pure host matcher and connection decision, the
// ports the proxy and the control plane meet at, and the proxy's CONNECT handler. The proxy holds no authority: the
// control plane decides every connection against the subject's resolved SandboxProfile and records it.
package egress

import (
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// DefaultPorts are the ports an allowlist entry without an explicit port permits: HTTPS only. Port 80 (or any other)
// must be named on the entry (`host:80`), and is then still tunnelled through CONNECT only — the proxy never serves
// plain-HTTP forwarding.
var DefaultPorts = []int{443}

// Entry is one allowlist entry: an exact host or a `*.suffix` wildcard (any subdomain, never the apex), and the
// ports it permits.
type Entry struct {
	Host     string
	Wildcard bool
	Ports    []int
}

// Allowlist is a parsed SandboxProfile network.allow.
type Allowlist []Entry

// ParseAllow parses `host`, `*.suffix` and either with `:port`. An IP literal, an empty host or a bare `*` is refused:
// the allowlist names hosts, never addresses or everything.
func ParseAllow(entries []string) (Allowlist, error) {
	var out Allowlist
	for _, raw := range entries {
		s := strings.ToLower(strings.TrimSpace(raw))
		host, ports := s, DefaultPorts
		if h, p, ok := strings.Cut(s, ":"); ok {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return nil, fmt.Errorf("allow entry %q: invalid port", raw)
			}
			host, ports = h, []int{n}
		}
		e := Entry{Host: host, Ports: ports}
		if strings.HasPrefix(host, "*.") {
			e.Wildcard, e.Host = true, host[2:]
		}
		if !validHost(e.Host) {
			return nil, fmt.Errorf("allow entry %q: not a host name", raw)
		}
		out = append(out, e)
	}
	return out, nil
}

func validHost(h string) bool {
	if h == "" || len(h) > 253 || strings.ContainsAny(h, "*/@[] ") || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") {
		return false
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return false
	}
	return strings.Contains(h, ".")
}

// Permits reports whether host:port is on the allowlist (case-insensitive; a wildcard matches subdomains only).
func (a Allowlist) Permits(host string, port int) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, e := range a {
		match := host == e.Host
		if e.Wildcard {
			match = strings.HasSuffix(host, "."+e.Host)
		}
		if !match {
			continue
		}
		for _, p := range e.Ports {
			if p == port {
				return true
			}
		}
	}
	return false
}

// blocked are the destinations no allowlisted host may resolve to: private, loopback, link-local (the cloud metadata
// endpoints among them), CGNAT, unique-local, multicast and unspecified — the cluster and the node, never the internet.
var blocked = mustPrefixes("0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
	"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/3", "::/128", "::1/128", "::ffff:0:0/96", "64:ff9b::/96",
	"fc00::/7", "fe80::/10", "ff00::/8")

func mustPrefixes(s ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(s))
	for _, p := range s {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

// ParseCIDRs parses extra blocked ranges (the cluster's pod and service CIDRs).
func ParseCIDRs(list string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range strings.Split(list, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, fmt.Errorf("blocked range %q: %w", s, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// Blocked reports whether addr is a destination the proxy never dials.
func Blocked(addr netip.Addr, extra []netip.Prefix) bool {
	addr = addr.Unmap()
	for _, p := range append(append([]netip.Prefix{}, blocked...), extra...) {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// Request is one connection the proxy asks about: the CONNECT target and the addresses the proxy resolved it to (it
// dials only those, so a later DNS answer cannot redirect it).
type Request struct {
	Host  string   `json:"host"`
	Port  int      `json:"port"`
	Addrs []string `json:"addrs"`
}

// Decision is the verdict on a Request.
type Decision struct {
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason,omitempty"`
}

// Decide is the pure decision: an IP-literal target, a host not on the allowlist, no resolved address, or any resolved
// address in a blocked range is refused.
func Decide(allow Allowlist, req Request, extra []netip.Prefix) Decision {
	host := strings.ToLower(strings.TrimSuffix(req.Host, "."))
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return Decision{Reason: "an IP-literal target is never allowed; name the host"}
	}
	if !validHost(host) || req.Port < 1 || req.Port > 65535 {
		return Decision{Reason: "not a host:port target"}
	}
	if !allow.Permits(host, req.Port) {
		return Decision{Reason: fmt.Sprintf("%s:%d is not on the sandbox profile's allowlist", host, req.Port)}
	}
	if len(req.Addrs) == 0 {
		return Decision{Reason: "the host did not resolve"}
	}
	for _, a := range req.Addrs {
		addr, err := netip.ParseAddr(a)
		if err != nil {
			return Decision{Reason: fmt.Sprintf("resolved address %q is invalid", a)}
		}
		if Blocked(addr, extra) {
			return Decision{Reason: fmt.Sprintf("%s resolves to %s, a private, link-local or cluster address", host, addr)}
		}
	}
	return Decision{Allowed: true}
}
