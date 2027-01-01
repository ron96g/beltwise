// Server-side reads of the control-plane UI API (ADR-0220 §1): the same projections as lib/api.ts, but each request
// carries the signed-in user's session token as the bearer credential the control plane verifies. Used only by server
// components (pages); client components read through the same-origin proxy instead.

import { redirect } from "next/navigation";

import {
  ApiError,
  UI_API_BASE,
  type BrowsableKind,
  type ItemDetail,
  type ItemSummary,
  type NewItemOptions,
  type ResourceDoc,
  type Transcript,
} from "../api";
import { serverAuthHeaders } from "./auth";

async function errorMessage(res: Response, fallback: string): Promise<string> {
  try {
    const text = (await res.text()).trim();
    if (!text) return fallback;
    try {
      const parsed = JSON.parse(text) as { error?: unknown; message?: unknown };
      const named = typeof parsed.error === "string" ? parsed.error : typeof parsed.message === "string" ? parsed.message : "";
      if (named) return named;
    } catch {
      // Not JSON: the text itself is the message.
    }
    return text.length > 300 ? `${text.slice(0, 300)}…` : text;
  } catch {
    return fallback;
  }
}

async function getJSON<T>(path: string, base: string = UI_API_BASE): Promise<T> {
  const res = await fetch(`${base}${path}`, { cache: "no-store", headers: await serverAuthHeaders() });
  if (res.status === 401) {
    // An expired or cleared session on a console page returns to the sign-in page (ADR-0220 §1).
    redirect("/login");
  }
  if (!res.ok) {
    throw new ApiError(res.status, await errorMessage(res, `GET ${path} -> ${res.status}`));
  }
  return (await res.json()) as T;
}

export function getItems(base: string = UI_API_BASE): Promise<ItemSummary[]> {
  return getJSON<ItemSummary[]>("/api/v1/workitems", base);
}

export function getItem(name: string, base: string = UI_API_BASE): Promise<ItemDetail> {
  return getJSON<ItemDetail>(`/api/v1/workitems/${encodeURIComponent(name)}`, base);
}

export function getTranscript(run: string, base: string = UI_API_BASE): Promise<Transcript> {
  return getJSON<Transcript>(`/api/v1/transcripts/${encodeURIComponent(run)}`, base);
}

export function getBrowsableKinds(base: string = UI_API_BASE): Promise<BrowsableKind[]> {
  return getJSON<BrowsableKind[]>("/api/v1/resources", base);
}

export function getResources(plural: string, base: string = UI_API_BASE): Promise<ResourceDoc[]> {
  return getJSON<ResourceDoc[]>(`/api/v1/resources/${encodeURIComponent(plural)}`, base);
}

export function getResource(plural: string, name: string, base: string = UI_API_BASE): Promise<ResourceDoc> {
  return getJSON<ResourceDoc>(`/api/v1/resources/${encodeURIComponent(plural)}/${encodeURIComponent(name)}`, base);
}

export function getNewItemOptions(base: string = UI_API_BASE): Promise<NewItemOptions> {
  return getJSON<NewItemOptions>("/api/v1/new-item-options", base);
}
