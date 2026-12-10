# ADR-0202: An egress allowlist proxy for check pods on the kubernetes backend

- **Status:** Accepted (2026-12-07, implemented by K3)
- **Date:** 2026-12-07
- **Amends:** ADR-0187 §5 (egress: "a profile with `network: allowlist/open` gets an additional, profile-named policy")
- **Builds on:** ADR-0080 (the runtime boundary, S3), ADR-0151 (checks can build: network per the profile), ADR-0187
  (runtime listener, token audiences, hostAliases, network canary), ADR-0198, rules 14, 16, 18, 19, 22

## Context

On the `kubernetes` backend a check pod is isolated by NetworkPolicy: default deny, egress only to the runtime
listener, no DNS (ADR-0187 §5). The check executor therefore refused every SandboxProfile whose network is not `none`
("until NetworkPolicy enforcement exists"). The `go-build` profile declares `network: {mode: allowlist, allow: [...]}`
— a build/test needs the Go module proxy — so readiness checks failed on kubernetes.

ADR-0187 §5 planned "an additional, profile-named policy" for an allowlist. Plain NetworkPolicy matches IP blocks, not
host names; host-name (FQDN) policies need Cilium or Calico Enterprise, which we cannot install. An allowlist of host
names needs an enforcement point that sees the host: a proxy.

## Decision

### 1. A separate, language-neutral egress proxy

`factory-egress` is an HTTP **CONNECT** forward proxy, its own Deployment and Service (the manager image's `/egress`
binary, `controlplane/cmd/egress`; core logic in `controlplane/internal/egress`). It serves every toolchain that honours
`HTTPS_PROXY`/`HTTP_PROXY`/`NO_PROXY` (Go's GOPROXY, npm, pip, cargo, maven). Plain-HTTP forwarding is **not** served
(405): every registry we need is HTTPS, and a CONNECT tunnel never lets the proxy see or alter content.

Only the proxy's pods get internet egress (`config/egress/network_policy.yaml`: TCP 443 — and 80, only for an entry that
names it — to `0.0.0.0/0` and `::/0` **except** every range the proxy itself blocks: private, loopback, link-local/
metadata, CGNAT, IETF protocol assignments (192.0.0.0/24), benchmarking (198.18.0.0/15), multicast/reserved
(224.0.0.0/3), unique-local, IPv4-mapped (`::ffff:0:0/96`) and NAT64 (`64:ff9b::/96`); DNS to kube-dns; the runtime listener).
Check pods keep the default deny; the run namespace's one added allow is egress to the proxy's pods on 3128
(`factory-pods-to-egress`). Pods reach the proxy by its Service's ClusterIP under `--egress-proxy-url`'s host in
`hostAliases` (no DNS), as they reach the runtime listener. The proxy resolves DNS itself.

```mermaid
sequenceDiagram
    participant C as check pod (go test)
    participant P as factory-egress
    participant R as runtime listener
    participant U as proxy.golang.org
    C->>P: CONNECT proxy.golang.org:443 (Proxy-Authorization: egress token)
    P->>P: resolve proxy.golang.org
    P->>R: POST /egress/authorize {host, port, addrs} (Bearer: egress token)
    R->>R: token → subject → grant (profile allow) → Decide; record in the check's log
    R-->>P: {allowed}
    P->>U: dial exactly a resolved address it asked about
    P-->>C: 200 Connection established, tunnel
```

### 2. The proxy holds no authority

The caller's identity is its **own egress token** (a new audience `egress`, ADR-0187 Q14), delivered as a per-check
Secret (`<check>-check-egress`) and kept for the check's life (the single-use fetch token is unchanged). The check
container's `HTTPS_PROXY`/`HTTP_PROXY` (both spellings, one mapping: `backend.ProxyEnv` over `proxyVars`) are
`http://egress:$(FACTORY_EGRESS_TOKEN)@<proxy>`, expanded by the kubelet from the Secret; `ALL_PROXY` is unset.

