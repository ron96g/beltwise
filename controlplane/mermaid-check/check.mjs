// Validates Mermaid diagrams with Mermaid's own parser (ADR-0160), so a published diagram renders in the console.
// Long-lived: reads one JSON request per line on stdin ({"id", "diagrams": [string]}) and writes one JSON response per
// line on stdout ({"id", "results": [{"ok"} | {"ok": false, "message", "line"?}]}). `--version` prints the mermaid version.
import { createRequire } from "node:module";
import { createInterface } from "node:readline";
import { JSDOM } from "jsdom";

const version = createRequire(import.meta.url)("mermaid/package.json").version;
if (process.argv.includes("--version")) {
  process.stdout.write(version + "\n");
  process.exit(0);
}

const dom = new JSDOM("<!doctype html><html><body></body></html>");
globalThis.window = dom.window;
globalThis.document = dom.window.document;
const { default: mermaid } = await import("mermaid");
mermaid.initialize({ startOnLoad: false, securityLevel: "strict" });

function lineOf(err) {
  // The message's line is the one the console shows; the parser's hash is a fallback (it can be 0-based).
  const m = /line (\d+)/i.exec(String(err?.message ?? err));
  if (m) return Number(m[1]);
  const loc = err?.hash?.loc?.first_line;
  return Number.isInteger(loc) ? loc : undefined;
}

async function check(code) {
  try {
    await mermaid.parse(code);
    return { ok: true };
  } catch (err) {
    const message = String(err?.message ?? err).slice(0, 2000);
    const line = lineOf(err);
    return line === undefined ? { ok: false, message } : { ok: false, message, line };
  }
}

process.stdout.write(JSON.stringify({ ready: true, version }) + "\n");
const rl = createInterface({ input: process.stdin, crlfDelay: Infinity });
for await (const raw of rl) {
  if (!raw.trim()) continue;
  let req;
  try {
    req = JSON.parse(raw);
  } catch {
    process.stdout.write(JSON.stringify({ error: "invalid request" }) + "\n");
    continue;
  }
  const results = [];
  for (const d of req.diagrams ?? []) results.push(await check(String(d)));
  process.stdout.write(JSON.stringify({ id: req.id, results }) + "\n");
}
