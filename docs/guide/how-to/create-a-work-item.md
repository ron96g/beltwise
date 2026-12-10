---
title: Create a work item
description: Start BELTWISE work from the console or a WorkItem resource with an explicit workflow and repository.
---

# Create a work item

## From the console

1. Open **New item**.
2. Write a title and the outcome you want. Include constraints, relevant links, and a useful definition of done.
3. Choose the Workflow and one or more Repositories.
4. Add optional context agents should know, then create the item.

Creating a WorkItem can invoke a model. Make sure its ModelProvider and Repository are configured first.

## From YAML

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: WorkItem
metadata:
  name: improve-getting-started
spec:
  title: Improve the getting-started guide
  description: Find one preventable onboarding failure and recommend a small fix.
  context: Stay within the public guide. Do not publish anything.
  sourceRef: {name: manual}
  workflowRef: {name: guided-review}
  repositoryRefs: [{name: beltwise}]
```

```bash
kubectl apply -f workitem.yaml
kubectl get workitem improve-getting-started -w
```

## Write a useful request

Include the user problem, desired outcome, important constraints, and what evidence would satisfy you. Do not put tokens
or other secrets in the description or context. The item's Workflow and Repository choices are fixed after creation;
use a follow-up item for a different configuration.

Next: [Daily use](../user-journey.md) and [Review a gate](review-and-approve-a-gate.md).
