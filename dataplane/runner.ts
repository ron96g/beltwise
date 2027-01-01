/**
 * The sandbox entrypoint (the "runtime image" the bwrap backend launches, ADR-0080 §2/§7). It runs one run through the
 * **real OpenCode host** inside the sandbox (ADR-0118 §8): it reads the delivered agent, skills, inputs and outputs from
 * the run directory (mounted at `/session`), materializes them as OpenCode configuration there, and drives one OpenCode
 * session with the run-scoped token.
 *
 * It has no authority (rule 19): it never writes status, never holds a long-lived secret, and reaches only the model
 * proxy and the MCP tool surface — both served on the control socket the backend mounts (ADR-0119 §6). The sandbox has
 * no network, so a loopback shim forwards the OpenAI-shaped model requests to the socket; OpenCode reaches the factory's
 * tools through the stdio MCP shim (ADR-0119 §6).
 *
 * Run with `node dataplane/runner.ts` (Node's type stripping). It is placed at the package root so the backend's
 * read-only bind of its directory makes `node_modules` (the OpenCode SDK) resolvable inside the sandbox.
 */
import { appendFileSync, readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import type { AddressInfo } from "node:net";
import { join } from "node:path";

import { OpenCodeRunner } from "./src/runner/opencode/host.ts";
import { httpOutputLedger } from "./src/runner/opencode/outputs.ts";
import { createOpenCodeRuntime } from "./src/runner/opencode/sdk.ts";
import { GitExporter, installFactoryExcludes } from "./src/runner/git-exporter.ts";
import { HttpExporter } from "./src/runner/http-exporter.ts";
import { HttpReporter } from "./src/runner/http-reporter.ts";
import { factoryRequest, transportFromEnv } from "./src/runner/transport.mjs";
import { DiscussionHost } from "./src/runner/discussion.ts";
import { HttpTurns, stdioTurns, type TurnChannel } from "./src/runner/turns.ts";
import type { Agent, Input, Output, RunResult, RunSpec, RuntimeEvent, Skill } from "./src/session/port.ts";

const session = process.env.FACTORY_SESSION || "/session";
const token = process.env.FACTORY_TOKEN || "";
// The control socket under bwrap, the runtime listener's URL in a runner pod (ADR-0187 §9).
const transport = transportFromEnv();
// A runner pod has no shared filesystem with the factory: it posts its events and result to the runtime listener with
// its run token (ADR-0187, Resolved question 10). Under bwrap they are files in the run directory.
const reportOverHttp = process.env.FACTORY_REPORT === "http";
const reporter = reportOverHttp ? new HttpReporter(transport, token) : undefined;
let exporter: HttpExporter | undefined;

/** Read a delivered JSON piece, or the fallback when it was not delivered. */
function readJSON<T>(name: string, fallback: T): T {
  try {
    return JSON.parse(readFileSync(join(session, name), "utf8")) as T;
  } catch {
    return fallback;
  }
}

/**
 * Report the run's result where the control plane reads it: posted once, after the events and the export, in a pod;
 * a file in the run directory under bwrap. A post that fails leaves the pod without a result, which the factory turns
 * into an infrastructure failure (ADR-0178).
 */
async function finishReport(result: RunResult): Promise<void> {
  if (reporter) {
    try {
      await reporter.result(result, exporter?.uploaded ?? false);
    } catch (err) {
      process.stderr.write(`runner: ${String(err)}\n`);
      process.exitCode = 1;
    }
  }
  writeResult(result);
}

/** Write the run's result file; never throws. */
function writeResult(result: RunResult): void {
  try {
    writeFileSync(join(session, "result.json"), JSON.stringify(result));
  } catch {
    /* nothing more we can do */
  }
}

/**
 * Start a loopback HTTP shim that forwards model requests to the control socket. OpenCode's OpenAI-compatible provider
 * posts to an HTTP URL, which cannot address a Unix socket; the shim bridges the two so the model proxy stays the only
 * model destination (rule 18/19). The sandbox's network is unshared, so the loopback listener is reachable only inside.
 */
function startModelShim(): Promise<{ port: number; close: () => Promise<void> }> {
  return new Promise((resolve, reject) => {
    const server = createServer((req, res) => {
      const chunks: Buffer[] = [];
      req.on("data", (chunk: Buffer) => chunks.push(chunk));
      req.on("end", () => {
        const body = Buffer.concat(chunks);
        // An unreachable factory (a control-plane restart) is retried for a while before the agent sees a 502; a
        // response, once started, is passed through as is.
        const deadline = Date.now() + Number(process.env.FACTORY_UNREACHABLE_RETRY_MS || 120_000);
        const attempt = () => {
          const upstream = factoryRequest(
            transport,
            {
              path: req.url ?? "/",
              method: req.method ?? "POST",
              headers: { "content-type": "application/json", authorization: `Bearer ${token}` },
            },
            (reply) => {
              res.writeHead(reply.statusCode ?? 502, reply.headers);
              reply.pipe(res);
            },
          );
          upstream.on("error", () => {
            if (!res.headersSent && Date.now() < deadline) {
              setTimeout(attempt, 2_000);
              return;
            }
            if (!res.headersSent) res.writeHead(502, { "content-type": "application/json" });
            res.end(JSON.stringify({ error: "model proxy unreachable" }));
          });
          upstream.end(body);
        };
        attempt();
      });
    });
    server.on("error", reject);
    server.listen(0, "127.0.0.1", () =>
      resolve({
        port: (server.address() as AddressInfo).port,
        close: () => new Promise((done) => server.close(() => done())),
      }),
    );
  });
}

async function main(): Promise<void> {
  // Apply the resolved sandbox profile's plain environment to this process (ADR-0116 §3); never secrets.
  const profile = readJSON<{ env?: Record<string, string> }>("profile.json", {});
  for (const [key, value] of Object.entries(profile.env ?? {})) process.env[key] = String(value);

  const agent = readJSON<Agent | null>("agent.json", null);
  if (!agent || !agent.id) {
    await finishReport({ status: "failed", message: "no agent was delivered for this run", failureClass: "infrastructure" });
    process.exitCode = 1;
    return;
  }

  const modelPort = await startModelShim();
  const spec: RunSpec = {
    protocol: 1,
    namespace: process.env.FACTORY_NAMESPACE || "",
    run: process.env.FACTORY_RUN || "run",
    task: { user: process.env.FACTORY_TASK || "do the task" },
    maxSteps: Number(process.env.FACTORY_MAX_STEPS) || 30,
    ttlSeconds: Number(process.env.FACTORY_TTL_SECONDS) || 3600,
    // The model is the requested tier; the proxy resolves it to a concrete model (rule 17). The shim is the base URL.
    model: { baseUrl: `http://127.0.0.1:${modelPort.port}/v1`, name: process.env.FACTORY_MODEL || "tier:coding" },
    // The tool surface is reached over the control socket by OpenCode's MCP client, not by URL (ADR-0119 §6).
    tools: { baseUrl: "" },
    agent,
    subagents: readJSON<Agent[]>("subagents.json", []),
    skills: readJSON<Skill[]>("skills.json", []),
    inputs: readJSON<Input[]>("inputs.json", []),
    // The item's repositories (ADR-0114 §3), so the agent can name the right one in a readiness-check identity.
    repositories: readJSON<string[]>("repositories.json", []),
    outputs: readJSON<Output[]>("outputs.json", []),
    // The step's declared outcomes: the run's `finish` must report one of them (ADR-0117 §3).
    outcomes: readJSON<string[]>("outcomes.json", []),
    unit: process.env.FACTORY_UNIT || undefined,
  };

  const runtime = createOpenCodeRuntime({ dataDir: join(session, ".opencode-state") });
  // Install the factory's delivery-file excludes on the checkout **before** the agent runs, so an agent that stages
  // everything (`git add -A && git commit`) cannot commit the factory's delivery files as code (ADR-0122 §2).
  installFactoryExcludes(session);
  // The base commit the checkout started at (the backend's pinned seed commit), so the export is the checkout's change
  // relative to it — an agent that commits its change still exports it (ADR-0122 §2).
  const gitExporter = new GitExporter("export.bundle", process.env.FACTORY_BASE_COMMIT || undefined);
  const runner = new OpenCodeRunner({
    runtime,
    // A runner pod uploads its export to the runtime listener (ADR-0187 §4); bwrap leaves it in the run directory.
    exporter: reportOverHttp ? (exporter = new HttpExporter(gitExporter, transport, token)) : gitExporter,
    // finish asks the factory which declared outputs it recorded (ADR-0176 §2), over the runner's transport.
    outputs: httpOutputLedger({ transport }, token),
  });
  try {
    const result = await runner.run(
      spec,
      { modelToken: token, toolToken: token },
      {
        event: async (event: RuntimeEvent) => {
          if (reporter) await reporter.event(event);
          appendFileSync(join(session, "events.jsonl"), `${JSON.stringify(event)}\n`);
        },
      },
      { directory: session },
    );
    await finishReport(result);
    if (result.status === "failed") process.exitCode = 1;
  } catch (err) {
    await finishReport({ status: "failed", message: String(err), failureClass: "infrastructure" });
    process.exitCode = 1;
  } finally {
    await runtime.close?.();
    await modelPort.close();
  }
}

/**
 * The serve-turns mode (ADR-0191 §1): a long-lived discussion host on the read-only checkout. Turns arrive as JSON
 * lines on stdin; answers stream as JSON lines on stdout. It ends on `close` or when stdin closes.
 */
async function discuss(): Promise<void> {
  // Turns come over stdio under bwrap, over the runtime listener in a pod (ADR-0187 Resolved question 7).
  const channel: TurnChannel =
    process.env.FACTORY_TURNS === "http"
      ? new HttpTurns(transport, token)
      : stdioTurns(process.stdin, (line) => process.stdout.write(line));
  const send = (m: Parameters<TurnChannel["send"]>[0]) => channel.send(m);
  const agent = readJSON<Agent | null>("agent.json", null);
  if (!agent || !agent.id) {
    send({ type: "failed", message: "no agent was delivered for this discussion" });
    await channel.flush();
    return;
  }
  const modelPort = await startModelShim();
  const runtime = createOpenCodeRuntime({ dataDir: join(session, ".opencode-state") });
  try {
    await new DiscussionHost(runtime, session, process.env.FACTORY_PREMATERIALIZED === "1").serve(
      {
        agent,
        skills: readJSON<Skill[]>("skills.json", []),
        inputs: readJSON<Input[]>("inputs.json", []),
        repositories: readJSON<string[]>("repositories.json", []),
        model: { baseUrl: `http://127.0.0.1:${modelPort.port}/v1`, name: process.env.FACTORY_MODEL || "tier:coding" },
        token,
        maxSteps: Number(process.env.FACTORY_MAX_STEPS) || 40,
      },
      channel.messages,
      send,
    );
  } finally {
    await channel.flush().catch(() => {});
    await runtime.close?.();
    await modelPort.close();
  }
}

/**
 * A discussion pod's init step (ADR-0187 Q7): write the discussion's OpenCode config (agent, skills, inputs) into the
 * session, which the runner then mounts read-only — only OpenCode's state directory and /tmp stay writable.
 */
function materializeDiscussion(): void {
  const agent = readJSON<Agent | null>("agent.json", null);
  if (!agent || !agent.id) return;
  DiscussionHost.materialize(session, {
    agent,
    skills: readJSON<Skill[]>("skills.json", []),
    inputs: readJSON<Input[]>("inputs.json", []),
    repositories: readJSON<string[]>("repositories.json", []),
    model: { baseUrl: "", name: process.env.FACTORY_MODEL || "tier:coding" },
    token: "",
    maxSteps: Number(process.env.FACTORY_MAX_STEPS) || 40,
  });
}

// The OpenCode host may leave child processes (the stdio MCP shim) or handles behind; exit explicitly once the run is
// recorded, so the sandbox process ends and the backend observes the result.
if (process.env.FACTORY_MODE === "materialize-discussion") {
  try {
    materializeDiscussion();
    process.exit(0);
  } catch (err) {
    process.stderr.write(`materialize: ${String(err)}\n`);
    process.exit(1);
  }
} else if (process.env.FACTORY_MODE === "discuss") {
  discuss()
    .then(() => process.exit(0))
    .catch((err) => {
      process.stdout.write(`${JSON.stringify({ type: "failed", message: String(err) })}\n`);
      process.exit(1);
    });
} else {
  main()
    .then(() => process.exit(process.exitCode ?? 0))
    .catch(async (err) => {
      await finishReport({ status: "failed", message: String(err), failureClass: "infrastructure" });
      process.exit(1);
    });
}
