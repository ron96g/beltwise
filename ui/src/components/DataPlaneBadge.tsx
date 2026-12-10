import { Badge, Tooltip } from "@mantine/core";

/** dataPlaneTooltip explains what a data-plane backend means for the runs the console shows (ADR-0133 §7). */
export function dataPlaneTooltip(backend: string): string {
  switch (backend) {
    case "fake":
      return "Fake data plane: no agent is ever executed — runs are simulated.";
    case "bwrap":
      return "bwrap data plane: agents run in an enforced bubblewrap sandbox.";
    default:
      return "The data-plane backend is unknown.";
  }
}

/** DataPlaneBadge shows the data-plane backend; `fake` is a warning, so simulated runs are never mistaken for real ones. */
export function DataPlaneBadge({ backend, size = "sm" }: { backend?: string; size?: "xs" | "sm" | "md" }) {
  if (!backend) return null;
  const color = backend === "fake" ? "orange" : backend === "bwrap" ? "teal" : "gray";
  return (
    <Tooltip label={dataPlaneTooltip(backend)} withArrow multiline w={260}>
      <Badge
        variant={backend === "fake" ? "filled" : "light"}
        color={color}
        size={size}
        data-data-plane={backend}
        aria-label={`Data plane: ${backend}`}
      >
        data plane: {backend}
      </Badge>
    </Tooltip>
  );
}
