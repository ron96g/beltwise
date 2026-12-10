---
title: Daily use
description: Create work, watch progress, inspect artifacts and evidence, respond to agents, and control publication from the console.
---

# Daily use

The console is organized around the work that needs your attention. The board groups items by queued, running, needs
you, blocked or failed, and done; the items list provides search and filtering.

## Create work

Choose **New item**, then provide:

- a concrete title and desired outcome;
- background and constraints agents should not have to guess;
- the Workflow that should process it;
- the Repositories it may read or change.

You can also apply a WorkItem resource:

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: WorkItem
metadata:
  name: improve-getting-started
spec:
  title: Improve the getting-started guide
  description: Find one preventable onboarding failure and propose a small documentation change.
  context: Stay within the public user guide. Do not publish a change.
  sourceRef: {name: manual}
  workflowRef: {name: guided-review}
  repositoryRefs: [{name: beltwise}]
```

The Workflow and Repository choices are fixed for the item's lifetime. Create a follow-up if you need a different flow.

## Watch and inspect

An item's page shows its phases and stages, current activity, typed artifacts, checks, and failures. Open a stage or run
to inspect what it read and produced. Live activity and transcripts help distinguish useful work from a stalled item.

Use **Export** to download the item's design as a single Markdown document when its workflow produces exportable design
artifacts.

## Respond when an item needs you

- **Clarification:** answer the agent's question and resume the item.
- **Approval:** review the artifact and criteria, then approve or reject. A rejection reason is delivered to the next
  attempt, so say what must change.
- **Blocked or failed:** read the named reason and the failed child run or check before restarting.

See [Gates and clarifications](gates.md).

## Give precise feedback

Select a passage in a rendered artifact to leave anchored feedback or ask the producing agent a read-only question.
Submit related notes together. The next attempt receives the selected quote and your comment, which is more useful than
“make it better.”

Rivet, the console assistant, can help find resources, explain an item, and prepare actions. A person confirms any
console action; an assistant does not independently approve a gate or publish work.

## Restart or review a newer revision

Use **Restart** to redo an item from a chosen stage or step while preserving earlier output as history. For an imported
change request, **Refresh from source** checks its current state; **Re-review at latest** deliberately moves the review
to the new head and restarts the flow.

## Import from a source

The **Sync** menu lists syncable Sources and reports how many items were created or updated. Polling Sources also sync
on their configured interval. A repeated sync is idempotent, and a change request remains pinned to its imported
revision until you choose to re-review it.

See [Connect a source](how-to/sync-from-a-source.md).
