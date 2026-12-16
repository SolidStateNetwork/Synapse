#!/usr/bin/env python3
"""Unit tests for portable hooks, environment detection, <4KB budget, dual schema & clean-room hygiene."""
from __future__ import annotations

import json
import os
import runpy
import shutil
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPTS_DIR.parents[1]

SESSION_MOD = runpy.run_path(str(SCRIPTS_DIR / "session-start-lexicon.py"))
STOP_MOD = runpy.run_path(str(SCRIPTS_DIR / "stop-verify-git.py"))
INIT_MOD = runpy.run_path(str(REPO_ROOT / "playbooks" / "scripts" / "init-repo.py"))
LEXICON_MOD = runpy.run_path(
    str(REPO_ROOT / "playbooks" / "scripts" / "verify-lexicon-completeness.py")
)


class EnvironmentDetectionTests(unittest.TestCase):
    def test_environment_profiles_across_init_and_hook(self) -> None:
        cases = [
            ({"CI": "true"}, "Linux", True, "ci"),
            ({"TERMUX_VERSION": "0.118.1"}, "Linux", False, "termux"),
            ({"PREFIX": "/data/data/com.termux/files/usr"}, "Linux", False, "termux"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "/root/.gemini/antigravity"}, "Linux", True, "cloud-vm"),
            ({"CODESPACES": "true"}, "Linux", True, "cloud-vm"),
            ({"GITPOD_WORKSPACE_ID": "ws-123"}, "Linux", False, "cloud-vm"),
            ({}, "Linux", True, "container"),
            ({}, "Linux", False, "workstation"),
            ({"ANTIGRAVITY_APP_DATA_DIR": "C:/Users/Admin/.gemini/antigravity"}, "Windows", False, "workstation"),
        ]
        for detect in (INIT_MOD["detect_environment"], SESSION_MOD["detect_environment"]):
            for env, sys_name, dockerenv, expected in cases:
                self.assertEqual(
                    detect(env, system=sys_name, dockerenv_exists=dockerenv, termux_exists=False),
                    expected,
                )

    def test_workstation_mutation_refusal_outside_workstation(self) -> None:
        check = INIT_MOD["check_workstation_mutation"]
        ok_ws, _ = check("workstation", allow_override=False)
        self.assertTrue(ok_ws)
        for non_ws in ("cloud-vm", "container", "termux", "ci"):
            ok, msg = check(non_ws, allow_override=False)
            self.assertFalse(ok)
            self.assertIn("refused", msg)
            ok_override, _ = check(non_ws, allow_override=True)
            self.assertTrue(ok_override)


