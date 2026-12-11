#!/usr/bin/env bash
# Brings the whole factory up on a kind cluster (created by ./hack/kind/cluster.sh): the CRDs, the manager in-cluster
# with the kubernetes data-plane backend, the run namespace and its NetworkPolicies, and the runtime listener's TLS.
#
#   make kind-up KIND_UP_CLUSTER=factory                  # local build (config/kind)
#   make kind-up-release KIND_UP_CLUSTER=factory          # published GHCR images (config/release, ADR-0219)
#
# FACTORY_KUSTOMIZE_DIR/FACTORY_RUNS_DIR override what gets built (a local path or a remote
# `github.com/org/repo/path?ref=tag` kustomize base) so this script also runs standalone, fetched by ./install.sh
# without a local checkout (ADR-0219); it reads no other repository-relative file.
#
# Idempotent. Definitions are applied separately (a private installation overlay or examples/quickstart, ADR-0202).
set -euo pipefail

name=${1:-factory}
ctx="kind-$name"
manager_ns=controlplane-system
runs_ns=factory-runs
KUBECTL=${KUBECTL:-kubectl}
kustomize_dir=${FACTORY_KUSTOMIZE_DIR:-config/kind}
runs_dir=${FACTORY_RUNS_DIR:-config/runs}
KUSTOMIZE=${KUSTOMIZE:-}
if [ -z "$KUSTOMIZE" ]; then
  if [ -x ./bin/kustomize ]; then KUSTOMIZE=./bin/kustomize; elif command -v kustomize >/dev/null 2>&1; then KUSTOMIZE=kustomize; fi
fi
k() { "$KUBECTL" --context "$ctx" "$@"; }
# A standalone kustomize binary is preferred (pinned version, dev/CI); without one, kubectl's own built-in kustomize
# applies directly, so the installer needs no extra binary.
build_apply() {
  local dir=$1
  shift
  if [ -n "$KUSTOMIZE" ]; then
    "$KUSTOMIZE" build "$dir" | k apply "$@" -f -
  else
    k apply -k "$dir" "$@"
  fi
}

echo "applying the CRDs, the manager and the kubernetes backend to $ctx ($kustomize_dir)"
build_apply "$kustomize_dir" --server-side --force-conflicts
echo "applying the run namespace ($runs_ns) ($runs_dir)"
build_apply "$runs_dir"

# The runtime listener's TLS (ADR-0187 §1, docs/security.md §6a). The pods reach the listener by the Service's
# ClusterIP under the name `factory-runtime`, so the certificate carries that name; the CA is mounted into the pods.
if k -n "$manager_ns" get secret factory-runtime-tls >/dev/null 2>&1; then
  echo "runtime TLS Secret already present"
else
  echo "creating the runtime listener's TLS (self-signed; a real cluster uses cert-manager or a Secret)"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 365 \
    -keyout "$tmp/ca.key" -out "$tmp/ca.crt" -subj "/CN=factory-runtime-ca" >/dev/null 2>&1
  cat >"$tmp/san.cnf" <<'EOF'
[ext]
subjectAltName=DNS:factory-runtime,DNS:controlplane-factory-runtime.controlplane-system.svc
EOF
  openssl req -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes \
    -keyout "$tmp/tls.key" -out "$tmp/tls.csr" -subj "/CN=factory-runtime" >/dev/null 2>&1
  openssl x509 -req -in "$tmp/tls.csr" -CA "$tmp/ca.crt" -CAkey "$tmp/ca.key" -CAcreateserial \
    -out "$tmp/tls.crt" -days 365 -extfile "$tmp/san.cnf" -extensions ext >/dev/null 2>&1
  k -n "$manager_ns" create secret tls factory-runtime-tls --cert="$tmp/tls.crt" --key="$tmp/tls.key"
  k -n "$runs_ns" create secret generic factory-runtime-ca --from-file=ca.crt="$tmp/ca.crt"
