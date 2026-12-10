import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { GitExporter, installFactoryExcludes } from "../../src/runner/git-exporter.ts";

/**
 * Acceptance test for the runner's export (ADR-0080 §13): the code a run wrote is exported as a git bundle the control
 * plane ingests as a candidate commit, while the factory's own delivery files are never committed. The delivery files
 * are the real ones — the job pieces the backend writes (agent, skills, inputs, outputs, profile, `pid`) and the config
 * the runner materializes (`.opencode/`, `.opencode-state/`, `.factory/`) — so a run that writes no code exports nothing.
 */

function hasGit(): boolean {
  try {
    execFileSync("git", ["--version"], { stdio: "ignore" });
    return true;
  } catch {
    return false;
  }
}

/** Run git in dir and return its trimmed stdout. */
function git(dir: string, args: string[]): string {
  return execFileSync("git", args, { cwd: dir, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] }).trim();
}

/** The factory's delivery files, never part of the run's export. */
const DELIVERY_FILES = [
  "agent.json",
  "subagents.json",
  "skills.json",
  "inputs.json",
  "outputs.json",
  "outcomes.json",
  "repositories.json",
  "profile.json",
  "result.json",
  "events.jsonl",
  "pid",
  ".opencode/agents/planner.md",
  ".opencode-state/cache.json",
  ".factory/inputs/spec.md",
  ".factory/inputs/index.json",
];

/** The factory's delivery files, exactly as the backend and the runner write them into the run directory. */
function writeDeliveryFiles(dir: string): void {
  writeFileSync(join(dir, "agent.json"), JSON.stringify({ id: "planner", system: "prompt" }), "utf8");
  writeFileSync(join(dir, "subagents.json"), JSON.stringify([{ id: "code-researcher", mode: "subagent" }]), "utf8");
  writeFileSync(join(dir, "skills.json"), "[]", "utf8");
  writeFileSync(join(dir, "inputs.json"), JSON.stringify([{ type: "spec", content: "# spec" }]), "utf8");
  writeFileSync(join(dir, "outputs.json"), "[]", "utf8");
  writeFileSync(join(dir, "outcomes.json"), JSON.stringify(["complete", "blocked"]), "utf8");
  // The item's repositories (ADR-0114 §3), so the agent can name the right one in a readiness-check identity.
  writeFileSync(join(dir, "repositories.json"), JSON.stringify(["factory-demo"]), "utf8");
  writeFileSync(join(dir, "profile.json"), JSON.stringify({ env: {} }), "utf8");
  writeFileSync(join(dir, "result.json"), JSON.stringify({ status: "succeeded" }), "utf8");
  writeFileSync(join(dir, "events.jsonl"), `${JSON.stringify({ seq: 1, role: "note", content: "run" })}\n`, "utf8");
  // The backend writes the run's pid into the run directory (mounted at /session) for restart reattachment.
  writeFileSync(join(dir, "pid"), "12345", "utf8");
  // The runner materializes the delivered agent/skills as OpenCode config and the stage inputs as files + an index.
  mkdirSync(join(dir, ".opencode", "agents"), { recursive: true });
  writeFileSync(join(dir, ".opencode", "agents", "planner.md"), "---\nmode: primary\n---\nprompt\n", "utf8");
  mkdirSync(join(dir, ".opencode-state"), { recursive: true });
  writeFileSync(join(dir, ".opencode-state", "cache.json"), "{}", "utf8");
  mkdirSync(join(dir, ".factory", "inputs"), { recursive: true });
  writeFileSync(join(dir, ".factory", "inputs", "spec.md"), "# spec\n", "utf8");
  writeFileSync(join(dir, ".factory", "inputs", "index.json"), `${JSON.stringify({ inputs: [] })}\n`, "utf8");
}

test("AC-M18-3: the exporter writes a git bundle of the run's code and skips an empty workspace", { skip: !hasGit() }, async () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-export-"));
  writeDeliveryFiles(dir);

  const exporter = new GitExporter();
  // Nothing but the factory's delivery files (agent/skills/inputs/outputs/profile, the run pid, the materialized
  // .opencode/.opencode-state config and the .factory/inputs files): a run that wrote no code exports nothing.
  assert.equal(await exporter.export(dir), undefined, "a no-code run must not export a bundle");

  // The code the run wrote is exported as a bundle at the path the backend reads.
  writeFileSync(join(dir, "main.go"), "package main\n", "utf8");
  const bundle = await exporter.export(dir);
  assert.ok(bundle, "the exporter returned a bundle");
  assert.equal(bundle!.path, join(dir, "export.bundle"));
  assert.ok(existsSync(bundle!.path), "the bundle exists on disk");

  // The bundle's HEAD resolves, and the tree carries the code but none of the factory's delivery files.
  assert.match(execFileSync("git", ["bundle", "list-heads", bundle!.path], { encoding: "utf8" }), /HEAD/);
  const tree = execFileSync("git", ["ls-tree", "-r", "--name-only", "HEAD"], { cwd: dir, encoding: "utf8" });
  const files = tree.trim().split("\n");
  assert.ok(files.includes("main.go"), `the export must contain the run's code; tree = ${JSON.stringify(files)}`);
  for (const delivery of DELIVERY_FILES) {
    assert.ok(!files.includes(delivery), `the export must not contain the delivery file ${delivery}; tree = ${JSON.stringify(files)}`);
  }
});

