#!/usr/bin/env bash
# Runs one scenario inside the pod and prints `RESULT <scenario> <key>=<seconds> …` lines for run.sh to collect.
set -euo pipefail
now() { date +%s.%N; }
since() { echo "$(now) - $1" | bc -l | xargs printf '%.3f'; }
# The checkout lives in an emptyDir as in K1 (ADR-0187 §3); the copy is not timed.
if [ -d /work ] && [ "$1" != idle ] && [ "$1" != start ]; then cp -a /src /work/ && cd /work/src; SRC=/work/src; else SRC=/src; fi
case "$1" in
  start) # S1: the process is up; the pod-level timing is taken by run.sh
    node -e '' ;;
  agent) # S2
    t=$(now); out=$(node /bench/agent-sim.mjs "$SRC"); echo "RESULT agent wall=$(since "$t") $out" ;;
  go) # S3: cold build cache, then warm after a one-file change
    export GOCACHE=/tmp/gocache; cd "$SRC/controlplane"
    t=$(now); go build ./... ; c=$(since "$t")
    t=$(now); go vet ./internal/backend/... ./internal/scope/... ; v=$(since "$t")
    echo "// bench" >> internal/backend/profile.go
    t=$(now); go build ./... ; w=$(since "$t")
    echo "RESULT go cold_build=$c vet=$v warm_build=$w" ;;
  npm) # S4: offline install from the pre-populated npm cache (file-extraction heavy)
    cd "$SRC/ui"
    t=$(now); npm ci --offline --ignore-scripts --no-audit --no-fund >/dev/null; c=$(since "$t")
    rm -rf node_modules
    t=$(now); npm ci --offline --ignore-scripts --no-audit --no-fund >/dev/null; w=$(since "$t")
    echo "RESULT npm ci1=$c ci2=$w" ;;
  idle) # S5: overhead only
    sleep "${2:-90}" ;;
esac
