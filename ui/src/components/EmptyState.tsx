import { Paper, Text } from "@mantine/core";

/**
 * EmptyState is the shared, explicit empty state for the list and the detail panels (ADR-0106 §1). It is
 * presentational — props in — so it renders in tests inside a `MantineProvider`.
 */
export function EmptyState({ title, hint }: { title: string; hint?: string }) {
  return (
    <Paper withBorder p="xl" ta="center" style={{ borderStyle: "dashed" }}>
      <Text fw={500}>{title}</Text>
      {hint ? (
        <Text size="sm" c="dimmed" mt={4}>
          {hint}
        </Text>
      ) : null}
    </Paper>
  );
}
