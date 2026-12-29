"""Check candidate metadata and tag-only publication without publishing anything."""
from __future__ import annotations

import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import textwrap
import unittest


ROOT = Path(__file__).resolve().parents[2]
WORKFLOW = ROOT / ".github/workflows/ci.yml"
# Avoid Windows .cmd wrappers: they cannot reliably forward multiline -c code.
BASH = shutil.which("bash.exe" if os.name == "nt" else "bash")


def job_blocks(workflow: str) -> dict[str, str]:
    return dict(re.findall(r"^  ([a-z][a-z0-9-]*):\n(.*?)(?=^  [a-z][a-z0-9-]*:|\Z)", workflow, re.M | re.S))


def dependencies(block: str) -> set[str]:
    match = re.search(r"^    needs: \[([^\]]*)\]$", block, re.M)
    return {item.strip() for item in match.group(1).split(",") if item.strip()} if match else set()


class ReleaseMetadataTests(unittest.TestCase):
    def test_candidate_versions_and_notes_are_consistent(self) -> None:
        package = json.loads((ROOT / "frontend/package.json").read_text(encoding="utf-8"))
        lock = json.loads((ROOT / "frontend/package-lock.json").read_text(encoding="utf-8"))
        version = package["version"]
        self.assertRegex(version, r"^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$")
        self.assertEqual(version, lock["version"])
        self.assertEqual(version, lock["packages"][""]["version"])
        tag = "v" + version
        notes = ROOT / "docs/releases" / (tag + ".md")
        self.assertTrue(notes.is_file(), "current candidate must have versioned release notes")
        self.assertTrue(notes.read_text(encoding="utf-8").startswith("## " + tag + " — "))
        self.assertIn("## " + tag + " — ", (ROOT / "CHANGELOG.md").read_text(encoding="utf-8"))

    def test_published_image_defaults_use_one_explicit_version(self) -> None:
        compose = (ROOT / "docker-compose.ghcr.yml").read_text(encoding="utf-8")
        defaults = re.findall(r"CAIYUN_IMAGE_TAG:-([^}]+)", compose)
        self.assertEqual(len(defaults), 2)
        self.assertEqual(defaults[0], defaults[1])
        self.assertRegex(defaults[0], r"^v\d+\.\d+\.\d+$")

    def test_publication_waits_for_all_checks_and_remains_tag_only(self) -> None:
        workflow = WORKFLOW.read_text(encoding="utf-8")
        jobs = job_blocks(workflow)
        gates = {"backend", "frontend", "mariadb-compat", "windows-release", "compose-deploy", "compose-e2e"}
        self.assertTrue(gates.issubset(dependencies(jobs["images"])))
        self.assertTrue((gates | {"images"}).issubset(dependencies(jobs["release"])))
        self.assertIn("if: startsWith(github.ref, 'refs/tags/')", jobs["release"])
        for step in ("Login to GHCR", "Push images to GHCR", "Sign images with cosign keyless"):
            self.assertIn("- name: " + step + "\n        if: startsWith(github.ref, 'refs/tags/')", jobs["images"])
        self.assertIn("body_path: ${{ steps.release-notes.outputs.path }}", jobs["release"])
        self.assertIn("generate_release_notes: true", jobs["release"])
        self.assertIn("Require release signing key", jobs["release"])
        self.assertIn("test -n \"$RELEASE_SIGN_KEY_B64\"", jobs["release"])

    def test_job_dependencies_have_no_missing_nodes_or_cycles(self) -> None:
        jobs = job_blocks(WORKFLOW.read_text(encoding="utf-8"))
        visiting: set[str] = set()
        complete: set[str] = set()

        def visit(name: str) -> None:
            self.assertIn(name, jobs, "workflow dependency references an unknown job")
            self.assertNotIn(name, visiting, "workflow dependencies contain a cycle")
            if name in complete:
                return
            visiting.add(name)
            for dependency in dependencies(jobs[name]):
                visit(dependency)
            visiting.remove(name)
            complete.add(name)

        for name in jobs:
            visit(name)

    @unittest.skipUnless(BASH, "native bash is required to exercise the workflow selector")
    def test_versioned_notes_selector_and_missing_notes_fallback(self) -> None:
        workflow = WORKFLOW.read_text(encoding="utf-8")
        step = workflow.split("      - name: Select versioned release notes\n", 1)[1].split("\n      - name:", 1)[0]
        script = textwrap.dedent(step.split("        run: |\n", 1)[1])
        for exists in (False, True):
            with self.subTest(notes_exist=exists), tempfile.TemporaryDirectory(prefix="release-notes-test-") as temporary:
                root = Path(temporary)
                if exists:
                    notes = root / "docs/releases/v9.8.7.md"
                    notes.parent.mkdir(parents=True)
                    notes.write_text("## v9.8.7 — fixture\n", encoding="utf-8")
                env = dict(os.environ, GITHUB_REF_NAME="v9.8.7", GITHUB_OUTPUT="output.txt")
                result = subprocess.run([BASH, "-e", "-c", script], cwd=root, env=env, capture_output=True, timeout=10)
                self.assertEqual(result.returncode, 0, result.stderr.decode("utf-8", errors="replace"))
                expected = "path=docs/releases/v9.8.7.md\n" if exists else "path=\n"
                self.assertEqual((root / "output.txt").read_text(encoding="utf-8"), expected)


if __name__ == "__main__":
    unittest.main()
