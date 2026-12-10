#!/usr/bin/env bash
# Installs a pinned gVisor release (runsc, containerd shim, gvisor-bin/) into a kind node and registers the runsc
# containerd handler. Benchmark-only (ADR-0198).
set -euo pipefail
NODE=${NODE:-rtbench-control-plane}
GVISOR=${GVISOR:-20261130.0}
URL=https://storage.googleapis.com/gvisor/releases/release/$GVISOR/x86_64
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSLo "$tmp/gvisor.tar.bz2" "$URL/gvisor.tar.bz2"
curl -fsSLo "$tmp/gvisor.tar.bz2.sha512" "$URL/gvisor.tar.bz2.sha512"
(cd "$tmp" && sha512sum -c gvisor.tar.bz2.sha512)
# The kind node image has no bzip2: extract on the host, copy the tree in.
mkdir "$tmp/x" && tar -xjf "$tmp/gvisor.tar.bz2" -C "$tmp/x"
docker cp "$tmp/x/." "$NODE:/usr/local/bin/"
docker exec "$NODE" bash -c '
set -e
grep -q "runtimes.runsc\]" /etc/containerd/config.toml || cat >> /etc/containerd/config.toml <<T

[plugins."io.containerd.grpc.v1.cri".containerd.runtimes.runsc]
  runtime_type = "io.containerd.runsc.v1"
T
systemctl restart containerd
runsc --version | head -1
'
