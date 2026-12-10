#!/usr/bin/env sh
set -eu

CORE_URL="${SYNAPSE_CORE_URL:-http://127.0.0.1:8081}"
TOKEN="${SYNAPSE_JOIN_TOKEN:-}"
TIER="TIER_2_WORKSPACE_JAIL"
NODE_ID=""
DEBUG_FLAG=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --core)
      CORE_URL="$2"
      shift 2
      ;;
    --token)
      TOKEN="$2"
      shift 2
      ;;
    --tier)
      TIER="$2"
      shift 2
      ;;
    --node-id|--node)
      NODE_ID="$2"
      shift 2
      ;;
    --debug|-d)
      DEBUG_FLAG="--debug"
      shift
      ;;
    *)
      if [ -z "$TOKEN" ]; then
        TOKEN="$1"
      elif [ "$TIER" = "TIER_2_WORKSPACE_JAIL" ] && ( [ "$1" = "TIER_1_UNLEASHED" ] || [ "$1" = "TIER_2_WORKSPACE_JAIL" ] || [ "$1" = "TIER_3_SUPERVISED" ] ); then
        TIER="$1"
      elif [ -z "$NODE_ID" ]; then
        NODE_ID="$1"
      fi
      shift
      ;;
  esac
done

if [ -z "$TOKEN" ]; then
  echo "Usage:" >&2
  echo "  1. Download and inspect/verify the installer script (prefer SHA256SUMS.txt from GitHub Releases):" >&2
  echo "     curl -fsSL https://<CORE_DOMAIN>/install.sh -o install-axon.sh" >&2
  echo "  2. Run with SYNAPSE_JOIN_TOKEN in the environment so the token stays out of the process list:" >&2
  echo "     sudo SYNAPSE_JOIN_TOKEN=<JOIN_TOKEN> sh install-axon.sh --core https://<CORE_DOMAIN> --tier TIER_2_WORKSPACE_JAIL [NODE_ID]" >&2
  exit 1
fi

require_secure_url() {
  target_url="$1"
  case "$target_url" in
    https://?*)
      return 0
      ;;
    http://?*)
      url_rest="${target_url#http://}"
      url_hostport="${url_rest%%/*}"
      case "$url_hostport" in
        127.0.0.1|127.0.0.1:*|localhost|localhost:*|"[::1]"|"[::1]:"*)
          return 0
          ;;
      esac
      if [ "${SYNAPSE_ALLOW_INSECURE_HTTP:-0}" = "1" ]; then
        echo "[synapse] WARNING: Allowing plain-HTTP Core URL (${target_url}) because SYNAPSE_ALLOW_INSECURE_HTTP=1 is set. Use only on isolated LAN/lab networks!" >&2
        return 0
      fi
      echo "[synapse] ERROR: Refusing insecure plain-HTTP Core URL (${target_url}). Terminate HTTPS in front of Core Gateway or set SYNAPSE_ALLOW_INSECURE_HTTP=1 for isolated LAN/lab testing only." >&2
      exit 1
      ;;
    *)
      echo "[synapse] ERROR: Unsupported Core URL scheme in '${target_url}' (expected https://)." >&2
      exit 1
      ;;
  esac
}

require_secure_url "$CORE_URL"

ARCH_RAW="$(uname -m)"
case "$ARCH_RAW" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *)
    echo "[synapse] ERROR: Unsupported CPU architecture '${ARCH_RAW}' (supported: amd64, arm64)." >&2
    exit 1
    ;;
esac

INSTALL_DIR="/usr/local/bin"
CONFIG_DIR="/etc/axon"
WORKSPACE_DIR="/opt/axon/workspaces"

if [ "$(id -u)" -ne 0 ] || [ ! -w "/usr/local" ]; then
  INSTALL_DIR="${HOME:-/tmp}/.local/bin"
  CONFIG_DIR="${HOME:-/tmp}/.config/axon"
  WORKSPACE_DIR="${HOME:-/tmp}/.local/share/axon/workspaces"
fi

mkdir -p "$INSTALL_DIR" "$CONFIG_DIR" "$WORKSPACE_DIR"

download_url() {
  SRC_URL="$1"
  DEST_FILE="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 2 --connect-timeout 10 "$SRC_URL" -o "$DEST_FILE" 2>/dev/null
    return $?
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$DEST_FILE" --timeout=10 "$SRC_URL" 2>/dev/null
    return $?
  else
    echo "[synapse] ERROR: Neither curl nor wget is installed." >&2
    return 1
  fi
}

