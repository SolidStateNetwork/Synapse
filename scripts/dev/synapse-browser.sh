#!/usr/bin/env bash
# Template for ~/bin/synapse-browser on Termux (aarch64 Android).
# Serializes cross-repository headless browser runs via a global workstation flock
# ($HOME/.cache/termux-proot-browser.lock) and executes Playwright E2E suites strictly
# inside proot-distro Ubuntu (/root/synapse-browser) using slim ARM64 Chromium.
set -euo pipefail

TERMUX_REPO="${SYNAPSE_REPO_DIR:-$HOME/projects/Synapse}"
TERMUX_SHOTS="${SYNAPSE_TERMUX_SHOTS_DIR:-$HOME/synapse-shots}"
UBUNTU_CLONE="/root/synapse-browser"

if [ ! -d "$TERMUX_REPO/.git" ]; then
  echo "[synapse-browser] ERROR: Synapse git repository not found at $TERMUX_REPO" >&2
  exit 1
fi

if [ -n "$(git -C "$TERMUX_REPO" status --porcelain)" ]; then
  echo "[synapse-browser] WARNING: Working tree in $TERMUX_REPO is dirty; only committed HEAD state will be tested!" >&2
fi

HEAD_SHA="$(git -C "$TERMUX_REPO" rev-parse HEAD)"
BRANCH_NAME="$(git -C "$TERMUX_REPO" symbolic-ref --quiet --short HEAD 2>/dev/null || printf 'detached-head')"

mkdir -p "$TERMUX_SHOTS"

LOCK_FILE="${TERMUX_BROWSER_LOCK:-$HOME/.cache/termux-proot-browser.lock}"
LOCK_TIMEOUT="${TERMUX_BROWSER_LOCK_TIMEOUT:-900}"
mkdir -p "$(dirname "$LOCK_FILE")"

if ! flock -n "$LOCK_FILE" true 2>/dev/null; then
  echo "[browser-lock] Global browser lock ($LOCK_FILE) is active; waiting up to ${LOCK_TIMEOUT}s..." >&2
fi

