// The chat model helper (ADR-0107 §2). It builds an OpenAI-compatible client pointed at the factory's model proxy, so
// the proxy stays the only model path and the UI never holds a provider key (AGENTS.md rule 17). Pure — env in — so it
// is unit-testable without a browser or a network.

import { createOpenAICompatible } from "@ai-sdk/openai-compatible";

/** The factory model proxy's base URL; the chat route reaches the model only through it. */
export const DEFAULT_MODEL_PROXY = "http://127.0.0.1:8082";

/** The model tier a chat requests by default (a tier, never a vendor or model name; rule 17). */
export const DEFAULT_CHAT_MODEL = "tier:fast";

/** The environment shape the config reads (a structural subset of process.env, so tests pass a plain object). */
export type Env = Record<string, string | undefined>;

/** The scoped chat token the control plane issues; it replaces the apiKey the proxy verifies. */
export interface ChatModelConfig {
  /** The proxy base URL the OpenAI-compatible client posts to. */
  baseURL: string;
  /** The model (tier) the chat requests from the proxy. */
  model: string;
}

/** The part of a chat session the model config uses (so it does not depend on the session client). */
export interface ChatSessionInfo {
  model?: string;
  proxyBaseUrl?: string;
}

/**
 * chatModelConfig resolves the proxy base URL and the chat model. `FACTORY_MODEL_PROXY` (the operator override) wins
 * for the base URL, then the control-plane-issued session, then the loopback default; the session's model wins over the
 * `FACTORY_CHAT_MODEL` env default.
 */
export function chatModelConfig(env: Env = process.env, session?: ChatSessionInfo): ChatModelConfig {
  return {
    baseURL: env.FACTORY_MODEL_PROXY?.trim() || session?.proxyBaseUrl?.trim() || DEFAULT_MODEL_PROXY,
    model: session?.model?.trim() || env.FACTORY_CHAT_MODEL?.trim() || DEFAULT_CHAT_MODEL,
  };
}

/**
 * buildChatModel builds an OpenAI-compatible language model for the factory proxy, authenticated with the scoped chat
 * token. The proxy verifies the token and records the observed call (rule 14); the token is the only credential here.
 */
export function buildChatModel(config: ChatModelConfig, token: string) {
  const provider = createOpenAICompatible({
    name: "factory",
    baseURL: config.baseURL,
    apiKey: token,
  });
  return provider(config.model);
}
