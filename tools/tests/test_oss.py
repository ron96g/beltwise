#!/usr/bin/env python3
"""Public-surface acceptance tests for the BELTWISE OSS distribution."""
from __future__ import annotations

import os
import re
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


def read(rel: str) -> str:
    return (ROOT / rel).read_text()


class OSSDistributionAcceptance(unittest.TestCase):
    # AC-OSS1-1
    def test_AC_OSS1_1_license_and_community_guides(self):
        license_text = read("LICENSE")
        self.assertIn("Apache License", license_text)
        self.assertIn("Version 2.0, January 2004", license_text)
        self.assertIn("Copyright 2026 BELTWISE contributors", license_text)
        readme = read("README.md")
        self.assertIn('src="site/static/img/icon.png"', readme)
        self.assertFalse((ROOT / "icon.png").exists(), "keep one canonical icon in site/static/img")
        for rel in ("LICENSE", "CONTRIBUTING.md", "CODE_OF_CONDUCT.md", "SECURITY.md"):
            self.assertTrue((ROOT / rel).is_file(), rel)
            self.assertIn(f"]({rel})", readme)
        self.assertIn("https://github.com/ron96g/beltwise", read("CONTRIBUTING.md"))

    # AC-OSS1-3
    def test_AC_OSS1_3_installer_public_surface(self):
        for script in ("install.sh", "uninstall.sh"):
            self.assertTrue(os.access(ROOT / script, os.X_OK), f"{script} is not executable")
            subprocess.run(["bash", "-n", str(ROOT / script)], check=True)
            self.assertNotIn("software-factory-manifests", read(script))
        checked = subprocess.run(
            [str(ROOT / "install.sh"), "--check"],
            cwd=ROOT,
            text=True,
            capture_output=True,
            check=True,
        )
        self.assertIn("No cluster or local files were changed", checked.stdout)
        for resource in (ROOT / "examples/quickstart").glob("*.yaml"):
            self.assertNotIn("software-factory-manifests", resource.read_text())

        # Drive the real uninstall CLI twice against an empty fake kind inventory:
        # both calls must be successful and must not target another cluster.
        with tempfile.TemporaryDirectory() as tmp:
            bin_dir = Path(tmp) / "bin"
            bin_dir.mkdir()
            kind = bin_dir / "kind"
            kind.write_text('#!/bin/sh\n[ "$1 $2" = "get clusters" ] && exit 0\nexit 1\n')
            kind.chmod(0o755)
            env = dict(os.environ, PATH=f"{bin_dir}:{os.environ['PATH']}")
            for _ in range(2):
                result = subprocess.run(
                    [str(ROOT / "uninstall.sh"), "--cluster", "oss-acceptance"],
                    env=env,
                    text=True,
                    capture_output=True,
                    check=True,
                )
                self.assertIn("nothing to remove", result.stdout)

    # AC-OSS1-4
    def test_AC_OSS1_4_user_and_agent_documentation(self):
        index = read("llms.txt")
        full = read("llms-full.txt")
        for rel in (
            "docs/guide/getting-started.md",
            "docs/guide/agent-guide.md",
            "docs/guide/building-blocks.md",
            "docs/guide/artifacts.md",
            "docs/guide/workflows.md",
            "docs/guide/stage-blocks.md",
            "docs/guide/user-journey.md",
        ):
            site_rel = rel[len("docs/"):-len(".md")]
            self.assertIn(f"https://ron96g.github.io/beltwise/{site_rel}/", index)
            self.assertIn(f"<!-- source: {rel} -->", full)
        for forbidden in (
            "docs/adr/",
            "docs/architecture.md",
            "docs/patterns.md",
            "acceptance/criteria.yaml",
            "ROADMAP.md",
            "AGENTS.md",
            "software-factory-manifests",
            "AC-",
        ):
            self.assertNotIn(forbidden, index)
            self.assertNotIn(forbidden, full)
        for required in (
            "./install.sh",
            "kind: Repository",
            "kind: Source",
            "kind: Agent",
            "kind: Skill",
            "kind: ArtifactType",
            "kind: ModelProvider",
            "kind: SandboxProfile",
            "kind: ApprovalPolicy",
            "kind: Workflow",
            "kind: WorkItem",
            "https://ron96g.github.io/beltwise/llms-full.txt",
        ):
            self.assertIn(required, full)

        # All relative Markdown links in the public guide resolve locally.
        for page in (ROOT / "docs/guide").rglob("*.md"):
            for target in re.findall(r"\[[^]]*\]\(([^)]+)\)", page.read_text()):
                if "://" in target or target.startswith("#"):
                    continue
                path = target.split("#", 1)[0]
                if path:
                    self.assertTrue((page.parent / path).resolve().exists(), f"{page}: {target}")

    # AC-OSS1-5
    def test_AC_OSS1_5_pages_build_and_agent_files(self):
        self.assertFalse((ROOT / "site/static/llms.txt").exists(), "keep llms sources only at repository root")
        self.assertFalse((ROOT / "site/static/llms-full.txt").exists(), "keep llms sources only at repository root")
        subprocess.run(["npm", "--prefix", "site", "run", "build"], cwd=ROOT, check=True)
        build = ROOT / "site/build"
        self.assertIn("The Factory Must Grow", (build / "index.html").read_text())
        self.assertIn("https://ron96g.github.io/beltwise/guide/getting-started/", (build / "llms.txt").read_text())
        self.assertIn("kind: Workflow", (build / "llms-full.txt").read_text())
        self.assertFalse((build / "adr").exists())
        self.assertFalse((build / "architecture").exists())
        config = read("site/docusaurus.config.ts")
        self.assertIn("path: '../docs/guide'", config)
        self.assertIn("baseUrl: '/beltwise/'", config)
        workflow = yaml.safe_load(read(".github/workflows/pages.yml"))
        self.assertIn("workflow_dispatch", workflow[True])
        rendered = yaml.dump(workflow)
        self.assertIn("actions/upload-pages-artifact@v3", rendered)
        self.assertIn("actions/deploy-pages@v4", rendered)
        self.assertIn("path: site/build", rendered)

    # AC-OSS1-6
    def test_AC_OSS1_6_high_level_architecture_is_public(self):
        page = read("docs/guide/architecture.md")
        for required in (
            "Kubernetes-native operator",
            "Everything as code",
            "Control plane",
            "Data plane",
            "OpenCode",
            "gVisor",
            "run-scoped",
            "NetworkPolicy",
            "observed",
            "reported",
        ):
            self.assertIn(required, page)
        self.assertIn("https://ron96g.github.io/beltwise/guide/architecture/", read("llms.txt"))
        full = read("llms-full.txt")
        self.assertIn("<!-- source: docs/guide/architecture.md -->", full)
        self.assertIn("## How BELTWISE works", read("README.md"))
        self.assertIn("'architecture'", read("site/sidebars.ts"))
        config = read("site/docusaurus.config.ts")
        self.assertIn("'@docusaurus/theme-mermaid',", config)
        self.assertIn("mermaid: true", config)
        self.assertIn('"@docusaurus/theme-mermaid": "3.10.2"', read("site/package.json"))
        for forbidden in ("docs/adr/", "docs/patterns.md", "acceptance/criteria.yaml"):
            self.assertNotIn(forbidden, page)


    # AC-OSS1-7
    def test_AC_OSS1_7_offline_documentation_search(self):
        self.assertIn('"@easyops-cn/docusaurus-search-local": "0.55.3"', read("site/package.json"))
        config = read("site/docusaurus.config.ts")
        self.assertIn("'@easyops-cn/docusaurus-search-local'", config)
        self.assertIn("docsDir: '../docs/guide'", config)
        self.assertIn("trailingSlash: false", config)
        self.assertNotIn("algolia", config.lower())
        indexes = list((ROOT / "site/build").rglob("search-index*.json"))
        self.assertTrue(indexes, "the static build did not emit a local search index")
        content = "\n".join(path.read_text() for path in indexes)
        self.assertIn("How BELTWISE works", content)
        self.assertNotIn("ADR-0216", content)


    # AC-OSS1-8
    def test_AC_OSS1_8_install_from_published_images_without_a_clone(self):
        installer = read("install.sh")
        # No local build: the installer pulls the published images, never builds one itself.
        self.assertIn("ghcr.io/ron96g/beltwise", installer)
        for forbidden in ("docker build", "docker-build", "npm ci", "npm install", "go build", "go install"):
            self.assertNotIn(forbidden, installer)

        prereqs = re.search(r"for command_name in ([^;\n]+);", installer)
        self.assertIsNotNone(prereqs, "install.sh must list its required commands")
        required = prereqs.group(1).split()
        for tool in ("go", "node", "npm", "make"):
            self.assertNotIn(tool, required, f"{tool} should not be a prerequisite of the published-image installer")
        for tool in ("docker", "kind", "kubectl", "git", "curl", "openssl"):
            self.assertIn(tool, required)

        # The example SandboxProfile names a runner image that actually contains the factory runner (ADR-0205); a
        # stock toolchain image never does.
        profile = read("examples/quickstart/sandbox-profile.yaml")
        self.assertIn("ghcr.io/ron96g/beltwise-runner", profile)

        # Fetched standalone — a bare copy of install.sh, nothing else — --check still validates the quickstart by
        # fetching its helper scripts and the quickstart kustomization straight from GitHub.
        with tempfile.TemporaryDirectory() as tmp:
            standalone = Path(tmp) / "install.sh"
            standalone.write_text(installer)
            standalone.chmod(0o755)
            result = subprocess.run(
                [str(standalone), "--check"],
                cwd=tmp,
                text=True,
                capture_output=True,
                timeout=60,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn("No local checkout found", result.stdout)
            self.assertIn("No cluster or local files were changed", result.stdout)


if __name__ == "__main__":
    unittest.main()
