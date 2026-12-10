#!/usr/bin/env python3
"""Validate the acceptance-criteria registry (proof-based verification, ADR-0100).

Every feature has numbered acceptance criteria (`AC-<item>-<n>`) in `acceptance/criteria.yaml`. A criterion is
`verified` only when it references at least one acceptance test that exists and names the criterion. `--strict` also
requires every criterion of a `done` milestone to be verified.

Usage:
    python tools/acceptance.py            # report
    python tools/acceptance.py --check    # exit non-zero on error (CI)
    python tools/acceptance.py --strict   # also require `done` milestones to be fully verified
"""
from __future__ import annotations

import re
import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent
REGISTRY = ROOT / "acceptance" / "criteria.yaml"
TEST_DIRS = [
    ROOT / "controlplane" / "test" / "acceptance",
    ROOT / "dataplane" / "test" / "acceptance",
    ROOT / "ui" / "test" / "acceptance",
    ROOT / "ui" / "test" / "e2e",
]
ID_RE = re.compile(r"AC-[A-Z0-9]+-\d+")


def main() -> int:
    strict = "--strict" in sys.argv
    if not REGISTRY.exists():
        print(f"error: {REGISTRY} not found")
        return 1

    data = yaml.safe_load(REGISTRY.read_text()) or {}
    milestones: dict = data.get("milestones", {}) or {}
    criteria: list = data.get("criteria", []) or []

    errors: list[str] = []
    seen: set[str] = set()

    for c in criteria:
        cid = str(c.get("id", ""))
        if not ID_RE.fullmatch(cid):
            errors.append(f"{cid!r}: id must match AC-<item>-<n>")
        if cid in seen:
            errors.append(f"{cid}: duplicate id")
        seen.add(cid)
        if c.get("milestone") not in milestones:
            errors.append(f"{cid}: unknown milestone {c.get('milestone')!r}")
        if not str(c.get("statement", "")).strip():
            errors.append(f"{cid}: empty statement")
        status = c.get("status")
        if status not in ("pending", "verified"):
            errors.append(f"{cid}: status must be pending|verified, got {status!r}")
        tests = c.get("tests") or []
        if status == "verified" and not tests:
            errors.append(f"{cid}: verified but names no test")
        for t in tests:
            path = ROOT / t
            if not path.exists():
                errors.append(f"{cid}: test not found: {t}")
            elif cid not in path.read_text(errors="ignore"):
                errors.append(f"{cid}: {t} does not name the criterion")

    # Orphans: an AC id in an acceptance test that is not in the registry.
    for d in TEST_DIRS:
        if not d.exists():
            continue
        for path in d.rglob("*"):
            if path.is_file():
                for found in ID_RE.findall(path.read_text(errors="ignore")):
                    if found not in seen:
                        errors.append(f"orphan criterion in {path.relative_to(ROOT)}: {found}")

    if strict:
        for mid, meta in milestones.items():
            if meta.get("status") == "done":
                pending = [
                    c["id"] for c in criteria
                    if c.get("milestone") == mid and c.get("status") != "verified"
                ]
                if pending:
                    errors.append(f"milestone {mid} is done but has pending criteria: {', '.join(pending)}")

    for mid, meta in milestones.items():
        cs = [c for c in criteria if c.get("milestone") == mid]
        done = sum(1 for c in cs if c.get("status") == "verified")
        print(f"{mid} [{meta.get('status')}] {done}/{len(cs)} verified — {meta.get('title', '')}")

    for e in errors:
        print(f"error: {e}")
    print(f"\n{len(criteria)} criteria, {len(errors)} errors")
    return 1 if errors else 0


if __name__ == "__main__":
    raise SystemExit(main())
