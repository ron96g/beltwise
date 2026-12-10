import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { createServer as createHttpsServer } from "node:https";
import { createServer as createHttpServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

import { HttpExporter } from "../../src/runner/http-exporter.ts";
import { HttpReporter } from "../../src/runner/http-reporter.ts";
import { httpOutputLedger } from "../../src/runner/opencode/outputs.ts";
import { factoryMCPServer, MCP_SHIM } from "../../src/runner/opencode/sdk.ts";
import { transportFromEnv, type Transport } from "../../src/runner/transport.mjs";
import type { Exporter } from "../../src/runner/port.ts";

/**
 * Acceptance tests for K1 slice 2 on the data-plane side (ADR-0187 §3/§4/§9): a runner pod reaches the factory over
 * the runtime listener's URL (TLS with a mounted CA) through the same transport the bwrap sandbox uses over its socket;
 * it uploads its export there and its init step clones the workspace bundle from there.
 */

const FETCH_WORKSPACE = fileURLToPath(new URL("../../src/runner/fetch-workspace.mjs", import.meta.url));

type Handler = (req: IncomingMessage, body: Buffer, res: ServerResponse) => void;

function collect(handler: Handler) {
  return (req: IncomingMessage, res: ServerResponse) => {
    const chunks: Buffer[] = [];
    req.on("data", (c: Buffer) => chunks.push(c));
    req.on("end", () => handler(req, Buffer.concat(chunks), res));
  };
}

/** A self-signed certificate for 127.0.0.1, written to dir. */
function certificate(dir: string): { cert: string; key: string } {
  const cert = join(dir, "tls.crt");
  const key = join(dir, "tls.key");
  execFileSync("openssl", ["req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:prime256v1", "-nodes", "-days", "1",
    "-subj", "/CN=factory-runtime", "-addext", "subjectAltName=IP:127.0.0.1", "-keyout", key, "-out", cert], { stdio: "ignore" });
  return { cert, key };
}

async function listen(server: ReturnType<typeof createHttpServer>): Promise<number> {
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", () => resolve()));
  return (server.address() as AddressInfo).port;
}

function git(dir: string, args: string[]): string {
  return execFileSync("git", args, {
    cwd: dir,
    encoding: "utf8",
    stdio: ["ignore", "pipe", "pipe"],
    env: { ...process.env, GIT_CONFIG_GLOBAL: "/dev/null", GIT_CONFIG_NOSYSTEM: "1", GIT_AUTHOR_NAME: "t", GIT_AUTHOR_EMAIL: "t@e",
      GIT_COMMITTER_NAME: "t", GIT_COMMITTER_EMAIL: "t@e" },
  }).trim();
}

test("AC-K1-12: the MCP shim and the output ledger reach the factory over FACTORY_RUNTIME_URL with TLS and a CA", async () => {
  const dir = mkdtempSync(join(tmpdir(), "k1-tls-"));
  const { cert, key } = certificate(dir);
  const seen: string[] = [];
  const server = createHttpsServer({ cert: readFileSync(cert), key: readFileSync(key) }, collect((req, body, res) => {
    seen.push(`${req.method} ${req.url} ${req.headers.authorization}`);
    if (req.url === "/mcp") {
      const msg = JSON.parse(body.toString());
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ jsonrpc: "2.0", id: msg.id, result: { serverInfo: { name: "factory-over-tcp" } } }));
      return;
    }
    if (req.url === "/run/outputs") {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify({ declared: ["plan"], recorded: ["plan"], missing: [] }));
      return;
    }
    res.writeHead(404).end();
  }));
  const port = await listen(server as unknown as ReturnType<typeof createHttpServer>);
  const env = { FACTORY_RUNTIME_URL: `https://127.0.0.1:${port}`, FACTORY_RUNTIME_CA: cert };
  try {
    // OpenCode's MCP config hands the shim the runner's transport, not a socket.
    const saved = { ...process.env };
    Object.assign(process.env, env);
    delete process.env.FACTORY_SOCKET;
    const config = factoryMCPServer({ token: "run-token" }) as { environment: Record<string, string> };
    process.env = saved;
    assert.equal(config.environment.FACTORY_RUNTIME_URL, env.FACTORY_RUNTIME_URL);
    assert.equal(config.environment.FACTORY_RUNTIME_CA, cert);
    assert.equal(config.environment.FACTORY_SOCKET, undefined, "a runner pod has no control socket");

    const shim = spawn(process.execPath, [MCP_SHIM], { env: { PATH: process.env.PATH, ...config.environment }, stdio: ["pipe", "pipe", "inherit"] });
    const reply = new Promise<Record<string, any>>((resolve) => {
      let buf = "";
      shim.stdout!.setEncoding("utf8");
      shim.stdout!.on("data", (c: string) => {
        buf += c;
        const i = buf.indexOf("\n");
        if (i >= 0) resolve(JSON.parse(buf.slice(0, i)));
      });
    });
    shim.stdin!.write(JSON.stringify({ jsonrpc: "2.0", id: 1, method: "initialize", params: {} }) + "\n");
    const init = await reply;
    shim.stdin!.end();
    assert.equal(init.result.serverInfo.name, "factory-over-tcp", "the shim proxied MCP over TLS");

    const ledger = httpOutputLedger({ transport: transportFromEnv(env) }, "run-token");
    assert.deepEqual((await ledger.status()).missing, []);
    assert.ok(seen.every((s) => s.endsWith("Bearer run-token")), "every call carries the run token");

    // Without the CA the listener is not trusted: TLS is verified, never skipped.
    await assert.rejects(httpOutputLedger({ transport: transportFromEnv({ FACTORY_RUNTIME_URL: env.FACTORY_RUNTIME_URL }) }, "run-token").status());
  } finally {
    server.close();
  }
});

