// The chat session client (ADR-0107 §2). The chat route asks the control plane for a scoped token before it calls the
// model proxy, so usage, budgets and the factory's observed record stay authoritative (rule 14). The UI never reads a
// provider key (rule 17).

/** A scoped chat session issued by the control plane. */
export interface ChatSession {
  /** The scoped token the proxy verifies (sent as the bearer credential). */
  token: string;
  /** The model (tier) the session requests from the proxy. */
  model: string;
  /** The proxy base URL the control plane advertises. */
  proxyBaseUrl: string;
  /** Rivet's persona from `Agent/rivet` (ADR-0142 §1); empty when the CR is not applied. */
  agent?: string;
  prompt?: string;
  tier?: string;
}

/** The control-plane UI API's base URL; read at call time so tests can point it at a stub. */
export function uiApiBase(): string {
  return process.env.FACTORY_UI_API ?? "http://127.0.0.1:8083";
}

/**
 * createChatSession obtains a scoped chat token from the control plane. It is the only call the chat makes to obtain
 * model access; a provider key is never involved.
 */
export async function createChatSession(base: string = uiApiBase(), name = ""): Promise<ChatSession> {
  const { serverAuthHeaders } = await import("./server/auth");
  const res = await fetch(`${base}/api/v1/chat/sessions`, {
    method: "POST",
    headers: { "content-type": "application/json", ...(await serverAuthHeaders()) },
    body: JSON.stringify({ name }),
    cache: "no-store",
  });
  if (!res.ok) {
    throw new Error(`POST /api/v1/chat/sessions -> ${res.status}`);
  }
  return (await res.json()) as ChatSession;
}