test("AC-C6-2: the export is the checkout's diff, rooted at the pinned commit", { skip: !hasGit() }, async () => {
  // The run's working tree is a checkout of the pinned repository (ADR-0121): a git work tree at the pinned commit,
  // with the factory's delivery files alongside it in the run directory (the backend writes them there).
  const dir = mkdtempSync(join(tmpdir(), "factory-checkout-"));
  git(dir, ["init", "-q"]);
  writeFileSync(join(dir, "README.md"), "hello\n", "utf8");
  git(dir, ["add", "-A"]);
  git(dir, ["-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "pinned"]);
  const pinned = git(dir, ["rev-parse", "HEAD"]);
  writeDeliveryFiles(dir);

  const exporter = new GitExporter();
  // A run that changed no code exports nothing, even with a checkout and the delivery files present.
  assert.equal(await exporter.export(dir), undefined, "a no-change run must not export a bundle");

  // The agent's edit is exported as the checkout's diff: the bundle's tree carries the change and none of the
  // delivery files, and its history is rooted at the pinned commit (so a candidate commit can be published against it).
  writeFileSync(join(dir, "NOTES.md"), "the implemented change\n", "utf8");
  const bundle = await exporter.export(dir);
  assert.ok(bundle, "the exporter returned a bundle");
  assert.ok(existsSync(bundle!.path), "the bundle exists on disk");

  const files = git(dir, ["ls-tree", "-r", "--name-only", "HEAD"]).split("\n");
  assert.ok(files.includes("NOTES.md"), `the export must contain the run's change; tree = ${JSON.stringify(files)}`);
  assert.ok(files.includes("README.md"), `the export must contain the pinned tree; tree = ${JSON.stringify(files)}`);
  for (const delivery of DELIVERY_FILES) {
    assert.ok(!files.includes(delivery), `the export must not contain the delivery file ${delivery}; tree = ${JSON.stringify(files)}`);
  }
  assert.equal(git(dir, ["rev-parse", "HEAD^"]), pinned, "the export must be rooted at the pinned commit");
});

test("AC-C6-4: an agent that commits its change still exports the item's candidate commit (the diff from the pinned base)", { skip: !hasGit() }, async () => {
  // The run's working tree is a checkout of the pinned repository at the pinned commit, with the factory's delivery
  // files alongside it in the run directory.
  const dir = mkdtempSync(join(tmpdir(), "factory-committed-"));
  git(dir, ["init", "-q"]);
  writeFileSync(join(dir, "README.md"), "hello\n", "utf8");
  git(dir, ["add", "-A"]);
  git(dir, ["-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "pinned"]);
  const pinned = git(dir, ["rev-parse", "HEAD"]);
  writeDeliveryFiles(dir);
  // The runner installs the factory's excludes on the checkout before the agent runs, so the agent's own commit can
  // never include the factory's delivery files (ADR-0122 §2).
  installFactoryExcludes(dir);

  // The agent commits its change the normal way (`git add -A && git commit`), exactly as the implementing run did
  // live: the change is now in a commit on top of the pinned base, not in the working tree.
  writeFileSync(join(dir, "NOTES.md"), "the implemented change\n", "utf8");
  git(dir, ["add", "-A"]);
  git(dir, ["-c", "user.email=dev@example.com", "-c", "user.name=dev", "commit", "-q", "-m", "Add GET /healthz"]);
  const agentCommit = git(dir, ["rev-parse", "HEAD"]);
  assert.notEqual(agentCommit, pinned, "the agent made a new commit");

  // The base-aware exporter still exports the agent's commit — the bug was that a committed change was invisible
  // (`git status` was clean, so no bundle was produced and the item got no candidate commit).
  const bundle = await new GitExporter("export.bundle", pinned).export(dir);
  assert.ok(bundle, "an agent that committed its change must still export a bundle");
  assert.ok(existsSync(bundle!.path), "the bundle exists on disk");

  const files = git(dir, ["ls-tree", "-r", "--name-only", "HEAD"]).split("\n");
  assert.ok(files.includes("NOTES.md"), `the export must contain the agent's committed change; tree = ${JSON.stringify(files)}`);
  assert.ok(files.includes("README.md"), `the export must contain the pinned tree; tree = ${JSON.stringify(files)}`);
  for (const delivery of DELIVERY_FILES) {
    assert.ok(!files.includes(delivery), `the export must not contain the delivery file ${delivery}; tree = ${JSON.stringify(files)}`);
  }
  assert.equal(git(dir, ["rev-parse", "HEAD^"]), pinned, "the export must be rooted at the pinned base");

  // A run that made no change still exports nothing, even with the base known.
  const clean = mkdtempSync(join(tmpdir(), "factory-committed-clean-"));
  git(clean, ["init", "-q"]);
  writeFileSync(join(clean, "README.md"), "hello\n", "utf8");
  git(clean, ["add", "-A"]);
  git(clean, ["-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "pinned"]);
  const cleanBase = git(clean, ["rev-parse", "HEAD"]);
  writeDeliveryFiles(clean);
  installFactoryExcludes(clean);
  assert.equal(await new GitExporter("export.bundle", cleanBase).export(clean), undefined, "a no-change run must not export a bundle");
});