fetch_text() {
  SRC_URL="$1"
  FETCHED_OUT=""
  if command -v curl >/dev/null 2>&1; then
    if ! FETCHED_OUT="$(curl -fsSL --connect-timeout 10 "$SRC_URL" 2>/dev/null)"; then
      return 1
    fi
  elif command -v wget >/dev/null 2>&1; then
    if ! FETCHED_OUT="$(wget -qO- --timeout=10 "$SRC_URL" 2>/dev/null)"; then
      return 1
    fi
  else
    echo "[synapse] ERROR: Neither curl nor wget is installed." >&2
    return 1
  fi
  if [ -z "$FETCHED_OUT" ]; then
    return 1
  fi
  printf '%s\n' "$FETCHED_OUT"
}

verify_sha256() {
  FILE_PATH="$1"
  EXPECTED_RAW="$2"
  EXPECTED="$(printf '%s' "$EXPECTED_RAW" | awk '{print $1}' | tr '[:upper:]' '[:lower:]' | tr -d '[:space:]')"
  if [ "${#EXPECTED}" -ne 64 ]; then
    echo "[synapse] ERROR: Missing or invalid expected SHA-256 checksum (must be exactly 64 hex characters)." >&2
    rm -f "$FILE_PATH"
    exit 1
  fi
  case "$EXPECTED" in
    *[!0-9a-f]*)
      echo "[synapse] ERROR: Expected SHA-256 checksum contains non-hexadecimal characters." >&2
      rm -f "$FILE_PATH"
      exit 1
      ;;
  esac

  ACTUAL=""
  if command -v sha256sum >/dev/null 2>&1; then
    ACTUAL="$(sha256sum "$FILE_PATH" | awk '{print $1}' | tr '[:upper:]' '[:lower:]')"
  elif command -v shasum >/dev/null 2>&1; then
    ACTUAL="$(shasum -a 256 "$FILE_PATH" | awk '{print $1}' | tr '[:upper:]' '[:lower:]')"
  elif command -v openssl >/dev/null 2>&1; then
    ACTUAL="$(openssl dgst -sha256 "$FILE_PATH" | awk '{print $NF}' | tr '[:upper:]' '[:lower:]')"
  else
    echo "[synapse] ERROR: Cannot verify SHA-256 checksum (none of sha256sum, shasum, or openssl is installed)." >&2
    rm -f "$FILE_PATH"
    exit 1
  fi

  if [ -z "$ACTUAL" ] || [ "$ACTUAL" != "$EXPECTED" ]; then
    echo "[synapse] ERROR: SHA-256 checksum mismatch! Expected ${EXPECTED}, got ${ACTUAL:-<empty>}." >&2
    rm -f "$FILE_PATH"
    exit 1
  fi
  echo "[synapse] ✔ SHA-256 binary integrity verified (${ACTUAL})"
}

verify_signature() {
  # TODO(P2): verify a detached signature (cosign or minisign) before chmod/mv
  echo "[synapse] INFO: release signature verification is not available yet (planned, decision E17)"
  return 0
}

echo "[synapse] 1/3 Downloading static Axon Muscle binary (linux/${ARCH})..."
TMP_BIN="$INSTALL_DIR/axon.tmp.$$"
CORE_BASE="${CORE_URL%/}"
BIN_NAME="axon-linux-${ARCH}"
EXPECTED_SHA=""

if EXPECTED_SHA="$(fetch_text "${CORE_BASE}/dl/${BIN_NAME}?sha256=1")" && download_url "${CORE_BASE}/dl/${BIN_NAME}" "$TMP_BIN"; then
  verify_sha256 "$TMP_BIN" "$EXPECTED_SHA"
