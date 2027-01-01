# Generic BELTWISE quickstart

This overlay is a minimal public example, not a personal installation manifest. It defines:

- a public `beltwise` Repository;
- a read-only SandboxProfile;
- an OpenAI-compatible ModelProvider whose credential is referenced as the `openai/api-key` Secret;
- one repository-guide Agent and repository-briefing Skill;
- `signal` and `project-brief` ArtifactTypes;
- a `guided-review` Workflow with a human-approval gate;
- a `manual` Source with those defaults;
- an example `RoleMapping` that maps generic IdP group names (`sso-tech-leads`, …) to the factory's internal roles
  (`tech-lead`, `developer`, `viewer`, `operator`, ADR-0223); it is inert until you configure OIDC with a matching
  issuer, so replace its issuer and group names with your identity provider's and bind the internal roles as
  Kubernetes `Group` subjects in `RoleBinding`s.

Apply the definitions with `kubectl apply -k examples/quickstart`, or use the repository root's `./install.sh` to create
an isolated kind installation. Configure the model provider Secret before applying `workitem.yaml`; the WorkItem is
intentionally excluded from the Kustomize overlay so installation never starts model usage automatically.

These resources contain no private repository, source, credential, or personal workflow configuration. Copy them into
your own configuration repository and replace the repository, models, prompts, and policies with your own.
