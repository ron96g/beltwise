"use client";

// OwnerHeader shows the item's one accountable owner and, where permitted, the Claim / Assign / Transfer controls
// (ADR-0220 §2/§4). Ownership is accountability, not access: the server re-checks the caller's Principal and
// SubjectAccessReview on every change. It is rendered only when collaboration is enabled.

import { Badge, Button, Group, Modal, Stack, Text, TextInput } from "@mantine/core";
import { useState } from "react";

import type { OwnershipChange, PrincipalSnapshot } from "../lib/api";
import { assignOwner, claimOwner, ownerLabel, transferOwner } from "../lib/collab";

export function OwnerHeader({
  itemName,
  owner,
  history = [],
  collaboration,
  canWrite,
  resourceVersion,
}: {
  itemName: string;
  owner?: PrincipalSnapshot;
  history?: OwnershipChange[];
  collaboration: boolean;
  canWrite: boolean;
  resourceVersion?: string;
}) {
  const [modal, setModal] = useState<"assign" | "transfer" | null>(null);
  const [subject, setSubject] = useState("");
  const [email, setEmail] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  if (!collaboration) return null;

  const run = async (fn: () => Promise<{ ok: boolean; error?: string }>) => {
    setBusy(true);
    setError(null);
    const res = await fn();
    setBusy(false);
    if (!res.ok) {
      setError(res.error ?? "the change failed");
      return;
    }
    setModal(null);
    if (typeof window !== "undefined") window.location.reload();
  };

  return (
    <Group gap="xs" wrap="wrap" data-owner-header data-owner={owner ? owner.subject : "unassigned"}>
      <Text size="sm" c="dimmed">
        Owner:
      </Text>
      {owner ? (
        <Text size="sm" fw={600} title={owner.email ?? owner.subject} data-owner-name>
          {ownerLabel(owner)}
        </Text>
      ) : (
        <Badge size="xs" variant="light" color="gray" data-owner-unassigned>
          Unassigned
        </Badge>
      )}
      {history.length > 0 ? (
        <Text size="xs" c="dimmed" title={history.map((h) => `${h.action} → ${ownerLabel(h.to)} (${h.actor})`).join("\n")}>
          {history.length} change{history.length === 1 ? "" : "s"}
        </Text>
      ) : null}
      {canWrite && !owner ? (
        <>
          <Button size="compact-xs" variant="light" loading={busy} onClick={() => run(() => claimOwner(itemName))} data-owner-claim>
            Claim
          </Button>
          <Button size="compact-xs" variant="subtle" loading={busy} onClick={() => setModal("assign")} data-owner-assign>
            Assign
          </Button>
        </>
      ) : null}
      {canWrite && owner ? (
        <Button size="compact-xs" variant="subtle" loading={busy} onClick={() => setModal("transfer")} data-owner-transfer>
          Transfer
        </Button>
      ) : null}
      {error ? (
        <Text size="xs" c="red" role="alert" data-owner-error>
          {error}
        </Text>
      ) : null}
      <Modal opened={modal !== null} onClose={() => setModal(null)} title={modal === "transfer" ? "Transfer ownership" : "Assign an owner"}>
        <Stack gap="sm">
          <TextInput label="Subject" value={subject} onChange={(e) => setSubject(e.currentTarget.value)} placeholder="the user's subject id" required />
          <TextInput label="Email" value={email} onChange={(e) => setEmail(e.currentTarget.value)} placeholder="person@example.com" />
          {error ? (
            <Text size="xs" c="red" role="alert">
              {error}
            </Text>
          ) : null}
          <Button
            loading={busy}
            disabled={!subject.trim()}
            onClick={() =>
              run(() =>
                modal === "transfer"
                  ? transferOwner(itemName, { subject: subject.trim(), email: email.trim() || undefined }, resourceVersion)
                  : assignOwner(itemName, { subject: subject.trim(), email: email.trim() || undefined }),
              )
            }
          >
            {modal === "transfer" ? "Transfer" : "Assign"}
          </Button>
        </Stack>
      </Modal>
    </Group>
  );
}
