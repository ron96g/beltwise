"use client";

import {
  Accordion,
  Anchor,
  Badge,
  Box,
  Card,
  Group,
  Paper,
  Tabs,
  Text,
  Title,
} from "@mantine/core";
import { useEffect, useState } from "react";

import { registerNavigator, setPageSelection } from "../lib/rivet/page-state";

import type {
  ItemDetail as ItemDetailData,
  RunSummary,
  Transcript as TranscriptData,
} from "../lib/api";
import { SHOW_STAGE_EVENT } from "../lib/live";
import { ITEM_TABS, parseTab, tabHref, type ItemTab } from "../lib/item-tabs";
import { PlanDesignTab } from "./PlanDesignTab";
import { defaultPhase, derivePhaseArtifact, derivePhases } from "../lib/phase";
import { deriveStageState } from "../lib/stage-state";
import { TimeAgo } from "./TimeAgo";
import { ActionPanel } from "./ActionPanel";
import { ArtifactTypesContext, ItemDetailContext } from "./artifacts/context";
import { FailureAlerts } from "./FailureAlerts";
import { FeedbackBar } from "./FeedbackBar";
import { OutdatedBanner, RefreshFromSource } from "./SourceFreshness";
import { DiscussButton } from "./DiscussionPanel";
import { ExportDesignButton } from "./ExportDesignButton";
import { ItemDetail } from "./ItemDetail";
import { OwnerHeader } from "./OwnerHeader";
import { ItemPanels } from "./ItemPanels";
import { MarkdownView } from "./Markdown";
import { PhaseArtifactView } from "./PhaseArtifact";
import { PhaseBadge } from "./PhaseBadge";
import { PhaseRow } from "./PhaseRow";
import { RestartButton } from "./RestartButton";
import { StageCards } from "./StageCards";
import { RunInspector } from "./RunInspector";
import { NowStrip } from "./NowStrip";
import { ResultSection } from "./ResultSection";
import { HandedOverThreads } from "./HandedOverThreads";
import { CheckLogDrawer } from "./CheckLogDrawer";
import { StageDrawer } from "./StageDrawer";
import { Transcript } from "./Transcript";

/**
 * ItemView is the phase-centric item view (ADR-0112 §1) reshaped into a panel layout (M20): a header, a clickable top
 * row of the workflow's phases, the selected phase's one main artifact, and the capability-gated panels (planning,
 * verification, checks, Units, metrics). A stage opens its **stage drawer**; a run opens the **run inspector**. The
 * description/context and the child-kind panels stay behind disclosures. The selected phase shows its stages as foldable
 * cards (ADR-0133 §3). It never approves or decides (rule 8); its one control that writes is Restart, which only sends
 * work back (ADR-0133).
 */
