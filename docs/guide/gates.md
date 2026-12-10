---
title: Gates and clarifications
description: Understand when BELTWISE waits for information, approval, check evidence, or a review decision.
---

# Gates and clarifications

BELTWISE pauses for two different human needs:

| Need | What it means | What you do |
|---|---|---|
| **Clarification** | An agent lacks information and should not guess. | Answer the question and resume. |
| **Approval gate** | The workflow requires a human decision. | Review the covered artifacts and criteria; approve or reject with a reason. |

Both persist as resources, so the item survives a factory restart while it waits.

## Review an approval

The **Action required** area shows the gate's criteria, approver roles, covered artifacts, and where approval or
rejection sends the item. Read the actual artifact, not only its summary. Use inline feedback for specific passages.

- **Approve** when the output satisfies the criteria and you accept the stated next action.
- **Reject** when the producing stage should revise it. Write an actionable reason; the next run receives it.
- **Check publication language carefully.** If the next action opens a pull request, posts a review, or creates an issue,
  approval authorizes that effect.

An optional ApprovalPolicy may approve a narrow low-impact gate from deterministic evidence. Start policies in
`dry-run`, inspect their decisions, and switch to `enforce` only when their selector and rules match your intent.

## Answer a clarification

Answer every required question with the context you would give a teammate. If the Source is bidirectional, a question
may also appear on the original issue; a human answer there can resume the item on a later sync. A factory-authored
comment is marked so it is not mistaken for a human answer.

## Automatic routing

Not every gate needs a person:

- `decision` routes on a step's declared outcome.
- `check` and verification-oriented gates use CheckRun evidence.
- `unit-progress` advances Units only when their declared readiness evidence is complete.
- watch-oriented gates react to review feedback or source state.

A failed or exhausted automatic path becomes visible; it must not loop forever or silently declare success.

## Good gate criteria

Write criteria a reviewer can answer from evidence:

```yaml
criteria:
  - Every finding cites a changed file and explains its user impact.
  - The recommended change stays within the requested scope.
  - Unknowns and unverified claims are named explicitly.
```

Avoid criteria such as “the output is good” or “the agent did its job.” The gate is a user decision point, not a ceremonial
button.
