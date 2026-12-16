#!/usr/bin/env python3
"""TDD regression tests for Go coverage percentage parsing in playbooks/scripts/verify-go-coverage.sh."""
from __future__ import annotations

import os
import shutil
import stat
import subprocess
import tempfile
import unittest
from pathlib import Path

SCRIPTS_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPTS_DIR.parents[1]
VERIFY_SCRIPT = REPO_ROOT / "playbooks" / "scripts" / "verify-go-coverage.sh"


def _find_bash() -> str | None:
    candidates: list[str] = []
    if os.name == "nt":
        for git_bash in (
            Path("C:/Program Files/Git/bin/bash.exe"),
            Path("C:/Program Files/Git/usr/bin/bash.exe"),
        ):
            if git_bash.is_file():
                candidates.append(str(git_bash))
    found = shutil.which("bash")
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


class VerifyGoCoverageParserTests(unittest.TestCase):
    def _run_verify_with_stub_go(self, go_test_body: str) -> subprocess.CompletedProcess[str]:
        bash = _find_bash()
        if bash is None:
            self.skipTest("POSIX bash runtime not available")

        with tempfile.TemporaryDirectory() as tmp:
            bin_dir = Path(tmp) / "bin"
            bin_dir.mkdir(parents=True, exist_ok=True)
            go_stub = bin_dir / "go"
            script_text = (
                "#!/usr/bin/env bash\n"
                "set -euo pipefail\n"
                'if [ "${1:-}" = "list" ]; then\n'
                '  mod="${3:-.}"\n'
                '  case "${mod}" in\n'
                '    .) echo "github.com/SolidStateNetwork/Synapse/internal/gateway/hub" ;;\n'
                '    proto) echo "github.com/SolidStateNetwork/Synapse/proto" ;;\n'
                '    apps/core-gateway) echo "github.com/SolidStateNetwork/Synapse/apps/core-gateway" ;;\n'
                '    agents/axon) echo "github.com/SolidStateNetwork/Synapse/agents/axon/internal/guard" ;;\n'
                "  esac\n"
                "  exit 0\n"
                "fi\n"
                'pkg="${*: -1}"\n'
                + go_test_body
                + "\n"
            )
            go_stub.write_bytes(script_text.encode("utf-8"))
            go_stub.chmod(go_stub.stat().st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)

            script_posix = _to_posix_path(VERIFY_SCRIPT)
            bin_posix = _to_posix_path(bin_dir)
            return subprocess.run(
                [bash, "-c", f'export PATH="{bin_posix}:$PATH"; bash "{script_posix}"'],
                cwd=str(REPO_ROOT),
                capture_output=True,
                text=True,
                timeout=20,
                check=False,
            )

    def test_failing_package_with_cpu_percent_log_parses_real_coverage_and_fails_nonzero(self) -> None:
        proc = self._run_verify_with_stub_go(
            'if [ "${pkg}" = "github.com/SolidStateNetwork/Synapse/internal/gateway/hub" ]; then\n'
            '  echo "2026/12/16 09:05:10 [core-gateway:DEBUG] [telemetry] node=node-a Heartbeat CPU=22.0% RAM=45.0% DSK=0.0% PTY=0 (0ms)"\n'
            '  echo "--- FAIL: TestHubServeMTLSLiveSessionReplacementAndVaultTargetSync (0.62s)"\n'
            '  echo "    testing.go:1619: TempDir RemoveAll cleanup: directory not empty"\n'
            '  echo "FAIL"\n'
            '  echo "coverage: 91.3% of statements"\n'
            '  echo "FAIL\tgithub.com/SolidStateNetwork/Synapse/internal/gateway/hub\t0.695s"\n'
            "  exit 1\n"
            "fi\n"
            'printf "ok  \\t%s\\t0.100s\\tcoverage: 95.0%% of statements\\n" "${pkg}"\n'
        )
        combined = proc.stdout + proc.stderr
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn(
            "::error::go test failed for github.com/SolidStateNetwork/Synapse/internal/gateway/hub",
            combined,
        )
        self.assertNotIn("22.0% is below 90.0%", combined)
        self.assertNotIn("is below 90.0%", combined)

    def test_passing_package_with_low_percent_in_logs_passes_above_90(self) -> None:
        proc = self._run_verify_with_stub_go(
            'echo "[core-gateway:DEBUG] Heartbeat CPU=22.0% RAM=12.5%"\n'
            'printf "ok  \\t%s\\t0.100s\\tcoverage: 91.3%% of statements\\n" "${pkg}"\n'
        )
        combined = proc.stdout + proc.stderr
        self.assertEqual(proc.returncode, 0, msg=combined)
        self.assertNotIn("::error::", combined)

    def test_low_coverage_not_masked_by_high_percent_in_logs(self) -> None:
        proc = self._run_verify_with_stub_go(
            'if [ "${pkg}" = "github.com/SolidStateNetwork/Synapse/internal/gateway/hub" ]; then\n'
            '  echo "[core-gateway:DEBUG] Heartbeat CPU=99.5% RAM=98.0%"\n'
            '  printf "ok  \\t%s\\t0.100s\\tcoverage: 84.5%% of statements\\n" "${pkg}"\n'
            "  exit 0\n"
            "fi\n"
            'printf "ok  \\t%s\\t0.100s\\tcoverage: 95.0%% of statements\\n" "${pkg}"\n'
        )
        combined = proc.stdout + proc.stderr
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn(
            "::error::Package github.com/SolidStateNetwork/Synapse/internal/gateway/hub coverage 84.5% is below 90.0%",
            combined,
        )

    def test_missing_coverage_token_fails_even_when_logs_contain_percentages(self) -> None:
        proc = self._run_verify_with_stub_go(
            'if [ "${pkg}" = "github.com/SolidStateNetwork/Synapse/proto" ]; then\n'
            '  echo "progress 99.9%"\n'
            '  printf "ok  \\t%s\\t0.100s\\tcoverage: [no statements]\\n" "${pkg}"\n'
            "  exit 0\n"
            "fi\n"
            'printf "ok  \\t%s\\t0.100s\\tcoverage: 95.0%% of statements\\n" "${pkg}"\n'
        )
        combined = proc.stdout + proc.stderr
        self.assertNotEqual(proc.returncode, 0)
        self.assertIn("::error::Missing coverage output for github.com/SolidStateNetwork/Synapse/proto", combined)


if __name__ == "__main__":
    unittest.main()
