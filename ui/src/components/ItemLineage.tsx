"use client";

// An item's lineage in its header: what it is based on (ADR-0168 §6, with the pinned commit), which item it follows up,
// its follow-ups, and the Create follow-up action (ADR-0221). The action writes through the same-origin seam; the
// control plane derives the follow-up's base and origin from this item, so the browser sends only optional choices.

import { Alert, Badge, Button, Group, Text } from "@mantine/core";
import { IconArrowFork } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useState } from "react";

import { createFollowUp, type FollowUpSummary, type ItemSummary } from "../lib/api";
import { baseLabel, shortSHA } from "../lib/base";
import { AnchorLink } from "./AppLink";

/** canFollowUp: the item reviewed a change request on a repository (the server still validates it). */
export function canFollowUp(item: ItemSummary): boolean {
  return Boolean(item.externalRef?.id && (item.repositoryRefs?.length ?? 0) > 0);
}

/** ItemLineage shows the base, the origin and the follow-ups; it renders nothing when there is none of them. */
export function ItemLineage({ item, followUps }: { item: ItemSummary; followUps: FollowUpSummary[] }) {
  if (!item.base && !item.origin && followUps.length === 0) return null;
  return (
    <Group gap="xs" mt={6} wrap="wrap" data-item-lineage>
      {item.base ? (
        <Text size="sm" data-base>
          {baseLabel(item.base)}
          {item.revision ? (
            <Text span ff="monospace" c="dimmed">
              {" "}
              @ {shortSHA(item.revision)}
            </Text>
          ) : null}
        </Text>
      ) : null}
      {item.origin ? (
        <Text size="sm" data-origin>
          Follow-up of <AnchorLink href={`/items/${encodeURIComponent(item.origin.name)}`}>{item.origin.name}</AnchorLink>
        </Text>
      ) : null}
      {followUps.length > 0 ? (
        <Text size="sm" data-follow-ups>
          Follow-ups:{" "}
          {followUps.map((f, i) => (
            <span key={f.name}>
              {i > 0 ? ", " : ""}
              <AnchorLink href={`/items/${encodeURIComponent(f.name)}`}>
                {f.name}
              </AnchorLink>
              {f.phase ? (
                <Badge component="span" size="xs" variant="light" ml={4}>
                  {f.phase}
                </Badge>
              ) : null}
            </span>
          ))}
        </Text>
      ) : null}
    </Group>
  );
}

/** CreateFollowUpButton creates a follow-up of the item and opens it; a refusal shows the control plane's reason. */
export function CreateFollowUpButton({ item }: { item: ItemSummary }) {
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | undefined>();
  if (!canFollowUp(item)) return null;
  const create = async () => {
    setBusy(true);
    setError(undefined);
    try {
      const created = await createFollowUp(item.name);
      router.push(`/items/${encodeURIComponent(created.name)}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : "could not create the follow-up");
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Button size="xs" variant="default" leftSection={<IconArrowFork size={14} />} loading={busy} onClick={create} data-create-follow-up>
        Create follow-up
      </Button>
      {error ? (
        <Alert color="red" variant="light" role="alert" p={6}>
          {error}
        </Alert>
      ) : null}
    </>
  );
}