The proxy forwards that token to a new runtime route **`POST /egress/authorize`** (on the runtime allowlist only, never
the UI listener; only `egress` tokens; run/check tokens 403). The control plane resolves the token to its subject, looks
up the subject's **grant** (the resolved SandboxProfile's `network.allow`, registered by the check executor when it
creates — or reattaches to — the pod, dropped when the check ends) and decides with a pure function. The proxy has no
ServiceAccount token, no credential of its own and no list of hosts. Ports: `egress.Authorizer` (the proxy's one port),
`egress.Granter` (the executor), `egress.GrantLookup` (the route).

### 3. What is allowed

- An allowlist entry is an exact host or `*.suffix` (subdomains only, never the apex), case-insensitive, port **443 only**
  unless the entry names one (`host:80`, `host:8443`). Port 80 is never a default: the proxy serves CONNECT only, so a
  `host:80` entry is still a CONNECT tunnel, never plain-HTTP forwarding (a toolchain that speaks plain HTTP through
  `HTTP_PROXY` is refused 405). A trailing dot on the target (`host.`) is the same host. An IP literal, `*` or an invalid port in the profile is refused when the
  check starts.
- Refused: an IP-literal target, a host off the allowlist, a host that does not resolve, and a host **any** of whose
  resolved addresses is private, loopback, link-local (169.254.169.254, fd00:ec2::254), CGNAT, unique-local,
  multicast or in `--egress-blocked-cidrs` (the cluster's pod/service CIDRs) — no SSRF into the cluster, the node or the
  metadata endpoint. The proxy dials only an address it asked about (no DNS rebinding) and re-checks the ranges.
- Every allowed and refused decision is recorded by the control plane in the check's observed record (its live log,
  role `egress`; target and verdict only, no credential), bounded at 500 per check (rule 14).
- `allowlist` without `--egress-proxy-url` is refused with a readable reason. **`open` stays refused on kubernetes**,
  even with the proxy and `acceptWeakerIsolation`: the proxy serves no unfiltered tunnel (MVP; a later ADR may add it).
- Agent runs and discussions still get no network (unchanged; checks are the need).

### 4. The network canary

The canary (ADR-0187 §5) is unchanged for direct egress (internet, metadata, API server, IPv6, DNS must fail) and, in a
pod with egress, also CONNECTs through the proxy with the pod's token to `canary.factory.invalid:443` — a host on no
allowlist. A tunnel there fails the pod (the proxy is not an allowlist); a refusal or an unreachable proxy passes
(isolation holds; a check that needs the network then fails readably).

### 5. Deployment

`config/egress` is a kustomize component (Deployment `controlplane-factory-egress`, 2 replicas, hardened, no SA token;
Service on 3128; its NetworkPolicy; the manager flags `--egress-proxy-url`, `--egress-proxy-service`). The proxy
reaches the runtime listener at its Service DNS name with `--runtime-server-name=factory-runtime` for TLS and needs the
listener's CA as Secret `factory-runtime-ca` **in the manager's namespace**. The kind overlay includes it
(`hack/kind/up.sh` copies the CA into the manager's namespace).

**Upstream proxy.** A network with no direct internet route (a corporate proxy) sets `--upstream-proxy` (env
`FACTORY_EGRESS_UPSTREAM_PROXY`, an `http://` URL, never read from `HTTPS_PROXY`). After the control plane's
decision, the proxy sends `CONNECT <approved address>:<port>` to the upstream — the address it resolved and the control plane
approved, never the hostname — so the pinning against DNS rebinding holds through the upstream. Its NetworkPolicy
must allow that one address and port; `hack/kind/up.sh` adds `controlplane-factory-egress-upstream` when
`FACTORY_EGRESS_UPSTREAM_PROXY` is set.

The definitions are the manifests repository's (ADR-0195): `go-build`'s `allow` must include `proxy.golang.org` and
`sum.golang.org` (and e.g. `storage.googleapis.com` for some modules); a check that sets up envtest also needs
`raw.githubusercontent.com` and `release-assets.githubusercontent.com`; `node-build`'s `registry.npmjs.org`.

## Consequences

- Builds and tests that fetch dependencies run on kubernetes, each connection decided and recorded per check.
- A new runtime route and token audience; the route matrix stays the one list (`services.RouteAudiences`).
- The grant table is in memory. The allowlist granted to a check is stored as an annotation on its egress token
  Secret, and a restarted manager rebuilds the table **at startup** (a manager runnable on every replica, before the
  reconcilers run): each egress token Secret still in the run namespace is re-adopted for its remaining lifetime and
  its allowlist re-granted; a reattach re-grants again (idempotent). A running check is therefore not refused after a
  restart; a Secret that is gone (the check ended) restores nothing.
- The proxy is a new deployment unit with internet egress: its NetworkPolicy and its own refusal of private ranges are
  two independent layers.

## Security notes

- **The pod → proxy hop is plain text inside the cluster.** The proxy credential (the check's egress token, in the
  proxy URL's userinfo and sent as `Proxy-Authorization`) crosses the pod network unencrypted; the tunnelled content
  stays TLS end to end. The exposure is bounded: the token has the `egress` audience only (it reaches no other route),
  lives for the check only (revoked and its Secret deleted when the check ends) and grants exactly that check's
  allowlist. Toolchains may log the proxy URL including the token into the check's own log; the evidence is the
  check's and the token is useless after it. TLS or mTLS to the proxy is future work.
- **CONNECT only.** The proxy never forwards plain HTTP (405) and never sees tunnelled content.
- **Tunnels are bounded** (`/egress` flags): `--idle-timeout` (default 5m, no traffic either way),
  `--max-tunnel-lifetime` (default 1h, busy or not) and `--max-tunnels-per-subject` (default 64 open tunnels per
  credential; beyond it 429 with the reason, logged by the proxy — the control plane is not asked, so the refusal is in
  the proxy's log, not the check's record).
- **A check pod can call `/egress/authorize` directly** (it holds the egress token and the run namespace reaches the
  runtime listener). It gains nothing: the route only answers about the caller's own grant, opens no connection, and
  each call is recorded in the check's record, bounded by `MaxRecorded` (500); the per-check counter is dropped when
  the grant is revoked.

## Alternatives

- **FQDN NetworkPolicy (Cilium/Calico):** cannot be installed here.
- **Proxy inside the manager:** would give the manager pod internet egress and mix a data-path component into the
  control plane.
- **IP-block NetworkPolicy per profile, resolved at pod start:** CDN addresses change; no per-connection record.
- **Proxy decides from a ConfigMap of allowlists:** would hand the proxy authority and a second source of truth.
