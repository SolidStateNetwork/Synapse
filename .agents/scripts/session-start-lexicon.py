#!/usr/bin/env python3
"""
session-start-lexicon.py — Portable, Compact (< 4 KB), Dual-Schema SessionStart Hook
====================================================================================
Injects environment-aware execution profile guidance, current Git branch status,
summarized subsystem state, open milestones, and the latest [BB-NNN] header.
Supports both modern (`hook_event_name` -> `hookSpecificOutput`) and legacy
(`injectSteps`) hook schemas while guaranteeing < 4096 UTF-8 output bytes.
"""
from __future__ import annotations

import json
import os
import platform
import re
import subprocess
import sys
import time
from collections.abc import Mapping
from pathlib import Path

MAX_PAYLOAD_BYTES = 4096
MAX_MESSAGE_BYTES = 3500
VALID_ENVIRONMENTS = ("ci", "termux", "cloud-vm", "container", "workstation")
_WIN_DRIVE_RE = re.compile(r"^[A-Za-z]:[/\\]")

ENV_GUIDANCE: dict[str, str] = {
    "termux": (
        "Profile=termux (android/arm64): use `python3` and `gh` CLI (`gh auth status`, `gh run list`); "
        "NEVER install Playwright in Termux — run browser/axe checks via `~/bin/synapse-browser` "
        "(`proot-distro` Ubuntu); run `go test -cover` locally (mark `-race` and Docker skipped on Termux; "
        "verify in Linux CI); copy saved final reports to `~/reports/`."
    ),
    "cloud-vm": (
        "Profile=cloud-vm (Linux cloud devbox): use `python3` and `gh` CLI (`gh auth status` incl. `workflow` "
        "scope before `.github/workflows/*` edits); verify Go aligns with `go.mod` (`go 1.27.5`, or `GOTOOLCHAIN=auto` "
        "if VM ships older Go); run Node 22 + Playwright/Chromium directly (`SYNAPSE_CHROMIUM_NO_SANDBOX=1` if needed); "
        "work on a feature branch + PR."
    ),
    "container": (
        "Profile=container (/.dockerenv): use `python3` and `gh` CLI; align Go with `go.mod` (`go 1.27.5` / "
        "`GOTOOLCHAIN=auto`); set `SYNAPSE_CHROMIUM_NO_SANDBOX=1` for headless Chromium when userns is restricted; "
        "never commit directly to `main`."
    ),
    "ci": (
        "Profile=ci: non-interactive CI runner; use `python3`, `gh` CLI, sequential gates, and strict exit codes."
    ),
    "workstation": (
        "Profile=workstation (local PC): use `python3` (or `python` on Windows) and `gh` CLI (`gh auth status`, "
        "`gh run list`); run Playwright/Chromium directly in `apps/core-web` and `node scripts/ui-check/run.mjs`; "
        "work one `<type>/<slug>` branch and one PR at a time."
    ),
}


def detect_environment(
    env: Mapping[str, str] | None = None,
    *,
    system: str | None = None,
    dockerenv_exists: bool | None = None,
    termux_exists: bool | None = None,
) -> str:
    """Classify runtime into ci, termux, cloud-vm, container, or workstation."""
    environ = os.environ if env is None else env
    sys_name = (platform.system() if system is None else system).strip().lower()
    override = environ.get("SYNAPSE_EXECUTION_ENV", "").strip().lower()
    if override in VALID_ENVIRONMENTS:
        return override
    if environ.get("CI", "").strip().lower() in {"1", "true", "yes"} or environ.get("GITHUB_ACTIONS", "").strip().lower() == "true":
        return "ci"
    has_termux_dir = Path("/data/data/com.termux/files/usr").exists() if termux_exists is None else termux_exists
    if bool(environ.get("TERMUX_VERSION", "").strip()) or "/com.termux/" in environ.get("PREFIX", "") or has_termux_dir:
        return "termux"
    app_data = environ.get("ANTIGRAVITY_APP_DATA_DIR", "").strip()
    is_agy_cloud = bool(app_data) and not _WIN_DRIVE_RE.match(app_data) and sys_name not in {"windows", "darwin"}
    if bool(environ.get("CODESPACES", "").strip()) or bool(environ.get("GITPOD_WORKSPACE_ID", "").strip()) or is_agy_cloud:
        return "cloud-vm"
    if Path("/.dockerenv").exists() if dockerenv_exists is None else dockerenv_exists:
        return "container"
    return "workstation"


