"use client";

// RunInspector shows one AgentRun's detail (M20, like v1's `run-inspector.tsx`): the agent, stage, step and phase it
// ran under, the outcome it reported, its declared inputs/outputs, the artifacts it produced, and the run's transcript
// with the factory-observed record kept separate from the runtime-reported events (ADR-0080 §8). Read-only.

import { Alert, Drawer, Group, Stack, Table, Text, Title } from "@mantine/core";
import { useEffect, useRef, useState } from "react";

import { duration } from "../lib/now";

import type { ArtifactSummary, ItemDetail, RunSummary, Transcript as TranscriptData } from "../lib/api";
import { getTranscript } from "../lib/api";
import { useDataPlane } from "../lib/use-data-plane";
import { phaseTone } from "../lib/view";
import { Badge as ToneBadge } from "./Badge";
import { DataPlaneBadge } from "./DataPlaneBadge";
import { RestartFromHere } from "./RestartButton";
import { ArtifactBody } from "./ItemPanels";
import { Transcript } from "./Transcript";

/** RunInspector renders a run's metadata, its artifacts and its transcript in a right-hand drawer. */
export function RunInspector({
  detail,
  run,
  onClose,
  follow = false,
}: {
  detail: ItemDetail;
  run: RunSummary | null;
  onClose: () => void;
  /** Watch live (ADR-0152): poll the transcript while the run runs and keep the view at its end. */
  follow?: boolean;
}) {
  const running = !!run && (run.phase === "Running" || run.phase === "Pending" || !run.phase);
  const live = follow && running;
  const transcript = useTranscript(run?.name, live);
  const startedAt = (detail.activity ?? []).find((a) => a.name === run?.name)?.startedAt ?? run?.createdAt;
  const end = useRef<HTMLDivElement>(null);
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (!live) return;
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [live]);
  useEffect(() => {
    if (live) end.current?.scrollIntoView({ block: "end" });
  }, [live, transcript]);
  const dataPlane = useDataPlane();
  const artifacts = run ? (detail.artifacts ?? []).filter((a) => a.producedBy?.name === run.name) : [];
  // The run's "Ask this agent" thread: the asks about its output, oldest first (ADR-0140 §1).
  // Explanations (ADR-0144) and, as history, pre-ADR-0144 ask runs.
  const asks = run ? detail.runs.filter((r) => r.askAbout === run.name) : [];
  const explanations = run ? (detail.explanations ?? []).filter((e) => e.run === run.name) : [];

  return (
    <Drawer
      opened={!!run}
      onClose={onClose}
      position="right"
      size="xl"
      title={run ? `Run ${run.name}` : undefined}
    >
      {run ? (
        <Stack gap="md" data-run-inspector={run.name}>
          <Group gap="xs">
            <ToneBadge label={run.phase} tone={phaseTone(run.phase)} />
            <DataPlaneBadge backend={dataPlane} size="xs" />
            {run.isolation ? (
              <ToneBadge
                label={`isolation ${run.isolation.class}${run.isolation.runtimeClass ? ` · ${run.isolation.runtimeClass}` : ""}`}
                tone="info"
              />
            ) : null}
            {!run.superseded && !run.unit && run.step ? (
              <RestartFromHere item={detail.item.name} stage={run.stage} step={run.step} />
            ) : null}
            <Text size="sm" c="dimmed">
              {run.agentRef?.name ?? "agent"} · stage <b>{run.stage}</b> · step <b>{run.step}</b>
              {run.unit ? ` · unit ${run.unit}` : ""}
            </Text>
          </Group>
          {run.result?.outcome ? (
            <Text size="sm">
              Outcome: <b>{run.result.outcome}</b>
            </Text>
          ) : null}
          {run.message ? (
            run.phase === "Failed" ? (
              <Alert color="red" variant="light" title="Run failed" data-run-failure>
                {run.message}
              </Alert>
            ) : (
              <Text size="sm" c="dimmed">
                {run.message}
              </Text>
            )
          ) : null}
          {run.result?.summary ? (
            <section>
              <Title order={5} mb={4}>
                Summary
              </Title>
              <ArtifactBody artifact={{ name: "summary", type: "summary", format: "markdown", stage: run.stage, content: run.result.summary }} />
            </section>
          ) : null}

          <section>
            <Title order={5} mb={4}>
              Inputs &amp; outputs
            </Title>
            <Text size="sm">
              reads {run.inputs?.length ? run.inputs.join(", ") : "—"} · produces {run.outputs?.length ? run.outputs.join(", ") : "—"}
            </Text>
          </section>

          <section>
            <Title order={5} mb={4}>
              Artifacts
            </Title>
            {artifacts.length === 0 ? (
              <Text size="sm" c="dimmed" fs="italic">
                This run produced no artifacts.
              </Text>
            ) : (
              <Stack gap="md">
                {artifacts.map((artifact: ArtifactSummary) => (
                  <div key={artifact.name}>
                    <Text size="xs" c="dimmed" ff="monospace" mb={4}>
                      {artifact.type} · {artifact.format}
                    </Text>
                    <ArtifactBody artifact={artifact} />
                  </div>
                ))}
              </Stack>
            )}
          </section>

          <section data-ask-thread>
            <Title order={5} mb={4}>
              Ask this agent
            </Title>
            {explanations.length > 0 ? (
              <Stack gap="xs" mb="xs">
                {explanations.map((e) => (
                  <div key={e.name} data-explanation={e.name}>
                    <Text size="xs" c="dimmed">
                      {e.askedBy ?? "someone"} via {e.via}
                      {e.createdAt ? ` · ${new Date(e.createdAt).toISOString().slice(0, 16).replace("T", " ")}` : ""}
                    </Text>
                    {e.quote ? (
                      <Text size="xs" fs="italic" lineClamp={2} style={{ borderLeft: "2px solid var(--mantine-color-cyan-5)", paddingLeft: 6 }}>
                        {e.quote}
                      </Text>
                    ) : null}
                    <Text size="sm" c="dimmed" style={{ whiteSpace: "pre-wrap" }}>
                      Q: {e.question}
                    </Text>
                    <Text size="sm" style={{ whiteSpace: "pre-wrap" }} c={e.phase === "Failed" ? "red" : undefined}>
                      {e.phase === "Answered" ? e.answer : e.phase === "Failed" ? `The answer failed: ${e.message ?? ""}` : "answering…"}
                    </Text>
                  </div>
                ))}
              </Stack>
            ) : null}
            {asks.length === 0 && explanations.length === 0 ? (
              <Text size="sm" c="dimmed" fs="italic">
                No questions yet — select a passage of this run's output and choose Ask.
              </Text>
            ) : (
              <Stack gap="xs">
                {asks.map((a) => (
                  <div key={a.name} data-ask={a.name}>
                    <Text size="sm" style={{ whiteSpace: "pre-wrap" }} c="dimmed">
                      {a.question}
                    </Text>
                    <Text size="sm" style={{ whiteSpace: "pre-wrap" }}>
                      {a.result?.summary || a.result?.outcome || (a.phase === "Succeeded" ? "" : "waiting for the answer…")}
                    </Text>
                  </div>
                ))}
              </Stack>
            )}
          </section>

          {live ? (
            <Text size="sm" c="cyan" data-follow-mode>
              Following live · {startedAt ? duration((now - Date.parse(startedAt)) / 1000) : ""} elapsed
            </Text>
          ) : null}
          {transcript ? (
            <Transcript transcript={transcript} live={live} />
          ) : (
            <Text size="sm" c="dimmed" fs="italic">
              Loading the transcript…
            </Text>
          )}
          <div ref={end} />
        </Stack>
      ) : null}
    </Drawer>
  );
}

