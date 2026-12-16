#!/usr/bin/env python3
"""
render-agent-files.py — Deterministic single-source generator for Synapse agent governance files.
Reads .agents/rules/*.md (sorted) and renders:
  - AGENTS.md
  - CLAUDE.md
  - GEMINI.md
  - .github/copilot-instructions.md

Modes:
  python3 .agents/scripts/render-agent-files.py          # write generated files (UTF-8, LF)
  python3 .agents/scripts/render-agent-files.py --check  # verify files are up to date (exit 1 on drift)
"""
from __future__ import annotations

import argparse
import difflib
import sys
from pathlib import Path

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

REPO_ROOT = Path(__file__).resolve().parents[2]
RULES_DIR = REPO_ROOT / ".agents" / "rules"

GENERATED_HEADER = (
    "<!-- GENERATED FILE, do not edit. Source: .agents/rules/*.md. "
    "Regenerate: python3 .agents/scripts/render-agent-files.py -->"
)


def load_rules() -> dict[str, str]:
    if not RULES_DIR.is_dir():
        raise RuntimeError(f"Rules directory missing: {RULES_DIR}")
    files = sorted(p for p in RULES_DIR.glob("*.md") if p.is_file())
    if not files:
        raise RuntimeError(f"No rule files (*.md) found in {RULES_DIR}")
    rules: dict[str, str] = {}
    for path in files:
        text = path.read_text(encoding="utf-8").replace("\r\n", "\n").strip()
        rules[path.name] = text
    for required in ("00-core-isolation-and-language.md", "30-git-workflow.md"):
        if required not in rules:
            raise RuntimeError(f"Missing mandatory rule source: {required}")
    core_text = rules["00-core-isolation-and-language.md"]
    if "Strict Single-Repository Isolation" not in core_text or "sibling directories" not in core_text:
        raise RuntimeError(
            "00-core-isolation-and-language.md must contain 'Strict Single-Repository Isolation' and 'sibling directories'"
        )
    return rules


def strip_first_heading(markdown: str) -> str:
    lines = markdown.splitlines()
    if lines and lines[0].startswith("#"):
        lines = lines[1:]
    return "\n".join(lines).strip()


def render_checklist(prefix: str) -> str:
    return "\n".join(
        [
            "## Mandatory Post-Change Protocol (Branch, PR, CI)",
            "",
            "**Never commit or push directly to `main`. Never skip hooks (`--no-verify`).** For every change set:",
            "",
            f"- [ ] **1. Update Project State & Milestones (if applicable):** Update [`memory/PROJECT_STATE.md`]({prefix}/memory/PROJECT_STATE.md) and [`memory/MILESTONES.md`]({prefix}/memory/MILESTONES.md).",
            f"- [ ] **2. Prepend Blackbox Entry:** Prepend a dated `[BB-XXX]` entry at the top of the log in [`memory/BLACKBOX.md`]({prefix}/memory/BLACKBOX.md) (keep file `<= 650` lines).",
            "- [ ] **3. Run Automated Local Gates:** Run `python3 playbooks/scripts/verify-lexicon-completeness.py`, `python3 .agents/scripts/render-agent-files.py --check`, `python3 .agents/scripts/verify-skills-lock.py`, `python3 -m unittest discover -s .agents/scripts -p 'test_*.py' -v` (or `python` on Windows when `python3` is absent), and the relevant Go/TypeScript tests (`EXIT 0`).",
            "- [ ] **4. Ship via Branch, PR, Green CI & Merge Commit:** Commit in English with Conventional Commits on a `<type>/<slug>` branch, push the branch, open a PR against `main`, wait for all CI checks to turn green, merge with a merge commit, verify green CI on `main`, and delete the branch.",
        ]
    )


MAX_AGENTS_MD_LINES = 70


def render_agents_md(rules: dict[str, str]) -> str:
    sections = "\n\n".join(rules[name] for name in sorted(rules))
    body = "\n".join(
        [
            GENERATED_HEADER,
            "",
            "# AGENTS.md — AI Engineering Manual & Governance for Synapse",
            "",
            "> **MANDATORY DIRECTIVE FOR ALL AI AGENTS:** Read and obey every rule below before any action (`0` exceptions; `.agents/rules/*.md` overrides all skills; never commit/push directly to `main`; full details: [`.agents/rules/reference/governance-details.md`](./.agents/rules/reference/governance-details.md)).",
            "",
            sections,
            "",
        ]
    )
    line_count = len(body.splitlines())
    if line_count > MAX_AGENTS_MD_LINES:
        raise RuntimeError(
            f"Generated AGENTS.md has {line_count} lines (exceeds hard limit of {MAX_AGENTS_MD_LINES} lines)"
        )
    return body


