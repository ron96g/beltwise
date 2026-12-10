"use client";

// The DecisionsView (ADR-0139 §1): one visual language for a plan's decision sheet, read-only or answerable. Each
// decision is a compact card — an id badge, the question as the title, Required/Optional and answered/open badges —
// with its options as radio-style rows (the recommended one marked, the chosen answer highlighted with who/when) and the
// rationale behind a "Why" disclosure; a progress header sums the sheet up. With an open decisions Clarification the
// same cards become interactive (radio rows, "Other" with a text field, a note) under one "Submit decisions"
// (answering never approves; the planner re-runs). A plan planned before decision Clarifications existed offers a
// restart of the plan stage instead.

import { Alert, Badge, Button, Card, Collapse, Group, Modal, Radio, Stack, Text, TextInput, Textarea, UnstyledButton } from "@mantine/core";
import { notifications } from "@mantine/notifications";
import { IconChevronDown, IconChevronRight } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { createContext, useContext, useState, type ReactNode } from "react";

import type { ClarificationSummary, DecisionLedgerEntry, DecisionQuestion, ResolvedDecision } from "../lib/api";
import { answerDecisions } from "../lib/api";
import { OTHER, answersPayload, decisionErrors, displayOptions, initialDrafts, type DecisionDraft } from "../lib/decisions";
import {
  givenAnswers,
  needsRestartToAnswer,
  openDecisionClarification,
  progressLine,
  type GivenAnswer,
} from "../lib/decisions-state";
import { TimeAgo } from "./TimeAgo";
import { useItemDetail } from "./artifacts/context";
import { MarkdownView } from "./Markdown";
import { RestartFromHere } from "./RestartButton";
import { primary } from "./PrimaryHint";

/** DecisionsTabContext marks the plan stage's Decisions tab, the one place the view shows where to answer. */
export const DecisionsTabContext = createContext(false);

/**
 * DecisionsView renders a decision sheet. `clarification` (an open decisions Clarification) makes it answerable;
 * `stage` is the stage that produced the sheet (for the restart hint).
 */
