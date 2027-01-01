"use client";

// The "Action required" panel (ADR-0135 §1): when an item waits for a human, the top of the item says what to do. For an
// open Approval it shows the gate (stage, type, approver roles), its criteria as a checklist, what to review (the
// artifacts the gate covers, inline) and what approve / reject will do; the decision posts through the same-origin
// write seam after a confirm. For an open Clarification it shows the questions and an answer form. The live update
// (ADR-0133 §4) then moves the view.

import { Alert, Anchor, Badge, Button, Card, Checkbox, Code, Collapse, Group, Modal, Stack, Text, Tabs, Textarea, ThemeIcon, Title } from "@mantine/core";
import { notifications } from "@mantine/notifications";
import { IconCheck, IconHandStop, IconX } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useState } from "react";

import type { ArtifactSummary, ClarificationSummary, ItemDetail } from "../lib/api";
import { CONSOLE_PRINCIPAL, answerClarification, decideApproval } from "../lib/api";
import { blockedState } from "../lib/blocked";
import { pendingActions, policyLines, routeLabel, type PendingAction } from "../lib/action";
import { artifactSummarizer } from "./artifacts";
import { parsedValue } from "./artifacts/summaries";
import { DecisionSheet } from "./DecisionSheet";
import { ArtifactBody } from "./ItemPanels";
import { primary } from "./PrimaryHint";

export function ActionPanel({
  detail,
  onOpenStage,
  onOpenRun,
}: {
  detail: ItemDetail;
  onOpenStage: (stage: string) => void;
  onOpenRun: (run: string) => void;
}) {
  const actions = pendingActions(detail);
  if (actions.length === 0) {
    // Blocked with nothing to answer: a loop used all its attempts or a check could not run (ADR-0156).
    const blocked = blockedState(detail);
    if (!blocked) return null;
    return (
      <Stack gap="md" mb="md" data-action-required>
        <ActionCard title={blocked.cause === "publication" ? "a publication failed" : "the item is blocked"}>
          <Text size="sm" style={{ overflowWrap: "anywhere" }} data-blocked data-blocked-cause={blocked.cause}>
            {blocked.reason}
          </Text>
          <Text size="xs" c="dimmed" mt="xs" data-blocked-remedy>
            {blocked.remedy}
          </Text>
          {blocked.details ? <RawDetails details={blocked.details} /> : null}
        </ActionCard>
      </Stack>
    );
  }
  return (
    <Stack gap="md" mb="md" data-action-required>
      {actions.map((action) =>
        action.kind === "approval" ? (
          <ApprovalAction key={action.approval.name} action={action} detail={detail} onOpenStage={onOpenStage} onOpenRun={onOpenRun} />
        ) : (
          action.clarification.decisions?.length ? (
            <ActionCard key={action.clarification.name} title={`decide “${action.clarification.stage}”`}>
              <DecisionSheet clarification={action.clarification} />
            </ActionCard>
          ) : (
            <ClarificationAction key={action.clarification.name} clarification={action.clarification} />
          )
        ),
      )}
    </Stack>
  );
}

/** RawDetails keeps the full error behind a toggle (ADR-0165 §2). */
function RawDetails({ details }: { details: string }) {
  const [open, setOpen] = useState(false);
  return (
    <>
      <Button variant="subtle" size="compact-xs" mt="xs" onClick={() => setOpen((v) => !v)} data-blocked-raw-toggle>
        {open ? "Hide details" : "Show details"}
      </Button>
      <Collapse expanded={open} transitionDuration={0}>
        <Code block mt="xs" style={{ whiteSpace: "pre-wrap", overflowWrap: "anywhere" }} data-blocked-raw>
          {details}
        </Code>
      </Collapse>
    </>
  );
}

function ActionCard({ title, children, sticky = false }: { title: string; children: React.ReactNode; sticky?: boolean }) {
  // A Card clips its overflow, which would stop the decision panel from sticking to the viewport (ADR-0209 §2).
  return (
    <Card withBorder radius="md" style={{ borderColor: "var(--mantine-color-orange-6)", borderWidth: 2, overflow: sticky ? "visible" : undefined }}>
      <Group gap="xs" mb="sm">
        <ThemeIcon color="orange" variant="filled" size="md" radius="sm">
          <IconHandStop size={16} />
        </ThemeIcon>
        <Title order={4}>Action required: {title}</Title>
      </Group>
      {children}
    </Card>
  );
}