def write_session_marker(repo_root: Path) -> None:
    """Record session start timestamp so the Stop hook can verify report persistence."""
    try:
        marker_dir = repo_root / "test-results"
        marker_dir.mkdir(parents=True, exist_ok=True)
        (marker_dir / ".synapse-session-start").write_text(
            str(time.time()), encoding="utf-8"
        )
    except OSError:
        pass


def _clean_cell(text: str, limit: int = 44) -> str:
    cleaned = re.sub(r"[`*_~]+", "", text)
    cleaned = re.sub(r"[^\x20-\x7E]+", " ", cleaned)
    cleaned = " ".join(cleaned.split())
    return cleaned[:limit]


def summarize_project_state(state_path: Path) -> str:
    if not state_path.is_file():
        return "(missing memory/PROJECT_STATE.md)"
    try:
        lines = state_path.read_text(encoding="utf-8", errors="replace").splitlines()
    except OSError:
        return "(unreadable memory/PROJECT_STATE.md)"

    version = "unknown"
    subsystems: list[str] = []
    for line in lines:
        if "**Current Version**" in line and "|" in line:
            cells = [c.strip() for c in line.strip().strip("|").split("|")]
            if len(cells) >= 2:
                version = _clean_cell(cells[1], 24)
        elif line.lstrip().startswith("| **`"):
            cells = [c.strip() for c in line.strip().strip("|").split("|")]
            if len(cells) >= 6:
                sub_id = _clean_cell(cells[0], 24)
                status = _clean_cell(cells[5], 32)
                if sub_id and status:
                    subsystems.append(f"{sub_id}={status}")
    sub_summary = ", ".join(subsystems[:12]) if subsystems else "none parsed"
    return f"Version: {version} | Subsystems: {sub_summary}"[:700]


def summarize_open_milestones(milestones_path: Path) -> str:
    if not milestones_path.is_file():
        return "(missing memory/MILESTONES.md)"
    try:
        lines = milestones_path.read_text(encoding="utf-8", errors="replace").splitlines()
    except OSError:
        return "(unreadable memory/MILESTONES.md)"

    items: list[str] = []
    for line in lines:
        if re.match(r"^\s*-\s*\[\s*\]\s+", line):
            compact = re.sub(r"\s+", " ", line.strip())
            items.append(compact[:110])
            if len(items) >= 6:
                break
    return "\n".join(items) if items else "(all listed milestones completed)"


def summarize_latest_blackbox(blackbox_path: Path) -> str:
    if not blackbox_path.is_file():
        return "(missing memory/BLACKBOX.md)"
    try:
        lines = blackbox_path.read_text(encoding="utf-8", errors="replace").splitlines()
    except OSError:
        return "(unreadable memory/BLACKBOX.md)"

    header = ""
    goal = ""
    started = False
    for line in lines:
        if re.match(r"^#{2,3}\s+\[BB-\d+\]", line):
            if started:
                break
            started = True
            header = line.strip()[:160]
            continue
        if started and line.lstrip().startswith("- **Goal / Context:**"):
            goal = re.sub(r"\s+", " ", line.strip())[:240]
            break
    if not header:
        return "(no numeric [BB-NNN] entry found)"
    return f"{header}\n{goal}".strip()


def read_git_status(repo_root: Path) -> str:
    try:
        out = subprocess.check_output(
            ["git", "-c", f"safe.directory={repo_root.as_posix()}", "-C", str(repo_root), "status", "-sb"],
            stdin=subprocess.DEVNULL, stderr=subprocess.DEVNULL, text=True, timeout=2,
        ).strip()
    except Exception:
        return "unknown"
    status_lines = out.splitlines()
    if len(status_lines) > 6:
        return "\n".join(status_lines[:6]) + f"\n... (+{len(status_lines) - 6} more)"
    return out or "unknown"


