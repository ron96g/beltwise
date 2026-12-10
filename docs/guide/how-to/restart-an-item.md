---
title: Restart an item
description: Redo a BELTWISE workflow from a chosen stage or step without losing the earlier run and artifact history.
---

# Restart an item

Use **Restart** when new context, corrected configuration, or review feedback requires another pass.

1. Open the item and choose **Restart**.
2. Select the stage to re-enter. For a multi-step stage, you can select a specific later step.
3. Confirm the restart. Earlier stages keep their live output; the restarted and later work becomes superseded history
   and no longer supplies gate evidence.

Restarting from a step keeps the stage's earlier step results and reuses their artifacts. Restarting the first step is a
stage restart.

For an imported pull or merge request whose head moved, prefer **Re-review at latest**: it updates the pinned revision
and restarts the review together. A restart alone reuses the item's current pinned revision.