class SessionStartHookTests(unittest.TestCase):
    def test_real_repo_payload_under_4kb_in_both_schemas(self) -> None:
        build_out = SESSION_MOD["build_hook_output"]
        for env_name in ("workstation", "cloud-vm", "termux", "container", "ci"):
            legacy = build_out(
                REPO_ROOT,
                stdin_text=json.dumps({"hookEventName": "SessionStart"}),
                env_name=env_name,
                git_status="## chore/test...origin/main",
                write_marker=False,
            )
            legacy_bytes = len(json.dumps(legacy).encode("utf-8"))
            self.assertLess(legacy_bytes, 4096, f"Legacy payload {legacy_bytes}B >= 4096B for {env_name}")
            legacy_msg = legacy["injectSteps"][0]["systemMessage"]["systemMessage"]
            self.assertIn(f"Profile={env_name}", legacy_msg)
            self.assertNotIn("[BB-XXX]", legacy_msg)
            self.assertRegex(legacy_msg, r"\[BB-\d+\]")
            self.assertNotIn("github` MCP", legacy_msg)
            self.assertIn("gh", legacy_msg)

            modern = build_out(
                REPO_ROOT,
                stdin_text=json.dumps({"hook_event_name": "SessionStart"}),
                env_name=env_name,
                git_status="## chore/test...origin/main",
                write_marker=False,
            )
            modern_bytes = len(json.dumps(modern).encode("utf-8"))
            self.assertLess(modern_bytes, 4096, f"Modern payload {modern_bytes}B >= 4096B for {env_name}")
            self.assertEqual(modern["hookSpecificOutput"]["hookEventName"], "SessionStart")
            self.assertEqual(modern["hookSpecificOutput"]["additionalContext"], legacy_msg)

    def test_oversized_synthetic_memory_stays_under_4kb(self) -> None:
        build_out = SESSION_MOD["build_hook_output"]
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            mem = root / "memory"
            mem.mkdir()
            (mem / "PROJECT_STATE.md").write_text(
                "| **Current Version** | **`v2.5.1`** |\n"
                + "\n".join(
                    f"| **`SUB-{i:02d}`** | Comp | path | fn | port | PRODUCTION ({'X' * 80}) |"
                    for i in range(40)
                ),
                encoding="utf-8",
            )
            (mem / "MILESTONES.md").write_text(
                "\n".join(f"- [ ] **P{i}:** " + ("long milestone text " * 20) for i in range(25)),
                encoding="utf-8",
            )
            (mem / "BLACKBOX.md").write_text(
                "### [BB-999] 2026-12-16 10:00 (CET) - Summary " + ("W" * 300) + "\n"
                "- **Goal / Context:** " + ("G" * 500) + "\n",
                encoding="utf-8",
            )
            out = build_out(
                root,
                stdin_text=json.dumps({"hook_event_name": "SessionStart"}),
                env_name="cloud-vm",
                git_status="## branch\n" + "\n".join(f" M file_{i}.py" for i in range(30)),
                write_marker=False,
            )
            self.assertLess(len(json.dumps(out).encode("utf-8")), 4096)


class StopHookDualSchemaTests(unittest.TestCase):
    def test_stop_hook_modern_and_legacy_schemas(self) -> None:
        build_stop = STOP_MOD["build_stop_output"]
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            marker_dir = root / "test-results"
            reports_dir = marker_dir / "reports"
            reports_dir.mkdir(parents=True)
            marker = marker_dir / ".synapse-session-start"
            marker.write_text(str(time.time()), encoding="utf-8")

            # Missing report + dirty tree -> legacy continue, modern block + systemMessage
            legacy_dirty = build_stop(
                root,
                json.dumps({"terminationReason": "NO_TOOL_CALL", "executionNum": 1}),
                porcelain=" M README.md",
            )
            self.assertEqual(legacy_dirty["decision"], "continue")
            self.assertIn("SYNAPSE-LEXICON-GUARDRAIL", legacy_dirty["reason"])
            self.assertIn("SYNAPSE-REPORT-GUARDRAIL", legacy_dirty["reason"])

            modern_dirty = build_stop(
                root,
                json.dumps({"hook_event_name": "Stop", "stop_hook_active": False}),
                porcelain=" M README.md",
            )
            self.assertEqual(modern_dirty["decision"], "block")
            self.assertIn("SYNAPSE-REPORT-GUARDRAIL", modern_dirty["systemMessage"])

            # Loop guards prevent infinite continuation in both schemas
            self.assertEqual(
                build_stop(
                    root,
                    json.dumps({"hook_event_name": "Stop", "stop_hook_active": True}),
                    porcelain=" M README.md",
                ),
                {},
            )
            self.assertEqual(
                build_stop(
                    root,
                    json.dumps({"terminationReason": "NO_TOOL_CALL", "executionNum": 2}),
                    porcelain=" M README.md",
                ),
                {"decision": "stop"},
            )

            # Saved report + clean tree -> clean stop in both schemas
            report = reports_dir / "2026-12-16-1030-portable-governance.md"
            report.write_text("# Abschlussbericht\n", encoding="utf-8")
            now = time.time() + 2
            os.utime(report, (now, now))

            self.assertEqual(
                build_stop(
                    root,
                    json.dumps({"terminationReason": "NO_TOOL_CALL", "executionNum": 1}),
                    porcelain="",
                ),
                {"decision": "stop"},
            )
            self.assertEqual(
                build_stop(
                    root,
                    json.dumps({"hook_event_name": "Stop", "stop_hook_active": False}),
                    porcelain="",
                ),
                {},
            )


