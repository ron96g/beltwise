// The item header's Export button (ADR-0177): downloads the item's design as one Markdown file through the console's
// same-origin read seam. A plain link — it reads, it never writes.

import { Button } from "@mantine/core";
import { IconFileExport } from "@tabler/icons-react";

/** designExportURL is the same-origin read path of an item's design export. */
export function designExportURL(item: string, namespace?: string): string {
  const ns = namespace ? `?namespace=${encodeURIComponent(namespace)}` : "";
  return `/api/ui/api/v1/workitems/${encodeURIComponent(item)}/export.md${ns}`;
}

export function ExportDesignButton({ item, namespace }: { item: string; namespace?: string }) {
  return (
    <Button
      component="a"
      href={designExportURL(item, namespace)}
      download={`${item}-design.md`}
      variant="default"
      size="xs"
      leftSection={<IconFileExport size={14} />}
      data-export-design={item}
    >
      Export
    </Button>
  );
}