test("AC-K1-14: the HTTP exporter uploads the run's bundle to /export with the run token, once per change", async () => {
  const dir = mkdtempSync(join(tmpdir(), "k1-export-"));
  const bundlePath = join(dir, "export.bundle");
  writeFileSync(bundlePath, "PACK");
  const uploads: { auth?: string; body: string }[] = [];
  let failFirst = true;
  const server = createHttpServer(collect((req, body, res) => {
    if (req.url !== "/export" || req.method !== "POST") return void res.writeHead(404).end();
    if (failFirst) {
      failFirst = false;
      return void res.writeHead(503).end("busy");
    }
    uploads.push({ auth: req.headers.authorization, body: body.toString() });
    res.writeHead(201).end();
  }));
  const port = await listen(server);
  const transport: Transport = { kind: "url", url: `http://127.0.0.1:${port}` };
  const produced: Exporter = { export: async () => ({ path: bundlePath, ref: "HEAD" }) };
  const nothing: Exporter = { export: async () => undefined };
  try {
    const exp = await new HttpExporter(produced, transport, "run-token").export(dir);
    assert.deepEqual(exp, { path: bundlePath, ref: "HEAD" });
    assert.deepEqual(uploads, [{ auth: "Bearer run-token", body: "PACK" }], "a transient failure is retried, then uploaded once");
    assert.equal(await new HttpExporter(nothing, transport, "run-token").export(dir), undefined);
    assert.equal(uploads.length, 1, "a run that changed nothing uploads nothing");
    await assert.rejects(new HttpExporter(produced, { kind: "url", url: "http://127.0.0.1:1" }, "run-token", 2, 0).export(dir), /export upload failed/);
  } finally {
    server.close();
  }
});