def _truncate_utf8(text: str, max_bytes: int) -> str:
    raw = text.encode("utf-8")
    if len(raw) <= max_bytes:
        return text
    suffix = b"\n...(truncated to <4KB hook budget)"
    clipped = raw[: max(0, max_bytes - len(suffix))].decode("utf-8", errors="ignore")
    return clipped + suffix.decode("utf-8")


def build_context_message(
    repo_root: Path,
    *,
    env_name: str,
    git_status: str | None = None,
) -> str:
    status_text = read_git_status(repo_root) if git_status is None else git_status
    state_summary = summarize_project_state(repo_root / "memory" / "PROJECT_STATE.md")
    open_ms = summarize_open_milestones(repo_root / "memory" / "MILESTONES.md")
    latest_bb = summarize_latest_blackbox(repo_root / "memory" / "BLACKBOX.md")
    guidance = ENV_GUIDANCE.get(env_name, ENV_GUIDANCE["workstation"])

    msg = (
        "[SYNAPSE SESSION DIRECTIVE — COMPACT SINGLE-REPO CONTEXT]\n"
        "Repo: SolidStateNetwork/Synapse | Scope: 100% inside CWD (never touch ../ siblings).\n"
        f"{guidance}\n"
        "Rules:\n"
        "0. INIT: On 'init' / 'rufe init auf', run `python3 playbooks/scripts/init-repo.py` "
        "(or `python`), check CI via `gh run list --limit 3`, and give a German readiness briefing.\n"
        "1. LANGUAGE: German in chat & final report (`docs/REPORT_TEMPLATE.md`); 100% English in repo files, code, commits, PRs.\n"
        "2. READ & SKILLS: Follow `.agents/rules/reference/inventory.md`; load UI/browser skills ONLY on UI/frontend/browser tasks.\n"
        "3. WORKFLOW: Never commit/push to `main`. Run `python3 playbooks/scripts/verify-lexicon-completeness.py` & "
        "`python3 .agents/scripts/render-agent-files.py --check`, update memory + `[BB-NNN]`, merge PR on green CI, "
        "and save `test-results/reports/YYYY-MM-DD-HHMM-<short-name>.md`.\n\n"
        f"Git: {status_text}\n"
        f"State: {state_summary}\n"
        f"Latest Blackbox:\n{latest_bb}\n"
        f"Open Milestones:\n{open_ms}"
    )
    return _truncate_utf8(msg, MAX_MESSAGE_BYTES)


def build_hook_output(
    repo_root: Path,
    stdin_text: str = "",
    *,
    env_name: str | None = None,
    git_status: str | None = None,
    write_marker: bool = True,
) -> dict[str, object]:
    try:
        payload = json.loads(stdin_text.strip() or "{}")
        if not isinstance(payload, dict):
            payload = {}
    except Exception:
        payload = {}

    if write_marker:
        write_session_marker(repo_root)

    detected_env = detect_environment() if env_name is None else env_name
    msg = build_context_message(repo_root, env_name=detected_env, git_status=git_status)

    def _wrap(text: str) -> dict[str, object]:
        if "hook_event_name" in payload:
            return {"hookSpecificOutput": {"hookEventName": "SessionStart", "additionalContext": text}}
        return {"injectSteps": [{"systemMessage": {"systemMessage": text}}]}

    out = _wrap(msg)
    encoded_len = len(json.dumps(out).encode("utf-8"))
    if encoded_len >= MAX_PAYLOAD_BYTES:
        over = encoded_len - (MAX_PAYLOAD_BYTES - 128)
        out = _wrap(_truncate_utf8(msg, max(512, len(msg.encode("utf-8")) - over)))
    return out


def main() -> None:
    repo_root = Path(__file__).resolve().parents[2]
    stdin_text = ""
    try:
        if not sys.stdin.isatty():
            stdin_text = sys.stdin.read()
    except Exception:
        stdin_text = ""
    output = build_hook_output(repo_root, stdin_text)
    print(json.dumps(output))


if __name__ == "__main__":
    main()
