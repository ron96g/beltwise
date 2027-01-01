import { Group } from "@mantine/core";
import { notFound } from "next/navigation";

import { AnchorLink } from "../../../components/AppLink";
import { ItemView } from "../../../components/ItemView";
import { PageError } from "../../../components/PageError";
import { ApiError } from "../../../lib/api";
import { getItem, getTranscript } from "../../../lib/server/api";

// The item detail: an async server component that reads the UI API (the item and, for a selected run, its transcript)
// and hands the data to the phase-centric `ItemView` (ADR-0105 §2, ADR-0112 §1). The browser stays behind this
// server-side read seam (ADR-0109 §3): the page fetches, the client component only selects a phase.
//
// A missing item is not an error: the UI API's 404 becomes the not-found view (app/not-found.tsx). Any other failure
// renders the console's error view with the upstream reason (a server component's thrown message does not survive to a
// client error boundary).
export default async function ItemPage({
  params,
  searchParams,
}: {
  params: Promise<{ name: string }>;
  searchParams: Promise<{ run?: string; tab?: string }>;
}) {
  const { name } = await params;
  const { run, tab } = await searchParams;
  let detail;
  try {
    detail = await getItem(name);
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) notFound();
    return <PageError error={err} retryHref={`/items/${encodeURIComponent(name)}`} />;
  }
  const selectedRun = run ?? detail.runs[0]?.name;
  // A run whose transcript is gone (superseded and pruned) leaves the phase view usable rather than failing the page.
  const transcript = selectedRun
    ? await getTranscript(selectedRun).catch((err) => {
        if (err instanceof ApiError && err.status === 404) return undefined;
        throw err;
      })
    : undefined;

  return (
    <>
      <Group justify="space-between" mb="sm">
        <AnchorLink href="/" size="sm">
          ← Items
        </AnchorLink>
      </Group>
      <ItemView detail={detail} transcript={transcript} selectedRun={selectedRun} itemName={name} tab={tab} />
    </>
  );
}