test("AC-K1-15: the pod init step clones the workspace bundle at the start commit, with no remote, beside the job pieces (none for a check)", async () => {
  const dir = mkdtempSync(join(tmpdir(), "k1-ws-"));
  const repo = join(dir, "repo");
  mkdirSync(repo);
  git(repo, ["init", "-q", "-b", "main"]);
  writeFileSync(join(repo, "README.md"), "hello\n");
  git(repo, ["add", "-A"]);
  git(repo, ["commit", "-q", "-m", "base"]);
  const base = git(repo, ["rev-parse", "HEAD"]);
  git(repo, ["bundle", "create", "-q", join(dir, "ws.bundle"), "HEAD"]);
  const bundle = readFileSync(join(dir, "ws.bundle"));

  const job = join(dir, "job");
  mkdirSync(join(job, "..data"), { recursive: true });
  writeFileSync(join(job, "agent.json"), JSON.stringify({ id: "developer" }));

  let code = 200;
  const server = createHttpServer(collect((req, _body, res) => {
    if (req.url !== "/workspace/bundle" || req.headers.authorization !== "Bearer run-token") return void res.writeHead(401).end();
    if (code === 204) return void res.writeHead(204).end();
    res.writeHead(200, { "content-type": "application/x-git-bundle" }).end(bundle);
  }));
  const port = await listen(server);
  const run = (session: string) =>
    new Promise<number>((resolve) => {
      const tmp = mkdtempSync(join(dir, "tmp-"));
      const child = spawn(process.execPath, [FETCH_WORKSPACE], {
        env: { PATH: process.env.PATH, FACTORY_RUNTIME_URL: `http://127.0.0.1:${port}`, FACTORY_TOKEN: "run-token",
          FACTORY_SESSION: session, FACTORY_JOB: job, FACTORY_BASE_COMMIT: base, TMPDIR: tmp },
        stdio: ["ignore", "inherit", "inherit"],
      });
      child.on("exit", (c) => resolve(c ?? 1));
    });
  try {
    const session = join(dir, "session");
    assert.equal(await run(session), 0);
    assert.equal(git(session, ["rev-parse", "HEAD"]), base, "the checkout is at the start commit");
    assert.equal(git(session, ["remote"]), "", "the checkout keeps no remote");
    assert.equal(readFileSync(join(session, "README.md"), "utf8"), "hello\n");
    assert.ok(existsSync(join(session, "agent.json")), "the job pieces sit beside the checkout");
    assert.ok(!existsSync(join(session, "..data")), "the ConfigMap's bookkeeping is not copied");

    code = 204;
    const empty = join(dir, "empty");
    assert.equal(await run(empty), 0);
    assert.ok(!existsSync(join(empty, ".git")), "a run with no code state gets no checkout");
    assert.ok(existsSync(join(empty, "agent.json")));

    // A check pod has no job pieces: only the candidate checkout (ADR-0187 §6).
    code = 200;
    const candidate = join(dir, "candidate");
    const tmp = mkdtempSync(join(dir, "tmp-"));
    const checkCode = await new Promise<number>((resolve) => {
      const child = spawn(process.execPath, [FETCH_WORKSPACE], {
        env: { PATH: process.env.PATH, FACTORY_RUNTIME_URL: `http://127.0.0.1:${port}`, FACTORY_TOKEN: "run-token",
          FACTORY_SESSION: candidate, FACTORY_BASE_COMMIT: base, TMPDIR: tmp },
        stdio: ["ignore", "inherit", "inherit"],
      });
      child.on("exit", (c) => resolve(c ?? 1));
    });
    assert.equal(checkCode, 0);
    assert.equal(git(candidate, ["rev-parse", "HEAD"]), base);
    assert.ok(!existsSync(join(candidate, "agent.json")), "a check gets no job pieces");
  } finally {
    server.close();
  }
});

test("AC-K1-20: the runner posts its events in order, then its result once after the export, over the run token", async () => {
  const log: string[] = [];
  let exportStored = false;
  let resultBody = "";
  let failEventsOnce = true;
  const server = createHttpServer(collect((req, body, res) => {
    if (req.headers.authorization !== "Bearer run-token") return void res.writeHead(401).end();
    if (req.url === "/run/events") {
      if (failEventsOnce) {
        failEventsOnce = false;
        return void res.writeHead(503).end();
      }
      const seqs = (JSON.parse(body.toString()).events as { seq: number }[]).map((e) => e.seq);
      log.push(`events ${seqs.join(",")}`);
      return void res.writeHead(204).end();
    }
    if (req.url === "/run/result") {
      const rep = JSON.parse(body.toString());
      if (rep.export === "uploaded" && !exportStored) {
        log.push("result refused (412)");
        exportStored = true; // the upload lands meanwhile
        return void res.writeHead(412).end("export pending");
      }
      if (resultBody && resultBody !== body.toString()) return void res.writeHead(409).end("different");
      log.push(`result ${rep.export} ${rep.result.status}`);
      resultBody = body.toString();
      return void res.writeHead(201).end();
    }
    res.writeHead(404).end();
  }));
  const port = await listen(server);
  const transport: Transport = { kind: "url", url: `http://127.0.0.1:${port}` };
  try {
    const reporter = new HttpReporter(transport, "run-token", { flushMs: 10, retryDelayMs: 5 });
    for (let seq = 1; seq <= 3; seq++) await reporter.event({ seq, role: "assistant", content: `e${seq}` });
    await reporter.result({ status: "succeeded", message: "done" }, true);
    assert.deepEqual(log, ["events 1,2,3", "result refused (412)", "result uploaded succeeded"],
      "events first (a failed batch retried), then the result, retried until the export is stored");

    const late = new HttpReporter(transport, "run-token", { retryDelayMs: 5, retryForMs: 0 });
    await assert.rejects(late.result({ status: "failed", message: "other" }, false), /409/, "a different second result is refused");
  } finally {
    server.close();
  }
});