export function ItemView({
  detail,
  transcript,
  selectedRun,
  itemName,
  tab: initialTab,
}: {
  detail: ItemDetailData;
  transcript?: TranscriptData;
  selectedRun?: string;
  itemName: string;
  /** The `?tab=` the page was opened with (ADR-0190 §1). */
  tab?: string;
}) {
  const item = detail.item;
  const [tab, setTabState] = useState<ItemTab>(() => parseTab(initialTab));
  const setTab = (next: ItemTab) => {
    setTabState(next);
    if (typeof window !== "undefined") window.history.replaceState(window.history.state, "", tabHref(window.location.href, next));
  };
  const phases = derivePhases(detail);
  const [selected, setSelected] = useState(() => defaultPhase(detail));
  const [stage, setStage] = useState<string | null>(null);
  const [inspected, setInspected] = useState<RunSummary | null>(null);
  // Watch live (ADR-0152): the run inspector follows its run; a check opens its live log.
  const [follow, setFollow] = useState(false);
  const [watchCheck, setWatchCheck] = useState<string | null>(null);
  const phase = phases.find((p) => p.name === selected) ?? phases.at(-1);
  const artifact = derivePhaseArtifact(detail, phase);
  // The failure banner says the message; nothing else repeats it (ADR-0190 §5).
  const failureSaid =
    item.phase === "Failed" || (detail.failures ?? []).some((f) => f.message === item.message);
  const stageState = item.stage && item.phase !== "Failed" && item.phase !== "Blocked"
    ? deriveStageState(detail, item.stage)
    : undefined;

  // A link elsewhere on the page (the Planning panel) asks to show a stage: select its phase (ADR-0139 §3).
  useEffect(() => {
    const onShow = (e: Event) => {
      const stage = (e as CustomEvent<{ stage: string }>).detail?.stage;
      const owner = phases.find((p) => p.stages.includes(stage));
      if (owner) {
        setTab("overview");
        setSelected(owner.name);
      }
    };
    window.addEventListener(SHOW_STAGE_EVENT, onShow);
    return () => window.removeEventListener(SHOW_STAGE_EVENT, onShow);
  }, [phases]);

  const openRun = (name: string) => {
    setStage(null);
    setInspected(detail.runs.find((r) => r.name === name) ?? null);
  };

  // Share the selection with the assistant's page context and let its navigation tools drive it (ADR-0142 §2/§5).
  useEffect(() => {
    setPageSelection({ item: item.name, phase: phase?.name, stage: stage ?? undefined, run: inspected?.name, tab });
  }, [item.name, phase?.name, stage, inspected?.name, tab]);
  useEffect(
    () =>
      registerNavigator({
        selectPhase: (name) => (phases.some((p) => p.name === name) ? (setTab("overview"), setSelected(name), true) : false),
        selectTab: (name) => (ITEM_TABS.some((t) => t.id === name) ? (setTab(name as ItemTab), true) : false),
        openStage: (name) => {
          const owner = phases.find((p) => p.stages.includes(name));
          if (!owner) return false;
          setTab("overview");
          setSelected(owner.name);
          setInspected(null);
          setStage(name);
          return true;
        },
        openRun: (name) => {
          const run = detail.runs.find((r) => r.name === name);
          if (!run) return false;
          setStage(null);
          setInspected(run);
          return true;
        },
      }),
    [phases, detail.runs],
  );

  return (
    <ItemDetailContext.Provider value={detail}>
      <ArtifactTypesContext.Provider value={detail.artifactTypes ?? {}}>
        <article>
          <Paper withBorder p="lg" mb="md" radius="md">
            <Group justify="space-between" mb={6} wrap="wrap">
              <Group gap="sm" wrap="wrap">
                <Title order={2}>{item.title || item.name}</Title>
                <PhaseBadge phase={item.phase} size="md" />
              </Group>
              <Group gap="xs" wrap="nowrap">
                <RefreshFromSource item={item} />
                <DiscussButton item={item.name} namespace={item.namespace} />
                <ExportDesignButton item={item.name} namespace={item.namespace} />
                <RestartButton
                  item={item.name}
                  stages={detail.workflow?.stages ?? []}
                  stepsByStage={Object.fromEntries(
                    (detail.stages ?? []).map((st) => [
                      st.name,
                      st.steps.map((x) => x.name),
                    ]),
                  )}
                />
              </Group>
            </Group>
            <Text size="sm" c="dimmed" ff="monospace">
              {item.namespace}/{item.name}
              {item.sourceRef ? ` · source ${item.sourceRef.name}` : ""}
              {item.externalRef ? (
                <>
                  {" · "}
                  <Anchor
                    href={item.externalRef.url}
                    target="_blank"
                    rel="noreferrer noopener"
                  >
                    #{item.externalRef.id}
                  </Anchor>
                </>
              ) : null}
              {item.pullRequest ? (
                <>
                  {" · "}
                  <Anchor
                    data-pull-request
                    href={item.pullRequest.url}
                    target="_blank"
                    rel="noreferrer noopener"
                  >
                    PR #{item.pullRequest.number}
                  </Anchor>{" "}
                  <Badge
                    component="span"
                    data-pr-state={item.pullRequest.state ?? "open"}
                    size="xs"
                    variant="light"
                    color={
                      item.pullRequest.state === "merged"
                        ? "grape"
                        : item.pullRequest.state === "closed"
                          ? "red"
                          : "green"
                    }
                  >
                    {item.pullRequest.state ?? "open"}
                  </Badge>
                </>
              ) : null}
              {(item.repositoryRefs?.length ?? 0) > 0
                ? ` · repos ${item.repositoryRefs!.map((r) => r.name).join(", ")}`
                : ""}
              <TimeAgo iso={item.createdAt} prefix=" · created " />
            </Text>
            {item.message && !failureSaid ? (
              <Text size="sm" mt={8}>
                {item.message}
              </Text>
            ) : null}
            <Box mt={8}>
              <OwnerHeader
                itemName={item.name}
                owner={item.owner}
                history={item.ownerHistory ?? []}
                collaboration={detail.collaboration ?? false}
                canWrite={detail.permissions?.canWrite ?? false}
              />
            </Box>
          </Paper>

          <NowStrip
            detail={detail}
            onWatch={(kind, name) => {
              if (kind === "check") {
                setWatchCheck(name);
                return;
              }
              setStage(null);
              setFollow(true);
              setInspected(detail.runs.find((r) => r.name === name) ?? null);
            }}
          />
          <CheckLogDrawer name={watchCheck} onClose={() => setWatchCheck(null)} />
          <OutdatedBanner item={item} />
          <FailureAlerts item={item} failures={detail.failures ?? []} />
          <Tabs value={tab} onChange={(v) => setTab(parseTab(v))} mb="md" data-item-tabs>
            <Tabs.List mb="md">
              {ITEM_TABS.map((t) => (
                <Tabs.Tab key={t.id} value={t.id} data-item-tab={t.id}>
                  {t.label}
                </Tabs.Tab>
              ))}
            </Tabs.List>
            <Tabs.Panel value="overview" data-tab-panel="overview">
              <ActionPanel
                detail={detail}
                onOpenStage={(name) => {
                  setInspected(null);
                  setStage(name);
                }}
                onOpenRun={openRun}
              />
              <ResultSection detail={detail} onOpenRun={openRun} />
              <HandedOverThreads detail={detail} />

              {phases.length > 0 ? (
                <PhaseRow
                  phases={phases}
                  selected={phase?.name}
                  onSelect={setSelected}
                />
              ) : null}
              <StageCards
                detail={detail}
                phase={phase}
                onOpenStage={(name) => {
                  setInspected(null);
                  setStage(name);
                }}
                onOpenRun={openRun}
              />
              <PhaseArtifactView
                phase={phase}
                artifact={artifact}
                itemName={itemName}
                detail={detail}
                defaultOpen={
                  !(detail.stages ?? []).some((st) =>
                    phase?.stages.includes(st.name),
                  )
                }
                notes={(detail.feedback ?? []).filter(
                  (f) => f.target === artifact.artifact?.name,
                )}
              />
              {stageState ? (
                <Card mb="md" padding="sm" data-now-in>
                  <Group gap="xs" wrap="wrap">
                    <Text size="sm" c="dimmed">
                      Now in{" "}
                      <Text span fw={600} c="var(--mantine-color-text)">
                        {item.stage}
                      </Text>
                      : {stageState.waitingFor}
                    </Text>
                    <Text
                      component="button"
                      type="button"
                      size="xs"
                      c="cyan"
                      style={{
                        cursor: "pointer",
                        background: "none",
                        border: 0,
                        padding: 0,
                      }}
                      onClick={() => setStage(item.stage)}
                    >
                      Show stage details
                    </Text>
                  </Group>
                </Card>
              ) : null}
            </Tabs.Panel>
            <Tabs.Panel value="plan" data-tab-panel="plan">
              <PlanDesignTab detail={detail} onOpenRun={openRun} />
            </Tabs.Panel>
            <Tabs.Panel value="implementation" data-tab-panel="implementation">
              <ItemPanels detail={detail} only={["unit-progress", "verification", "checks"]} />
            </Tabs.Panel>
            <Tabs.Panel value="activity" data-tab-panel="activity">
              <ItemDetail
                detail={detail}
                onOpenStage={setStage}
                onOpenRun={openRun}
              />
              {transcript ? (
                <Transcript
                  transcript={transcript}
                  runs={detail.runs}
                  selectedRun={selectedRun}
                  itemName={itemName}
                />
              ) : (
                <Card mt="md">
                  <Text size="sm" c="dimmed" fs="italic">
                    No run to view a transcript for.
                  </Text>
                </Card>
              )}
              <ItemPanels detail={detail} only={["item-metrics"]} />
              {item.description || item.context ? (
                <Accordion variant="separated" mt="md">
                  <Accordion.Item value="description">
                    <Accordion.Control>Description &amp; context</Accordion.Control>
                    <Accordion.Panel>
                      {item.description ? (
                        <MarkdownView>{item.description}</MarkdownView>
                      ) : null}
                      {item.context ? (
                        <>
                          <Text fw={600} size="sm" mt="sm" mb={4}>
                            Additional context
                          </Text>
                          <MarkdownView>{item.context}</MarkdownView>
                        </>
                      ) : null}
                    </Accordion.Panel>
                  </Accordion.Item>
                </Accordion>
              ) : null}
            </Tabs.Panel>
          </Tabs>

          <StageDrawer
            detail={detail}
            stage={stage}
            onClose={() => setStage(null)}
            onOpenRun={openRun}
          />
          <RunInspector
            detail={detail}
            run={inspected ? (detail.runs.find((r) => r.name === inspected.name) ?? inspected) : null}
            follow={follow}
            onClose={() => {
              setInspected(null);
              setFollow(false);
            }}
          />
          <FeedbackBar detail={detail} />
        </article>
      </ArtifactTypesContext.Provider>
    </ItemDetailContext.Provider>
  );
}
