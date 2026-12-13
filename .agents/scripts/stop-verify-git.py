#!/usr/bin/env python3
import json
import os
import subprocess
import sys


def report_missing_since_session_start(repo_root: str) -> bool:
    """True when the SessionStart marker exists and no report was saved after it."""
    try:
        marker = os.path.join(repo_root, "test-results", ".synapse-session-start")
        if not os.path.isfile(marker):
            return False
        started = os.path.getmtime(marker)
        reports = os.path.join(repo_root, "test-results", "reports")
        if not os.path.isdir(reports):
            return True
        for name in os.listdir(reports):
            path = os.path.join(reports, name)
            if name.endswith(".md") and os.path.isfile(path) and os.path.getmtime(path) >= started:
                return False
        return True
    except Exception:
        return False


def main() -> None:
    try:
        payload = json.loads(sys.stdin.read() or "{}")
    except Exception:
        payload = {}

    termination_reason = payload.get("terminationReason", "")
    execution_num = payload.get("executionNum", 1)

    if termination_reason != "NO_TOOL_CALL" or execution_num > 1:
        print(json.dumps({"decision": "stop"}))
        return

    repo_root = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
    try:
        porcelain = subprocess.check_output(
            ["git", "-C", repo_root, "status", "--porcelain"],
            stdin=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            text=True,
            timeout=2,
        ).strip()
    except Exception:
        porcelain = ""

    reasons = []
    if porcelain:
        reasons.append(
            "[SYNAPSE-LEXICON-GUARDRAIL]: Uncommitted changes detected in the working tree:\n"
            f"{porcelain}\n"
            "Please ensure memory/BLACKBOX.md, memory/PROJECT_STATE.md, and memory/MILESTONES.md "
            "are updated in English, run `python playbooks/scripts/verify-lexicon-completeness.py` "
            "and `python .agents/scripts/render-agent-files.py --check`, and commit on a feature branch "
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

    if reasons:
        print(json.dumps({"decision": "continue", "reason": "\n\n".join(reasons)}))
    else:
        print(json.dumps({"decision": "stop"}))


if __name__ == "__main__":
    main()