test("AC-K1-31: a discussion pod pulls its turns and pushes its answer over the runtime listener, in sequence and idempotently", async () => {
  const { HttpTurns, stdioTurns } = await import("../../src/runner/turns.ts");
  const turns = [
    { seq: 1, message: { type: "turn", turn: "t1", text: "why?", conversation: 1 } },
    { seq: 2, message: { type: "close" } },
  ];
  const asked: number[] = [];
  const posted: { from: number; types: string[] }[] = [];
  let failPostOnce = true;
  let emptyOnce = true;
  const server = createHttpServer(collect((req, body, res) => {
    if (req.headers.authorization !== "Bearer disc-token") return void res.writeHead(401).end();
    const url = new URL(req.url ?? "/", "http://x");
    if (url.pathname === "/discussion/turns") {
      const after = Number(url.searchParams.get("after"));
      asked.push(after);
      if (after === 1 && emptyOnce) {
        emptyOnce = false;
        return void res.writeHead(204).end(); // the long poll ran out: ask again with the same after
      }
      const next = turns.find((t) => t.seq > after);
      if (!next) return void res.writeHead(410).end();
      return void res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify(next));
    }
    if (url.pathname === "/discussion/events") {
      if (failPostOnce) {
        failPostOnce = false;
        return void res.writeHead(503).end();
      }
      const batch = JSON.parse(body.toString()) as { from: number; messages: { type: string }[] };
      posted.push({ from: batch.from, types: batch.messages.map((m) => m.type) });
      return void res.writeHead(204).end();
    }
    res.writeHead(404).end();
  }));
  const port = await listen(server);
  try {
    const channel = new HttpTurns({ kind: "url", url: `http://127.0.0.1:${port}` }, "disc-token", { retryDelayMs: 5, flushMs: 5 });
    channel.send({ type: "ready" });
    const got: string[] = [];
    for await (const m of channel.messages) {
      got.push(m.type);
      if (m.type === "turn") {
        channel.send({ type: "event", turn: m.turn, event: { kind: "text", text: "because" } });
        channel.send({ type: "turn-end", turn: m.turn, text: "because" });
      }
    }
    await channel.flush();
    assert.deepEqual(got, ["turn", "close"], "the turn, then the close; no turn twice");
    assert.deepEqual(asked, [0, 1, 1], "a run-out poll asks again with the same sequence number");
    const seqs = posted.flatMap((p) => p.types.map((_, i) => p.from + i));
    assert.deepEqual(seqs, [1, 2, 3], "every message once, in sequence, after a retried batch");
    assert.deepEqual(posted.flatMap((p) => p.types), ["ready", "event", "turn-end"]);

    // The stdio adapter carries the same protocol over the process's pipes (bwrap).
    const lines: string[] = [];
    const stdio = stdioTurns((async function* () { yield '{"type":"close"}\n'; })(), (l) => lines.push(l));
    stdio.send({ type: "ready" });
    const stdioGot: string[] = [];
    for await (const m of stdio.messages) stdioGot.push(m.type);
    assert.deepEqual(stdioGot, ["close"]);
    assert.deepEqual(lines, ['{"type":"ready"}\n']);
  } finally {
    server.close();
  }
});

test("AC-K1-41: the network canary passes only when an outside address and DNS are both unreachable, within its bound", async () => {
  const { networkCanary } = await import("../../src/runner/canary.mjs");
  const { createServer: createTcp } = await import("node:net");
  // Nothing listens on these: the connection is refused and DNS has no server — isolation holds.
  const isolated = await networkCanary({ addr: "127.0.0.1:1", host: "example.com", dnsServers: ["127.0.0.1:5399"], boundMs: 1500, attemptMs: 300 });
  assert.equal(isolated.ok, true, JSON.stringify(isolated));
  assert.ok(isolated.ms < 1000, `an isolated pod passes at once (${isolated.ms} ms)`);

  // A reachable outside address fails the canary after its bound, with a readable reason.
  const open = createTcp((s) => s.end());
  await new Promise<void>((resolve) => open.listen(0, "127.0.0.1", () => resolve()));
  const port = (open.address() as AddressInfo).port;
  const leaky = await networkCanary({ addr: `127.0.0.1:${port}`, host: "example.com", dnsServers: ["127.0.0.1:5399"], boundMs: 800, attemptMs: 200 });
  assert.equal(leaky.ok, false);
  assert.match(leaky.reason ?? "", /network isolation is not enforced: a connection to 127\.0\.0\.1:\d+ succeeded/);
  assert.ok(leaky.ms >= 800 && leaky.ms < 1500, `bounded (${leaky.ms} ms)`);

  // Enforcement that lags (the address closes after ~400 ms) is waited for, not failed.
  setTimeout(() => open.close(), 400);
  const lagging = await networkCanary({ addr: `127.0.0.1:${port}`, host: "example.com", dnsServers: ["127.0.0.1:5399"], boundMs: 2000, attemptMs: 200 });
  assert.equal(lagging.ok, true, JSON.stringify(lagging));
  assert.ok(lagging.attempts > 1, "it retried while the address was still reachable");
});

