import type { DiscussionIn, DiscussionOut } from "./discussion.ts";
import { readMessages } from "./discussion.ts";
import { factoryRequest, type Transport } from "./transport.mjs";

/** The runtime listener's discussion routes (ADR-0187 Resolved question 7). */
export const TURNS_PATH = "/discussion/turns";
export const DISCUSSION_EVENTS_PATH = "/discussion/events";

/**
 * Where a discussion host gets its turns and sends its protocol messages: one abstraction, two adapters — stdio under
 * bwrap (the control plane holds the process's pipes) and HTTP in a pod (the pod pulls its turns from the runtime
 * listener and pushes its answer there; egress only).
 */
export interface TurnChannel {
  messages: AsyncIterable<DiscussionIn>;
  send(m: DiscussionOut): void;
  /** Deliver every message sent so far. */
  flush(): Promise<void>;
}

/** The stdio adapter: newline-delimited JSON on stdin/stdout. */
export function stdioTurns(input: AsyncIterable<string | Buffer>, write: (line: string) => void): TurnChannel {
  return {
    messages: readMessages(input),
    send: (m) => write(`${JSON.stringify(m)}\n`),
    flush: async () => {},
  };
}

export interface HttpTurnsOptions {
  /** How long the factory may be unreachable (a control-plane restart) before the host gives up. */
  giveUpMs?: number;
  /**
   * Once the factory has answered this host, a 401 means its token was revoked (the session closed) rather than not yet
   * re-adopted after a restart: it is retried only this long (default 60 s), not giveUpMs.
   */
  unauthorizedMs?: number;
  retryDelayMs?: number;
  flushMs?: number;
}

interface Answer {
  status: number;
  body: string;
}

/**
 * The HTTP adapter. Turns are long-polled with `after=<last seq>`: asking again after a lost answer returns the same line,
 * so a turn is neither lost nor run twice. Messages are posted in sequence-numbered batches, idempotent on retry. A
 * `410` ends the channel (the session closed); an unreachable or refusing factory is retried for `giveUpMs`.
 */
export class HttpTurns implements TurnChannel {
  readonly messages: AsyncIterable<DiscussionIn>;
  private readonly transport: Transport;
  private readonly token: string;
  private readonly giveUpMs: number;
  private readonly unauthorizedMs: number;
  private answered = false;
  private readonly retryDelayMs: number;
  private readonly flushMs: number;
  private seq = 0;
  private pending: { seq: number; m: DiscussionOut }[] = [];
  private chain: Promise<void> = Promise.resolve();
  private timer: ReturnType<typeof setTimeout> | undefined;

  constructor(transport: Transport, token: string, options: HttpTurnsOptions = {}) {
    this.transport = transport;
    this.token = token;
    this.giveUpMs = options.giveUpMs ?? 120_000;
    this.unauthorizedMs = options.unauthorizedMs ?? 60_000;
    this.retryDelayMs = options.retryDelayMs ?? 1_000;
    this.flushMs = options.flushMs ?? 50;
    this.messages = this.poll();
  }

  send(m: DiscussionOut): void {
    this.pending.push({ seq: ++this.seq, m });
    // The end of a turn, readiness and failures go out at once; streamed text is batched briefly.
    if (m.type !== "event") {
      void this.flush().catch(() => {});
      return;
    }
    if (!this.timer) this.timer = setTimeout(() => void this.flush().catch(() => {}), this.flushMs);
  }

  flush(): Promise<void> {
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = undefined;
    }
    this.chain = this.chain.catch(() => {}).then(async () => {
      while (this.pending.length > 0) {
        const batch = this.pending.slice(0, 100);
        const body = JSON.stringify({ from: batch[0]!.seq, messages: batch.map((p) => p.m) });
        const answer = await this.retrying(() => this.request("POST", DISCUSSION_EVENTS_PATH, body), (a) => a.status === 204);
        if (answer.status === 410) {
          this.pending = [];
          return;
        }
        this.pending = this.pending.slice(batch.length);
      }
    });
    return this.chain;
  }

  private async *poll(): AsyncIterable<DiscussionIn> {
    let after = 0;
    for (;;) {
      const answer = await this.retrying(() => this.request("GET", `${TURNS_PATH}?after=${after}`), (a) => a.status === 200 || a.status === 204);
      if (answer.status === 410 || (answer.status !== 200 && answer.status !== 204)) return;
      if (answer.status === 204) continue;
      const line = JSON.parse(answer.body) as { seq: number; message: DiscussionIn };
      after = line.seq;
      yield line.message;
      if (line.message.type === "close") return;
    }
  }

  /** Retry until ok, a 410, or the factory stayed unreachable for giveUpMs. */
  private async retrying(call: () => Promise<Answer>, ok: (a: Answer) => boolean): Promise<Answer> {
    const start = Date.now();
    let firstUnauthorized = 0;
    for (;;) {
      let answer: Answer;
      try {
        answer = await call();
      } catch {
        answer = { status: 0, body: "" };
      }
      if (ok(answer)) {
        this.answered = true;
        return answer;
      }
      if (answer.status === 410) return answer;
      if (answer.status === 401 && this.answered) {
        firstUnauthorized ||= Date.now();
        if (Date.now() - firstUnauthorized > this.unauthorizedMs) return answer;
      }
      if (Date.now() - start > this.giveUpMs) return answer;
      await new Promise((resolve) => setTimeout(resolve, this.retryDelayMs));
    }
  }

  private request(method: string, path: string, body?: string): Promise<Answer> {
    return new Promise((resolve, reject) => {
      const req = factoryRequest(
        this.transport,
        {
          path,
          method,
          headers: {
            authorization: `Bearer ${this.token}`,
            ...(body !== undefined ? { "content-type": "application/json", "content-length": Buffer.byteLength(body) } : {}),
          },
          timeout: 60_000,
        },
        (res) => {
          let text = "";
          res.setEncoding("utf8");
          res.on("data", (chunk: string) => (text += chunk));
          res.on("end", () => resolve({ status: res.statusCode ?? 0, body: text }));
        },
      );
      req.on("timeout", () => req.destroy(new Error("the factory did not answer in time")));
      req.on("error", reject);
      req.end(body);
    });
  }
}
