import { Alert, Anchor, List, Text } from "@mantine/core";

import type { ItemDetail } from "../lib/api";
import { handedOverThreads } from "../lib/followup";

/** HandedOverThreads lists the review threads the factory's follow-up rounds handed to a human (ADR-0172 §7). */
export function HandedOverThreads({ detail }: { detail: ItemDetail }) {
  const threads = handedOverThreads(detail);
  if (!threads.length) return null;
  return (
    <Alert color="grape" title={`Handed over to you (${threads.length})`} data-handed-over>
      <Text size="sm" mb={4}>
        The factory will not argue these threads further; a human decides them on the pull request.
      </Text>
      <List size="sm">
        {threads.map((t) => {
          const where = t.path ? `${t.path}${t.line ? `:${t.line}` : ""}` : `thread ${t.threadId}`;
          return (
            <List.Item key={t.threadId}>
              {t.url ? (
                <Anchor href={t.url} target="_blank" rel="noreferrer">
                  {where}
                </Anchor>
              ) : (
                where
              )}
            </List.Item>
          );
        })}
      </List>
    </Alert>
  );
}