test("AC-K1-42: a spent single-use token ends the workspace fetch at once (410); an unreachable factory ends it after its bound, a refusing one sooner", async () => {
  let answer = 410;
  const server = createHttpServer((req, res) => res.writeHead(answer).end());
  const port = await listen(server);
  const dir = mkdtempSync(join(tmpdir(), "k1-fetch-"));
  const run = (extra: Record<string, string> = {}) =>
    new Promise<{ code: number; ms: number; stderr: string }>((resolve) => {
      const start = Date.now();
      let stderr = "";
      const child = spawn(process.execPath, [FETCH_WORKSPACE], {
        env: { PATH: process.env.PATH, FACTORY_RUNTIME_URL: `http://127.0.0.1:${port}`, FACTORY_TOKEN: "t",
          FACTORY_SESSION: join(dir, `s-${answer}`), TMPDIR: dir, FACTORY_FETCH_RETRY_MS: "3000", ...extra },
        stdio: ["ignore", "ignore", "pipe"],
      });
      child.stderr!.on("data", (c) => (stderr += c));
      child.on("exit", (code) => resolve({ code: code ?? 1, ms: Date.now() - start, stderr }));
    });
  try {
    const spent = await run();
    assert.notEqual(spent.code, 0);
    assert.match(spent.stderr, /already fetched with this single-use token/);
    assert.ok(spent.ms < 2000, `no retry loop on 410 (${spent.ms} ms)`);

    answer = 503;
    const unreachable = await run();
    assert.notEqual(unreachable.code, 0);
    assert.match(unreachable.stderr, /answered 503; gave up after 3 s/);
    assert.ok(unreachable.ms >= 3000 && unreachable.ms < 8000, `bounded (${unreachable.ms} ms)`);

    // A factory that answers but keeps refusing the token gets less time than an unreachable one.
    answer = 401;
    const refused = await run({ FACTORY_FETCH_RETRY_MS: "60000", FACTORY_UNAUTHORIZED_RETRY_MS: "2000" });
    assert.notEqual(refused.code, 0);
    assert.match(refused.stderr, /answered 401; the factory kept refusing the token for 2 s/);
    assert.ok(refused.ms >= 2000 && refused.ms < 7000, `bounded by the shorter 401 window (${refused.ms} ms)`);
  } finally {
    server.close();
  }
});

test("AC-K1-43: the network canary spot-checks the internet, the metadata endpoint, the API server's Service and IPv6", async () => {
  const { canaryTargets } = await import("../../src/runner/canary.mjs");
  assert.deepEqual(canaryTargets({ KUBERNETES_SERVICE_HOST: "10.96.0.1", KUBERNETES_SERVICE_PORT: "443" }, true),
    ["1.1.1.1:443", "169.254.169.254:80", "10.96.0.1:443", "[2606:4700:4700::1111]:443"]);
  assert.deepEqual(canaryTargets({ KUBERNETES_SERVICE_HOST: "fd00::1" }, false), ["1.1.1.1:443", "169.254.169.254:80", "[fd00::1]:443"]);
  assert.deepEqual(canaryTargets({}, false), ["1.1.1.1:443", "169.254.169.254:80"], "no IPv6 probe without an IPv6 address");
  assert.deepEqual(canaryTargets({ KUBERNETES_SERVICE_HOST: "10.96.0.1", FACTORY_CANARY_EXEMPT: "apiserver" }, false),
    ["1.1.1.1:443", "169.254.169.254:80"], "an exempted probe is skipped by name");
});