/** useTranscript loads a run's transcript through the console's same-origin read proxy when the run changes. */
function useTranscript(run?: string, live = false): TranscriptData | undefined {
  const [transcript, setTranscript] = useState<TranscriptData | undefined>(undefined);
  useEffect(() => {
    if (!run) {
      setTranscript(undefined);
      return;
    }
    let alive = true;
    const load = () =>
      getTranscript(run, "/api/ui")
        .then((t) => alive && setTranscript(t))
        .catch(() => undefined);
    void load();
    // Follow mode re-reads the transcript while the run runs (ADR-0152); entries appear as they are recorded.
    const timer = live ? setInterval(load, 2000) : undefined;
    return () => {
      alive = false;
      if (timer) clearInterval(timer);
    };
  }, [run, live]);
  return transcript;
}

/** RunTable renders a run list whose rows open the run inspector. */
export function RunTable({
  runs,
  onInspect,
  empty = "No runs yet.",
}: {
  runs: RunSummary[];
  onInspect: (run: RunSummary) => void;
  empty?: string;
}) {
  if (runs.length === 0) {
    return (
      <Text size="sm" c="dimmed" fs="italic">
        {empty}
      </Text>
    );
  }
  return (
    <Table verticalSpacing={4} fz="sm">
      <Table.Tbody>
        {runs.map((run) => (
          <Table.Tr key={run.name}>
            <Table.Td>
              <Text size="sm" fw={600}>
                {run.name}
              </Text>
              <Text size="xs" c="dimmed">
                {run.agentRef?.name ?? "agent"} · {run.stage}/{run.step}
              </Text>
            </Table.Td>
            <Table.Td>
              <ToneBadge label={run.phase} tone={phaseTone(run.phase)} />
            </Table.Td>
            <Table.Td>
              <Text
                component="button"
                type="button"
                size="xs"
                c="cyan"
                style={{ cursor: "pointer", background: "none", border: 0, padding: 0 }}
                onClick={() => onInspect(run)}
              >
                Inspect
              </Text>
            </Table.Td>
          </Table.Tr>
        ))}
      </Table.Tbody>
    </Table>
  );
}
