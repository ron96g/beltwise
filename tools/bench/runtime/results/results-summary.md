# Sandbox runtime benchmark

Median of 5 runs per cell; ± is the spread; **n×** is the slowdown against runc (1.0× = as fast).


## Startup — how long until a sandbox is ready

| | runc (no sandbox) | gVisor | Kata (Cloud Hypervisor) |
|---|---|---|---|
| Pod created → process finished | 2.06 s <sub>±0.78 s</sub> | 2.84 s <sub>±0.47 s</sub> · **1.4×** | 6.34 s <sub>±0.52 s</sub> · **3.1×** |
| 8 pods created → all running | 3.08 s <sub>±0.05 s</sub> | 3.10 s <sub>±0.37 s</sub> · **1.0×** | 5.59 s <sub>±0.54 s</sub> · **1.8×** |

## Agent runs — file and git work, without the model

| | runc (no sandbox) | gVisor | Kata (Cloud Hypervisor) |
|---|---|---|---|
| Read, grep, edit, diff, bundle | 0.33 s <sub>±0.02 s</sub> | 1.63 s <sub>±0.13 s</sub> · **4.9×** | 5.04 s <sub>±0.26 s</sub> · **15.1×** |
| Same, including pod start | 2.73 s <sub>±0.39 s</sub> | 4.72 s <sub>±0.41 s</sub> · **1.7×** | 13.3 s <sub>±0.84 s</sub> · **4.9×** |

## Checks — builds

| | runc (no sandbox) | gVisor | Kata (Cloud Hypervisor) |
|---|---|---|---|
| `go build ./...` (empty build cache) | 70.8 s <sub>±4.19 s</sub> | 123 s <sub>±4.37 s</sub> · **1.7×** | 102 s <sub>±6.84 s</sub> · **1.4×** |
| `go build ./...` after a one-file change | 2.72 s <sub>±0.41 s</sub> | 6.38 s <sub>±0.60 s</sub> · **2.3×** | 8.76 s <sub>±2.45 s</sub> · **3.2×** |
| `go vet` (two packages) | 7.94 s <sub>±0.45 s</sub> | 15.4 s <sub>±1.01 s</sub> · **1.9×** | 14.6 s <sub>±4.28 s</sub> · **1.8×** |
| `npm ci` offline (first) | 16.4 s <sub>±1.34 s</sub> | 29.4 s <sub>±1.87 s</sub> · **1.8×** | 25.2 s <sub>±0.95 s</sub> · **1.5×** |
| `npm ci` offline (second) | 17.4 s <sub>±1.20 s</sub> | 29.2 s <sub>±1.37 s</sub> · **1.7×** | 20.3 s <sub>±0.28 s</sub> · **1.2×** |

## Density — what a fan-out costs

| | runc (no sandbox) | gVisor | Kata (Cloud Hypervisor) |
|---|---|---|---|
| Memory per idle pod | 5 MB <sub>±26 MB</sub> | 23 MB <sub>±1 MB</sub> | 260 MB <sub>±6 MB</sub> |

## Takeaways

- **An agent-like run**: gVisor 1.7×, Kata (Cloud Hypervisor) 4.9×.
- **A cold go build**: gVisor 1.7×, Kata (Cloud Hypervisor) 1.4×.
- **`npm ci`**: gVisor 1.8×, Kata (Cloud Hypervisor) 1.5×.
- **Memory per pod**: gVisor 23 MB, Kata (Cloud Hypervisor) 260 MB.

Measured on one developer machine (WSL2, Kata nested); compare ratios, not absolute times.
