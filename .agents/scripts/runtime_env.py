#!/usr/bin/env python3
"""
runtime_env.py — Single-Source Host OS & Execution Profile Classifier for Synapse
=================================================================================
Classifies host operating system (`windows`, `macos`, `linux`, `posix`) and
execution environment (`ci`, `termux`, `cloud-vm`, `container`, `workstation`).

Important Windows Antigravity 2.0 guardrail:
`ANTIGRAVITY_APP_DATA_DIR` is classified as `cloud-vm` strictly on Linux/POSIX
hosts (never on Windows/macOS/MSYS2/MinGW/Cygwin/WSL and never when the path
carries a Windows drive, UNC, backslash, or drive-mount prefix such as `C:/...`),
so a local Windows workstation running Antigravity 2.0 stays `workstation`/`windows`.
"""
from __future__ import annotations

import os
import platform
import re
from collections.abc import Mapping
from pathlib import Path

VALID_ENVIRONMENTS = ("ci", "termux", "cloud-vm", "container", "workstation")
_WIN_DRIVE_RE = re.compile(r"^[A-Za-z]:(?:[/\\]|$)")
_WIN_MOUNT_RE = re.compile(r"^/(?:(?:cygdrive|mnt)/[A-Za-z]|[A-Za-z])(?:/|$)")


def _resolve_os_name(sys_name: str, os_name: str | None, system_given: bool) -> str:
    if os_name is not None:
        return os_name.strip().lower()
    if system_given:
        is_win = sys_name.startswith(("win", "mingw", "msys", "cygwin")) or sys_name == "nt"
        return "nt" if is_win else "posix"
    return os.name.strip().lower()


def detect_host_os(
    env: Mapping[str, str] | None = None,
    *,
    system: str | None = None,
    os_name: str | None = None,
) -> str:
    """Classify host operating system into windows, macos, linux, or posix."""
    environ = os.environ if env is None else env
    sys_name = (platform.system() if system is None else system).strip().lower()
    eff_os = _resolve_os_name(sys_name, os_name, system is not None)
    if (
        eff_os == "nt"
        or sys_name.startswith(("win", "mingw", "msys", "cygwin"))
        or sys_name == "nt"
        or environ.get("OS", "").strip().lower() == "windows_nt"
        or bool(environ.get("MSYSTEM", "").strip())
        or bool(environ.get("CYGWIN", "").strip())
        or bool(environ.get("WINDIR", "").strip())
    ):
        return "windows"
    if sys_name in {"darwin", "macos", "mac"} or sys_name.startswith("darwin"):
        return "macos"
    if sys_name == "linux" or sys_name.startswith("linux"):
        return "linux"
    return "posix" if eff_os == "posix" else (sys_name or "unknown")


def _is_linux_posix_agy_cloud(
    app_data: str, environ: Mapping[str, str], host_os: str, eff_os: str
) -> bool:
    cleaned = app_data.strip().strip("\"'").strip()
    if not cleaned or host_os != "linux" or eff_os != "posix":
        return False
    if environ.get("WSL_DISTRO_NAME", "").strip() or environ.get("WSL_INTEROP", "").strip():
        return False
    if _WIN_DRIVE_RE.match(cleaned) or "\\" in cleaned or _WIN_MOUNT_RE.match(cleaned):
        return False
    return cleaned.startswith("/")


def detect_environment(
    env: Mapping[str, str] | None = None,
    *,
    system: str | None = None,
    os_name: str | None = None,
    dockerenv_exists: bool | None = None,
    termux_exists: bool | None = None,
) -> str:
    """Classify runtime into ci, termux, cloud-vm, container, or workstation."""
    environ = os.environ if env is None else env
    sys_name = (platform.system() if system is None else system).strip().lower()
    eff_os = _resolve_os_name(sys_name, os_name, system is not None)
    host_os = detect_host_os(environ, system=sys_name, os_name=eff_os)
    override = environ.get("SYNAPSE_EXECUTION_ENV", "").strip().lower()
    if override in VALID_ENVIRONMENTS:
        return override
    if environ.get("CI", "").strip().lower() in {"1", "true", "yes"} or environ.get("GITHUB_ACTIONS", "").strip().lower() == "true":
        return "ci"
    has_termux_dir = (host_os != "windows" and Path("/data/data/com.termux/files/usr").exists()) if termux_exists is None else termux_exists
    if bool(environ.get("TERMUX_VERSION", "").strip()) or "/com.termux/" in environ.get("PREFIX", "") or has_termux_dir:
        return "termux"
    is_agy_cloud = _is_linux_posix_agy_cloud(environ.get("ANTIGRAVITY_APP_DATA_DIR", ""), environ, host_os, eff_os)
    if bool(environ.get("CODESPACES", "").strip()) or bool(environ.get("GITPOD_WORKSPACE_ID", "").strip()) or is_agy_cloud:
        return "cloud-vm"
    has_dockerenv = (host_os != "windows" and Path("/.dockerenv").exists()) if dockerenv_exists is None else dockerenv_exists
    if has_dockerenv:
        return "container"
    return "workstation"
