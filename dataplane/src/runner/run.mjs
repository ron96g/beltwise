// Minimal M1 data-plane runner (ADR-0099, ADR-0080).
//
// It executes one run inside the sandbox: it calls the model proxy and a tool over the control socket with the
// run-scoped token, writes a commit and exports it as a git bundle. It has no authority — it never writes status and
// never sees a provider key. The full OpenCode runner is the next increment; this proves the boundary end to end.
import { request } from "node:http";
import { appendFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";

const socket = process.env.FACTORY_SOCKET;
const token = process.env.FACTORY_TOKEN;
const run = process.env.FACTORY_RUN ?? "run";
const session = process.env.FACTORY_SESSION ?? "/session";
const workspace = `${session}/workspace`;

const events = [];
const report = (role, content) => {
  const entry = { seq: events.length + 1, role, content };
  events.push(entry);
  try {
    appendFileSync(`${session}/events.jsonl`, JSON.stringify(entry) + "\n");
  } catch {
    /* the session dir may not exist yet on the first report */
  }
};

// call posts to the control socket (the model proxy or the MCP tool surface) with the run-scoped token.
function call(path, body) {
  return new Promise((resolve, reject) => {
    const req = request(
      {
        socketPath: socket,
        path,
        method: "POST",
        headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
      },
      (res) => {
        let data = "";
        res.on("data", (chunk) => (data += chunk));
        res.on("end", () => resolve({ status: res.statusCode, body: data }));
      },
    );
    req.on("error", reject);
    req.end(JSON.stringify(body));
  });
}

// mcpCall calls one of the factory's authoritative tools over MCP (ADR-0119 §1): interface 3 is an MCP server, reached
// over the control socket. `body` is the raw JSON string (already serialized).
function mcpCall(name, args) {
  return call("/mcp", { jsonrpc: "2.0", id: 1, method: "tools/call", params: { name, arguments: args } });
}

async function main() {
  mkdirSync(workspace, { recursive: true });

  // AC-M14-5: the factory delivers the required artifact outputs (type + format + JSON Schema) in outputs.json, so the
  // agent is told the shape it must produce. We report them and put them in the model's system prompt.
  let outputs = [];
  try {
    outputs = JSON.parse(readFileSync(`${session}/outputs.json`, "utf8"));
  } catch {
    /* no declared outputs */
  }
  if (outputs.length > 0) {
    report("assistant", `outputs required: ${outputs.map((o) => `${o.type} (${o.format})`).join(", ")}`);
  }

  // AC-M15-2: when the run implements a Unit of the plan's manifest (ADR-0114 §2), the job carries its id; report it.
  if (process.env.FACTORY_UNIT) {
    report("assistant", `unit: ${process.env.FACTORY_UNIT}`);
  }

  // AC-C2-4: the control plane resolves the repository's SandboxProfile and delivers it (ADR-0116 §3). Apply its env to
  // the sandbox process, so every command the runner runs — and the git export below — sees it.
  let profile = {};
  try {
    profile = JSON.parse(readFileSync(`${session}/profile.json`, "utf8"));
  } catch {
    /* the repository named no profile */
  }
  for (const [key, value] of Object.entries(profile.env ?? {})) {
    process.env[key] = String(value);
  }
  if (profile.isolation) {
    report("assistant", `profile: ${profile.isolation}`);
  }

  // AC-M3-4 / AC-C6-1: when the factory pinned a code state, the run's working tree is a writable checkout of the
  // repository at the pinned commit (ADR-0121); we report what we can see in it.
  const repository = process.env.FACTORY_REPOSITORY;
  if (repository) {
    report("assistant", `workspace: ${repository}`);
    try {
      const readme = `${session}/README.md`;
      if (existsSync(readme)) {
        report("assistant", `workspace ${repository} README: ${readFileSync(readme, "utf8").trim()}`);
      }
    } catch (err) {
      report("assistant", `workspace read failed: ${String(err)}`);
    }
  }

  const messages = [];
  if (outputs.length > 0) {
    messages.push({
      role: "system",
      content:
        "You must produce these artifacts, each as valid JSON conforming to its JSON Schema: " +
        JSON.stringify(outputs.map((o) => ({ type: o.type, format: o.format, schema: o.schema }))),
    });
  }
  messages.push({ role: "user", content: process.env.FACTORY_TASK || "do the task" });

  const model = await call("/v1/chat/completions", {
    model: process.env.FACTORY_MODEL || "tier:coding",
    messages,
  });
  report("assistant", `model ${model.status}`);

  execFileSync("git", ["init", "-q"], { cwd: workspace });
  writeFileSync(`${workspace}/CHANGES.md`, `# run ${run}\n\n${events.map((e) => e.content).join("\n")}\n`);
  execFileSync("git", ["add", "-A"], { cwd: workspace });
  execFileSync(
    "git",
    ["-c", "user.email=factory@example.com", "-c", "user.name=factory", "commit", "-q", "-m", `run ${run}`],
    { cwd: workspace },
  );
  execFileSync("git", ["bundle", "create", `${session}/export.bundle`, "HEAD"], { cwd: workspace });

  // The minimal demo runner publishes one typed artifact: an `implementation-plan` (ADR-0113). The factory's
  // publish_artifact tool is the authority — it validates the content against the ArtifactType's JSON Schema and records
  // the Artifact (or returns a structured error the agent repairs from). result.json keeps a fallback draft. The full
  // OpenCode runner is the next increment; this proves the artifact path end to end.
  const plan = {
    summary: `Plan produced by run ${run}.`,
    risks: "None identified for the minimal demo runner.",
    decisions: [
      {
        id: "scope",
        question: "How large should the change be?",
        options: ["minimal", "full"],
        recommendation: "minimal",
        rationale: "The minimal change proves the boundary end to end.",
        required: true,
      },
    ],
  };
  const published = await mcpCall("publish_artifact", {
    artifactType: "implementation-plan",
    content: JSON.stringify(plan),
  });
  report("assistant", `publish_artifact ${published.status}`);
  writeFileSync(
    `${session}/result.json`,
    JSON.stringify({
      status: "succeeded",
      message: "run completed",
      artifacts: [{ type: "implementation-plan", format: "json", content: JSON.stringify(plan) }],
    }),
  );
}

main().catch((err) => {
  try {
    writeFileSync(`${session}/result.json`, JSON.stringify({ status: "failed", message: String(err) }));
  } catch {
    /* nothing more we can do */
  }
  process.exit(1);
});
