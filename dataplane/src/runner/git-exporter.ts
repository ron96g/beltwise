import { execFileSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";

import type { Export } from "../session/port.ts";
import type { Exporter } from "./port.ts";

/**
 * GitExporter produces the run's export as a git bundle (ADR-0080 §13). When the run has a working tree — the writable
 * checkout of the pinned repository the backend prepared as the session directory (ADR-0121) — the export is **that
 * checkout's change relative to the pinned base commit** (ADR-0122 §2): the agent's own commits plus any uncommitted
 * change, rooted at the pinned commit, so the control plane ingests a candidate commit whose parent is the item's code
 * state. An agent that commits its change (the normal case) therefore still exports it. When the run has no checkout
 * (no pinned code) it falls back to a repository initialized in the session directory.
 *
 * The factory's own delivery files (the job pieces the backend writes and the config the runner materializes) are never
 * the run's code, so they are excluded via `.git/info/exclude` (never committed). When `HEAD` is at the base and the
 * tree is clean — or git is unavailable — it returns `undefined` and the control plane records no exportRef.
 */
export class GitExporter implements Exporter {
  /** The bundle file name the backend expects inside the run directory (mounted at /session). */
  readonly bundleName: string;
  /**
   * The commit the run's checkout started at (the backend's pinned `seed.Commit`), so the export is the change
   * **relative to it** (ADR-0122 §2) rather than only the uncommitted working-tree change. Empty for a run with no
   * pinned code state (no checkout), where the export falls back to the session's own repository.
   */
  private readonly baseCommit?: string;

  constructor(bundleName = "export.bundle", baseCommit?: string) {
    this.bundleName = bundleName;
    this.baseCommit = baseCommit;
  }

  async export(directory: string): Promise<Export | undefined> {
    try {
      mkdirSync(directory, { recursive: true });
      // A run with a pinned code state already has a checkout (`.git`); a run without one gets a repository so a run
      // that wrote files in the session still exports them.
      if (!existsSync(join(directory, ".git"))) this.git(directory, ["init", "-q"]);
      installFactoryExcludes(directory);
      // Fold any uncommitted change the agent left into a commit, on top of the commits it made itself, so `HEAD` is
      // the run's full change (ADR-0122 §2).
      this.git(directory, ["add", "-A"]);
      const dirty = this.git(directory, ["status", "--porcelain"]).trim() !== "";
      if (dirty) this.commit(directory);
      // Nothing to export when `HEAD` is the base and the tree is clean (an empty diff is not an export).
      if (!this.hasChange(directory, dirty)) return undefined;
      const bundle = join(directory, this.bundleName);
      this.git(directory, ["bundle", "create", bundle, "HEAD"]);
      return { path: bundle, ref: "HEAD" };
    } catch {
      // The export is best-effort: a run with no git, or no changes, still succeeded.
      return undefined;
    }
  }

  /**
   * Whether the checkout has a change to export. With a pinned base, that is "`HEAD` is ahead of the base" — the agent
   * committed its change, or we just committed its uncommitted change on top of the base. Without a base (a run with no
   * pinned code) it is whether we just committed a change in the session's own repository.
   */
  private hasChange(directory: string, dirty: boolean): boolean {
    if (!this.baseCommit) return dirty;
    try {
      return this.git(directory, ["rev-parse", "HEAD"]).trim() !== this.baseCommit;
    } catch {
      // No `HEAD` yet (an unborn branch): nothing to export.
      return false;
    }
  }

  private commit(directory: string): void {
    this.git(directory, [
      "-c",
      "user.email=factory@ai-dlc.io",
      "-c",
      "user.name=software-factory",
      "commit",
      "-q",
      "-m",
      "software factory run",
    ]);
  }

  private git(directory: string, args: string[]): string {
    return execFileSync("git", args, { cwd: directory, encoding: "utf8", stdio: ["ignore", "pipe", "pipe"] });
  }
}

/**
 * Installs the factory's delivery-file excludes on a run's checkout, so neither the agent's own commits nor the
 * exporter's can include them (ADR-0122 §2). Idempotent (marked so a repo's own excludes survive); a no-op when the
 * directory is not a git checkout. The runner calls it **before** the agent runs, so an agent that stages everything
 * (`git add -A`) still cannot commit the factory's delivery files.
 */
export function installFactoryExcludes(directory: string): void {
  if (!existsSync(join(directory, ".git"))) return;
  const info = join(directory, ".git", "info");
  mkdirSync(info, { recursive: true });
  const path = join(info, "exclude");
  let existing = "";
  try {
    existing = readFileSync(path, "utf8");
  } catch {
    /* no exclude file yet */
  }
  if (existing.includes(FACTORY_EXCLUDE_MARKER)) return;
  const separator = existing === "" || existing.endsWith("\n") ? "" : "\n";
  writeFileSync(path, `${existing}${separator}${FACTORY_EXCLUDES}`);
}

/** Marks the factory's block in `.git/info/exclude`, so re-installing never appends it twice. */
const FACTORY_EXCLUDE_MARKER = "# software-factory delivery files";

/**
 * The factory's delivery files, never committed into the run's export: the job pieces the backend writes (agent,
 * skills, inputs, outputs, profile, the run's `pid`) and the config/state the runner materializes (`.opencode`,
 * `.opencode-state`, `.factory`). Anchored to the run directory's root. A run that writes no code stages nothing and
 * exports nothing.
 */
const FACTORY_EXCLUDES = [
  FACTORY_EXCLUDE_MARKER,
  "/agent.json",
  "/subagents.json",
  "/skills.json",
  "/inputs.json",
  "/outputs.json",
  "/outcomes.json",
  "/repositories.json",
  "/profile.json",
  "/result.json",
  "/events.jsonl",
  "/export.bundle",
  "/pid",
  "/.opencode/",
  "/.opencode-state/",
  "/.factory/",
].join("\n") + "\n";
