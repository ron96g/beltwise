import { Group, Title } from "@mantine/core";

import { BoardView } from "../../components/board/BoardView";
import { NewItemButton } from "../../components/NewItemButton";
import { PageError } from "../../components/PageError";
import { SyncButton } from "../../components/SyncButton";
import { getItems, getNewItemOptions } from "../../lib/server/api";
import { getSyncableSources } from "../../lib/syncable";

// The Kanban board (ADR-0194): an async server component that reads the UI API through the server-side seam
// (ADR-0109 §3) and hands the items to the client board, which filters them. Live updates re-run this read. A failed
// read renders the console's error view with the upstream reason.
export default async function BoardPage({ searchParams }: { searchParams: Promise<{ sort?: string }> }) {
  const { sort } = await searchParams;
  let items, options, syncable;
  try {
    [items, options, syncable] = await Promise.all([getItems(), getNewItemOptions(), getSyncableSources()]);
  } catch (err) {
    return <PageError error={err} retryHref="/board" />;
  }
  return (
    <>
      <Group justify="space-between" align="flex-end" mb="md">
        <Title order={1}>Board</Title>
      </Group>
      <BoardView
        items={items}
        sort={sort}
        actions={
          <Group gap="xs">
            <SyncButton sources={syncable} />
            <NewItemButton options={options} />
          </Group>
        }
      />
    </>
  );
}
