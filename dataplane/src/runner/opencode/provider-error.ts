/**
 * Classify an upstream model-call failure so the host can end a run deterministically instead of looping (ADR-0125,
 * ADR-0201).
 *
 * The factory's model proxy is the only model endpoint the runtime reaches, and it answers a provider failure with its
 * own 502 whose body carries the **provider's** status and message (`{"error":{"status":402,"message":"..."}}`).
 * OpenCode surfaces that body on the error (`error.response.body`), so the host tells apart:
 *
 * - a **transient** failure — a provider blip (408/425/5xx, or a 429 whose `Retry-After` is short or absent) — retried
 *   in the pod a bounded number of times (ADR-0201);
 * - a **terminal** failure — 401/402/403, a 429 whose `Retry-After` is long (quota/credits exhausted), or anything
 *   unclassifiable — fails the run at once with the provider's message, so the item stops and a human can act.
 *
 * Kept pure and separate from the SDK host so it is testable without OpenCode.
 */

/** The shape OpenCode exposes on a failed model call (`SessionError.Error`). */
export interface ProviderErrorLike {
  message?: string;
  /** The HTTP status the runtime saw — the proxy's 502 when the provider was reached through it. */
  status?: number;
  /** The raw response body, where the proxy carries the provider's own status and message. */
  response?: { body?: string };
  /** How long the provider asked to wait before retrying, when it said so. */
  retryAfterMs?: number;
}

export interface ProviderFailure {
  /** The clearest message available: the provider's own, never a factory secret. */
  message: string;
  /** True for a provider blip that may succeed on a bounded in-pod retry; false for a terminal failure. */
  transient: boolean;
  /** The provider's requested wait, when it supplied one. */
  retryAfterMs?: number;
  /** A provider failure is an infrastructure stop (ADR-0178 §1): retry the same attempt, never an agent attempt. */
  failureClass: "infrastructure";
  /** The provider's HTTP status, when recognized. */
  status?: number;
}

/**
 * A 429 whose `Retry-After` is longer than this is not a momentary rate limit but a quota/credits exhaustion
 * (ADR-0201): it will not succeed on a short retry, so the run stops rather than retrying. A minute cleanly separates
 * a rate limit from a quota reset, which can be hours or days.
 */
export const RETRY_AFTER_TRANSIENT_MAX_MS = 60_000;

/** The JSON body the model proxy writes for a provider error (`{"error":{"status":402,"message":"..."}}`). */
interface ErrorBody {
  status?: number;
  message?: string;
}

/** Parse the proxy's structured error body, or undefined when it is not that shape. */
function parseErrorBody(body: string | undefined): ErrorBody | undefined {
  if (!body) return undefined;
  try {
    const parsed = JSON.parse(body) as { error?: { status?: unknown; message?: unknown } };
    const error = parsed?.error;
    if (!error || typeof error !== "object") return undefined;
    const status = typeof error.status === "number" ? error.status : undefined;
    const message = typeof error.message === "string" ? error.message : undefined;
    return status === undefined && message === undefined ? undefined : { status, message };
  } catch {
    return undefined;
  }
}

/** The first 3-digit HTTP status named in free text (e.g. "model provider ... returned 402: ..."). */
function statusFromText(text: string | undefined): number | undefined {
  if (!text) return undefined;
  const match = /(?:^|\D)([45]\d\d)(?:\D|$)/.exec(text);
  return match ? Number(match[1]) : undefined;
}

/**
 * Whether a failure is transient: a provider blip that a bounded retry may absorb (ADR-0201). Anything else —
 * including a 429 the provider asked to wait a long time for, and an unclassifiable failure — is terminal: stopping
 * loudly is better than looping or waiting on an exhausted quota.
 */
function isTransient(status: number | undefined, retryAfterMs: number | undefined): boolean {
  if (status === 408 || status === 425) return true;
  if (status === 429) return retryAfterMs === undefined || retryAfterMs <= RETRY_AFTER_TRANSIENT_MAX_MS;
  return status !== undefined && status >= 500 && status <= 599;
}

/** Classify a failed model call into a terminal failure or a transient blip to retry in the pod (ADR-0201). */
export function classifyProviderError(error: ProviderErrorLike): ProviderFailure {
  const body = parseErrorBody(error.response?.body);
  const status = body?.status ?? error.status ?? statusFromText(error.message) ?? statusFromText(error.response?.body);
  const message =
    (body?.message ?? error.response?.body?.trim() ?? error.message ?? "").trim() || "the model provider call failed";
  return {
    message,
    transient: isTransient(status, error.retryAfterMs),
    retryAfterMs: error.retryAfterMs,
    failureClass: "infrastructure",
    status,
  };
}
