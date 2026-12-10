# ADR-0218: Repository renamed to Beltwise

- **Status:** Accepted
- **Date:** 2026-12-10

## Context

The project already uses the Beltwise name in its product documentation, while its repository and canonical import
paths still use `software-factory-v2`. The repository move is also an intentional boundary: the new repository starts
from the reviewed current tree without carrying forward the previous Git history.

## Decision

1. The canonical repository is `github.com/ron96g/beltwise`; its local checkout and package identifiers use `beltwise`.
2. The Go module is `github.com/ron96g/beltwise/controlplane`. Active source, generated metadata, workflows, package
   manifests, installation instructions, and agent configuration use the new repository and product names.
3. The new repository starts with one root commit on `main`. Old branches, tags, releases, and commit history are not
   imported. The previous GitHub repository remains unchanged as the historical record.
4. Existing ADRs remain append-only. Mentions of the former repository inside numbered ADRs are historical context and
   are not rewritten. The quickstart acceptance test retains the former repository URL only as a forbidden-value
   regression guard.
5. The separate `software-factory-manifests` repository and the read-only v1 `software-factory` reference are not
   renamed or otherwise changed. The Kubernetes API group remains `factory.ai-dlc.io`.

## Consequences

- Consumers must clone the new repository and use its Go module path; no compatibility history is retained in Git.
- Repository settings, credentials, GitHub Pages, and branch protection are configured independently in Beltwise.
- Historical ADRs can contain the former name; current code and operational documentation must not.
