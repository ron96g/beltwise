---
title: Review and approve a gate
description: Evaluate covered artifacts, give anchored feedback, and approve or reject a BELTWISE gate deliberately.
---

# Review and approve a gate

1. Open the item showing **Needs you** or **AwaitingApproval**.
2. In **Action required**, read the gate's criteria, approver roles, and where each decision sends the item.
3. Open the covered artifacts and relevant check evidence. Select a passage to ask the producing agent a read-only
   question or leave anchored feedback.
4. Check whether a publication effect follows approval.
5. Choose **Approve** only when the output and next action are acceptable. Otherwise reject with a specific reason.

A rejection returns to the stage named by `onReject`. Its next run receives your reason and submitted feedback, so name
the expected correction rather than writing only “rejected.”

If an ApprovalPolicy is attached, its recorded signals explain a policy approval. A dry-run policy records what it would
do while leaving the decision to you.

See [Gates and clarifications](../gates.md).
