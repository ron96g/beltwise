#!/usr/bin/env bash
# Creates the kind cluster the whole factory runs on and installs the sandbox runtime it defaults to.
#
#   ./hack/kind/cluster.sh [cluster-name]     # default: factory
#
# Idempotent: an existing cluster is reused. Installs a pinned, checksum-verified gVisor release into the node and
# registers the `gvisor` RuntimeClass (ADR-0198), because every workload defaults to the `gvisor` isolation class and
# a run is refused — never downgraded — when the cluster cannot serve it.
set -euo pipefail

name=${1:-factory}
ctx="kind-$name"
node="$name-control-plane"
GVISOR=${GVISOR:-20261130.0}
ARCH=x86_64
KUBECTL=${KUBECTL:-kubectl}

if "$(command -v kind)" get clusters | grep -qx "$name"; then
  echo "cluster $name already exists"
else
  echo "creating kind cluster $name"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cat >"$tmp/kind.yaml" <<'EOF'
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
    # The console (NodePort 30789, config/kind/console_service.yaml) on the host's 127.0.0.1:7890.
    extraPortMappings:
      - containerPort: 30789
        hostPort: 7890
        listenAddress: 127.0.0.1
    extraMounts:
      # gVisor needs /dev/kvm and the vhost devices; without them runsc cannot start a sandbox.
      - hostPath: /dev/kvm
        containerPath: /dev/kvm
      - hostPath: /dev/vhost-vsock
        containerPath: /dev/vhost-vsock
      - hostPath: /dev/vhost-net
        containerPath: /dev/vhost-net
EOF
  kind create cluster --name "$name" --config "$tmp/kind.yaml"
fi

if docker exec "$node" test -x /usr/local/bin/runsc; then
  echo "gVisor is already installed in $node"
else
  echo "installing gVisor release $GVISOR into $node"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  url="https://storage.googleapis.com/gvisor/releases/release/$GVISOR/$ARCH"
  curl -fsSLo "$tmp/gvisor.tar.bz2" "$url/gvisor.tar.bz2"
  curl -fsSLo "$tmp/gvisor.tar.bz2.sha512" "$url/gvisor.tar.bz2.sha512"
  (cd "$tmp" && sha512sum -c gvisor.tar.bz2.sha512)
  # The kind node image has no bzip2: extract on the host and copy the tree in (runsc and its gvisor-bin/ sidecars).
  mkdir "$tmp/x" && tar -xjf "$tmp/gvisor.tar.bz2" -C "$tmp/x"
  docker cp "$tmp/x/." "$node:/usr/local/bin/"
  docker exec "$node" bash -c '
    set -e
    grep -q "runtimes.runsc\]" /etc/containerd/config.toml || cat >> /etc/containerd/config.toml <<T

[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.runsc]
  runtime_type = "io.containerd.runsc.v1"
T
    systemctl restart containerd
    runsc --version | head -1
  '
fi

# systrap (gVisor's default platform) cannot install its seccomp notify rules on some kernels (e.g. WSL2: "device or
# resource busy", reported by runsc as "out of memory"); fall back to ptrace there. GVISOR_PLATFORM forces a platform.
platform=${GVISOR_PLATFORM:-}
if [ -z "$platform" ]; then
  if docker exec "$node" timeout 30 runsc --network=none do true >/dev/null 2>&1; then
    platform=systrap
  else
    platform=ptrace
  fi
fi
docker exec -e PLATFORM="$platform" "$node" bash -c '
  set -e
  want="[runsc_config]
  platform = \"$PLATFORM\""
  if [ "$(cat /etc/containerd/runsc.toml 2>/dev/null)" != "$want" ]; then
    printf "%s\n" "$want" > /etc/containerd/runsc.toml
    grep -q "runsc.options\]" /etc/containerd/config.toml || cat >> /etc/containerd/config.toml <<T
[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.runsc.options]
  TypeUrl = "io.containerd.runsc.v1.options"
  ConfigPath = "/etc/containerd/runsc.toml"
T
    systemctl restart containerd
  fi
'
echo "gVisor platform: $platform"

# The RuntimeClass the manager maps its `gvisor` isolation class to (--runtime-class=gvisor=gvisor, config/kubernetes-backend).
"$KUBECTL" --context "$ctx" apply -f - <<'EOF'
apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: gvisor
handler: runsc
EOF

echo "cluster $ctx is ready; bring the factory up with: make kind-up KIND_UP_CLUSTER=$name"
