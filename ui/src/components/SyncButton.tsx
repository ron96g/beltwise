"use client";

// The console's Sync button (ADR-0131), ported from v1's `web/src/app/page.tsx`. It lists the **syncable** sources —
// the ones the resource browser returns, excluding the `manual` and `internal` types — and, on click, triggers a source
// sync through the same-origin write seam (`/api/ui/api/v1/sources/{name}/sync`), which forwards the POST to the
// control-plane UI listener server-side. It is the console's third write path; it pulls a source's items into new
// WorkItems and never approves, decides or moves an existing item. The sources are read server-side and passed in, so
// the browser stays behind the read seam (ADR-0109 §3).

import { Button, Menu, Text } from "@mantine/core";
import { notifications } from "@mantine/notifications";
import { IconCloudDownload } from "@tabler/icons-react";
import { useState } from "react";

import { syncSource } from "../lib/api";

/** One source the console can sync: its resource name and its connector type. */
export interface SyncableSource {
  name: string;
  type: string;
}

/** SyncButton is the items page's header action: a menu of the syncable sources that triggers an on-demand sync. */
export function SyncButton({ sources }: { sources: SyncableSource[] }) {
  const [busy, setBusy] = useState<string | undefined>();

  const run = async (source: SyncableSource) => {
    setBusy(source.name);
    try {
      const result = await syncSource(source.name);
      notifications.show({
        message: `${source.name}: ${result.created} new, ${result.updated} updated`,
        color: "lime",
      });
    } catch (err) {
      notifications.show({
        message: err instanceof Error ? err.message : `could not sync ${source.name}`,
        color: "red",
      });
    } finally {
      setBusy(undefined);
    }
  };

  // Sources are synced one after another so a failing source is reported on its own and the rest still run.
  const runAll = async () => {
    setBusy("*");
    let created = 0;
    let updated = 0;
    const failed: string[] = [];
    for (const source of sources) {
      try {
        const result = await syncSource(source.name);
        created += result.created;
        updated += result.updated;
      } catch (err) {
        failed.push(source.name);
        notifications.show({
          message: err instanceof Error ? `${source.name}: ${err.message}` : `could not sync ${source.name}`,
          color: "red",
        });
      }
    }
    const synced = sources.length - failed.length;
    notifications.show({
      message: `All sources (${synced}/${sources.length}): ${created} new, ${updated} updated`,
      color: failed.length === 0 ? "lime" : "yellow",
    });
    setBusy(undefined);
  };

  return (
    <Menu position="bottom-end" withinPortal>
      <Menu.Target>
        <Button variant="default" leftSection={<IconCloudDownload size={16} />} loading={busy !== undefined}>
          Sync
        </Button>
      </Menu.Target>
      <Menu.Dropdown>
        {sources.length === 0 && <Menu.Item disabled>No syncable sources</Menu.Item>}
        {sources.length > 1 && (
          <>
            <Menu.Item fw={600} onClick={runAll}>
              Sync all
            </Menu.Item>
            <Menu.Divider />
          </>
        )}
        {sources.map((source) => (
          <Menu.Item key={source.name} onClick={() => run(source)}>
            {source.name}{" "}
            <Text span size="xs" c="dimmed">
              ({source.type})
            </Text>
          </Menu.Item>
        ))}
      </Menu.Dropdown>
    </Menu>
  );
}
