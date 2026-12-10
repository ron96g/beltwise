// A model-free stand-in for an agent run's file and git activity (OpenCode's read/grep/glob/edit, then the export):
// it exercises the sandbox the way a run does without the model latency that dominates a real run.
import { readdirSync, readFileSync, writeFileSync, statSync } from "node:fs";
import { join } from "node:path";
import { execFileSync } from "node:child_process";

const root = process.argv[2] ?? "/src";
const files = [];
(function walk(d) {
  for (const e of readdirSync(d, { withFileTypes: true })) {
    if (e.name === ".git" || e.name === "node_modules") continue;
    const p = join(d, e.name);
    if (e.isDirectory()) walk(p);
    else if (/\.(go|ts|tsx|md|yaml)$/.test(e.name)) files.push(p);
  }
})(root);

const t0 = performance.now();
let bytes = 0;
for (const f of files) bytes += readFileSync(f).length; // read
const patterns = ["func ", "interface", "Reconcile", "status", "export ", "TODO", "context.Context", "useState"];
let hits = 0;
for (let i = 0; i < 3; i++)
  for (const p of patterns) for (const f of files) if (readFileSync(f, "utf8").includes(p)) hits++; // grep
for (let i = 0; i < 40 && i < files.length; i++) statSync(files[i * 7 % files.length]); // glob-ish stats
const edited = files.filter((f) => f.endsWith(".go")).slice(0, 25);
for (const f of edited) writeFileSync(f, readFileSync(f, "utf8") + "\n// bench edit\n"); // edit
const git = (...a) => execFileSync("git", ["-c", "user.email=b@b", "-c", "user.name=b", ...a], { cwd: root });
git("diff", "--numstat");
git("add", "-A");
git("commit", "-qm", "run");
git("bundle", "create", "/tmp/export.bundle", "HEAD~1..HEAD"); // export
console.log(JSON.stringify({ files: files.length, bytes, hits, edited: edited.length, ms: Math.round(performance.now() - t0) }));