exec flock -w "$LOCK_TIMEOUT" -E 75 -o "$LOCK_FILE" \
  proot-distro login ubuntu --bind "$HOME:/termux-home" -- env \
    HOME=/root \
    TMPDIR=/tmp \
    PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
    TERMUX_REPO="$TERMUX_REPO" \
    TERMUX_SHOTS="$TERMUX_SHOTS" \
    UBUNTU_CLONE="$UBUNTU_CLONE" \
    HEAD_SHA="$HEAD_SHA" \
    BRANCH_NAME="$BRANCH_NAME" \
    PROOT_BROWSER=1 \
    SYNAPSE_IN_PROOT_UBUNTU=1 \
    SYNAPSE_CHROMIUM_NO_SANDBOX=1 \
    SYNAPSE_E2E_PORT="${SYNAPSE_E2E_PORT:-${E2E_PORT:-3100}}" \
    bash -lc '
      set -euo pipefail
      unset CI
      export PROOT_BROWSER=1

      echo "[synapse-browser] Syncing Ubuntu clone to committed HEAD $HEAD_SHA (branch: $BRANCH_NAME) ..."
      git config --global --add safe.directory "$TERMUX_REPO" 2>/dev/null || true
      git config --global --add safe.directory "$TERMUX_REPO/.git" 2>/dev/null || true
      git config --global --add safe.directory "$UBUNTU_CLONE" 2>/dev/null || true

      if [ ! -d "$UBUNTU_CLONE/.git" ]; then
        echo "[synapse-browser] Creating initial clone at $UBUNTU_CLONE ..."
        git clone --no-hardlinks "$TERMUX_REPO" "$UBUNTU_CLONE"
      fi

      BUILD_STAMP="$UBUNTU_CLONE/.git/synapse-core-web-build.sha256"
      PREV_BUILD_HASH=""
      if [ -f "$BUILD_STAMP" ]; then
        PREV_BUILD_HASH="$(cat "$BUILD_STAMP")"
      fi

      branch="$BRANCH_NAME"
      git -C "$UBUNTU_CLONE" fetch --prune "$TERMUX_REPO" "+refs/heads/*:refs/remotes/termux/*"
      git -C "$UBUNTU_CLONE" fetch "$TERMUX_REPO" "$HEAD_SHA"
      git -C "$UBUNTU_CLONE" checkout -f -B "$branch" FETCH_HEAD

      CUR_BUILD_HASH="$(git -C "$UBUNTU_CLONE" rev-parse HEAD:apps/core-web/src HEAD:apps/core-web/package.json HEAD:apps/core-web/next.config.ts | sha256sum | awk "{print \$1}")"
      if [ "$CUR_BUILD_HASH" = "$PREV_BUILD_HASH" ] && [ -f "$UBUNTU_CLONE/apps/core-web/.next/standalone/server.js" ]; then
        git -C "$UBUNTU_CLONE" clean -fdx -e apps/core-web/node_modules -e apps/core-web/.next -e ui/node_modules -e test-results
      else
        git -C "$UBUNTU_CLONE" clean -fdx -e apps/core-web/node_modules -e ui/node_modules -e test-results
      fi

      PKG_LOCK_FILE="$UBUNTU_CLONE/apps/core-web/package-lock.json"
      STAMP_FILE="$UBUNTU_CLONE/.git/synapse-core-web-lock.sha256"
      LOCK_HASH="$(sha256sum "$PKG_LOCK_FILE" | awk "{print \$1}")"
      PREV_HASH=""
      if [ -f "$STAMP_FILE" ]; then
        PREV_HASH="$(cat "$STAMP_FILE")"
      fi

      cd "$UBUNTU_CLONE/apps/core-web"
      if [ "$LOCK_HASH" != "$PREV_HASH" ] || [ ! -d "node_modules" ]; then
        echo "[synapse-browser] package-lock.json hash changed ($LOCK_HASH); running npm ci ..."
        npm ci
        npx playwright install chromium
        printf "%s\n" "$LOCK_HASH" > "$STAMP_FILE"
      else
        echo "[synapse-browser] package-lock.json unchanged ($LOCK_HASH); skipping npm ci."
      fi

      MODE="${1:-e2e}"
      NEED_NEXT_BUILD=1
      case "$MODE" in
        node|bash|sh|python3|--)
          NEED_NEXT_BUILD=0
          ;;
      esac

      if [ "$NEED_NEXT_BUILD" -eq 1 ]; then
        if [ ! -f ".next/standalone/server.js" ] || [ "$CUR_BUILD_HASH" != "$PREV_BUILD_HASH" ]; then
          echo "[synapse-browser] Building production Next.js standalone bundle for HEAD $HEAD_SHA ..."
          rm -rf .next
          RAYON_NUM_THREADS=2 UV_THREADPOOL_SIZE=2 NODE_OPTIONS="--max-old-space-size=1536" NEXT_TELEMETRY_DISABLED=1 npm run build
          printf "%s\n" "$CUR_BUILD_HASH" > "$BUILD_STAMP"
        fi
        rm -rf "$UBUNTU_CLONE/test-results/shots"
        mkdir -p "$UBUNTU_CLONE/test-results/shots"
      fi

      set +e
      if [ "$MODE" = "smoke" ]; then
        shift
        npx playwright test tests/e2e/smoke.spec.ts "$@"
        PW_EXIT=$?
      elif [ "$MODE" = "e2e" ]; then
        shift
        npx playwright test "$@"
        PW_EXIT=$?
      elif [ "$MODE" = "--" ]; then
        shift
        "$@"
        PW_EXIT=$?
      elif [ "${MODE#-}" = "$MODE" ] && command -v "$MODE" >/dev/null 2>&1; then
        "$@"
        PW_EXIT=$?
      else
        npx playwright test "$@"
        PW_EXIT=$?
      fi
      set -e

      if [ "$NEED_NEXT_BUILD" -eq 1 ] && [ -d "$UBUNTU_CLONE/test-results/shots" ]; then
        cp -a "$UBUNTU_CLONE/test-results/shots/." "$TERMUX_SHOTS/" 2>/dev/null || true
      fi
      exit "$PW_EXIT"
    ' synapse-browser "$@"
