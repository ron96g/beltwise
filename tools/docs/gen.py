#!/usr/bin/env python3
"""Generate the public, agent-readable BELTWISE guide index and full text.

Usage:
    python tools/docs/gen.py            # write the canonical llms.txt and llms-full.txt
    python tools/docs/gen.py --check    # fail when generated files are stale

Only task-oriented pages from docs/guide are included. Engineering notes, ADRs, acceptance
criteria, and milestone documents deliberately stay out of the public agent surface.
"""
from __future__ import annotations

import sys
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parent.parent.parent
SITE_URL = "https://ron96g.github.io/beltwise/"

# Explicit navigation: (path relative to repository, section).
NAV: list[tuple[str, str]] = [
    ("docs/guide/README.md", "Start here"),
    ("docs/guide/getting-started.md", "Start here"),
    ("docs/guide/agent-guide.md", "Start here"),
    ("docs/guide/concepts.md", "Start here"),
    ("docs/guide/architecture.md", "Start here"),
    ("docs/guide/building-blocks.md", "Configure your factory"),
    ("docs/guide/artifacts.md", "Configure your factory"),
    ("docs/guide/workflows.md", "Configure your factory"),
    ("docs/guide/stage-blocks.md", "Configure your factory"),
    ("docs/guide/user-journey.md", "Use BELTWISE"),
    ("docs/guide/gates.md", "Use BELTWISE"),
    ("docs/guide/how-to/create-a-work-item.md", "Use BELTWISE"),
    ("docs/guide/how-to/sync-from-a-source.md", "Use BELTWISE"),
    ("docs/guide/how-to/review-and-approve-a-gate.md", "Use BELTWISE"),
    ("docs/guide/how-to/answer-a-clarification.md", "Use BELTWISE"),
    ("docs/guide/how-to/restart-an-item.md", "Use BELTWISE"),
    ("docs/guide/how-to/troubleshoot.md", "Use BELTWISE"),
]
SECTIONS = ["Start here", "Configure your factory", "Use BELTWISE"]


def load_markdown(path: Path) -> tuple[dict, str]:
    """Split a guide page into (frontmatter dict, body)."""
    text = path.read_text()
    if not text.startswith("---"):
        raise ValueError(f"{path}: missing YAML frontmatter")
    _, front, body = text.split("---", 2)
    return yaml.safe_load(front), body.strip()


def page_meta(rel: str) -> tuple[str, str]:
    front, _ = load_markdown(ROOT / rel)
    return str(front.get("title") or Path(rel).stem), str(front.get("description", ""))


def site_link(rel: str) -> str:
    path = rel[len("docs/"):] if rel.startswith("docs/") else rel
    if path.endswith(".md"):
        path = path[:-3]
    if path.endswith("/README"):
        path = path[: -len("README")]
    return f"{SITE_URL}{path.strip('/')}/"


def render_llms() -> str:
    def link(rel: str) -> str:
        return site_link(rel)

    out = [
        "# BELTWISE — user guide",
        "",
        "> BELTWISE runs work through composable, declarative agent workflows with human oversight.",
        "> This index contains only the public user documentation: installation, configuration,",
        "> building blocks, typed artifacts, workflows, and daily operation. Every page is plain Markdown.",
        "",
    ]
    for section in SECTIONS:
        out += [f"## {section}", ""]
        for rel, sec in NAV:
            if sec != section:
                continue
            title, description = page_meta(rel)
            out.append(f"- [{title}]({link(rel)}): {description}")
        out.append("")
    full = f"{SITE_URL}llms-full.txt"
    out += [
        "## Complete guide and examples",
        "",
        f"- [llms-full.txt]({full}): the complete public guide in one file for a one-shot agent read.",
        "- [Generic quickstart resources](https://github.com/ron96g/beltwise/tree/main/examples/quickstart): "
        "a minimal valid Agent, Skill, ArtifactType, Workflow, Repository, Source, ModelProvider, and SandboxProfile.",
        "",
        "To configure BELTWISE with an agent, give it llms-full.txt and a specific task. Ask before applying",
        "resources, creating WorkItems, using credentials, changing Kubernetes contexts, or enabling publication.",
        "",
    ]
    return "\n".join(out)


def render_llms_full(pages: dict[str, str]) -> str:
    out = [
        "# BELTWISE — complete user guide",
        "",
        "This document contains only the public, task-oriented user guide. Use it to install and configure",
        "BELTWISE. Never invent credentials or personal manifests, and ask before applying resources or",
        "starting model usage. Source pages retain their original headings and examples.",
    ]
    for rel, _ in NAV:
        out += ["", "---", "", f"<!-- source: {rel} -->", "", pages[rel]]
    return "\n".join(out) + "\n"


def main() -> int:
    check = "--check" in sys.argv
    guide_pages: dict[str, str] = {}
    for rel, _ in NAV:
        _, body = load_markdown(ROOT / rel)
        guide_pages[rel] = body

    full_text = render_llms_full(guide_pages)
    outputs: dict[Path, str] = {
        ROOT / "llms.txt": render_llms(),
        ROOT / "llms-full.txt": full_text,
    }

    stale: list[Path] = []
    for path, text in outputs.items():
        if check:
            if not path.exists() or path.read_text() != text:
                stale.append(path)
        else:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(text)
            print(f"  wrote {path.relative_to(ROOT)}")
    if check and stale:
        print("Out of date (run `python tools/docs/gen.py`):", file=sys.stderr)
        for path in stale:
            print(f"  {path.relative_to(ROOT)}", file=sys.stderr)
        return 1
    if check:
        print("docs are up to date")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
