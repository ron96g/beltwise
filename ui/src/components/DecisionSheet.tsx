"use client";

// The DecisionSheet is the DecisionsView in answer mode (ADR-0139 §1): one visual language for reading and answering
// a decision sheet. The artifact that carries the sheet supplies a type-specific body per decision when one is
// registered (e.g. a retrospective's action items, ADR-0196) — the same card as the artifact's own view.

import type { ClarificationSummary } from "../lib/api";
import { parseJSON } from "../lib/artifact-view";
import { sheetArtifact } from "../lib/decisions-state";
import { DecisionsView } from "./DecisionsView";
import { decisionDetail } from "./artifacts";
import { useItemDetail } from "./artifacts/context";

export function DecisionSheet({ clarification }: { clarification: ClarificationSummary }) {
  const detail = useItemDetail();
  const artifact = detail ? sheetArtifact(detail.artifacts ?? [], clarification) : undefined;
  const Body = artifact ? decisionDetail(artifact.type) : undefined;
  const value = artifact ? parseJSON(artifact.content) : undefined;
  return (
    <DecisionsView
      decisions={clarification.decisions ?? []}
      clarification={clarification}
      stage={clarification.stage}
      detail={Body ? (id) => <Body value={value} id={id} /> : undefined}
    />
  );
}
