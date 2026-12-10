"use client";

// The Now strip (ADR-0152): what is running for the item right now — an agent run or a readiness check, its elapsed
// time and latest activity, a Watch live link — or what waits for a human. It ticks every second and re-reads the item
// every 10s while something runs (the transcript and the check log are not resource changes the SSE stream carries).

import { Alert, Anchor, Badge, Group, Stack, Text } from "@mantine/core";
import { IconActivity } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";

import type { ItemDetail } from "../lib/api";
import { nowLines } from "../lib/now";

export function NowStrip({ detail, onWatch }: { detail: ItemDetail; onWatch: (kind: "run" | "check", name: string) => void }) {
  const router = useRouter();
  // Times depend on the clock, so the strip renders only after mount (no server/client hydration mismatch).
  const [now, setNow] = useState<number | null>(null);
  const running = (detail.activity ?? []).length > 0;
  useEffect(() => {
    setNow(Date.now());
    const tick = setInterval(() => setNow(Date.now()), 1000);
    const refresh = running ? setInterval(() => router.refresh(), 10_000) : undefined;
    return () => {
      clearInterval(tick);
      if (refresh) clearInterval(refresh);
    };
  }, [running, router]);
  const lines = nowLines(detail, now);
  if (lines.length === 0) return null;
  return (
    <Alert color="cyan" variant="light" mb="md" p="xs" icon={<IconActivity size={18} />} data-now-strip>
      <Stack gap={4}>
        {lines.map((l) => (
          <Group key={l.key} gap="xs" wrap="wrap" data-now-line={l.key} data-now-tone={l.tone}>
            <Badge size="xs" variant="light" color={l.tone === "waiting" ? "orange" : l.tone === "queued" ? "gray" : "cyan"}>
              {l.tone === "waiting" ? "waiting" : l.tone === "queued" ? "queued" : "now"}
            </Badge>
            <Text size="sm">{l.text}</Text>
            {l.stale ? (
              <Badge size="xs" color="orange" variant="filled" data-now-stale>
                {l.staleText}
              </Badge>
            ) : null}
            {l.watch ? (
              <Anchor component="button" size="sm" onClick={() => onWatch(l.watch!.kind, l.watch!.name)} data-watch-live={l.watch.name}>
                Watch live
              </Anchor>
            ) : null}
          </Group>
        ))}
      </Stack>
    </Alert>
  );
}
