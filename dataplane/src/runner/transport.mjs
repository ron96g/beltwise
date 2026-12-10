// The runner's one transport to the factory (ADR-0187 §9): the bwrap sandbox reaches the runtime surface over the
// control unix socket it mounts (FACTORY_SOCKET); a runner pod reaches it over TCP at FACTORY_RUNTIME_URL, verifying the
// listener with the CA at FACTORY_RUNTIME_CA. Every caller (the model shim, the MCP shim, the output ledger, the
// workspace fetch and the export upload) goes through it, so the two adapters are the only place that differs.
import { readFileSync } from "node:fs";
import http from "node:http";
import https from "node:https";

/** The transport the environment selects: the runtime URL when set, else the control socket. */
export function transportFromEnv(env = process.env) {
  if (env.FACTORY_RUNTIME_URL) {
    return {
      kind: "url",
      url: env.FACTORY_RUNTIME_URL,
      ca: env.FACTORY_RUNTIME_CA ? readFileSync(env.FACTORY_RUNTIME_CA) : undefined,
      caPath: env.FACTORY_RUNTIME_CA || undefined,
    };
  }
  return { kind: "socket", socketPath: env.FACTORY_SOCKET || "/run/control.sock" };
}

/** The environment that selects the same transport in a child process (the stdio MCP shim). */
export function transportEnv(t) {
  if (t.kind === "url") return { FACTORY_RUNTIME_URL: t.url, ...(t.caPath ? { FACTORY_RUNTIME_CA: t.caPath } : {}) };
  return { FACTORY_SOCKET: t.socketPath };
}

/** Start a request to the factory at `options.path`; the callback gets the response (node's http/https request). */
export function factoryRequest(t, options, callback) {
  if (t.kind === "socket") return http.request({ ...options, socketPath: t.socketPath }, callback);
  const url = new URL(options.path, t.url);
  const client = url.protocol === "https:" ? https : http;
  return client.request(
    { ...options, protocol: url.protocol, hostname: url.hostname, port: url.port, path: url.pathname + url.search, ca: t.ca },
    callback,
  );
}
