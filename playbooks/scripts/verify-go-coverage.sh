#!/usr/bin/env bash
# Enforce a passing `go test -race` and >= 90% statement coverage
# for every package in the root (cmd/synapse + internal/*), proto, core-gateway, and axon modules.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT"

FAILED=0
for mod in . proto apps/core-gateway agents/axon; do
  echo "=== Module: ${mod} ==="
  if ! pkgs="$(go list -C "$mod" ./...)"; then
    echo "::error::go list failed for ${mod}"
    exit 1
  fi
  if [ -z "${pkgs}" ]; then
    echo "::error::No Go packages found in ${mod}"
    exit 1
  fi
  tested=0
  while IFS= read -r pkg; do
    [ -n "${pkg}" ] || continue
    case "${pkg}" in
      */node_modules/* | */node_modules)
        echo "Skipping vendored node_modules package: ${pkg}"
        continue
        ;;
    esac
    tested=$((tested + 1))
    set +e
    out="$(go test -C "$mod" -race -cover "${pkg}" 2>&1)"
    status=$?
    set -e
    printf '%s\n' "${out}"
    if [ "${status}" -ne 0 ]; then
      echo "::error::go test failed for ${pkg}"
      FAILED=1
    fi
    # Avoid `grep | head` under pipefail (SIGPIPE makes a successful match look failed).
    # Match specifically Go's `coverage: NN.N% of statements` report token, never arbitrary log percentages.
    cov="$(printf '%s\n' "${out}" | grep -oE 'coverage:[[:space:]]*[0-9]+\.[0-9]+% of statements' | grep -oE '[0-9]+\.[0-9]+' | awk '{ last = $0 } END { if (NR > 0) print last }' || true)"
    if [ -z "${cov}" ]; then
      echo "::error::Missing coverage output for ${pkg}"
      FAILED=1
      continue
    fi
    if ! awk -v c="${cov}" -v p="${pkg}" 'BEGIN { if (c + 0.0 < 90.0) { printf "::error::Package %s coverage %.1f%% is below 90.0%%\n", p, c; exit 1 } }'; then
      FAILED=1
    fi
  done <<< "${pkgs}"
  if [ "${tested}" -eq 0 ]; then
    echo "::error::No first-party Go packages found in ${mod}"
    exit 1
  fi
done

exit "${FAILED}"
