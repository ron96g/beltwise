"use client";

import { Button, Collapse, Stack } from "@mantine/core";
import { IconCode } from "@tabler/icons-react";
import { useState } from "react";

import type { ArtifactSummary } from "../../lib/api";
import { buildView, parseJSON, type SchemaNode } from "../../lib/artifact-view";
import { MarkdownView } from "../Markdown";
import { useArtifactType } from "./context";
import { GenericArtifact } from "./GenericArtifact";
import { artifactRenderer } from "./registry";

/** StructuredArtifact picks the rendering for an artifact by its format and type (ADR-0137). */
export function StructuredArtifact({ artifact }: { artifact: ArtifactSummary }) {
  const type = useArtifactType(artifact.type);
  const format = artifact.format || type?.format || "";
  const [raw, setRaw] = useState(false);
  if (format === "markdown") {
    return <MarkdownView>{artifact.content}</MarkdownView>;
  }
  const value = format === "json" || format === "" ? parseJSON(artifact.content) : null;
  if (value === null) {
    const lang = format === "json" || format === "yaml" ? format : "";
    return <MarkdownView>{"```" + lang + "\n" + artifact.content + "\n```"}</MarkdownView>;
  }
  const schema = (type?.schema ?? undefined) as SchemaNode | undefined;
  const Renderer = artifactRenderer(artifact.type);
  return (
    <Stack gap="xs" data-structured-artifact={artifact.type}>
      {Renderer ? <Renderer artifact={artifact} value={value} schema={schema} /> : <GenericArtifact node={buildView(value, schema)} />}
      <div>
        <Button
          variant="subtle"
          size="compact-xs"
          color="gray"
          leftSection={<IconCode size={14} />}
          onClick={() => setRaw((v) => !v)}
          aria-expanded={raw}
        >
          {raw ? "Hide raw JSON" : "Raw JSON"}
        </Button>
        <Collapse expanded={raw} transitionDuration={0}>
          {raw ? (
            <div data-raw-json>
              <MarkdownView>{"```json\n" + JSON.stringify(value, null, 2) + "\n```"}</MarkdownView>
            </div>
          ) : null}
        </Collapse>
      </div>
    </Stack>
  );
}
