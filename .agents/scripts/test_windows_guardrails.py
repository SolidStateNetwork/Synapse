#!/usr/bin/env python3
"""TDD regression suite for Windows Antigravity 2.0 classification and python3 stub hook fallback."""
from __future__ import annotations

import json
import os
import runpy
import shutil
import stat
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPTS_DIR.parents[1]

SESSION_MOD = runpy.run_path(str(SCRIPTS_DIR / "session-start-lexicon.py"))
INIT_MOD = runpy.run_path(str(REPO_ROOT / "playbooks" / "scripts" / "init-repo.py"))


def _find_posix_shell(name: str) -> str | None:
    candidates: list[str] = []
    if os.name == "nt":
        for git_shell in (
            Path(f"C:/Program Files/Git/bin/{name}.exe"),
            Path(f"C:/Program Files/Git/usr/bin/{name}.exe"),
        ):
            if git_shell.is_file():
                candidates.append(str(git_shell))
    found = shutil.which(name)
    if found is not None and "system32" not in found.lower():
        candidates.append(found)
    for candidate in candidates:
        try:
            probe = subprocess.run(
                [candidate, "-c", "exit 0"],
                capture_output=True,
                timeout=3,
                check=False,
            )
            if probe.returncode == 0:
                return candidate
        except OSError:
            continue
    return None


def _to_posix_path(path: Path | str) -> str:
    raw = str(path).replace("\\", "/")
    if len(raw) >= 2 and raw[1] == ":":
        return f"/{raw[0].lower()}{raw[2:]}"
    return raw


def _write_exec(path: Path, body: str) -> None:
    path.write_bytes(body.encode("utf-8"))
    path.chmod(path.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


class WindowsAntigravityGuardrailTests(unittest.TestCase):
    def test_detect_host_os_across_platforms_and_msys(self) -> None:
        cases = [
            ({}, "Linux", "posix", "linux"),
            ({}, "Windows", "nt", "windows"),
            ({}, "MINGW64_NT-10.0-26100", "posix", "windows"),
            ({}, "MSYS_NT-10.0-19045", "posix", "windows"),
            ({}, "CYGWIN_NT-10.0-19045", "posix", "windows"),
            ({"OS": "Windows_NT"}, "Linux", "posix", "windows"),
            ({"MSYSTEM": "MINGW64"}, "Linux", "posix", "windows"),
            ({"WINDIR": "C:\\Windows"}, "Linux", "posix", "windows"),
            ({}, "Darwin", "posix", "macos"),
            ({}, "macOS", "posix", "macos"),
            ({}, "FreeBSD", "posix", "posix"),
        ]
        for mod_name, mod in (("init-repo", INIT_MOD), ("session-start", SESSION_MOD)):
            self.assertIn("detect_host_os", mod, f"{mod_name} missing detect_host_os")
            detect_os = mod["detect_host_os"]
            for env, sys_name, os_name, expected in cases:
                with self.subTest(module=mod_name, sys_name=sys_name, env=env):
                    self.assertEqual(
                        detect_os(env, system=sys_name, os_name=os_name),
                        expected,
                    )

    def test_antigravity_app_data_dir_only_cloud_vm_on_linux_posix(self) -> None:
        cases = [
            # Genuine Linux/POSIX Antigravity remote sandbox -> cloud-vm
            ({"ANTIGRAVITY_APP_DATA_DIR": "/root/.gemini/antigravity"}, "Linux", "posix", "cloud-vm"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/tmp/antigravity"}, "Linux", "posix", "cloud-vm"),
            # Windows native & Git Bash / MSYS2 / MinGW / Cygwin -> workstation
            ({"ANTIGRAVITY_APP_DATA_DIR": "C:/Users/Dev/.gemini/antigravity"}, "Windows", "nt", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "C:\\Users\\Dev\\.gemini\\antigravity"}, "Windows", "nt", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/root/.gemini/antigravity"}, "Windows", "nt", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/c/Users/Dev/.gemini/antigravity"}, "MINGW64_NT-10.0-26100", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/tmp/antigravity"}, "MSYS_NT-10.0", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/cygdrive/c/Users/Dev/.gemini/antigravity"}, "CYGWIN_NT-10.0", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/root/.gemini/antigravity", "OS": "Windows_NT"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/root/.gemini/antigravity", "MSYSTEM": "MINGW64"}, "Linux", "posix", "workstation"),
            # macOS & non-Linux POSIX -> workstation
            ({"ANTIGRAVITY_APP_DATA_DIR": "/Users/dev/.gemini/antigravity"}, "Darwin", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/Users/dev/.gemini/antigravity"}, "macOS", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/var/lib/antigravity"}, "FreeBSD", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/root/.gemini/antigravity"}, "", "posix", "workstation"),
            # Windows drive prefixes, UNC paths, mounts, or WSL on Linux -> workstation
            ({"ANTIGRAVITY_APP_DATA_DIR": "C:/Users/Dev/.gemini/antigravity"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "c:\\Users\\Dev\\.gemini\\antigravity"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "D:"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": '"C:/Users/Dev/.gemini/antigravity"'}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "\\\\?\\C:\\Users\\Dev\\.gemini\\antigravity"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/c/Users/Dev/.gemini/antigravity"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/mnt/c/Users/Dev/.gemini/antigravity"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/cygdrive/c/Users/Dev/.gemini/antigravity"}, "Linux", "posix", "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/root/.gemini/antigravity", "WSL_DISTRO_NAME": "Ubuntu"}, "Linux", "posix", "workstation"),
        ]
        for mod_name, mod in (("init-repo", INIT_MOD), ("session-start", SESSION_MOD)):
            detect_env = mod["detect_environment"]
            for env, sys_name, os_name, expected in cases:
                with self.subTest(module=mod_name, sys_name=sys_name, env=env):
                    self.assertEqual(
                        detect_env(
                            env,
                            system=sys_name,
                            os_name=os_name,
                            dockerenv_exists=False,
                            termux_exists=False,
                        ),
                        expected,
                    )

    def test_live_windows_host_stays_workstation_windows(self) -> None:
        if os.name != "nt":
            self.skipTest("Live Windows host check applies only when os.name == 'nt'")
        for mod in (INIT_MOD, SESSION_MOD):
            self.assertEqual(mod["detect_environment"](), "workstation")
            self.assertEqual(mod["detect_host_os"](), "windows")


