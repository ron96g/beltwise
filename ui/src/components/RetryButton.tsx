"use client";

// The console's Retry controls (ADR-0178 §2): a human retries one Unit (and its downstream Units) or one failed step
// through the same-origin write seam (`/api/ui/api/v1/workitems/{name}/retry`). The route writes only `spec.retry`; the
// engine superseeds only the affected children and handles the request once.

import { Button } from "@mantine/core";
import { notifications } from "@mantine/notifications";
import { IconRefresh } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useState } from "react";

import { retryItem } from "../lib/api";

export function RetryButton({ item, unit, step }: { item: string; unit?: string; step?: string }) {
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  const target = unit ? `unit ${unit}` : `step ${step}`;
  const run = async () => {
    setBusy(true);
    try {
      await retryItem(item, unit ? { unit } : { step: step! });
      notifications.show({ message: `${item}: retrying ${target}`, color: "lime" });
      router.refresh();
    } catch (err) {
      notifications.show({
        message: err instanceof Error ? err.message : `could not retry ${target} of ${item}`,
        color: "red",
      });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Button
      variant="subtle"
      size="compact-xs"
      leftSection={<IconRefresh size={12} />}
      loading={busy}
      onClick={run}
      title={`Retry ${target}`}
      data-retry-button={unit ? `unit:${unit}` : `step:${step}`}
    >
      Retry
    </Button>
  );
}