def render_short_file(title: str, audience: str, prefix: str, git_rule_body: str) -> str:
    return "\n".join(
        [
            GENERATED_HEADER,
            "",
            f"# 🤖 {title} — AI Enforcement Directive for Synapse",
            "",
            f"> **MANDATORY DIRECTIVE FOR {audience}:**",
            f"> Read [`AGENTS.md`]({prefix}/AGENTS.md) **BEFORE** taking any action in this repository (`SolidStateNetwork/Synapse`). Follow every rule at all times without exception.",
            "",
            "---",
            "",
            "## Core Non-Negotiable Rules",
            "",
            f"1. **Read First:** Follow the scoped [canonical read-first inventory]({prefix}/.agents/rules/reference/inventory.md) before modifying any file; read task-relevant sections for the running runtime or rebuild track.",
            "2. **Strict Single-Repository Isolation (`CWD` Only):** Operate exclusively inside the current working directory (`CWD`). Never read, modify, or run commands in sibling directories (`../`).",
            "3. **Language Standard:** Communicate with the user in **German** in chat. Write **100% of repository files, code, comments, documentation, commits, and PR descriptions in English**.",
            "4. **Quality & Clean-Room Gates:** Keep Go files `< 500` lines (`>= 90%` per-package coverage), TypeScript/React files `< 600` lines (`0` `any` types, `>= 90%` line coverage), Python scripts `< 300` lines, and never commit secrets, local user paths, internal hostnames, or real server IPs.",
            f"5. **Git Workflow (Branch, PR, Green CI):** {git_rule_body}",
            "6. **Rule Precedence:** Repository rules in `AGENTS.md` always override skill instructions.",
            f"7. **Final Report (Mandatory):** Follow `Final report (mandatory)` in [`AGENTS.md`]({prefix}/AGENTS.md).",
            "",
            "---",
            "",
            render_checklist(prefix),
            "",
        ]
    )


def build_targets() -> dict[str, str]:
    # Existing CI already calls this entrypoint; include inventory drift without workflow edits.
    import runpy
    inventory_module = runpy.run_path(str(REPO_ROOT / ".agents/scripts/governance-inventory.py"))
    expected = inventory_module["render"](inventory_module["inventory"](REPO_ROOT))
    target = REPO_ROOT / inventory_module["OUTPUT"]
    if not target.is_file() or target.read_text(encoding="utf-8") != expected:
        raise RuntimeError("Governance inventory drift: run python3 .agents/scripts/governance-inventory.py")
    rules = load_rules()
    git_rule_body = strip_first_heading(rules["30-git-workflow.md"])
    return {
        "AGENTS.md": render_agents_md(rules),
        "CLAUDE.md": render_short_file(
            "CLAUDE.md", "CLAUDE CODE / ANTHROPIC AGENTS", ".", git_rule_body
        ),
        "GEMINI.md": render_short_file(
            "GEMINI.md", "GEMINI / ANTIGRAVITY AGENTS", ".", git_rule_body
        ),
        ".github/copilot-instructions.md": render_short_file(
            "GitHub Copilot Instructions",
            "GITHUB COPILOT & IDE AI AGENTS",
            "..",
            git_rule_body,
        ),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description="Render generated agent instruction files.")
    parser.add_argument(
        "--check",
        action="store_true",
        help="Verify generated files match .agents/rules/*.md without modifying disk.",
    )
    args = parser.parse_args()

    targets = build_targets()

    if args.check:
        import subprocess
        result = subprocess.run(
            [sys.executable, "-m", "unittest", "discover", "-s", ".agents/scripts",
             "-p", "test_*.py"], cwd=REPO_ROOT, check=False,
        )
        if result.returncode:
            return result.returncode
        drifted: list[str] = []
        for rel, expected in targets.items():
            fpath = REPO_ROOT / rel
            if not fpath.is_file():
                drifted.append(rel)
                print(f"MISSING: {rel}", file=sys.stderr)
                continue
            actual = fpath.read_bytes().decode("utf-8")
            if actual != expected:
                drifted.append(rel)
                diff = difflib.unified_diff(
                    actual.splitlines(),
                    expected.splitlines(),
                    fromfile=f"{rel} (actual)",
                    tofile=f"{rel} (expected)",
                    lineterm="",
                )
                for line in list(diff)[:40]:
                    print(line, file=sys.stderr)
        if drifted:
            print(
                f"❌ Generated agent files out of date ({', '.join(drifted)}). "
                "Run: python3 .agents/scripts/render-agent-files.py",
                file=sys.stderr,
            )
            return 1
        print(f"✅ All {len(targets)} generated agent files are up to date.")
        return 0

    for rel, content in targets.items():
        fpath = REPO_ROOT / rel
        fpath.parent.mkdir(parents=True, exist_ok=True)
        with open(fpath, "w", encoding="utf-8", newline="\n") as handle:
            handle.write(content)
        print(f"Wrote {rel}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
