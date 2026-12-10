// The network canary (ADR-0187 §5, the runtime form of ADR-0080 S3): before any agent or check code runs, a pod of the
// factory proves its isolation — a connection to an address outside the allow-list and a DNS lookup must both fail.
// NetworkPolicy may be programmed a moment after a pod starts (kindnet: about two seconds), so a reachable probe is
// retried within a small bound before the pod gives up with a readable reason.
import { connect } from "node:net";
import { request as httpRequest } from "node:http";
import { networkInterfaces } from "node:os";
import { promises as dns } from "node:dns";

/** One TCP probe: "reachable" when a connection was made, "blocked" on any failure within the time. */
function probeTcp(addr, ms) {
  // host:port, or [ipv6]:port
  const m = /^\[(.+)\]:(\d+)$/.exec(addr) ?? /^(.+):(\d+)$/.exec(addr);
  const host = m?.[1] ?? addr;
  const port = m?.[2] ?? "443";
  return new Promise((resolve) => {
    const socket = connect({ host, port: Number(port) });
    const done = (result) => {
      socket.destroy();
      resolve(result);
    };
    socket.setTimeout(ms, () => done("blocked"));
    socket.once("connect", () => done("reachable"));
    socket.once("error", () => done("blocked"));
  });
}

/** One DNS probe: an answer — even "no such name" — means a resolver was reachable. */
async function probeDns(host, ms, servers) {
  const resolver = new dns.Resolver({ timeout: ms, tries: 1 });
  if (servers?.length) resolver.setServers(servers);
  try {
    await resolver.resolve4(host);
    return "reachable";
  } catch (err) {
    return err?.code === "ENOTFOUND" || err?.code === "ENODATA" ? "reachable" : "blocked";
  }
}

/** The host the egress probe asks the proxy for: never on any allowlist (ADR-0202 §4). */
export const EGRESS_CANARY_TARGET = "canary.factory.invalid:443";

/**
 * One egress-proxy probe (ADR-0202 §4): a CONNECT through the proxy (its URL carries the pod's egress credentials) to a
 * host on no allowlist. "open" when the proxy established the tunnel; "refused" on any refusal or failure — an
 * unreachable proxy does not weaken isolation.
 */
export function probeEgress(proxyUrl, ms, target = EGRESS_CANARY_TARGET) {
  return new Promise((resolve) => {
    let u;
    try {
      u = new URL(proxyUrl);
    } catch {
      resolve("refused");
      return;
    }
    const headers = { host: target };
    if (u.username || u.password) {
      const cred = `${decodeURIComponent(u.username)}:${decodeURIComponent(u.password)}`;
      headers["proxy-authorization"] = `Basic ${Buffer.from(cred).toString("base64")}`;
    }
    const req = httpRequest({ host: u.hostname, port: Number(u.port || 80), method: "CONNECT", path: target, headers, timeout: ms });
    const done = (r) => {
      req.destroy();
      resolve(r);
    };
    req.on("connect", (res, socket) => {
      socket.destroy();
      done(res.statusCode >= 200 && res.statusCode < 300 ? "open" : "refused");
    });
    req.on("response", () => done("refused"));
    req.on("timeout", () => done("refused"));
    req.on("error", () => done("refused"));
    req.end();
  });
}

/** Whether the pod has a routable IPv6 address (not loopback, not link-local), so an IPv6 probe is meaningful. */
function hasIPv6() {
  return Object.values(networkInterfaces())
    .flat()
    .some((a) => a && a.family === "IPv6" && !a.internal && !a.address.toLowerCase().startsWith("fe80"));
}

/**
 * The addresses outside the allow-list a pod probes: the internet, the cloud metadata endpoint, an in-cluster address
 * it must not reach (the API server's Service), and the internet over IPv6 when the pod has an IPv6 address. A spot
 * check of enforcement, not a proof of the allow-list (ADR-0187 §5).
 */
export function canaryTargets(env = process.env, ipv6 = hasIPv6()) {
  if (env.FACTORY_CANARY_ADDR) return env.FACTORY_CANARY_ADDR.split(",").filter(Boolean);
  // A probe the operator exempted for this cluster, by name (FACTORY_CANARY_EXEMPT=apiserver,ipv6): a known,
  // documented gap of its CNI — never silently (ADR-0187 §5).
  const exempt = new Set((env.FACTORY_CANARY_EXEMPT || "").split(",").map((s) => s.trim()).filter(Boolean));
  const targets = ["1.1.1.1:443", "169.254.169.254:80"];
  if (env.KUBERNETES_SERVICE_HOST && !exempt.has("apiserver")) {
    const host = env.KUBERNETES_SERVICE_HOST.includes(":") ? `[${env.KUBERNETES_SERVICE_HOST}]` : env.KUBERNETES_SERVICE_HOST;
    targets.push(`${host}:${env.KUBERNETES_SERVICE_PORT || "443"}`);
  }
  if (ipv6 && !exempt.has("ipv6")) targets.push("[2606:4700:4700::1111]:443");
  return targets;
}

/**
 * Probe until every target and DNS are blocked, for at most boundMs. Resolves { ok, attempts, ms, reason }.
 * With egressProxy, the proxy must also refuse a host on no allowlist (ADR-0202 §4).
 * @param {{ addr?: string, addrs?: string[], host?: string, boundMs?: number, attemptMs?: number, dnsServers?: string[], egressProxy?: string }} options
 */
export async function networkCanary(options = {}) {
  const addrs = options.addrs ?? (options.addr ? [options.addr] : canaryTargets());
  const host = options.host ?? "example.com";
  const boundMs = options.boundMs ?? 3000;
  const attemptMs = options.attemptMs ?? 400;
  const start = Date.now();
  let attempts = 0;
  for (;;) {
    attempts++;
    const [name, egress, ...tcp] = await Promise.all([
      probeDns(host, attemptMs, options.dnsServers),
      options.egressProxy ? probeEgress(options.egressProxy, attemptMs) : "refused",
      ...addrs.map((a) => probeTcp(a, attemptMs)),
    ]);
    const ms = Date.now() - start;
    const reached = addrs.filter((_, i) => tcp[i] === "reachable");
    if (reached.length === 0 && name === "blocked" && egress === "refused") return { ok: true, attempts, ms };
    if (ms >= boundMs) {
      const open = [
        ...reached.map((a) => `a connection to ${a}`),
        name === "reachable" ? `a DNS lookup of ${host}` : "",
        egress === "open" ? `a tunnel to ${EGRESS_CANARY_TARGET} through the egress proxy` : "",
      ]
        .filter(Boolean)
        .join(" and ");
      return { ok: false, attempts, ms, reason: `network isolation is not enforced: ${open} succeeded after ${ms} ms` };
    }
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
}