export function DecisionsView({
  decisions: listed,
  resolved = [],
  clarification,
  stage,
  detail: decisionBody,
}: {
  decisions: DecisionQuestion[];
  resolved?: ResolvedDecision[];
  clarification?: ClarificationSummary;
  stage?: string;
  /** The type-specific body of a decision (a registered DecisionDetail), shown in its card. */
  detail?: (id: string) => ReactNode;
}) {
  // Inside the plan stage's Decisions tab (ADR-0139 §4) the view points to where decisions are answered: Action
  // required while a decisions Clarification is open, else a restart for a plan from before decision Clarifications.
  const inTab = useContext(DecisionsTabContext);
  const detail = useItemDetail();
  const router = useRouter();
  const answers = detail ? givenAnswers(detail.clarifications) : {};
  // ADR-0149: a decision in the ledger is decided — shown under Decided, never asked (even on an older open sheet).
  const ledger = detail?.decisionLedger ?? [];
  const decided = decidedRows(ledger, resolved);
  const decisions = listed.filter((d) => !decided.some((x) => x.id === d.id));
  const answering = clarification !== undefined;
  const [drafts, setDrafts] = useState<Record<string, DecisionDraft>>(() => initialDrafts(decisions));
  const [touched, setTouched] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const errors = answering ? decisionErrors(decisions, drafts) : {};
  const valid = Object.keys(errors).length === 0;
  const restart = inTab && !answering && detail && stage ? needsRestartToAnswer(detail, stage, decisions) : false;
  const answerAbove = inTab && !answering && detail && stage ? openDecisionClarification(detail, stage) !== undefined : false;

  const submit = async () => {
    if (!clarification) return;
    setBusy(true);
    try {
      await answerDecisions(clarification.name, answersPayload(decisions, drafts));
      notifications.show({ message: "Answers sent: the stage re-runs with them", color: "lime" });
      setConfirm(false);
      router.refresh();
    } catch (err) {
      notifications.show({ message: err instanceof Error ? err.message : "the answers failed", color: "red" });
    } finally {
      setBusy(false);
    }
  };

  return (
    <Stack gap="sm" data-decisions-view data-decision-sheet={clarification?.name} data-primary-scope>
      <Group justify="space-between">
        <Text fw={600}>Decisions</Text>
        <Text size="sm" c="dimmed" data-decisions-progress>
          {progressLine(decisions, answers, decided.length)}
        </Text>
      </Group>
      {answerAbove ? (
        <Alert color="orange" variant="light" data-answer-above>
          <Group justify="space-between">
            <Text size="sm">These decisions are waiting for your answers.</Text>
            <Button
              size="xs"
              variant="light"
              color="orange"
              onClick={() => document.querySelector("[data-action-required]")?.scrollIntoView({ block: "start" })}
            >
              Answer in Action required ↑
            </Button>
          </Group>
        </Alert>
      ) : null}
      {restart && detail && stage ? (
        <Alert color="orange" variant="light" data-restart-hint title={`Restart from ${stage} to answer these decisions`}>
          <Stack gap="xs">
            <Text size="sm">
              This plan was produced before the console could ask for its decisions, so there is nothing to answer here.
              Restarting the {stage} stage re-plans and asks you for the required decisions.
            </Text>
            <div>
              <RestartFromHere item={detail.item.name} stage={stage} label={`Restart from ${stage}`} asButton />
            </div>
          </Stack>
        </Alert>
      ) : null}
      {decided.length ? <DecidedSection rows={decided} body={decisionBody} /> : null}
      {decided.length && decisions.length ? (
        <Text fw={600} size="sm" data-open-decisions-title>
          Open
        </Text>
      ) : null}
      {decisions.map((d) => (
        <DecisionCard
          key={d.id}
          decision={d}
          answer={answers[d.id]}
          body={decisionBody?.(d.id)}
          draft={answering ? (drafts[d.id] ?? { choice: "", note: "" }) : undefined}
          error={touched ? errors[d.id] : undefined}
          onChange={(patch) =>
            setDrafts((prev) => ({ ...prev, [d.id]: { ...(prev[d.id] ?? { choice: "", note: "" }), ...patch } }))
          }
        />
      ))}
      {answering ? (
        <>
          <Group>
            <Button
              {...primary()}
              onClick={() => {
                setTouched(true);
                if (valid) setConfirm(true);
              }}
            >
              Submit decisions
            </Button>
            {touched && !valid ? (
              <Text size="sm" c="red">
                Answer every required decision.
              </Text>
            ) : null}
          </Group>
          <Modal opened={confirm} onClose={() => setConfirm(false)} title="Submit the answers?" centered>
            <Text size="sm" mb="md">
              The stage re-runs once with your answers and records them. Answering approves nothing — you still decide
              at the stage's gate.
            </Text>
            <Group justify="flex-end">
              <Button variant="default" onClick={() => setConfirm(false)}>
                Cancel
              </Button>
              <Button loading={busy} onClick={submit} {...primary()}>
                Confirm decisions
              </Button>
            </Group>
          </Modal>
        </>
      ) : null}
    </Stack>
  );
}

