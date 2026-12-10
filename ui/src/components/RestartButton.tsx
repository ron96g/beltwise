"use client";

// The console's Restart controls (ADR-0133, ADR-0138), ported from v1's item page. Restart asks the engine to re-enter a
// stage (the first by default) and, optionally, a step of it — the stage's earlier steps keep their results. It posts
// through the same-origin write seam (`/api/ui/api/v1/workitems/{name}/restart`) and writes only the item's
// `spec.restart`; the engine supersedes the restarted work and open gates, so a restart only sends work back (rule 8).

import {
  Button,
  Group,
  Modal,
  Select,
  Text,
  UnstyledButton,
} from "@mantine/core";
import { notifications } from "@mantine/notifications";
import { IconPlayerTrackPrev, IconRefresh } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useState } from "react";

import { restartItem } from "../lib/api";
import { primary } from "./PrimaryHint";

const FIRST_STEP = "";

function useRestart(item: string) {
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  const run = async (
    stage: string | undefined,
    step: string | undefined,
    isFirstStage: boolean,
  ): Promise<boolean> => {
    setBusy(true);
    try {
      await restartItem(
        item,
        stage && !(isFirstStage && !step) ? stage : undefined,
        step || undefined,
      );
      notifications.show({
        message: `${item}: restarting from ${stage ?? "the first stage"}${step ? ` at step ${step}` : ""}`,
        color: "lime",
      });
      router.refresh();
      return true;
    } catch (err) {
      notifications.show({
        message:
          err instanceof Error ? err.message : `could not restart ${item}`,
        color: "red",
      });
      return false;
    } finally {
      setBusy(false);
    }
  };
  return { busy, run };
}

const NOTE =
  "The runs, artifacts, checks and open approvals of what you restart, and of every later stage, are marked superseded (kept as history); the item re-enters with a fresh round.";

export function RestartButton({
  item,
  stages,
  stepsByStage = {},
}: {
  item: string;
  stages: string[];
  /** The declared steps of each stage (a stage with fewer than two has no step choice). */
  stepsByStage?: Record<string, string[]>;
}) {
  const [opened, setOpened] = useState(false);
  const [stage, setStage] = useState<string | null>(stages[0] ?? null);
  const [step, setStep] = useState<string>(FIRST_STEP);
  const { busy, run } = useRestart(item);
  const steps = stage ? (stepsByStage[stage] ?? []) : [];

  return (
    <>
      <Button
        variant="default"
        size="sm"
        leftSection={<IconRefresh size={16} />}
        onClick={() => {
          setStage(stages[0] ?? null);
          setStep(FIRST_STEP);
          setOpened(true);
        }}
        disabled={stages.length === 0}
      >
        Restart
      </Button>
      <Modal
        opened={opened}
        onClose={() => setOpened(false)}
        title="Restart this item"
        centered
      >
        <Select
          label="Restart from stage"
          data={stages}
          value={stage}
          onChange={(v) => {
            setStage(v);
            setStep(FIRST_STEP);
          }}
          allowDeselect={false}
          comboboxProps={{ withinPortal: false }}
          mb="sm"
        />
        {steps.length > 1 ? (
          <Select
            label="Restart at step"
            data={[
              { value: FIRST_STEP, label: "from the first step" },
              ...steps.slice(1).map((s) => ({ value: s, label: s })),
            ]}
            value={step}
            onChange={(v) => setStep(v ?? FIRST_STEP)}
            allowDeselect={false}
            comboboxProps={{ withinPortal: false }}
            mb="sm"
          />
        ) : null}
        <Text size="sm" c="dimmed" mb="md">
          {step
            ? `Steps before “${step}” keep their results and are not re-run. `
            : ""}
          {NOTE}
        </Text>
        <Group justify="flex-end">
          <Button variant="default" onClick={() => setOpened(false)}>
            Cancel
          </Button>
          <Button
            color="red"
            loading={busy}
            {...primary()}
            onClick={async () => {
              if (await run(stage ?? undefined, step, stage === stages[0]))
                setOpened(false);
            }}
          >
            Confirm restart
          </Button>
        </Group>
      </Modal>
    </>
  );
}

/** RestartFromHere restarts the item at one step of a stage (ADR-0138), or at the stage itself, after a confirm. */
export function RestartFromHere({
  item,
  stage,
  step,
  label,
  asButton = false,
}: {
  item: string;
  stage: string;
  step?: string;
  label?: string;
  /** Render as a filled button (a call to action) instead of an inline link. */
  asButton?: boolean;
}) {
  const [opened, setOpened] = useState(false);
  const { busy, run } = useRestart(item);
  const target = step ? `step “${step}”` : `stage “${stage}”`;
  return (
    <>
      {asButton ? (
        <Button
          color="orange"
          size="xs"
          leftSection={<IconPlayerTrackPrev size={14} />}
          onClick={() => setOpened(true)}
          aria-label={
            step ? `Restart from step ${step}` : `Restart from stage ${stage}`
          }
        >
          {label ?? "Restart from here"}
        </Button>
      ) : (
        <UnstyledButton
          onClick={() => setOpened(true)}
          aria-label={
            step ? `Restart from step ${step}` : `Restart from stage ${stage}`
          }
          title="Restart from here"
          style={{
            display: "inline-flex",
            alignItems: "center",
            gap: 4,
            fontSize: "var(--mantine-font-size-xs)",
            color: "var(--mantine-color-orange-6)",
          }}
        >
          <IconPlayerTrackPrev size={14} /> {label ?? "Restart from here"}
        </UnstyledButton>
      )}
      <Modal
        opened={opened}
        onClose={() => setOpened(false)}
        title={`Restart from ${target}?`}
        centered
      >
        <Text size="sm" mb="md">
          {step
            ? `Stage “${stage}” restarts at step “${step}”: earlier steps keep their results. `
            : `Stage “${stage}” restarts. `}
          {NOTE}
        </Text>
        <Group justify="flex-end">
          <Button variant="default" onClick={() => setOpened(false)}>
            Cancel
          </Button>
          <Button
            color="red"
            loading={busy}
            {...primary()}
            onClick={async () => {
              if (await run(stage, step, false)) setOpened(false);
            }}
          >
            Confirm restart
          </Button>
        </Group>
      </Modal>
    </>
  );
}
