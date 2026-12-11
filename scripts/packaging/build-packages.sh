#!/usr/bin/env bash
# =============================================================================
# scripts/packaging/build-packages.sh
# Builds zero-dependency static linux/amd64 and linux/arm64 Synapse binaries
# and packages .deb and .rpm artifacts into dist/packages/ via pinned nfpm.
# =============================================================================
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

NFPM_MODULE_VERSION="v2.49.1"
NFPM_PKG="github.com/goreleaser/nfpm/v2/cmd/nfpm@${NFPM_MODULE_VERSION}"

RAW_CORE_VER="$(sed -n 's/^[[:space:]]*CoreVersion[[:space:]]*=[[:space:]]*"v\{0,1\}\([^"]*\)".*/\1/p' internal/api/server.go | head -n 1)"
if [ -z "$RAW_CORE_VER" ]; then
  echo "ERROR: unable to extract CoreVersion from internal/api/server.go" >&2
  exit 1
fi

SHORT_SHA="$(git rev-parse --short=7 HEAD 2>/dev/null || echo "unknown")"
EXACT_TAG="$(git describe --tags --exact-match HEAD 2>/dev/null || true)"

if [ -n "${PACKAGE_VERSION:-}" ]; then
  PKG_VER="$PACKAGE_VERSION"
elif [ "$EXACT_TAG" = "v${RAW_CORE_VER}" ]; then
  PKG_VER="$RAW_CORE_VER"
else
  PKG_VER="${RAW_CORE_VER}~dev+${SHORT_SHA}"
fi

OUT_DIR="${OUT_DIR:-${ROOT_DIR}/dist/packages}"
STAGE_DIR="${ROOT_DIR}/dist/packages/.stage"
trap 'rm -rf "$STAGE_DIR"' EXIT

mkdir -p "$OUT_DIR" "$STAGE_DIR"

ARCH_LIST="${ARCHS:-amd64 arm64}"
for arch in $ARCH_LIST; do
  case "$arch" in
    amd64|arm64) ;;
    *)
      echo "ERROR: unsupported architecture '$arch' (expected amd64 or arm64)" >&2
      exit 1
      ;;
  esac

  BIN_OUT="${STAGE_DIR}/synapse"
  rm -f "$BIN_OUT"
  echo "[packaging] building static synapse binary (linux/${arch}, version=v${RAW_CORE_VER}, commit=${SHORT_SHA})..."
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
    go build -trimpath -ldflags="-s -w -X main.version=v${RAW_CORE_VER} -X main.commit=${SHORT_SHA}" \
    -o "$BIN_OUT" ./cmd/synapse

  for packager in deb rpm; do
    echo "[packaging] building ${packager} (${arch}, version=${PKG_VER}) via ${NFPM_PKG}..."
    VERSION="$PKG_VER" ARCH="$arch" GOWORK=off \
      go run "$NFPM_PKG" package \
      --config "${ROOT_DIR}/packaging/nfpm.yaml" \
      --packager "$packager" \
      --target "$OUT_DIR"
  done
done

echo "[packaging] artifacts written to ${OUT_DIR}:"
ls -lh "$OUT_DIR"