function DecisionCard({
  decision,
  answer,
  body,
  draft,
  error,
  onChange,
}: {
  decision: DecisionQuestion;
  answer?: GivenAnswer;
  body?: ReactNode;
  /** Present in answer mode. */
  draft?: DecisionDraft;
  error?: string;
  onChange: (patch: Partial<DecisionDraft>) => void;
}) {
  const [why, setWhy] = useState(false);
  const interactive = draft !== undefined;
  const selected = interactive ? draft.choice : (answer?.choice ?? "");
  const options = displayOptions(decision.options);
  return (
    <Card withBorder padding="sm" data-decision={decision.id}>
      <Group gap="xs" mb={6} wrap="nowrap" align="flex-start">
        <Badge variant="outline" color="gray" size="sm" style={{ flexShrink: 0 }}>
          {decision.id}
        </Badge>
        <Text fw={600} style={{ flex: 1 }}>
          {decision.question}
        </Text>
        {decision.required ? (
          <Badge color="red" variant="light" size="sm" data-required>
            Required
          </Badge>
        ) : (
          <Badge color="gray" variant="light" size="sm">
            Optional
          </Badge>
        )}
        <Badge color={answer ? "lime" : "orange"} variant="light" size="sm" data-decision-status>
          {answer ? "answered" : "open"}
        </Badge>
      </Group>

      {body ? (
        <div data-decision-body style={{ marginBottom: 8 }}>
          {body}
        </div>
      ) : null}
      <Radio.Group value={selected} onChange={(v) => interactive && onChange({ choice: v })} aria-label={decision.question}>
        <Stack gap={4}>
          {options.map((o) => {
            if (o === OTHER && !interactive && selected !== OTHER) return null;
            const chosen = selected === o;
            return (
              <Group
                key={o}
                gap="xs"
                wrap="nowrap"
                px="xs"
                py={4}
                data-option={o}
                data-chosen={chosen || undefined}
                style={{
                  borderRadius: "var(--mantine-radius-sm)",
                  border: `1px solid ${chosen ? "var(--mantine-color-lime-6)" : "var(--mantine-color-default-border)"}`,
                  background: chosen ? "var(--mantine-color-lime-light)" : undefined,
                }}
              >
                <Radio value={o} label={o === OTHER ? "Other" : o} disabled={!interactive} />
                {o === decision.recommendation ? (
                  <Badge size="xs" color="cyan" variant="light">
                    Recommended
                  </Badge>
                ) : null}
                {chosen && answer && !interactive ? (
                  <Text size="xs" c="dimmed" ml="auto">
                    {answer.by ?? "a human"}
                    <TimeAgo iso={answer.at} prefix=" · " />
                  </Text>
                ) : null}
              </Group>
            );
          })}
        </Stack>
      </Radio.Group>

      {!interactive && answer?.note ? (
        <Text size="sm" mt={4} data-answer-note>
          Note: {answer.note}
        </Text>
      ) : null}
      {interactive && draft.choice === OTHER ? (
        <TextInput mt="xs" label="Your choice" required value={draft.note} onChange={(e) => onChange({ note: e.currentTarget.value })} />
      ) : null}
      {interactive && draft.choice !== OTHER ? (
        <Textarea mt="xs" label="Note (optional)" autosize minRows={1} value={draft.note} onChange={(e) => onChange({ note: e.currentTarget.value })} />
      ) : null}
      {error ? (
        <Text size="sm" c="red" mt={4} data-decision-error>
          {error}
        </Text>
      ) : null}

      {decision.rationale ? (
        <>
          <UnstyledButton mt={6} onClick={() => setWhy((v) => !v)} aria-expanded={why} style={{ fontSize: "var(--mantine-font-size-xs)", color: "var(--mantine-color-dimmed)" }}>
            <Group gap={2}>
              {why ? <IconChevronDown size={12} /> : <IconChevronRight size={12} />}
              Why
            </Group>
          </UnstyledButton>
          <Collapse expanded={why} transitionDuration={0}>
            {why ? (
              <div style={{ color: "var(--mantine-color-dimmed)" }} data-rationale>
                <MarkdownView>{decision.rationale}</MarkdownView>
              </div>
            ) : null}
          </Collapse>
        </>
      ) : null}
    </Card>
  );
}

/** A decided decision as the Decided section shows it: the human's answer (ledger) and where the plan applies it. */
interface DecidedRow {
  id: string;
  question: string;
  choice: string;
  note?: string;
  by?: string;
  at?: string;
  appliedIn?: string;
}

/** decidedRows joins the ledger (what the human decided, authoritative) with the plan's `resolved` (where it applies). */
export function decidedRows(ledger: DecisionLedgerEntry[], resolved: ResolvedDecision[]): DecidedRow[] {
  const rows: DecidedRow[] = ledger.map((e) => ({ ...e, appliedIn: resolved.find((r) => r.id === e.id)?.appliedIn }));
  for (const r of resolved) if (!rows.some((x) => x.id === r.id)) rows.push({ ...r });
  return rows;
}

/** DecidedSection lists the decided decisions above the open ones (ADR-0149 §6). */
function DecidedSection({ rows, body }: { rows: DecidedRow[]; body?: (id: string) => ReactNode }) {
  return (
    <Stack gap={6} data-decided-section>
      <Text fw={600} size="sm">
        Decided
      </Text>
      {rows.map((r) => (
        <Card key={r.id} withBorder padding="xs" radius="sm" data-decided={r.id}>
          <Group gap="xs" wrap="nowrap" align="flex-start">
            <Badge variant="light" color="lime" size="sm">
              {r.id}
            </Badge>
            <Stack gap={2} style={{ flex: 1, minWidth: 0 }}>
              <Text size="sm" fw={500}>
                {r.question}
              </Text>
              <Text size="sm" data-decided-answer>
                {r.choice === "other" || !r.choice ? <i>Other: {r.note}</i> : r.note ? `${r.choice} — ${r.note}` : r.choice}
              </Text>
              <Text size="xs" c="dimmed">
                {r.by ? `decided by ${r.by}` : "decided"}
                {r.at ? <> · <TimeAgo iso={r.at} /></> : null}
                {r.appliedIn ? ` · applied in ${r.appliedIn}` : ""}
              </Text>
              {body ? <div data-decision-body>{body(r.id)}</div> : null}
            </Stack>
          </Group>
        </Card>
      ))}
    </Stack>
  );
}
