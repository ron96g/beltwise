import { Group, Title } from "@mantine/core";

import { ItemsBrowser } from "../components/ItemsBrowser";
import { NewItemButton } from "../components/NewItemButton";
import { PageError } from "../components/PageError";
import { SyncButton } from "../components/SyncButton";
import { getItems, getNewItemOptions } from "../lib/server/api";
import { getSyncableSources } from "../lib/syncable";

// The items list: an async server component that reads the UI API and hands the data to a client search box wrapping
// the presentational list (ADR-0105 §2, ADR-0106 §1). The header carries the console's create action (ADR-0130 §3) and
// the Sync menu (ADR-0131); their options are read server-side so the browser stays behind the read seam. A failed read
// renders the console's error view with the upstream reason.
export default async function Home() {
  let items, options, syncable;
  try {
    [items, options, syncable] = await Promise.all([getItems(), getNewItemOptions(), getSyncableSources()]);
  } catch (err) {
    return <PageError error={err} retryHref="/" />;
  }

  return (
    <>
      <Group justify="space-between" align="flex-end" mb="md">
        <Title order={1}>Work items</Title>
        <Group>
          <SyncButton sources={syncable} />
          <NewItemButton options={options} />
        </Group>
      </Group>
      <ItemsBrowser items={items} />
    </>
  );
}
