#!/usr/bin/env bash
# Runtime benchmark (ADR-0198): runs each scenario under each RuntimeClass on the rtbench kind cluster and appends
# rows to results/results.csv (runtime,scenario,rep,metric,seconds_or_mb).
set -euo pipefail
CTX=${CTX:-kind-rtbench}
NODE=${NODE:-rtbench-control-plane}
IMAGE=${IMAGE:-rtbench:8a62875}
REPS=${REPS:-5}
RUNTIMES=${RUNTIMES:-"runc gvisor kata-clh"}
SCENARIOS=${SCENARIOS:-"start agent go npm density"}
K="kubectl --context $CTX"
cd "$(dirname "$0")"
mkdir -p results
CSV=${CSV:-results/results.csv}
[ -f "$CSV" ] || echo "runtime,scenario,rep,metric,value" > "$CSV"

pod() { # name runtime cmd... → pod manifest on stdout
  local name=$1 rc=$2; shift 2
  local rcl=""; [ "$rc" != runc ] && rcl="runtimeClassName: $rc"
  cat <<E
apiVersion: v1
kind: Pod
metadata: {name: $name, labels: {app: rtbench}}
spec:
  $rcl
  restartPolicy: Never
  containers:
    - name: w
      image: $IMAGE
      imagePullPolicy: Never
      command: [$(printf '"%s",' "$@" | sed 's/,$//')]
      volumeMounts: [{name: work, mountPath: /work}]
      resources:
        requests: {cpu: "1", memory: 512Mi}
        limits: {cpu: "4", memory: 4Gi}
  volumes: [{name: work, emptyDir: {}}]
E
}

run_one() { # runtime scenario rep → wall seconds; RESULT lines into the CSV
  local rc=$1 sc=$2 rep=$3 name="b-$1-$2-$3"
  local t0 t1
  t0=$(date +%s.%N)
  pod "$name" "$rc" /bench/workloads.sh "$sc" | $K apply -f - >/dev/null
  $K wait --for=jsonpath='{.status.phase}'=Succeeded "pod/$name" --timeout=900s >/dev/null \
    || { echo "  $name failed: $($K get pod "$name" -o jsonpath='{.status.phase}')"; $K logs "$name" | tail -5; }
  t1=$(date +%s.%N)
  echo "$rc,$sc,$rep,pod_wall,$(echo "$t1 - $t0" | bc -l | xargs printf '%.3f')" >> "$CSV"
  { $K logs "$name" | grep '^RESULT' || true; } | while read -r _ _ rest; do
    for kv in $rest; do
      [[ $kv == *=* && $kv != \{* ]] || continue
      echo "$rc,$sc,$rep,${kv%%=*},${kv#*=}" >> "$CSV"
    done
  done
  $K delete pod "$name" --now >/dev/null
}

node_mem_mb() { docker stats --no-stream --format '{{.MemUsage}}' "$NODE" | awk '{v=$1; u=v; gsub(/[0-9.]/,"",u); gsub(/[A-Za-z]/,"",v); if(u=="GiB")v*=1024; if(u=="KiB")v/=1024; printf "%.0f", v}'; }

density() { # runtime rep: 8 idle pods at once → time until all Running, memory overhead per pod
  local rc=$1 rep=$2 base t0 t1 mem i
  base=$(node_mem_mb)
  t0=$(date +%s.%N)
  for i in $(seq 1 8); do pod "d-$rc-$i" "$rc" /bench/workloads.sh idle 120 | $K apply -f - >/dev/null; done
  $K wait --for=jsonpath='{.status.phase}'=Running pod -l app=rtbench --timeout=600s >/dev/null
  t1=$(date +%s.%N)
  sleep 20
  mem=$(node_mem_mb)
  echo "$rc,density,$rep,all_running,$(echo "$t1 - $t0" | bc -l | xargs printf '%.3f')" >> "$CSV"
  echo "$rc,density,$rep,mem_per_pod_mb,$(( (mem - base) / 8 ))" >> "$CSV"
  $K delete pod -l app=rtbench --now --wait >/dev/null
}

for rep in $(seq 1 "$REPS"); do
  for rc in $RUNTIMES; do
    for sc in $SCENARIOS; do
      echo "rep $rep · $rc · $sc"
      if [ "$sc" = density ]; then density "$rc" "$rep"; else run_one "$rc" "$sc" "$rep"; fi
    done
  done
done
python3 summarize.py "$CSV" | tee "${CSV%.csv}-summary.md"
