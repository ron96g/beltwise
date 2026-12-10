---
title: Artifacts
description: Define typed agent outputs with Markdown contracts and JSON Schemas, and connect them to workflow inputs and outputs.
---

# Artifacts

Artifacts are how a workflow carries useful context between agents and shows results to people. Define an `ArtifactType`
for each meaningful output, then reference its name in a step's `inputs` and `outputs`.

The quickstart's `project-brief` is a Markdown artifact with required sections. This page shows how to define your own.

## Markdown artifact

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: ArtifactType
metadata:
  name: project-brief
spec:
  format: markdown
  description: A concise, cited summary for a human reviewer.
  markdown:
    requiredSections: [Summary, Findings, Recommendations]
    diagrams:
      - purpose: The flow affected by the proposed change
        types: [flowchart, sequenceDiagram]
  export:
    design: true
```

`requiredSections` matches headings case-insensitively. A diagram requirement is satisfied by a Mermaid block of one of
the listed types; invalid Mermaid is returned to the agent for repair instead of being recorded. Both contracts are
optional. `export.design: true` includes the live artifact when a user exports an item's design.

Tell the agent what good content means in its Skill, not only in the ArtifactType. The type checks structure; the Skill
explains purpose, evidence, and quality.

## JSON artifact with a schema

Use draft 2020-12 JSON Schema and a schema version you own:

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: ArtifactType
metadata:
  name: review-summary
spec:
  format: json
  description: A structured review verdict and its actionable findings.
  schema:
    version: "1"
    jsonSchema:
      $schema: https://json-schema.org/draft/2020-12/schema
      type: object
      additionalProperties: false
      required: [verdict, findings]
      properties:
        verdict:
          type: string
          enum: [approve, changes-requested]
        findings:
          type: array
          maxItems: 50
          items:
            type: object
            additionalProperties: false
            required: [path, message]
            properties:
              path:
                type: string
                minLength: 1
              message:
                type: string
                minLength: 1
              suggestion:
                type: string
```

The agent receives the declared output contract and publishes through `publish_artifact`. A non-conforming result is
returned with a structured repair error; it is not recorded as a successful output.

`format` also supports `yaml` and `git-ref`. Use JSON when another step or a renderer benefits from a strict structure;
use Markdown when the main consumer is a person.

## Connect artifacts in a workflow

```yaml
steps:
  - name: research
    agentRef: {name: repository-guide}
    skillRefs: [{name: repository-briefing}]
    inputs: [signal]
    outputs: [project-brief]
  - name: review
    agentRef: {name: reviewer}
    inputs: [signal, project-brief]
    outputs: [review-summary]
```

Inputs arrive as readable files with a short index; the agent reads what it needs on demand. Declare only the inputs the
step actually uses. A declared input that does not exist is visible as missing rather than silently invented.

Every item starts with a `signal` artifact. Include a `signal` ArtifactType in your configuration, as the quickstart
does, and normally make it the first step's input.

## Design useful types

1. Name the user-visible outcome (`implementation-plan`, `research-notes`, `review-summary`), not the agent.
2. Keep one main purpose per type.
3. Start with a small contract and add constraints when agents repeatedly drift.
4. Give every finding or claim room for evidence and uncertainty.
5. Bound arrays and strings where practical.
6. Include Markdown types with `export.design` when they belong in a shareable design document.

Continue with [Workflows](workflows.md) or copy the complete files in
[`examples/quickstart/`](https://github.com/ron96g/beltwise/tree/main/examples/quickstart).