class WindowsPython3StubHookTests(unittest.TestCase):
    def test_pre_commit_and_hook_wrapper_contain_python3_probe_and_lf(self) -> None:
        targets = (
            REPO_ROOT / ".githooks" / "pre-commit",
            SCRIPTS_DIR / "run-lexicon-hook.sh",
        )
        for script_path in targets:
            raw = script_path.read_bytes()
            self.assertNotIn(b"\r\n", raw, f"{script_path.name} must use LF line endings")
            text = raw.decode("utf-8")
            self.assertIn(
                'python3 -B -c "import sys" >/dev/null 2>&1',
                text,
                f"{script_path.name} must probe python3 -B -c \"import sys\" >/dev/null 2>&1",
            )
            self.assertIn("python -B", text, f"{script_path.name} must fall back to python -B")

    def test_hook_wrapper_and_pre_commit_fallback_when_windowsapps_python3_stub_is_on_path(self) -> None:
        sh_bin = _find_posix_shell("sh")
        bash_bin = _find_posix_shell("bash")
        if not sh_bin or not bash_bin:
            self.skipTest("POSIX sh/bash not available on this host")

        real_py = _to_posix_path(sys.executable)
        stub_msg = "Python was not found; run without arguments to install from the Microsoft Store."

        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = Path(tmp)
            stub_bin = tmp_path / "stub_bin"
            stub_bin.mkdir()
            marker = tmp_path / "python_fallback.log"

            _write_exec(
                stub_bin / "python3",
                f'#!/bin/sh\nprintf "%s\\n" "{stub_msg}" >&2\nexit 49\n',
            )
            _write_exec(
                stub_bin / "python",
                f'#!/bin/sh\nprintf "python %s\\n" "$*" >> "{_to_posix_path(marker)}"\nexec "{real_py}" "$@"\n',
            )

            base_path = os.environ.get("PATH", "")
            shell_dir = str(Path(bash_bin).parent)
            test_env = dict(os.environ)
            test_env["PATH"] = os.pathsep.join([str(stub_bin), shell_dir, base_path])
            test_env["ANTIGRAVITY_APP_DATA_DIR"] = "C:/Users/Dev/.gemini/antigravity"

            # 1. Lifecycle hook wrapper falls back cleanly from broken python3 stub to python -B
            hook_res = subprocess.run(
                [sh_bin, ".agents/scripts/run-lexicon-hook.sh", "start"],
                cwd=REPO_ROOT,
                env=test_env,
                input=json.dumps({"hook_event_name": "SessionStart"}),
                capture_output=True,
                text=True,
                timeout=8,
                check=False,
            )
            self.assertEqual(hook_res.returncode, 0, hook_res.stderr)
            self.assertNotIn("Microsoft Store", hook_res.stderr)
            payload = json.loads(hook_res.stdout)
            ctx = payload["hookSpecificOutput"]["additionalContext"]
            if os.name == "nt":
                self.assertIn("Profile=workstation", ctx)
            self.assertTrue(marker.is_file(), "Expected fallback `python` wrapper to be invoked")
            self.assertIn("python -B", marker.read_text(encoding="utf-8"))

            # 2. .githooks/pre-commit falls back cleanly to python -B and enforces verifier exit code
            repo_dir = tmp_path / "git_repo"
            (repo_dir / "playbooks" / "scripts").mkdir(parents=True)
            verifier = repo_dir / "playbooks" / "scripts" / "verify-lexicon-completeness.py"
            verifier.write_text("import sys\nsys.exit(0)\n", encoding="utf-8")

            for git_cmd in (
                ["git", "init", "-q"],
                ["git", "config", "user.email", "ci@solidstatenetwork.invalid"],
                ["git", "config", "user.name", "Synapse Test"],
            ):
                subprocess.run(git_cmd, cwd=repo_dir, check=True, capture_output=True)

            (repo_dir / "sample.txt").write_text("clean content\n", encoding="utf-8")
            subprocess.run(["git", "add", "sample.txt"], cwd=repo_dir, check=True, capture_output=True)

            marker.unlink(missing_ok=True)
            pre_commit = (REPO_ROOT / ".githooks" / "pre-commit").as_posix()
            ok_res = subprocess.run(
                [bash_bin, pre_commit],
                cwd=repo_dir,
                env=test_env,
                capture_output=True,
                text=True,
                timeout=8,
                check=False,
            )
            self.assertEqual(ok_res.returncode, 0, ok_res.stderr)
            self.assertNotIn("Microsoft Store", ok_res.stderr)
            self.assertTrue(marker.is_file(), "Expected .githooks/pre-commit to invoke fallback python -B")
            self.assertIn(
                "python -B playbooks/scripts/verify-lexicon-completeness.py",
                marker.read_text(encoding="utf-8"),
            )

            # Failing lexicon check must block commit via fallback python -B
            verifier.write_text("import sys\nsys.stderr.write('lexicon fail\\n')\nsys.exit(1)\n", encoding="utf-8")
            fail_res = subprocess.run(
                [bash_bin, pre_commit],
                cwd=repo_dir,
                env=test_env,
                capture_output=True,
                text=True,
                timeout=8,
                check=False,
            )
            self.assertNotEqual(fail_res.returncode, 0)
            self.assertIn("lexicon fail", fail_res.stderr)

            # 3. Linux/Cloud-VM case: working python3 is preferred when its probe succeeds
            py3_bin = tmp_path / "py3_bin"
            py3_bin.mkdir()
            py3_marker = tmp_path / "python3_preferred.log"
            _write_exec(
                py3_bin / "python3",
                f'#!/bin/sh\nprintf "python3 %s\\n" "$*" >> "{_to_posix_path(py3_marker)}"\nexec "{real_py}" "$@"\n',
            )
            _write_exec(py3_bin / "python", "#!/bin/sh\nexit 127\n")
            py3_env = dict(os.environ)
            py3_env["PATH"] = os.pathsep.join([str(py3_bin), shell_dir, base_path])
            verifier.write_text("import sys\nsys.exit(0)\n", encoding="utf-8")

            py3_res = subprocess.run(
                [bash_bin, pre_commit],
                cwd=repo_dir,
                env=py3_env,
                capture_output=True,
                text=True,
                timeout=8,
                check=False,
            )
            self.assertEqual(py3_res.returncode, 0, py3_res.stderr)
            self.assertTrue(py3_marker.is_file(), "Expected working python3 to be selected first")
            self.assertIn(
                "python3 -B playbooks/scripts/verify-lexicon-completeness.py",
                py3_marker.read_text(encoding="utf-8"),
            )


if __name__ == "__main__":
    unittest.main()