function ApprovalAction({
  action,
  detail,
  onOpenStage,
  onOpenRun,
}: {
  action: Extract<PendingAction, { kind: "approval" }>;
  detail: ItemDetail;
  onOpenStage: (stage: string) => void;
  onOpenRun: (run: string) => void;
}) {
  const router = useRouter();
  const { approval, gate } = action;
  // The gate's final artifact (the decision document) first, as in the Result card (ADR-0165 §1).
  const artifacts = [...action.artifacts].reverse();
  const criteria = approval.criteria?.length ? approval.criteria : (gate?.criteria ?? []);
  const approvers = approval.approvers?.length ? approval.approvers : (gate?.approvers ?? []);
  const [checked, setChecked] = useState<string[]>([]);
  const [reason, setReason] = useState("");
  const [confirm, setConfirm] = useState<"approve" | "reject" | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async () => {
    if (!confirm) return;
    setBusy(true);
    try {
      await decideApproval(approval.name, confirm, confirm === "reject" ? reason.trim() : undefined, checked);
      notifications.show({ message: `${approval.stage}: ${confirm === "approve" ? "approved" : "rejected"}`, color: "lime" });
      setConfirm(null);
      router.refresh();
    } catch (err) {
      notifications.show({ message: err instanceof Error ? err.message : "the decision failed", color: "red" });
    } finally {
      setBusy(false);
    }
  };

  return (
    <ActionCard title={`review and decide “${approval.stage}”`} sticky>
      <div data-approval={approval.name} className="sf-decision">
        <Group gap="xs" mb="sm" wrap="wrap">
          <Badge color="orange" variant="light">
            {gate?.type ?? "human-approval"}
          </Badge>
          <Text size="sm" c="dimmed">
            gate at stage{" "}
            <Text
              span
              fw={600}
              c="var(--mantine-color-anchor)"
              style={{ cursor: "pointer" }}
              onClick={() => onOpenStage(approval.stage)}
            >
              {approval.stage}
            </Text>
            {approvers.length ? ` · approvers: ${approvers.join(", ")}` : ""}
          </Text>
        </Group>
        <div className="sf-decision-grid">
          <ReviewTabs artifacts={artifacts} detail={detail} onOpenRun={onOpenRun} />
          <Stack gap="sm" className="sf-decision-panel" data-decision-panel>
            {policyLines(approval).length ? (
              <Alert color="blue" variant="light" p="xs" data-policy-note>
                {policyLines(approval).map((l) => (
                  <Text size="xs" key={l}>
                    {l}
                  </Text>
                ))}
              </Alert>
            ) : null}
            {criteria.length ? (
              <Stack gap={6} data-criteria>
                <Text fw={600} size="sm">
                  Criteria
                </Text>
                {criteria.map((c) => (
                  <Checkbox
                    key={c}
                    label={c}
                    checked={checked.includes(c)}
                    onChange={(e) => {
                      const on = e.currentTarget.checked;
                      setChecked((prev) => (on ? [...prev, c] : prev.filter((x) => x !== c)));
                    }}
                  />
                ))}
              </Stack>
            ) : null}
            <Stack gap={4} data-routes>
              <Text size="sm">
                <b>Approve</b> {routeLabel(gate?.onApprove)}.
              </Text>
              <Text size="sm">
                <b>Reject</b> {routeLabel(gate?.onReject)}; your reason is delivered to the agents that redo the work.
              </Text>
            </Stack>
            <div data-primary-scope data-approval-form>
              <Textarea
                label="Reason (required to reject)"
                value={reason}
                onChange={(e) => setReason(e.currentTarget.value)}
                autosize
                minRows={2}
                mb="sm"
              />
              <Group>
                <Button color="lime" leftSection={<IconCheck size={16} />} onClick={() => setConfirm("approve")} {...primary(reason.trim() === "")}>
                  Approve
                </Button>
                <Button
                  color="red"
                  variant="light"
                  leftSection={<IconX size={16} />}
                  disabled={reason.trim() === ""}
                  {...primary(reason.trim() !== "")}
                  onClick={() => setConfirm("reject")}
                >
                  Reject
                </Button>
              </Group>
            </div>
            {approvers.length ? (
              <Alert color="gray" variant="light" p="xs" data-approver-note>
                <Text size="xs">
                  {detail.collaboration ? (
                    <>
                      Approver roles ({approvers.join(", ")}) are enforced: you must be signed in with one of these roles to
                      decide, and the decision is recorded under your signed-in identity.
                    </>
                  ) : (
                    <>
                      The console runs without sign-in (loopback mode): anyone using it can decide, and the decision is recorded
                      as “{CONSOLE_PRINCIPAL}”. Approver roles ({approvers.join(", ")}) are shown, not enforced.
                    </>
                  )}
                </Text>
              </Alert>
            ) : null}
          </Stack>
        </div>

        <Modal opened={confirm !== null} onClose={() => setConfirm(null)} title={confirm === "approve" ? "Approve this gate?" : "Reject this gate?"} centered>
          <Text size="sm" mb="md">
            {confirm === "approve"
              ? `The item ${routeLabel(gate?.onApprove)}.`
              : `The item ${routeLabel(gate?.onReject)} and the reason is delivered to the agents.`}{" "}
            {checked.length}/{criteria.length} criteria ticked.
          </Text>
          <Group justify="flex-end">
            <Button variant="default" onClick={() => setConfirm(null)}>
              Cancel
            </Button>
            <Button color={confirm === "approve" ? "lime" : "red"} loading={busy} onClick={submit} {...primary()}>
              {confirm === "approve" ? "Confirm approve" : "Confirm reject"}
            </Button>
          </Group>
        </Modal>
      </div>
    </ActionCard>
  );
}

