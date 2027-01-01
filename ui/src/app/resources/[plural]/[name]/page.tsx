import { Stack, Text, Title } from "@mantine/core";
import { stringify } from "yaml";

import { ErrorNotice } from "../../../../components/ErrorNotice";
import { PageError } from "../../../../components/PageError";
import { ResourceDetailView } from "../../../../components/ResourceDetailView";
import { ApiError, type ResourceDoc } from "../../../../lib/api";
import { getBrowsableKinds, getResource } from "../../../../lib/server/api";

// The read-only resource browser's detail (ADR-0130 §2), ported from v1's `resources/[plural]/[name]` page. It is a
// server component: it reads the resource through the console's server-side read seam (ADR-0109 §3) and hands it to the
// client view with its YAML pre-rendered. A missing kind or resource shows the not-found view; a failed read shows the
// error view with the upstream reason.
export default async function ResourceDetailPage({ params }: { params: Promise<{ plural: string; name: string }> }) {
  const { plural, name } = await params;
  let kinds;
  let doc: ResourceDoc | undefined;
  try {
    kinds = await getBrowsableKinds();
    if (kinds.some((k) => k.plural === plural)) {
      doc = await getResource(plural, name);
    }
  } catch (err) {
    if (!(err instanceof ApiError && err.status === 404)) {
      return <PageError error={err} retryHref={`/resources/${plural}/${encodeURIComponent(name)}`} />;
    }
  }
  if (!doc) {
    return <ErrorNotice title="Not found" message={`No resource ${name} of kind ${plural}. It may have been deleted.`} />;
  }
  return <ResourceDetailView plural={plural} doc={doc} yaml={stringify(doc)} />;
}
