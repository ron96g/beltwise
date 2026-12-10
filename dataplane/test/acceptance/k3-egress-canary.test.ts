import assert from "node:assert/strict";
import { createServer, type IncomingMessage } from "node:http";
import type { AddressInfo } from "node:net";
import type { Duplex } from "node:stream";
import test from "node:test";

/** A stand-in egress proxy: answers CONNECT with the given status and records the credentials it was sent. */
async function fakeProxy(status: number) {
  const seen: string[] = [];
  const server = createServer();
  server.on("connect", (req: IncomingMessage, socket: Duplex) => {
    seen.push(`${req.url} ${req.headers["proxy-authorization"] ?? ""}`);
    socket.end(`HTTP/1.1 ${status} ${status === 200 ? "Connection established" : "Forbidden"}\r\n\r\n`);
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", () => resolve()));
  return { server, seen, url: `http://egress:tok-123@127.0.0.1:${(server.address() as AddressInfo).port}` };
}

test("AC-K3-7: the network canary also requires the egress proxy to refuse a host on no allowlist; a tunnel it opens fails the pod", async () => {
  const { networkCanary, EGRESS_CANARY_TARGET } = await import("../../src/runner/canary.mjs");
  const isolatedBase = { addr: "127.0.0.1:1", host: "example.com", dnsServers: ["127.0.0.1:5399"], attemptMs: 300 };

  // A proxy that refuses (403) keeps isolation: the canary passes, and it asked with the pod's egress credentials.
  const refusing = await fakeProxy(403);
  try {
    const ok = await networkCanary({ ...isolatedBase, boundMs: 1500, egressProxy: refusing.url });
    assert.equal(ok.ok, true, JSON.stringify(ok));
    const basic = `Basic ${Buffer.from("egress:tok-123").toString("base64")}`;
    assert.ok(refusing.seen.includes(`${EGRESS_CANARY_TARGET} ${basic}`), JSON.stringify(refusing.seen));
  } finally {
    refusing.server.close();
  }

  // A proxy that tunnels to the canary host is not an allowlist: the canary fails with a readable reason.
  const open = await fakeProxy(200);
  try {
    const leaky = await networkCanary({ ...isolatedBase, boundMs: 600, egressProxy: open.url });
    assert.equal(leaky.ok, false);
    assert.match(leaky.reason ?? "", /a tunnel to canary\.factory\.invalid:443 through the egress proxy succeeded/);
  } finally {
    open.server.close();
  }

  // An unreachable proxy does not weaken isolation (the check fails later, readably, when it needs the network).
  const gone = await networkCanary({ ...isolatedBase, boundMs: 1500, egressProxy: "http://egress:t@127.0.0.1:1" });
  assert.equal(gone.ok, true, JSON.stringify(gone));
});