else
  rm -f "$TMP_BIN"
  GH_RELEASE_BASE="https://github.com/SolidStateNetwork/Synapse/releases/latest/download"
  if [ -n "${SYNAPSE_AXON_VERSION:-}" ]; then
    case "${SYNAPSE_AXON_VERSION}" in
      */*|*".."*)
        echo "[synapse] ERROR: Invalid SYNAPSE_AXON_VERSION '${SYNAPSE_AXON_VERSION}'." >&2
        exit 1
        ;;
    esac
    GH_RELEASE_BASE="https://github.com/SolidStateNetwork/Synapse/releases/download/${SYNAPSE_AXON_VERSION}"
  fi
  echo "[synapse] Core binary endpoint unavailable; falling back to verified GitHub Release (${GH_RELEASE_BASE}/${BIN_NAME})..."
  if ! SUMS_TEXT="$(fetch_text "${GH_RELEASE_BASE}/SHA256SUMS.txt")"; then
    echo "[synapse] ERROR: Failed to download ${GH_RELEASE_BASE}/SHA256SUMS.txt for fail-closed verification." >&2
    exit 1
  fi
  EXPECTED_SHA="$(printf '%s\n' "$SUMS_TEXT" | awk -v target="$BIN_NAME" 'NF >= 2 && $2 == target { print $1; exit }')"
  if [ -z "$EXPECTED_SHA" ]; then
    echo "[synapse] ERROR: Entry for '${BIN_NAME}' not found in SHA256SUMS.txt." >&2
    exit 1
  fi
  if ! download_url "${GH_RELEASE_BASE}/${BIN_NAME}" "$TMP_BIN"; then
    echo "[synapse] ERROR: Failed to download ${GH_RELEASE_BASE}/${BIN_NAME}." >&2
    rm -f "$TMP_BIN"
    exit 1
  fi
  verify_sha256 "$TMP_BIN" "$EXPECTED_SHA"
fi

verify_signature
chmod 0755 "$TMP_BIN"
mv -f "$TMP_BIN" "$INSTALL_DIR/axon"

echo "[synapse] 2/3 Authenticating with One-Time Token & bootstrapping mTLS 1.3 CSR with Core (${CORE_URL})..."
set -- join --core "$CORE_URL" --tier "$TIER" --config-dir "$CONFIG_DIR" --workspace-root "$WORKSPACE_DIR"
if [ -n "$DEBUG_FLAG" ]; then
  set -- "$@" "$DEBUG_FLAG"
fi
if [ -n "$NODE_ID" ]; then
  set -- "$@" --node-id "$NODE_ID"
fi
SYNAPSE_JOIN_TOKEN="$TOKEN" "$INSTALL_DIR/axon" "$@"

echo "[synapse] 3/3 Starting Axon Muscle Reverse Tunnel daemon..."
if [ "$(id -u)" -eq 0 ] && command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then
  cat >/etc/systemd/system/axon.service <<EOF
[Unit]
Description=Synapse Axon Muscle Node Agent
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
Environment="PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
ExecStart=$INSTALL_DIR/axon run${DEBUG_FLAG:+ $DEBUG_FLAG} --config-dir $CONFIG_DIR
KillMode=process
Restart=always
RestartSec=3s
TimeoutStopSec=3s
LimitNOFILE=65535

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable --now axon.service
  echo "[synapse] ✔ axon.service enabled and started via systemd (mTLS + Yamux Reverse Tunnel active)."
elif [ "$(id -u)" -eq 0 ] && command -v rc-service >/dev/null 2>&1 && [ -d /etc/init.d ]; then
  cat >/etc/init.d/axon <<EOF
#!/sbin/openrc-run
name="Synapse Axon Muscle Node Agent"
command="$INSTALL_DIR/axon"
command_args="run${DEBUG_FLAG:+ $DEBUG_FLAG} --config-dir $CONFIG_DIR"
command_background=true
pidfile="/run/axon.pid"
output_log="/var/log/axon.log"
error_log="/var/log/axon.err"
depend() {
  need net
}
EOF
  chmod 0755 /etc/init.d/axon
  rc-update add axon default >/dev/null 2>&1 || true
  rc-service axon restart
  echo "[synapse] ✔ axon service enabled and started via OpenRC."
else
  pkill -f "$INSTALL_DIR/axon run" 2>/dev/null || true
  if [ -n "$DEBUG_FLAG" ]; then
    nohup "$INSTALL_DIR/axon" run "$DEBUG_FLAG" --config-dir "$CONFIG_DIR" >/tmp/axon-agent.log 2>&1 </dev/null &
  else
    nohup "$INSTALL_DIR/axon" run --config-dir "$CONFIG_DIR" >/tmp/axon-agent.log 2>&1 </dev/null &
  fi
  echo "[synapse] ✔ Axon daemon started in background (PID $!, logs at /tmp/axon-agent.log)."
fi
