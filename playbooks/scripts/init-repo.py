#!/usr/bin/env python3
"""
init-repo.py — Portable Multi-Device Repository Initializer & Readiness Analyzer
================================================================================
Run this script when starting a new session across Cloud VM, Local PC, or Termux
via `python3 playbooks/scripts/init-repo.py` (or `python playbooks/scripts/init-repo.py`).

Actions performed strictly inside this repository (100% stdlib, clean-room safe):
1. Detects runtime environment (`ci`, `termux`, `cloud-vm`, `container`, `workstation`),
   configures repo-local `.githooks`, and refuses workstation-only mutations outside
   `workstation` unless `--allow-workstation-mutations` is explicitly passed.
2. Verifies GitHub CLI authentication portably via `gh auth status` (zero vault or
   home-directory scraping, zero personal identifiers).
3. Executes `playbooks/scripts/verify-lexicon-completeness.py` to validate structural
   and clean-room integrity.
4. Summarizes `memory/PROJECT_STATE.md`, `memory/BLACKBOX.md`, and open items from
   `memory/MILESTONES.md`.
"""
from __future__ import annotations

import argparse
import os
import platform
import re
import shutil
import subprocess
import sys
from collections.abc import Mapping
from pathlib import Path

if hasattr(sys.stdout, "reconfigure"):
    try:
        sys.stdout.reconfigure(encoding="utf-8", errors="replace")
        sys.stderr.reconfigure(encoding="utf-8", errors="replace")
    except Exception:
        pass

ROOT = Path(__file__).resolve().parents[2]
REPO_SLUG = "SolidStateNetwork/Synapse"
STATE_REL = "memory/PROJECT_STATE.md"
VALID_ENVIRONMENTS = ("ci", "termux", "cloud-vm", "container", "workstation")
_WIN_DRIVE_RE = re.compile(r"^[A-Za-z]:[/\\]")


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


def check_workstation_mutation(
    env_name: str, allow_override: bool = False
) -> tuple[bool, str]:
    """Refuse workstation-only mutations outside workstation unless explicitly allowed."""
    if env_name == "workstation":
        return True, "allowed (workstation environment)"
    if allow_override:
        return True, f"allowed via explicit override in '{env_name}'"
    return (
        False,
        f"refused workstation-only mutation in '{env_name}' environment "
        "(pass --allow-workstation-mutations or set SYNAPSE_ALLOW_WORKSTATION_MUTATIONS=1)",
    )


def run_git(*args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["git", "-c", f"safe.directory={ROOT.as_posix()}", "-C", str(ROOT), *args],
        stdin=subprocess.DEVNULL,
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
        check=False,
    )


def check_github_auth() -> str:
    """Verify GitHub CLI authentication without reading home vault files or leaking tokens."""
    if shutil.which("gh") is None:
        return "gh CLI not found in PATH (install GitHub CLI and run `gh auth login`)"
    try:
        res = subprocess.run(
            ["gh", "auth", "status"],
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            timeout=5,
            check=False,
        )
    except (OSError, subprocess.TimeoutExpired) as exc:
        return f"gh auth check unavailable ({exc.__class__.__name__}; run `gh auth login`)"

    combined = f"{res.stdout or ''}\n{res.stderr or ''}".lower()
    if res.returncode != 0:
        return "not authenticated (run `gh auth login`)"
    has_workflow = "'workflow'" in combined or '"workflow"' in combined or "workflow" in combined
    if has_workflow:
        return "authenticated via `gh auth status` (`workflow` scope verified)"
    return (
        "authenticated via `gh auth status` "
        "(missing `workflow` scope; run `gh auth refresh -h github.com -s workflow` before workflow edits)"
    )


def extract_head_lines(rel_path: str, max_lines: int = 22) -> str:
    path = ROOT / rel_path
    if not path.exists():
        return f"(missing: {rel_path})"
    lines = path.read_text(encoding="utf-8", errors="replace").splitlines()
    return "\n".join(lines[:max_lines])


def extract_open_milestones() -> list[str]:
    path = ROOT / "memory" / "MILESTONES.md"
    if not path.exists():
        return []
    open_items: list[str] = []
    for line in path.read_text(encoding="utf-8", errors="replace").splitlines():
        if re.match(r"^\s*-\s*\[\s*\]\s+", line):
            open_items.append(line.strip())
    return open_items[:12]


