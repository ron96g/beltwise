import { readFileSync } from "node:fs";

import type { Export } from "../session/port.ts";
import type { Exporter } from "./port.ts";
import { factoryRequest, type Transport } from "./transport.mjs";

/** The runtime listener's export route (ADR-0187 §4). */
export const EXPORT_PATH = "/export";

/**
 * HttpExporter uploads the run's export to the control plane over the runner's transport (a runner pod has no shared
 * filesystem with the factory, ADR-0187 §4). It wraps the bundle producer (the GitExporter): nothing to export uploads
 * nothing; otherwise the bundle is POSTed with the run-scoped token. The upload is idempotent on the factory's side, so
 * a failed attempt is retried; a failure that persists throws, so the run fails visibly rather than losing its code.
 */
export class HttpExporter implements Exporter {
  private readonly bundle: Exporter;
  private readonly transport: Transport;
  private readonly token: string;
  private readonly attempts: number;
  private readonly retryForMs: number;
  /** Whether this run's export was uploaded (the result then states it, so the factory orders export → result). */
  uploaded = false;

  /** retryForMs: how long an unreachable or refusing factory (a control-plane restart) is retried. */
  constructor(bundle: Exporter, transport: Transport, token: string, attempts = 3, retryForMs = 120_000) {
    this.retryForMs = retryForMs;
    this.bundle = bundle;
    this.transport = transport;
    this.token = token;
    this.attempts = attempts;
  }

  async export(directory: string): Promise<Export | undefined> {
    const produced = await this.bundle.export(directory);
    if (!produced) return undefined;
    const body = readFileSync(produced.path);
    let last: Error | undefined;
    const deadline = Date.now() + this.retryForMs;
    for (let i = 0; i < this.attempts || Date.now() < deadline; i++) {
      try {
        await this.upload(body);
        this.uploaded = true;
        return produced;
      } catch (e) {
        last = e as Error;
        if ((e as { permanent?: boolean }).permanent) break;
        await new Promise((resolve) => setTimeout(resolve, 1_000));
      }
    }
    throw new Error(`the export upload failed: ${last?.message ?? "unknown error"}`);
  }

  private upload(body: Buffer): Promise<void> {
    return new Promise((resolve, reject) => {
      const req = factoryRequest(
        this.transport,
        {
          path: EXPORT_PATH,
          method: "POST",
          headers: { authorization: `Bearer ${this.token}`, "content-type": "application/x-git-bundle", "content-length": body.length },
          timeout: 120_000,
        },
        (res) => {
          let text = "";
          res.setEncoding("utf8");
          res.on("data", (chunk: string) => (text += chunk));
          res.on("end", () => {
            // 201 stored, 200 the same export again (idempotent).
            if (res.statusCode === 200 || res.statusCode === 201) return resolve();
            const err = new Error(`the factory answered ${res.statusCode}: ${text.trim().slice(0, 200)}`);
            // A conflict or a refusal does not get better by retrying.
            // 401: a restarted factory has not re-adopted the token yet — retried like a 5xx.
            reject(Object.assign(err, { permanent: res.statusCode !== undefined && res.statusCode < 500 && res.statusCode !== 401 }));
          });
        },
      );
      req.on("timeout", () => req.destroy(new Error("the factory did not answer in time")));
      req.on("error", reject);
      req.end(body);
    });
  }
}
