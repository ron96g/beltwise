# ADR-0214: Ended pods of terminal runs and checks are reaped after a retention

- **Status:** Accepted
- **Date:** 2026-12-09
- **Amends:** ADR-0187 Resolved question 9 (the orphan reaper)

## Context

On the kubernetes backend the run namespace filled with ended runner and check pods (hundreds Completed, tens Error)
with their token Secrets and job ConfigMaps. The reaper removed only orphans (an owner that no longer exists) and
ended discussion pods; AgentRuns and CheckRuns are kept as history and never deleted, so their pods stayed forever.

## Decision

1. A live owner's objects (pod, Secret, ConfigMap) are reaped when the owner is **terminal** and its pods have ended
   past a **retention**. `OwnerKind` gains a per-kind `Terminal(owner) (done, since)` hook (rule 4): an AgentRun in
   `Succeeded`/`Failed`, a CheckRun in `Succeeded`/`Failed`, `since` = the `Ready` condition's last transition.
   Discussions keep `ReapEnded`; the orphan path is unchanged.
2. Terminal means consumed: both controllers write the terminal status only after the backend's `Poll` returned
   (the log tail of a failed pod is read inside `Poll`; a check's log and result are read there too), after the
   export was ingested (the bundle lives in the manager's `RunFiles`, not the pod) and the reported transcript was
   recorded. A terminal owner never reconciles further, so nothing reads the pod, its Secret or its ConfigMap
   afterwards. Exceptions, with no pod output to keep: a superseded in-flight run is cancelled (its pod and token
   deleted) before it is marked Failed, and the pre-start failures (`r.fail` before `StartRun` returns: profile,
   session, token, agent, candidate, start errors) never had a pod that reported anything. The token in the Secret is
   revoked at terminal (`revoke`, `endRun`). A reaped egress Secret is not re-adopted, and at startup
   `RestoreEgress` skips the egress Secret of a terminal or deleted CheckRun, so terminal checks' Secrets are not
   re-granted.
   **Dependency:** terminal phases are never reset. A retry (C29) must create a new AgentRun/CheckRun under a new
   name rather than move a terminal one back to Running, or its pod could be reaped mid-run.
3. Retention by pod outcome: all pods `Succeeded` (or none left) → `--reap-succeeded-after` (default 10m); any
   `Failed`, `Unknown` or still `Pending` (stuck init) pod → `--reap-failed-after` (default 24h, for debugging).
   Measured from the latest container `finishedAt`, else the owner's completion; with neither, nothing is reaped. A
   `Running` pod is never reaped. An owner whose pod is already gone has its Secret/ConfigMap reaped after the
   succeeded retention.
4. The sweep runs every `--reap-interval` (default 2m, was 10m), deletes at most 200 owners' objects per sweep, and
   logs the count each sweep. No new CRD field.

## Consequences

- The run namespace holds only in-flight work, recent successes and a day of failures.
- A failed pod's logs disappear after a day; its message and log tail stay on the owner's status.
