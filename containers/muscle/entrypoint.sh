#!/usr/bin/env bash
set -euo pipefail

CONFIG_DIR="${AXON_CONFIG_DIR:-/etc/axon}"
WORKSPACE_DIR="${AXON_WORKSPACE_DIR:-/opt/axon/workspaces}"
CORE_HTTP_URL="${SYNAPSE_CORE_HTTP_URL:-http://synapse-core:8081}"
CORE_TUNNEL_ADDR="${SYNAPSE_CORE_TUNNEL_ADDR:-}"
NODE_ID="${AXON_NODE_ID:-local-muscle}"
TIER="${AXON_TIER:-TIER_1_UNLEASHED}"
AXON_BIN="${AXON_BIN_PATH:-/usr/local/bin/axon}"

mkdir -p "$CONFIG_DIR" "$WORKSPACE_DIR"

echo "[synapse-muscle] Waiting for Synapse Core Enrollment Server at ${CORE_HTTP_URL}/healthz..."
for _ in $(seq 1 40); do
  if curl -fsS "${CORE_HTTP_URL}/healthz" >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

has_identity_files() {
  local f
  for f in config.json node.crt node.key ca.crt; do
    if [ ! -f "${CONFIG_DIR}/${f}" ] || [ -L "${CONFIG_DIR}/${f}" ] || [ ! -s "${CONFIG_DIR}/${f}" ]; then
      return 1
    fi
  done
  return 0
}

if ! has_identity_files; then
  JOIN_TOKEN="${SYNAPSE_JOIN_TOKEN:-}"
  if [ -z "$JOIN_TOKEN" ] && [ -n "${SYNAPSE_INTERNAL_TOKEN:-}" ] && [ -n "${SYNAPSE_CORE_CONTROL_URL:-}" ]; then
    TOKEN_JSON="$(curl -fsS -X POST "${SYNAPSE_CORE_CONTROL_URL}/api/v1/tokens" \
      -H "Authorization: Bearer ${SYNAPSE_INTERNAL_TOKEN}" \
      -H "Content-Type: application/json" \
      -d "{\"tier\":\"${TIER}\"}" || true)"
    JOIN_TOKEN="$(printf '%s' "$TOKEN_JSON" | sed -n 's/.*"token"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"
  fi

  if [ -z "$JOIN_TOKEN" ]; then
    echo "[synapse-muscle] ERROR: SYNAPSE_JOIN_TOKEN is required to enroll node '${NODE_ID}' (mint a one-time join token in Core WebUI)." >&2
    exit 1
  fi

  echo "[synapse-muscle] Bootstrapping mTLS identity for node '${NODE_ID}' (${TIER})..."
  GW_ARGS=()
  if [ -n "$CORE_TUNNEL_ADDR" ]; then
    GW_ARGS=(--gateway "$CORE_TUNNEL_ADDR")
  fi

  SYNAPSE_JOIN_TOKEN="$JOIN_TOKEN" "$AXON_BIN" join \
    --config-dir "$CONFIG_DIR" \
    --core "$CORE_HTTP_URL" \
    --node-id "$NODE_ID" \
    --tier "$TIER" \
    --workspace-root "$WORKSPACE_DIR" \
    "${GW_ARGS[@]}"
fi

echo "[synapse-muscle] Starting Axon mTLS + Yamux Reverse Tunnel (node=${NODE_ID})..."
exec "$AXON_BIN" run --config-dir "$CONFIG_DIR"
