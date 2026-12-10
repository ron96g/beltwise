"use client";

import { Alert, Button, Collapse, Stack, Text } from "@mantine/core";
import { IconAlertTriangle } from "@tabler/icons-react";
import { useState } from "react";

import type { FailureSummary, ItemSummary } from "../lib/api";

/**
 * FailureAlerts says an item's failure once (ADR-0133 §6, ADR-0190 §5): one banner with the item's message, the failed
 * children (AgentRun, Workspace, CheckRun) folded under it as "N related failures".
 */
export function FailureAlerts({ item, failures }: { item: ItemSummary; failures: FailureSummary[] }) {
  const [open, setOpen] = useState(false);
  const itemFailed = item.phase === "Failed";
  if (!itemFailed && failures.length === 0) return null;
  const n = failures.length;
  const related =
    n > 0 ? (
      <>
        <Button
          variant="subtle"
          size="compact-xs"
          color={itemFailed ? "gray" : "red"}
          mt={6}
          onClick={() => setOpen((o) => !o)}
          aria-expanded={open}
          data-related-failures={n}
        >
          {open ? "Hide" : "Show"} {n} related failure{n === 1 ? "" : "s"}
        </Button>
        <Collapse expanded={open} transitionDuration={0}>
          {open ? (
            <Stack gap="xs" mt="xs">
              {failures.map((f) => (
                <FailureAlert key={`${f.kind}/${f.name}`} failure={f} />
              ))}
            </Stack>
          ) : null}
        </Collapse>
      </>
    ) : null;
  return (
    <div data-failures style={{ marginBottom: "var(--mantine-spacing-md)" }}>
      {itemFailed ? (
        <Alert color="red" variant="light" icon={<IconAlertTriangle size={18} />} title="This item failed" data-item-failure>
          <Text size="sm" style={{ overflowWrap: "anywhere" }}>
            {item.message || "The item failed without a message."}
          </Text>
          {related}
        </Alert>
      ) : (
        <Alert color="red" variant="light" icon={<IconAlertTriangle size={18} />} p="xs" data-child-failures>
          {related}
        </Alert>
      )}
    </div>
  );
}

/** FailureAlert is one failed child and its reason. */
export function FailureAlert({ failure }: { failure: FailureSummary }) {
  return (
    <Alert
      color="red"
      variant="light"
      icon={<IconAlertTriangle size={18} />}
      title={`${failure.kind} ${failure.name} failed${failure.stage ? ` (stage ${failure.stage})` : ""}`}
      data-failure={failure.name}
    >
      <Text size="sm" style={{ overflowWrap: "anywhere" }}>
        {failure.message || "No reason was recorded."}
      </Text>
    </Alert>
  );
}