class CleanRoomAndShellWrapperTests(unittest.TestCase):
    def test_clean_room_absence_and_forbidden_pattern_detection(self) -> None:
        patterns = LEXICON_MOD["FORBIDDEN_PATTERNS"]
        audited_files = [
            REPO_ROOT / "playbooks" / "scripts" / "init-repo.py",
            REPO_ROOT / ".agents" / "hooks.json",
            SCRIPTS_DIR / "run-lexicon-hook.sh",
            SCRIPTS_DIR / "runtime_env.py",
            SCRIPTS_DIR / "session-start-lexicon.py",
            SCRIPTS_DIR / "stop-verify-git.py",
            SCRIPTS_DIR / "test_windows_guardrails.py",
        ]
        for fpath in audited_files:
            content = fpath.read_text(encoding="utf-8")
            for pat, label in patterns:
                self.assertIsNone(pat.search(content), f"Leak ({label}) in {fpath.name}")

        # Dynamically construct synthetic forbidden strings so test source stays clean-room
        samples = [
            "user.example" + "@" + "gm" + "ail.com",
            "/mnt/" + "In" + "sync/drive",
            "vault/" + "07-workstation" + "-recovery/tok",
            "~/.config/" + "ss" + "n/github_token",
        ]
        for sample in samples:
            self.assertTrue(
                any(pat.search(sample) for pat, _ in patterns),
                f"Expected FORBIDDEN_PATTERNS to reject sample: {sample}",
            )

    def test_shell_wrapper_structure_and_execution(self) -> None:
        wrapper = SCRIPTS_DIR / "run-lexicon-hook.sh"
        raw = wrapper.read_bytes()
        self.assertNotIn(b"\r\n", raw, "run-lexicon-hook.sh must use LF line endings")
        text = raw.decode("utf-8")
        for token in (
            "#!/usr/bin/env bash",
            ".agents/scripts/$TARGET_NAME",
            "scripts/$TARGET_NAME",
            "git rev-parse --show-toplevel",
            "python3 -B",
            "python -B",
            "printf '{}\\n'",
        ):
            self.assertIn(token, text)

        sh_bin = shutil.which("sh")
        if sh_bin is None and os.name == "nt":
            git_sh = Path("C:/Program Files/Git/bin/sh.exe")
            if git_sh.is_file():
                sh_bin = str(git_sh)
        if sh_bin is None:
            self.skipTest("POSIX sh not available on this host")
        probe = subprocess.run(
            [sh_bin, "-c", "exit 0"],
            capture_output=True,
            timeout=3,
            check=False,
        )
        if probe.returncode != 0:
            self.skipTest("POSIX sh blocked by host AppContainer sandbox")

        for cwd, rel in (
            (REPO_ROOT, ".agents/scripts/run-lexicon-hook.sh"),
            (REPO_ROOT / ".agents", "./scripts/run-lexicon-hook.sh"),
        ):
            res = subprocess.run(
                [sh_bin, rel, "stop"],
                cwd=cwd,
                input=json.dumps({"hook_event_name": "Stop", "stop_hook_active": True}),
                capture_output=True,
                text=True,
                timeout=5,
                check=False,
            )
            self.assertEqual(res.returncode, 0, res.stderr)
            self.assertEqual(json.loads(res.stdout), {})

        with tempfile.TemporaryDirectory() as empty_bin:
            res_nopy = subprocess.run(
                [sh_bin, str(wrapper), "start"],
                cwd=REPO_ROOT / ".agents",
                env={"PATH": empty_bin},
                input="{}",
                capture_output=True,
                text=True,
                timeout=5,
                check=False,
            )
            self.assertEqual(res_nopy.returncode, 0, res_nopy.stderr)
            self.assertEqual(json.loads(res_nopy.stdout), {})


if __name__ == "__main__":
    unittest.main()
