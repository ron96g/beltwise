// Acceptance test for the console's Export button (ADR-0177).
// Registry: acceptance/criteria.yaml (AC-M38-7).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { GET } from "../../src/app/api/ui/[...path]/route.ts";
import { ExportDesignButton, designExportURL } from "../../src/components/ExportDesignButton.tsx";
import { renderInProvider } from "./support.ts";

test("AC-M38-7: the item header's Export button downloads the design through the same-origin read seam", async () => {
  assert.equal(designExportURL("item 1"), "/api/ui/api/v1/workitems/item%201/export.md");
  const html = renderInProvider(h(ExportDesignButton, { item: "item-1", namespace: "default" }));
  assert.match(html, /href="\/api\/ui\/api\/v1\/workitems\/item-1\/export\.md\?namespace=default"/);
  assert.match(html, /download="item-1-design\.md"/);
  assert.match(html, />Export</);

  // The proxy forwards the GET and keeps the filename for exactly this path.
  const real = globalThis.fetch;
  const seen: string[] = [];
  globalThis.fetch = (async (url: URL | string, init?: RequestInit) => {
    seen.push(`${init?.method} ${String(url)}`);
    return new Response("# item-1 — design\n", {
      headers: { "content-type": "text/markdown; charset=utf-8", "content-disposition": 'attachment; filename="item-1-design.md"' },
    });
  }) as typeof fetch;
  try {
    const path = ["api", "v1", "workitems", "item-1", "export.md"];
    const res = await GET(new Request("http://console/api/ui/api/v1/workitems/item-1/export.md"), { params: Promise.resolve({ path }) });
    assert.equal(res.status, 200);
    assert.match(res.headers.get("content-type") ?? "", /text\/markdown/);
    assert.equal(res.headers.get("content-disposition"), 'attachment; filename="item-1-design.md"');
    assert.match(await res.text(), /design/);
    assert.match(seen[0] ?? "", /^GET .*\/api\/v1\/workitems\/item-1\/export\.md$/);

    const other = await GET(new Request("http://console/api/ui/api/v1/workitems/item-1"), {
      params: Promise.resolve({ path: ["api", "v1", "workitems", "item-1"] }),
    });
    assert.equal(other.headers.get("content-disposition"), null);
  } finally {
    globalThis.fetch = real;
  }
});
