#!/usr/bin/env bash
# =============================================================================
# run-lexicon-hook.sh — Portable POSIX/Bash Wrapper for Synapse Lifecycle Hooks
# =============================================================================
# Resolves the repository root whether invoked from the repo root, `.agents/`,
# or a subdirectory; prefers `python3 -B` then `python -B`; and emits `{}` with
# exit 0 if no working Python interpreter is available.

set -eu

MODE="${1:-}"
case "$MODE" in
  start|session-start)
    TARGET_NAME="session-start-lexicon.py"
    ;;
  stop)
    TARGET_NAME="stop-verify-git.py"
    ;;
  *)
    printf '{}\n'
    exit 0
    ;;
esac

SCRIPT_PATH=""
if [ -f ".agents/scripts/$TARGET_NAME" ]; then
  SCRIPT_PATH=".agents/scripts/$TARGET_NAME"
elif [ -f "scripts/$TARGET_NAME" ]; then
  SCRIPT_PATH="scripts/$TARGET_NAME"
else
  case "$0" in
    */*) SELF_REL="${0%/*}" ;;
    *) SELF_REL="." ;;
  esac
  SELF_DIR="$(CDPATH='' cd -- "$SELF_REL" 2>/dev/null && pwd)" || SELF_DIR=""
  if [ -n "$SELF_DIR" ] && [ -f "$SELF_DIR/$TARGET_NAME" ]; then
    SCRIPT_PATH="$SELF_DIR/$TARGET_NAME"
  elif command -v git >/dev/null 2>&1; then
    GIT_ROOT="$(git rev-parse --show-toplevel </dev/null 2>/dev/null)" || GIT_ROOT=""
    if [ -n "$GIT_ROOT" ] && [ -f "$GIT_ROOT/.agents/scripts/$TARGET_NAME" ]; then
      SCRIPT_PATH="$GIT_ROOT/.agents/scripts/$TARGET_NAME"
    fi
  fi
fi

if [ -z "$SCRIPT_PATH" ] || [ ! -f "$SCRIPT_PATH" ]; then
  printf '{}\n'
  exit 0
fi

PYTHON_BIN=""
if command -v python3 >/dev/null 2>&1 && python3 -B -c "import sys" </dev/null >/dev/null 2>&1; then
  PYTHON_BIN="python3"
elif command -v python >/dev/null 2>&1 && python -B -c "import sys" </dev/null >/dev/null 2>&1; then
  PYTHON_BIN="python"
fi

if [ -z "$PYTHON_BIN" ]; then
  printf '{}\n'
  exit 0
fi

exec "$PYTHON_BIN" -B "$SCRIPT_PATH"
