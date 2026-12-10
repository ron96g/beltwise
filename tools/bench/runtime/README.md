# Sandbox runtime benchmark (ADR-0198)

A throwaway harness comparing `runc`, gVisor (`runsc`) and Kata Containers (Cloud Hypervisor) for the factory's
sandboxed workloads. It does not use the factory's code paths: K1 (ADR-0187) does not exist yet, so the pods stand
in for runner and check pods.

## Setup

```bash
# host prerequisites: /dev/kvm, /dev/vhost-vsock, /dev/vhost-net; and with several kind clusters:
sudo sysctl -w fs.inotify.max_user_instances=1024
kind create cluster --config kind.yaml                 # cluster "rtbench", KVM + vhost devices passed in
./install-gvisor.sh                                    # pinned gVisor release, sha512-checked, `runsc` handler
helm --kube-context kind-rtbench install kata-deploy \
  oci://ghcr.io/kata-containers/kata-deploy-charts/kata-deploy --version 4.4.0 -n kube-system
kubectl --context kind-rtbench apply -f runtimeclasses.yaml   # `gvisor` → runsc (Kata's classes come from the chart)
git -C ../../.. archive --format=tar <commit> controlplane ui > src.tar
docker build -t rtbench:<commit> . && kind load docker-image rtbench:<commit> --name rtbench
REPS=5 ./run.sh                                        # → results/results.csv, results/results-summary.md
```

Always pass `--context kind-rtbench`: the current context can change underneath you.

## Scenarios

| Scenario | What it stands for | Metrics |
|---|---|---|
| `start` | a pod that only starts node — the floor of an agent run's / discussion's start | `pod_wall`: apply → Succeeded |
| `agent` | an agent run's file/git activity without the model (`agent-sim.mjs`: read, grep, edit, diff, bundle) | `wall` in the pod, `pod_wall` |
| `go` | a Go readiness check on `controlplane/` | `cold_build`, `vet`, `warm_build` (after a one-file change) |
| `npm` | a Node check's install on `ui/` (offline from a pre-filled cache) | `ci1`, `ci2` |
| `density` | 8 concurrent idle pods (fan-out branches) | `all_running`, `mem_per_pod_mb` (node container delta / 8) |

The checkout lives in an `emptyDir` as in K1; module and npm caches are in the image (no network).

## Known limits

- One node, under WSL2: Kata runs **nested** (KVM inside a Hyper-V guest) and gVisor uses the `systrap` platform;
  absolute numbers are worse than on bare metal or a managed offering. Compare ratios, and re-run on a KVM-capable
  cluster before deciding defaults.
- `kata-qemu` fails nested here (vsock timeout); only `kata-clh` is measured, the class ADR-0198 targets.
- The kata-deploy Helm `--wait` timed out while the node was NotReady (inotify); the install itself completed.
- Memory per pod is the node container's delta and includes kubelet/containerd noise; treat it as an estimate.
