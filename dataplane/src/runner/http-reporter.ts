import type { RunResult, RuntimeEvent } from "../session/port.ts";
import { factoryRequest, type Transport } from "./transport.mjs";

/** The runtime listener's report routes (ADR-0187, Resolved question 10). */
export const EVENTS_PATH = "/run/events";
export const RESULT_PATH = "/run/result";

/** Bounds of one events batch, below the factory's per-batch bound. */
const MAX_BATCH_EVENTS = 50;
const MAX_BATCH_BYTES = 512 << 10;

export interface HttpReporterOptions {
  flushMs?: number;
  attempts?: number;
  /** How long an unreachable or refusing factory (a control-plane restart) is retried; default two minutes. */
  retryForMs?: number;
  /** Once the factory has accepted a post from this run, how long a 401 (a revoked token) is retried; default 60 s. */
  unauthorizedMs?: number;
  retryDelayMs?: number;
}

class HttpStatusError extends Error {
  readonly status: number;
  constructor(status: number, text: string) {
    super(`the factory answered ${status}: ${text.trim().slice(0, 200)}`);
    this.status = status;
  }
}

/**
 * HttpReporter sends a runner pod's reported events and its result to the factory over the runner's transport: a
 * runner pod shares no filesystem with the control plane (ADR-0187, Resolved question 10). Events are batched and
 * sent in sequence; the factory appends them by `seq`, so a retried batch is idempotent. The result is sent once, after
 * the events and after the export upload (it states whether it exported code; the factory refuses it until the export
 * is stored). What it sends is reported, untrusted data (rule 14, rule 19).
 */
export class HttpReporter {
  private readonly transport: Transport;
  private readonly token: string;
  private readonly flushMs: number;
  private readonly attempts: number;
  private readonly retryForMs: number;
  private readonly unauthorizedMs: number;
  private answered = false;
  private readonly retryDelayMs: number;
  private pending: RuntimeEvent[] = [];
  private chain: Promise<void> = Promise.resolve();
  private timer: ReturnType<typeof setTimeout> | undefined;

  constructor(transport: Transport, token: string, options: HttpReporterOptions = {}) {
    this.transport = transport;
    this.token = token;
    this.flushMs = options.flushMs ?? 1000;
    this.attempts = options.attempts ?? 5;
    this.retryForMs = options.retryForMs ?? 120_000;
    this.unauthorizedMs = options.unauthorizedMs ?? 60_000;
    this.retryDelayMs = options.retryDelayMs ?? 500;
  }

  /** Queue an event; it is sent with the next batch. */
  event(event: RuntimeEvent): Promise<void> {
    this.pending.push(event);
    if (this.pending.length >= MAX_BATCH_EVENTS) return this.flush();
    if (!this.timer) this.timer = setTimeout(() => void this.flush().catch(() => {}), this.flushMs);
    return Promise.resolve();
  }

  /** Send every queued event, in order. */
  flush(): Promise<void> {
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = undefined;
    }
    this.chain = this.chain.catch(() => {}).then(async () => {
      while (this.pending.length > 0) {
        const batch: RuntimeEvent[] = [];
        let bytes = 0;
        for (const e of this.pending) {
          const size = JSON.stringify(e).length;
          if (batch.length >= MAX_BATCH_EVENTS || (batch.length > 0 && bytes + size > MAX_BATCH_BYTES)) break;
          batch.push(e);
          bytes += size;
        }
        await this.send(EVENTS_PATH, JSON.stringify({ events: batch }), () => false);
        this.pending = this.pending.slice(batch.length);
      }
    });
    return this.chain;
  }

  /** Send the run's result once, after its events; `exported` says the run uploaded an export first. */
  async result(result: RunResult, exported: boolean): Promise<void> {
    await this.flush().catch(() => {});
    // 412: the factory has not stored the export yet — retry; it will.
    await this.send(RESULT_PATH, JSON.stringify({ export: exported ? "uploaded" : "none", result }), (status) => status === 412);
  }

  private async send(path: string, body: string, retryOn: (status: number) => boolean): Promise<void> {
    let last: Error | undefined;
    const deadline = Date.now() + this.retryForMs;
    let firstUnauthorized = 0;
    for (let i = 0; i < this.attempts || Date.now() < deadline; i++) {
      try {
        await this.post(path, body);
        this.answered = true;
        return;
      } catch (e) {
        last = e as Error;
        const status = (e as { status?: number }).status;
        // After the factory accepted this run once, a lasting 401 is a revoked token, not a restart: give up sooner.
        if (status === 401 && this.answered) {
          firstUnauthorized ||= Date.now();
          if (Date.now() - firstUnauthorized > this.unauthorizedMs) break;
        }
        // A refusal (4xx) does not get better by retrying, unless the caller says it will.
        // 401: a restarted factory has not re-adopted the token yet.
        if (status !== undefined && status < 500 && status !== 401 && !retryOn(status)) break;
        await new Promise((resolve) => setTimeout(resolve, this.retryDelayMs));
      }
    }
    throw new Error(`reporting to ${path} failed: ${last?.message ?? "unknown error"}`);
  }

  private post(path: string, body: string): Promise<void> {
    return new Promise((resolve, reject) => {
      const req = factoryRequest(
        this.transport,
        {
          path,
          method: "POST",
          headers: { authorization: `Bearer ${this.token}`, "content-type": "application/json", "content-length": Buffer.byteLength(body) },
          timeout: 60_000,
        },
        (res) => {
          let text = "";
          res.setEncoding("utf8");
          res.on("data", (chunk: string) => (text += chunk));
          res.on("end", () => {
            const status = res.statusCode ?? 0;
            if (status >= 200 && status < 300) return resolve();
            reject(new HttpStatusError(status, text));
          });
        },
      );
      req.on("timeout", () => req.destroy(new Error("the factory did not answer in time")));
      req.on("error", reject);
      req.end(body);
    });
  }
}
