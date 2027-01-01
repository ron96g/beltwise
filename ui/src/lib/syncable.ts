import type { SyncableSource } from "../components/SyncButton";
import { getResources } from "./server/api";

/** The syncable sources are the ones that are not the `manual`/`internal` origins, exactly as v1 filtered them. */
export async function getSyncableSources(): Promise<SyncableSource[]> {
  const sources = await getResources("sources");
  return sources
    .map((s) => ({ name: s.metadata.name, type: String((s.spec?.type as string) ?? "") }))
    .filter((s) => s.type !== "manual" && s.type !== "internal");
}