/**
 * ReviewTabs shows the artifacts a gate covers one at a time, a tab per artifact type (ADR-0209 §2): each opens with its
 * registered summary and a preview that "Read full" expands inline.
 */
function ReviewTabs({ artifacts, detail, onOpenRun }: { artifacts: ArtifactSummary[]; detail: ItemDetail; onOpenRun: (run: string) => void }) {
  const [tab, setTab] = useState<string | null>(artifacts[0]?.name ?? null);
  if (artifacts.length === 0) {
    return (
      <Text size="sm" c="dimmed" fs="italic" data-review>
        No artifact to review was found; open the stage for the runs.
      </Text>
    );
  }
  const panel = (a: ArtifactSummary) => {
    const Summary = artifactSummarizer(a.type);
    return (
      <Stack gap="xs" pt="sm">
        <Group justify="space-between" gap="xs">
          {artifacts.length === 1 ? (
            <Text size="sm" fw={600} ff="monospace">
              {a.type}
            </Text>
          ) : (
            <span />
          )}
          {a.producedBy ? (
            <Anchor component="button" type="button" size="xs" onClick={() => onOpenRun(a.producedBy!.name)}>
              produced by {a.producedBy.name}
            </Anchor>
          ) : null}
        </Group>
        {Summary ? (
          <div data-review-summary>
            <Summary artifact={a} value={parsedValue(a)} detail={detail} />
          </div>
        ) : null}
        <ArtifactBody artifact={a} />
      </Stack>
    );
  };
  return (
    <div data-review style={{ minWidth: 0 }}>
      <Text fw={600} size="sm">
        What to review
      </Text>
      {artifacts.length === 1 ? (
        <div data-review-artifact={artifacts[0]!.type}>{panel(artifacts[0]!)}</div>
      ) : (
        <Tabs value={tab} onChange={setTab} keepMounted={false}>
          <Tabs.List>
            {artifacts.map((a) => (
              <Tabs.Tab key={a.name} value={a.name} ff="monospace" data-review-tab={a.type}>
                {a.type}
              </Tabs.Tab>
            ))}
          </Tabs.List>
          {artifacts.map((a) => (
            <Tabs.Panel key={a.name} value={a.name} data-review-artifact={a.type}>
              {panel(a)}
            </Tabs.Panel>
          ))}
        </Tabs>
      )}
    </div>
  );
}

function ClarificationAction({ clarification }: { clarification: ClarificationSummary }) {
  const router = useRouter();
  const questions = clarification.questions ?? [];
  const [answers, setAnswers] = useState<string[]>(questions.map(() => ""));
  const [busy, setBusy] = useState(false);
  const ready = answers.every((a) => a.trim() !== "");

  const submit = async () => {
    setBusy(true);
    try {
      await answerClarification(clarification.name, answers.map((a) => a.trim()));
      notifications.show({ message: `${clarification.stage}: answers sent`, color: "lime" });
      router.refresh();
    } catch (err) {
      notifications.show({ message: err instanceof Error ? err.message : "the answers failed", color: "red" });
    } finally {
      setBusy(false);
    }
  };

  return (
    <ActionCard title={`answer the questions of “${clarification.stage}”`}>
      <Stack gap="sm" data-clarification={clarification.name} data-primary-scope>
        {questions.map((q, i) => (
          <Textarea
            key={i}
            label={q}
            value={answers[i] ?? ""}
            onChange={(e) => {
              const v = e.currentTarget.value;
              setAnswers((prev) => prev.map((x, j) => (j === i ? v : x)));
            }}
            autosize
            minRows={1}
          />
        ))}
        <Group>
          <Button onClick={submit} disabled={!ready} loading={busy} {...primary()}>
            Send answers
          </Button>
        </Group>
      </Stack>
    </ActionCard>
  );
}