fi
# The egress proxy (ADR-0202) verifies the runtime listener with the same CA, from the manager's namespace.
if ! k -n "$manager_ns" get secret factory-runtime-ca >/dev/null 2>&1; then
  k -n "$runs_ns" get secret factory-runtime-ca -o jsonpath='{.data.ca\.crt}' | base64 -d >"${TMPDIR:-/tmp}/factory-runtime-ca.crt"
  k -n "$manager_ns" create secret generic factory-runtime-ca --from-file=ca.crt="${TMPDIR:-/tmp}/factory-runtime-ca.crt"
  rm -f "${TMPDIR:-/tmp}/factory-runtime-ca.crt"
fi

# A network without a direct internet route (a corporate proxy): FACTORY_EGRESS_UPSTREAM_PROXY=http://host:port sends
# the egress proxy's approved tunnels through it, and a NetworkPolicy lets the proxy pods (only) reach it.
if [ -n "${FACTORY_EGRESS_UPSTREAM_PROXY:-}" ]; then
  up_hostport=${FACTORY_EGRESS_UPSTREAM_PROXY#*://}
  up_hostport=${up_hostport##*@}
  up_hostport=${up_hostport%%/*}
  up_host=${up_hostport%:*}
  up_port=${up_hostport##*:}
  [ "$up_port" = "$up_hostport" ] && up_port=80
  up_ip=$(getent ahostsv4 "$up_host" | awk 'NR==1{print $1}')
  [ -n "$up_ip" ] || { echo "cannot resolve the upstream proxy $up_host" >&2; exit 1; }
  echo "egress proxy: tunnelling through the upstream proxy $up_host ($up_ip:$up_port)"
  k -n "$manager_ns" set env deploy/controlplane-factory-egress FACTORY_EGRESS_UPSTREAM_PROXY="$FACTORY_EGRESS_UPSTREAM_PROXY" >/dev/null
  k apply -f - <<EOF
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: controlplane-factory-egress-upstream
  namespace: $manager_ns
spec:
  podSelector:
    matchLabels:
      app.kubernetes.io/name: factory-egress
  policyTypes: [Egress]
  egress:
    - to:
        - ipBlock:
            cidr: $up_ip/32
      ports:
        - protocol: TCP
          port: $up_port
EOF
fi

echo "waiting for the manager"
k -n "$manager_ns" rollout status deploy/controlplane-controller-manager --timeout=300s

# The console on 127.0.0.1:7890. A cluster made by cluster.sh maps it already; an older cluster cannot gain a port
# mapping without being recreated, so a small restarting bridge container forwards to the node's NodePort instead.
node="$name-control-plane"
bridge="kind-$name-console"
if docker port "$node" 2>/dev/null | grep -q '^30789/'; then
  echo "console mapped by the kind cluster"
elif [ "$(docker inspect -f '{{.State.Running}}' "$bridge" 2>/dev/null)" = true ]; then
  echo "console bridge $bridge already running"
else
  docker rm -f "$bridge" >/dev/null 2>&1 || true
  echo "starting the console bridge $bridge (127.0.0.1:7890 -> $node:30789)"
  docker run -d --name "$bridge" --restart unless-stopped --network kind -p 127.0.0.1:7890:7890 \
    alpine/socat -d TCP-LISTEN:7890,fork,reuseaddr "TCP:$node:30789" >/dev/null
fi

cat <<EOF

The factory is up on $ctx. Next:

  1. apply your definitions overlay (Agent, Skill, Workflow, SandboxProfile, ModelProvider, Repository, Source):
       kubectl --context $ctx apply -k <your-definitions-overlay>
     The public generic example is examples/quickstart/; personal configuration can stay in a separate private overlay.
  2. give the model provider its key: create the Secret its secretRef names (docs/guide/getting-started.md)
  3. open the console: http://127.0.0.1:7890 (a sidecar of the manager; no port-forward needed).
     For console feature work only: make kind-console (forwards the UI API, runs the Next dev server on :3000)
  4. create a work item (kubectl apply -f item.yaml, or the console's New item button)

Notes: runs execute in the $runs_ns namespace under the gvisor isolation class. Checks whose profile asks for network
"allowlist" reach only the profile's allowed hosts through the factory-egress proxy (ADR-0202); "open" is refused. Checks
share their profile's caches through the claim factory-cache-<profile> in $runs_ns (ADR-0203); delete it to clear one.
EOF
