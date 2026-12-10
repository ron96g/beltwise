"use client";

// The item's artifact types (format, description, JSON Schema) for the renderers (ADR-0137 §2), provided once by the
// item view so every place that shows an artifact (phase, stage drawer, run inspector, action panel) renders alike.

import { createContext, useContext } from "react";

import type { ArtifactTypeSummary, ItemDetail } from "../../lib/api";

export const ArtifactTypesContext = createContext<Record<string, ArtifactTypeSummary>>({});

export function useArtifactType(name: string): ArtifactTypeSummary | undefined {
  return useContext(ArtifactTypesContext)[name];
}

/** The item the artifacts belong to, for renderers that show its state (a plan's answered decisions, ADR-0139). */
export const ItemDetailContext = createContext<ItemDetail | undefined>(undefined);

export function useItemDetail(): ItemDetail | undefined {
  return useContext(ItemDetailContext);
}
