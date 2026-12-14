#!/usr/bin/env python3
"""Dependency-free inventory unit and real-repository integration checks."""
import copy
import runpy
import unittest
from pathlib import Path
from unittest.mock import patch

MODULE = runpy.run_path(str(Path(__file__).with_name("governance-inventory.py")))
ROOT = MODULE["ROOT"]
inventory = MODULE["inventory"]
render = MODULE["render"]


class InventoryTests(unittest.TestCase):
    def test_real_repository_is_deterministic(self):
        self.assertEqual(render(inventory(ROOT)), render(inventory(ROOT)))

    def test_generated_inventory_is_current(self):
        self.assertEqual((ROOT / MODULE["OUTPUT"]).read_text(), render(inventory(ROOT)))

    def test_categories_are_disjoint_and_complete(self):
        data = inventory(ROOT)
        github, local = map(set, data["skills"].values())
        self.assertFalse(github & local)
        self.assertEqual(github | local, {p.name for p in (ROOT / ".agents/skills").iterdir()
                                          if p.is_dir()})

    def test_missing_adr_index_row_is_rejected(self):
        original = Path.read_text

        def read(path, *args, **kwargs):
            text = original(path, *args, **kwargs)
            if path == ROOT / "docs/DECISIONS.md":
                return "\n".join(line for line in text.splitlines() if "[./adr/" in line)
            return text

        with patch.object(Path, "read_text", read):
            with self.assertRaisesRegex(ValueError, "Decisions index"):
                inventory(ROOT)

    def test_unknown_category_and_duplicate_lock_are_rejected(self):
        original = MODULE["json"].loads
        for mutation in ("category", "duplicate"):
            def loads(text):
                data = original(text)
                if "skills" in data:
                    data = copy.deepcopy(data)
                    if mutation == "category":
                        data["skills"][0]["sourceType"] = "unknown"
                    else:
                        data["skills"].append(data["skills"][0])
                return data
            with self.subTest(mutation=mutation), patch.object(MODULE["json"], "loads", loads):
                with self.assertRaises(ValueError):
                    inventory(ROOT)

    def test_read_first_cannot_escape_or_reference_missing_file(self):
        original = MODULE["json"].loads
        for path in ("../outside.md", "/outside.md", "missing.md"):
            def loads(text):
                data = original(text)
                if "readFirst" in data:
                    data["readFirst"] = {"always": [path]}
                return data
            with self.subTest(path=path), patch.object(MODULE["json"], "loads", loads):
                with self.assertRaises(ValueError):
                    inventory(ROOT)

    def test_skill_category_summary_drift_is_rejected(self):
        original = Path.read_text

        def read(path, *args, **kwargs):
            text = original(path, *args, **kwargs)
            return text.replace("28 audited", "999 audited") if path == ROOT / ".agents/skills/README.md" else text

        with patch.object(Path, "read_text", read):
            with self.assertRaisesRegex(ValueError, "category count drift"):
                inventory(ROOT)

    def test_entrypoints_and_indexes_share_canonical_list(self):
        for name in ("AGENTS.md", "CLAUDE.md", "GEMINI.md", ".github/copilot-instructions.md",
                     "docs/README.md", ".agents/rules/reference/governance-details.md"):
            with self.subTest(name=name):
                self.assertIn("inventory.md", (ROOT / name).read_text())


if __name__ == "__main__":
    unittest.main()
