import { Badge, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import { FoldCard } from "./FoldCard";

/**
 * Panel is one child-kind section of the item detail (ADR-0106 §1): a titled, foldable card (ADR-0133 §5) with a count
 * and an explicit empty state. `item` keys the persisted fold state.
 */
export function Panel({
  title,
  count,
  empty,
  item,
  children,
}: {
  title: string;
  count: number;
  empty: string;
  item?: string;
  children: ReactNode;
}) {
  return (
    <FoldCard
      mb="md"
      item={item}
      card={`panel-${title.toLowerCase()}`}
      label={title}
      header={
        <Text fw={600} size="sm">
          {title}
        </Text>
      }
      right={
        <Badge variant="light" color="gray" size="sm">
          {count}
        </Badge>
      }
    >
      {count === 0 ? (
        <Text size="sm" c="dimmed" fs="italic">
          {empty}
        </Text>
      ) : (
        <Stack component="ul" gap="sm" style={{ listStyle: "none", padding: 0, margin: 0 }}>
          {children}
        </Stack>
      )}
    </FoldCard>
  );
}
