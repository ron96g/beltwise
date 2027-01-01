import { Group, Stack, Text, Title } from "@mantine/core";

import { ErrorNotice } from "../../../components/ErrorNotice";
import { PageError } from "../../../components/PageError";
import { ResourceTable } from "../../../components/ResourceTable";
import type { BrowsableKind, ResourceDoc } from "../../../lib/api";
import { getBrowsableKinds, getResources } from "../../../lib/server/api";

// The read-only resource browser's list (ADR-0130 §2), ported from v1's `resources/[plural]` page. It is a server
// component: it reads the UI API (the kind's info and its resources) through the console's server-side read seam
// (ADR-0109 §3) and hands the rows to the client `ResourceTable`. A WorkItem row links to its item page. An unknown
// kind shows the not-found view; a failed read shows the error view with the upstream reason.
export default async function ResourceListPage({ params }: { params: Promise<{ plural: string }> }) {
  const { plural } = await params;
  let kinds: BrowsableKind[];
  let resources: ResourceDoc[];
  try {
    kinds = await getBrowsableKinds();
  } catch (err) {
    return <PageError error={err} retryHref={`/resources/${plural}`} />;
  }
  const info = kinds.find((k) => k.plural === plural);
  if (!info) {
    return <ErrorNotice title="Not found" message={`There is no browsable kind at /resources/${plural}.`} />;
  }
  try {
    resources = await getResources(plural);
  } catch (err) {
    return <PageError error={err} retryHref={`/resources/${plural}`} />;
  }

  return (
    <Stack gap="lg">
      <Group justify="space-between" align="flex-end">
        <div>
          <Title order={2}>{info.kind}</Title>
          <Text c="dimmed" size="sm">
            {info.scope === "definition"
              ? "Definition (authored in Git, read-only at runtime)"
              : info.scope === "integration"
                ? "Integration (an external system the factory reaches)"
                : "Runtime resource"}{" "}
            · {resources.length} item{resources.length === 1 ? "" : "s"}
          </Text>
        </div>
      </Group>
      <ResourceTable plural={plural} scope={info.scope} resources={resources} />
    </Stack>
  );
}
