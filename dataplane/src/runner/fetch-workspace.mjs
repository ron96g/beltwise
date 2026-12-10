// The runner pod's init step (ADR-0187 §3): fetch the run's workspace bundle from the runtime listener with the
// run-scoped token, clone it into the session directory (an emptyDir) with a scrubbed git environment (ADR-0080 §13),
// detach at the start commit, drop the remote, and copy the delivered job pieces beside it. The pod never holds a git
// credential and never reaches a forge: the control plane keeps the only mirror.
import { execFileSync } from "node:child_process";
import { copyFileSync, mkdirSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { release } from "node:os";
import { join } from "node:path";

import { networkCanary } from "./canary.mjs";
import { factoryRequest, transportFromEnv } from "./transport.mjs";

const session = process.env.FACTORY_SESSION || "/session";
// A check pod has no job pieces (ADR-0187 §6): FACTORY_JOB is unset and nothing is copied.
const job = process.env.FACTORY_JOB || "";
const token = process.env.FACTORY_TOKEN || "";
const base = process.env.FACTORY_BASE_COMMIT || "";
const scratch = process.env.TMPDIR || "/tmp";

/** The git environment of ADR-0080 §13: no system or global config, no prompts, only the file protocol. */
const gitEnv = {
  PATH: process.env.PATH || "/usr/bin:/bin",
  HOME: scratch,
  GIT_CONFIG_NOSYSTEM: "1",
  GIT_CONFIG_GLOBAL: "/dev/null",
  GIT_TERMINAL_PROMPT: "0",
  GIT_ALLOW_PROTOCOL: "file",
  // The session is a volume's root, owned by root (the pod's fsGroup owns its contents): mark exactly it safe
  // (command-scope config, which a repository cannot set).
  GIT_CONFIG_COUNT: "1",
  GIT_CONFIG_KEY_0: "safe.directory",
  GIT_CONFIG_VALUE_0: session,
};

function git(cwd, args) {
  return execFileSync("git", args, { cwd, env: gitEnv, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
}

/**
 * GET the bundle, retrying while the factory is unreachable or does not know the token yet (a control-plane restart
 * re-adopts it, ADR-0187 §8) — for up to two minutes; a refusal that persists fails the pod.
 */
async function fetchBundle() {
  const retryMs = Number(process.env.FACTORY_FETCH_RETRY_MS || 120_000);
  // A factory that answers but keeps refusing the token (rather than being unreachable) is given less time: a restart
  // re-adopts tokens within seconds of the manager's start.
  const unauthorizedMs = Number(process.env.FACTORY_UNAUTHORIZED_RETRY_MS || 60_000);
  const deadline = Date.now() + retryMs;
  let firstUnauthorized = 0;
  for (;;) {
    try {
      return await fetchBundleOnce();
    } catch (err) {
      if (err?.permanent) throw err;
      if (err?.status === 401) {
        firstUnauthorized ||= Date.now();
        if (Date.now() - firstUnauthorized > unauthorizedMs) {
          throw new Error(`${err.message}; the factory kept refusing the token for ${Math.round(unauthorizedMs / 1000)} s`);
        }
      }
      if (Date.now() > deadline) throw new Error(`${err?.message ?? err}; gave up after ${Math.round(retryMs / 1000)} s`);
      await new Promise((resolve) => setTimeout(resolve, 2_000));
    }
  }
}

/** One GET of the bundle; resolves the path written, or undefined when the run has no code state (204). */
function fetchBundleOnce() {
  const path = join(scratch, "workspace.bundle");
  return new Promise((resolve, reject) => {
    const req = factoryRequest(
      transportFromEnv(),
      { path: "/workspace/bundle", method: "GET", headers: { authorization: `Bearer ${token}` }, timeout: 300_000 },
      (res) => {
        const chunks = [];
        res.on("data", (c) => chunks.push(c));
        res.on("end", () => {
          if (res.statusCode === 204) return resolve(undefined);
          if (res.statusCode !== 200) {
            // 401 (token not yet re-adopted after a restart) and 5xx may pass; 403/404 never will, and 410 says the
            // single-use token was already spent on a fetch — retrying cannot help.
            const permanent = res.statusCode === 403 || res.statusCode === 404 || res.statusCode === 410;
            const why = res.statusCode === 410 ? "the workspace was already fetched with this single-use token" : `the factory answered ${res.statusCode}`;
            return reject(Object.assign(new Error(`workspace bundle: ${why}`), { permanent, status: res.statusCode }));
          }
          writeFileSync(path, Buffer.concat(chunks));
          resolve(path);
        });
      },
    );
    req.on("timeout", () => req.destroy(new Error("workspace bundle: the factory did not answer in time")));
    req.on("error", reject);
    req.end();
  });
}

export async function fetchWorkspace() {
  // The kernel the pod sees: gVisor reports its own (4.4.0), so the evidence shows which runtime ran (ADR-0198).
  process.stderr.write(`fetch-workspace: kernel ${release()}\n`);
  // A pod proves its isolation before anything else runs in it (FACTORY_CANARY=1 in the factory's pods).
  if (process.env.FACTORY_CANARY === "1") {
    const canary = await networkCanary({
      host: process.env.FACTORY_CANARY_HOST || undefined,
      boundMs: Number(process.env.FACTORY_CANARY_BOUND_MS) || undefined,
      egressProxy: process.env.FACTORY_CANARY_EGRESS_PROXY || undefined,
    });
    process.stderr.write(`fetch-workspace: network canary ${canary.ok ? "passed" : "FAILED"} after ${canary.ms} ms, ${canary.attempts} attempt(s)\n`);
    if (!canary.ok) throw Object.assign(new Error(canary.reason), { infrastructure: true });
  }
  mkdirSync(session, { recursive: true });
  const bundle = await fetchBundle();
  if (bundle) {
    git(scratch, ["clone", "-q", "--no-checkout", "--", bundle, session]);
    git(session, ["checkout", "-q", "--detach", base || "HEAD"]);
    git(session, ["remote", "remove", "origin"]);
    rmSync(bundle, { force: true });
  }
  // A discussion's session is mounted read-only for the runner: the directories OpenCode writes are created here as
  // mount points for writable volumes (ADR-0191 §1, ADR-0187 Q7).
  for (const dir of (process.env.FACTORY_WRITABLE || "").split(",").filter(Boolean)) {
    mkdirSync(join(session, dir), { recursive: true });
  }
  if (!job) return;
  for (const name of readdirSync(job)) {
    if (name.startsWith("..")) continue; // the ConfigMap volume's own bookkeeping entries
    copyFileSync(join(job, name), join(session, name));
  }
}

if (process.argv[1] && import.meta.url.endsWith(process.argv[1].split("/").pop())) {
  fetchWorkspace().catch((err) => {
    const message = String(err?.message ?? err);
    process.stderr.write(`fetch-workspace: ${message}\n`);
    // The termination message is what the control plane reads as the reason (an infrastructure failure).
    try {
      writeFileSync("/dev/termination-log", message.slice(0, 4000));
    } catch {
      /* not in a pod */
    }
    process.exit(1);
  });
}
