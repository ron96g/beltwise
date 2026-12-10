import { request, type ClientRequest, type IncomingMessage, type RequestOptions } from "node:http";

import { factoryRequest, type Transport } from "../transport.mjs";

/**
 * What the factory recorded of a run's declared outputs (ADR-0176 §2). The factory is the authority (rule 19): `finish`
 * asks it instead of trusting the agent's own account of what it published.
 */
export interface OutputStatus {
  declared: string[];
  recorded: string[];
  missing: string[];
}

/** The narrow port `finish` depends on: which of the run's declared outputs the factory has recorded. */
export interface OutputLedger {
  status(): Promise<OutputStatus>;
}

/** The control plane's route on the services listener (socket or loopback), authorized by the run-scoped token. */
export const OUTPUTS_PATH = "/run/outputs";

/**
 * An OutputLedger over HTTP: the runner's transport (the control socket or the runtime listener, ADR-0187 §9), a unix
 * socket, or a base URL (tests, non-sandbox callers).
 */
export function httpOutputLedger(target: { socketPath: string } | { baseUrl: string } | { transport: Transport }, token: string): OutputLedger {
  return {
    status: () =>
      new Promise((resolve, reject) => {
        const url = "baseUrl" in target ? new URL(OUTPUTS_PATH, target.baseUrl) : undefined;
        const send = (options: RequestOptions & { path: string }, cb: (res: IncomingMessage) => void): ClientRequest =>
          "transport" in target ? factoryRequest(target.transport, options, cb) : request(options, cb);
        const req = send(
          {
            ...(url ? { host: url.hostname, port: url.port, protocol: url.protocol } : "socketPath" in target ? { socketPath: target.socketPath } : {}),
            path: OUTPUTS_PATH,
            method: "GET",
            agent: false,
            headers: { authorization: `Bearer ${token}`, accept: "application/json" },
            timeout: 30_000,
          },
          (res) => {
            let body = "";
            res.setEncoding("utf8");
            res.on("data", (chunk) => (body += chunk));
            res.on("end", () => {
              if (res.statusCode !== 200) return reject(new Error(`the factory answered ${res.statusCode}: ${body.trim().slice(0, 200)}`));
              try {
                const parsed = JSON.parse(body) as Partial<OutputStatus>;
                resolve({ declared: parsed.declared ?? [], recorded: parsed.recorded ?? [], missing: parsed.missing ?? [] });
              } catch (e) {
                reject(e as Error);
              }
            });
          },
        );
        req.on("timeout", () => req.destroy(new Error("the factory did not answer in time")));
        req.on("error", reject);
        req.end();
      }),
  };
}
