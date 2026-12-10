import { policyLines } from "../lib/action";
import { Box, Card, Group, Text } from "@mantine/core";
import type { ReactNode } from "react";

import type { CheckSummary, ItemDetail as ItemDetailData } from "../lib/api";
import { downgradeLabel, downgradeOf } from "../lib/result";
import { phaseTone, resultTone, summariseCheck } from "../lib/view";
import { workflowSteps } from "../lib/workflow";
import { TextLink } from "./AppLink";
import { Badge } from "./Badge";
import { Panel } from "./Panel";
import { WorkflowSteps } from "./WorkflowSteps";

/**
 * ItemDetail renders one item's evidence, its workflow steps and a panel per child kind (ADR-0105 §2, ADR-0106 §1,
 * ADR-0108 §4). It is the content of the phase-centric item view's "Details" disclosure (ADR-0112 §1): the item header
 * lives in `ItemView`, so it is not repeated here. It is presentational — props in — so it renders in tests inside a
 * `MantineProvider`; its links use Next's client-side router (ADR-0111 §1) so a run stays inside the mounted shell.
 */
export function ItemDetail({
  detail,
  onOpenStage,
  onOpenRun,
}: {
  detail: ItemDetailData;
  /** Opens the stage drawer for a stage (optional; the item view wires it). */
  onOpenStage?: (stage: string) => void;
  /** Opens the run inspector for a run (optional; the item view wires it). */
  onOpenRun?: (run: string) => void;
}) {
  const { item } = detail;
  const itemHref = `/items/${encodeURIComponent(item.name)}`;
  return (
    <div>
      <Evidence lastCheck={item.lastCheck} />

      {detail.workflow && detail.workflow.stages.length > 0 ? (
        <WorkflowSteps
          steps={workflowSteps(detail.workflow.stages, item.stage, item.phase)}
          phase={item.phase}
          stage={item.stage}
          onSelectStage={onOpenStage}
        />
      ) : null}

      <Panel item={item.name} title="Runs" count={detail.runs.length} empty="No runs yet.">
        {detail.runs.map((run) => (
          <Child
            key={run.name}
            name={run.name}
            phase={run.phase}
            href={`${itemHref}?run=${encodeURIComponent(run.name)}`}
            onInspect={onOpenRun ? () => onOpenRun(run.name) : undefined}
          >
            <Field label="Stage / step">
              {run.stage}/{run.step}
            </Field>
            {run.result?.outcome ? <Field label="Outcome">{run.result.outcome}</Field> : null}
            {run.message ? <Field label="Message">{run.message}</Field> : null}
            {run.exportRef ? <Field label="Export">{run.exportRef.slice(0, 8)}</Field> : null}
          </Child>
        ))}
      </Panel>

      <Panel item={item.name} title="Checks" count={detail.checks.length} empty="No checks yet.">
        {detail.checks.map((check) => (
          <Child key={check.name} name={check.check} phase={check.phase}>
            <Field label="Result">
              {check.result ? (
                <Badge label={check.result} tone={resultTone(check.result)} />
              ) : (
                <Text span c="dimmed">
                  pending
                </Text>
              )}
            </Field>
            <Field label="Commit">
              <Text span ff="monospace" size="xs">
                {check.commit.slice(0, 8)}
              </Text>
            </Field>
            {check.message ? <Field label="Message">{check.message}</Field> : null}
          </Child>
        ))}
      </Panel>

      <Panel item={item.name} title="Workspaces" count={detail.workspaces.length} empty="No workspaces yet.">
        {detail.workspaces.map((workspace) => (
          <Child key={workspace.name} name={workspace.repository} phase={workspace.phase}>
            {workspace.baseCommit ? (
              <Field label="Base commit">
                <Text span ff="monospace" size="xs">
                  {workspace.baseCommit.slice(0, 8)}
                </Text>
              </Field>
            ) : null}
            {workspace.message ? <Field label="Message">{workspace.message}</Field> : null}
          </Child>
        ))}
      </Panel>

      <Panel item={item.name} title="Approvals" count={detail.approvals.length} empty="No approvals yet.">
        {detail.approvals.map((approval) => (
          <Child key={approval.name} name={approval.stage} phase={approval.phase}>
            <Field label="Decision">{approval.decision || "pending"}</Field>
            {approval.decidedBy ? <Field label="Decided by">{approval.decidedBy}</Field> : null}
            {policyLines(approval).length ? <Field label="Approval policy">{policyLines(approval).join("; ")}</Field> : null}
          </Child>
        ))}
      </Panel>

      <Panel item={item.name} title="Clarifications" count={detail.clarifications.length} empty="No clarifications yet.">
        {detail.clarifications.map((clarification) => (
          <Child key={clarification.name} name={clarification.stage} phase={clarification.phase}>
            {(clarification.questions ?? []).map((question, i) => (
              <Field key={`q${i}`} label="Question">
                {question}
              </Field>
            ))}
            {(clarification.answers ?? []).map((answer, i) => (
              <Field key={`a${i}`} label="Answer">
                {answer}
              </Field>
            ))}
          </Child>
        ))}
      </Panel>

      <Panel item={item.name} title="Outbox" count={detail.outbox.length} empty="No outbound effects yet.">
        {detail.outbox.map((message) => (
          <Child key={message.name} name={message.action} phase={message.phase}>
            <Field label="Attempts">{message.attempts}</Field>
            {message.externalId ? <Field label="External id">{message.externalId}</Field> : null}
            {downgradeOf(message) ? <Field label="Posted">{downgradeLabel(downgradeOf(message)!)}</Field> : null}
            {message.message ? <Field label="Message">{message.message}</Field> : null}
          </Child>
        ))}
      </Panel>
    </div>
  );
}

