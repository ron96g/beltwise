import type { ClientRequest, IncomingMessage, RequestOptions } from "node:http";

export type Transport =
  | { kind: "socket"; socketPath: string }
  | { kind: "url"; url: string; ca?: Buffer; caPath?: string };

export function transportFromEnv(env?: NodeJS.ProcessEnv): Transport;
export function transportEnv(t: Transport): Record<string, string>;
export function factoryRequest(
  t: Transport,
  options: RequestOptions & { path: string },
  callback?: (res: IncomingMessage) => void,
): ClientRequest;
