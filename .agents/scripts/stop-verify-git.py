#!/usr/bin/env python3
"""
stop-verify-git.py — Portable Dual-Schema Stop Hook Guardrail for Synapse
=========================================================================
Checks for uncommitted working-tree changes and missing saved German final
reports (`test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md`).
Supports both modern (`hook_event_name` -> `systemMessage` + `decision: "block"`)
and legacy (`terminationReason` -> `decision: "continue"` / `"stop"`) schemas.
"""
from __future__ import annotations

import json
import os
import subprocess
import sys
from pathlib import Path


def report_missing_since_session_start(repo_root: str | Path) -> bool:
    """Return True when the SessionStart marker exists and no report was saved after it."""
    try:
        root = Path(repo_root)
        marker = root / "test-results" / ".synapse-session-start"
        if not marker.is_file():
            return False
        started = marker.stat().st_mtime
        reports = root / "test-results" / "reports"
        if not reports.is_dir():
            return True
        for entry in reports.iterdir():
            if (
                entry.name.endswith(".md")
                and entry.is_file()
                and entry.stat().st_mtime >= started
            ):
                return False
        return True
    except OSError:
        return False


def read_git_porcelain(repo_root: Path) -> str:
    try:
        return subprocess.check_output(
            [
                "git",
                "-c",
                f"safe.directory={repo_root.as_posix()}",
                "-C",
                str(repo_root),
                "status",
                "--porcelain",
            ],
            stdin=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            text=True,
            timeout=2,
        ).strip()
    except Exception:
        return ""


def collect_guardrail_reasons(
    repo_root: Path, *, porcelain: str | None = None
) -> list[str]:
    dirty = read_git_porcelain(repo_root) if porcelain is None else porcelain
    reasons: list[str] = []
    if dirty:
        reasons.append(
            "[SYNAPSE-LEXICON-GUARDRAIL]: Uncommitted changes detected in the working tree:\n"
            f"{dirty}\n"
            "Ensure memory/BLACKBOX.md, memory/PROJECT_STATE.md, and memory/MILESTONES.md "
            "are updated in English, run `python3 playbooks/scripts/verify-lexicon-completeness.py` "
            "and `python3 .agents/scripts/render-agent-files.py --check`, and commit on a feature branch "
            "(open a PR, wait for green CI, and merge with a merge commit — never push directly to `main`) "
            "before concluding your response."
        )
    if report_missing_since_session_start(repo_root):
        reasons.append(
            "[SYNAPSE-REPORT-GUARDRAIL]: No final report file was saved for this session. "
            "Every run, including read-only, analysis, question-only, and tiny tasks, must save a German "
            "final report (short form allowed for small tasks) to "
            "`test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md` following `docs/REPORT_TEMPLATE.md`, "
            "print the saved path, and never commit the report. A chat-only summary does not count."
        )
    return reasons


def build_stop_output(
    repo_root: Path,
    stdin_text: str = "",
    *,
    porcelain: str | None = None,
) -> dict[str, object]:
    try:
        payload = json.loads(stdin_text.strip() or "{}")
        if not isinstance(payload, dict):
            payload = {}
    except Exception:
        payload = {}

    is_modern = "hook_event_name" in payload
    try:
        exec_num = int(payload.get("executionNum", 1) or 1)
    except (TypeError, ValueError):
        exec_num = 1
    already_continuing = (
        bool(payload.get("stop_hook_active"))
        or bool(payload.get("continuationActive"))
        or exec_num > 1
    )

    if is_modern:
        if already_continuing:
            return {}
        reasons = collect_guardrail_reasons(repo_root, porcelain=porcelain)
        if not reasons:
            return {}
        combined = "\n\n".join(reasons)
        return {
            "decision": "block",
            "reason": combined,
            "systemMessage": combined,
        }

    termination_reason = payload.get("terminationReason", "")
    if termination_reason != "NO_TOOL_CALL" or already_continuing:
        return {"decision": "stop"}

    reasons = collect_guardrail_reasons(repo_root, porcelain=porcelain)
    if reasons:
        return {"decision": "continue", "reason": "\n\n".join(reasons)}
    return {"decision": "stop"}


def main() -> None:
    repo_root = Path(os.path.abspath(os.path.join(os.path.dirname(__file__), "..", "..")))
    stdin_text = ""
    try:
        if not sys.stdin.isatty():
            stdin_text = sys.stdin.read()
    except Exception:
        stdin_text = ""
    print(json.dumps(build_stop_output(repo_root, stdin_text)))


if __name__ == "__main__":
    main()
