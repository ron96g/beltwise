"""Turn results.csv into a readable Markdown report: one section per question, plain labels, units, the slowdown
against runc, and a one-line takeaway per row."""
import csv
import statistics
import sys
from collections import defaultdict

ROWS = [
    # (section, scenario, metric, label, unit)
    ("Startup — how long until a sandbox is ready", "start", "pod_wall", "Pod created → process finished", "s"),
    ("Startup — how long until a sandbox is ready", "density", "all_running", "8 pods created → all running", "s"),
    ("Agent runs — file and git work, without the model", "agent", "wall", "Read, grep, edit, diff, bundle", "s"),
    ("Agent runs — file and git work, without the model", "agent", "pod_wall", "Same, including pod start", "s"),
    ("Checks — builds", "go", "cold_build", "`go build ./...` (empty build cache)", "s"),
    ("Checks — builds", "go", "warm_build", "`go build ./...` after a one-file change", "s"),
    ("Checks — builds", "go", "vet", "`go vet` (two packages)", "s"),
    ("Checks — builds", "npm", "ci1", "`npm ci` offline (first)", "s"),
    ("Checks — builds", "npm", "ci2", "`npm ci` offline (second)", "s"),
    ("Density — what a fan-out costs", "density", "mem_per_pod_mb", "Memory per idle pod", "MB"),
]
NAMES = {"runc": "runc (no sandbox)", "gvisor": "gVisor", "kata-clh": "Kata (Cloud Hypervisor)"}

data = defaultdict(list)
for r in csv.DictReader(open(sys.argv[1])):
    try:
        data[(r["scenario"], r["metric"], r["runtime"])].append(float(r["value"]))
    except ValueError:
        pass
runtimes = [rt for rt in NAMES if any(k[2] == rt for k in data)]
reps = max((len(v) for v in data.values()), default=0)


def fmt(v, unit):
    return f"{v:.0f} {unit}" if unit == "MB" or v >= 100 else f"{v:.1f} {unit}" if v >= 10 else f"{v:.2f} {unit}"


def cell(v, base, unit):
    med = statistics.median(v)
    s = fmt(med, unit)
    if len(v) > 1:
        s += f" <sub>±{fmt(statistics.pstdev(v), unit)}</sub>"
    if base:
        b = statistics.median(base)
        if b > 0 and unit != "MB":
            s += f" · **{med / b:.1f}×**"
    return s


print("# Sandbox runtime benchmark\n")
print(f"Median of {reps} runs per cell; ± is the spread; **n×** is the slowdown against runc (1.0× = as fast).\n")
section = None
for sec, sc, m, label, unit in ROWS:
    if not any((sc, m, rt) in data for rt in runtimes):
        continue
    if sec != section:
        section = sec
        print(f"\n## {sec}\n")
        print("| | " + " | ".join(NAMES[rt] for rt in runtimes) + " |")
        print("|---|" + "---|" * len(runtimes))
    base = data.get((sc, m, "runc"))
    cells = [cell(data[(sc, m, rt)], base if rt != "runc" else None, unit) if (sc, m, rt) in data else "–"
             for rt in runtimes]
    print(f"| {label} | " + " | ".join(cells) + " |")

print("\n## Takeaways\n")
for sc, m, what in [("agent", "pod_wall", "an agent-like run"), ("go", "cold_build", "a cold Go build"),
                    ("npm", "ci1", "`npm ci`"), ("density", "mem_per_pod_mb", "memory per pod")]:
    base = data.get((sc, m, "runc"))
    parts = []
    for rt in runtimes:
        if rt == "runc" or (sc, m, rt) not in data or not base:
            continue
        med, b = statistics.median(data[(sc, m, rt)]), statistics.median(base)
        parts.append(f"{NAMES[rt]} {fmt(med, 'MB')}" if m.endswith("_mb") else f"{NAMES[rt]} {med / b:.1f}×")
    if parts:
        print(f"- **{what.capitalize()}**: " + ", ".join(parts) + ".")
print("\nMeasured on one developer machine (WSL2, Kata nested); compare ratios, not absolute times.")