def extract_latest_blackbox() -> str:
    path = ROOT / "memory" / "BLACKBOX.md"
    if not path.exists():
        return "(missing: memory/BLACKBOX.md)"
    lines = path.read_text(encoding="utf-8", errors="replace").splitlines()
    collected: list[str] = []
    started = False
    for line in lines:
        if re.match(r"^#{2,3}\s+\[BB-\d+\]", line):
            if started:
                break
            started = True
        if started:
            collected.append(line)
            if len(collected) >= 16:
                break
    return "\n".join(collected) if collected else "\n".join(lines[:22])


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Portable repository initializer and readiness analyzer for Synapse.")
    parser.add_argument("--no-sync", action="store_true", help="Skip remote `git fetch` and `git pull --rebase`.")
    parser.add_argument("--workstation-mutation", action="store_true", help="Require workstation-mutation permission.")
    parser.add_argument("--allow-workstation-mutations", action="store_true", help="Permit workstation-only mutations outside workstation.")
    return parser


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    allow_override = args.allow_workstation_mutations or (
        os.environ.get("SYNAPSE_ALLOW_WORKSTATION_MUTATIONS", "").strip().lower()
        in {"1", "true", "yes"}
    )
    env_name = detect_environment()

    print("=" * 78)
    print(f"INITIALIZING REPOSITORY : {REPO_SLUG}")
    print(f"Workspace               : {ROOT}")
    print(f"Detected Environment    : {env_name}")
    print("=" * 78)

    ws_allowed, ws_reason = check_workstation_mutation(env_name, allow_override)
    if args.workstation_mutation and not ws_allowed:
        print(f"[REFUSED] {ws_reason}", file=sys.stderr)
        return 2

    print("\n[1/4] Configuring repository hooks & inspecting Git state...")
    if env_name == "ci" and not allow_override:
        print(f"  Skipped local Git config/rebase mutations ({ws_reason}).")
    else:
        if (ROOT / ".githooks").exists():
            hook_res = run_git("config", "core.hooksPath", ".githooks")
            if hook_res.returncode == 0:
                print("  Repo-local Git hooksPath : .githooks")
        if args.no_sync:
            print("  Remote Git sync          : skipped (--no-sync)")
        elif not ws_allowed:
            print(f"  Automatic rebase sync    : skipped ({ws_reason})")
        else:
            run_git("fetch", "--all", "--prune")
            dirty = run_git("status", "--porcelain").stdout.strip()
            branch = run_git("rev-parse", "--abbrev-ref", "HEAD").stdout.strip()
            if dirty:
                print("  Local uncommitted changes present; skipped automatic rebase.")
            elif branch != "main":
                print(f"  Active branch is '{branch}'; skipped automatic main rebase.")
            else:
                pull_res = run_git("pull", "--rebase", "origin", "main")
                print(f"  Git pull (main)          : {pull_res.stdout.strip() or 'Up to date'}")

    head_sha = run_git("rev-parse", "--short", "HEAD").stdout.strip() or "unknown"
    branch_status = run_git("status", "-sb").stdout.strip()
    branch_line = branch_status.splitlines()[0] if branch_status else "unknown"
    print(f"  HEAD Commit              : {head_sha} ({branch_line})")

    print("\n[2/4] Verifying GitHub CLI Authentication (`gh auth status`)...")
    print(f"  GitHub CLI Status        : {check_github_auth()}")

    print("\n[3/4] Running Lexicon & Clean-Room Audit...")
    verifier = ROOT / "playbooks" / "scripts" / "verify-lexicon-completeness.py"
    verify_ok = True
    if verifier.exists():
        v_res = subprocess.run(
            [sys.executable, str(verifier)],
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            encoding="utf-8",
            errors="replace",
            check=False,
        )
        verify_out = f"{v_res.stdout or ''}{v_res.stderr or ''}".strip()
        for line in verify_out.splitlines():
            print(f"  {line}")
        verify_ok = v_res.returncode == 0

    print("\n[4/4] Project Memory & Readiness Briefing:")
    print("-" * 78)
    print(f"STATE SNAPSHOT ({STATE_REL}):")
    print(extract_head_lines(STATE_REL, 22))
    print("-" * 78)
    print("LATEST BLACKBOX ENTRY (memory/BLACKBOX.md):")
    print(extract_latest_blackbox())
    print("-" * 78)
    open_ms = extract_open_milestones()
    print(f"NEXT OPEN MILESTONES ({len(open_ms)} found in memory/MILESTONES.md):")
    for item in open_ms or ["(All current milestones marked [x] completed)"]:
        print(f"  {item}")
    print("=" * 78)
    print(f"[{REPO_SLUG} INIT COMPLETE] Environment '{env_name}' verified.")
    return 0 if verify_ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
