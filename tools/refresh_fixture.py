#!/usr/bin/env python3
"""Refresh the definition fixture from a software-factory-manifests checkout (ADR-0195).

The fixture (controlplane/test/acceptance/testdata/definitions/) is test data: this script copies the files it already
contains from the given checkout (same names; base/ for definitions, overlays/kind/ for repositories and sources) and
records the checkout's commit in FIXTURE_SOURCE. Run it by hand when a test needs newer definitions; tests and CI never
run it and never read the manifests repository.

Usage:
    python tools/refresh_fixture.py ../software-factory-manifests
"""
from __future__ import annotations

import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
FIXTURE = ROOT / "controlplane" / "test" / "acceptance" / "testdata" / "definitions"
OVERLAY_DIRS = {"repositories", "sources"}


def main() -> int:
    if len(sys.argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    manifests = Path(sys.argv[1]).resolve()
    missing = []
    for target in sorted(FIXTURE.glob("*/*")):
        section = target.parent.name
        source = manifests / ("overlays/kind" if section in OVERLAY_DIRS else "base") / section / target.name
        if not source.exists():
            missing.append(str(source))
            continue
        shutil.copyfile(source, target)
        print(f"  {target.relative_to(ROOT)}")
    commit = subprocess.run(["git", "-C", str(manifests), "rev-parse", "HEAD"], capture_output=True, text=True, check=True)
    (FIXTURE / "FIXTURE_SOURCE").write_text(f"ron96g/software-factory-manifests@{commit.stdout.strip()}\n")
    if missing:
        print("not in the checkout (kept as is):\n  " + "\n  ".join(missing), file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