/** Evidence shows the check behind the item's last routing decision, or an explicit empty state. */
function Evidence({ lastCheck }: { lastCheck?: CheckSummary }) {
  return (
    <Card mb="md">
      <Text size="xs" fw={600} c="dimmed" tt="uppercase" mb="xs">
        Evidence
      </Text>
      {lastCheck ? (
        <Group gap="sm" wrap="wrap">
          <Badge label={lastCheck.result} tone={resultTone(lastCheck.result)} />
          <Text size="xs" ff="monospace">
            {summariseCheck(lastCheck)}
          </Text>
        </Group>
      ) : (
        <Text size="sm" c="dimmed" fs="italic">
          No check has run yet.
        </Text>
      )}
    </Card>
  );
}

/** Child is one row inside a panel: a name (optionally a transcript link), a status badge and its fields. */
function Child({
  name,
  phase,
  href,
  onInspect,
  children,
}: {
  name: string;
  phase: string;
  href?: string;
  onInspect?: () => void;
  children?: ReactNode;
}) {
  return (
    <li style={{ border: "1px solid var(--mantine-color-default-border)", borderRadius: "var(--mantine-radius-sm)", padding: "10px 14px" }}>
      <Group gap="sm" wrap="wrap">
        {href ? (
          <TextLink href={href} fw={600} c="var(--mantine-color-anchor)">
            {name}
          </TextLink>
        ) : (
          <Text fw={600}>{name}</Text>
        )}
        <Badge label={phase} tone={phaseTone(phase)} />
        {onInspect ? (
          <Text
            component="button"
            type="button"
            size="xs"
            c="cyan"
            style={{ cursor: "pointer", background: "none", border: 0, padding: 0 }}
            onClick={onInspect}
          >
            Inspect
          </Text>
        ) : null}
      </Group>
      {children ? (
        <Box
          component="dl"
          mt="xs"
          style={{ display: "grid", gridTemplateColumns: "max-content 1fr", gap: "4px 16px", margin: 0, alignItems: "baseline" }}
        >
          {children}
        </Box>
      ) : null}
    </li>
  );
}

/** Field is one label/value pair inside a child row. */
function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <Text component="dt" size="xs" fw={500} c="dimmed" tt="uppercase" style={{ margin: 0 }}>
        {label}
      </Text>
      <Text component="dd" size="sm" style={{ margin: 0, minWidth: 0, overflowWrap: "anywhere" }}>
        {children}
      </Text>
    </>
  );
}
