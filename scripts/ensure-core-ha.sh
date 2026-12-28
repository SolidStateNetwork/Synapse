#!/usr/bin/env bash
set -euo pipefail

# Synapse Core High-Availability (HA) & Self-Healing Bootstrap Script
# Ensures local systemd --user units for Core Gateway and Core WebUI (plus an optional
# SSH reverse tunnel if SYNAPSE_SSH_REVERSE_HOST is explicitly set) are installed and active.

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SYSTEMD_USER_DIR="${HOME}/.config/systemd/user"
DATA_DIR="${SYNAPSE_DATA_DIR:-${REPO_ROOT}/.synapse-data}"
SSH_KNOWN_HOSTS="${SYNAPSE_SSH_KNOWN_HOSTS:-${DATA_DIR}/ssh_known_hosts}"
SSH_REVERSE_HOST="${SYNAPSE_SSH_REVERSE_HOST:-}"
REMOTE_TUNNEL_PORT="${SYNAPSE_REMOTE_TUNNEL_PORT:-9443}"
REMOTE_HTTP_PORT="${SYNAPSE_REMOTE_HTTP_PORT:-9081}"

validate_port() {
  local name="$1"
  local val="$2"
  if [[ ! "$val" =~ ^[0-9]+$ ]] || [ "$val" -lt 1 ] || [ "$val" -gt 65535 ]; then
    echo "[synapse-ha] ERROR: ${name} must be an integer between 1 and 65535." >&2
    exit 1
  fi
}

validate_safe_unit_path() {
  local name="$1"
  local val="$2"
  case "${val}" in
    /*) ;;
    *)
      echo "[synapse-ha] ERROR: ${name} must be an absolute path." >&2
      exit 1
      ;;
  esac
  case "${val}" in
    *[[:space:]]*|*[[:cntrl:]]*|*\"*|*\'*|*%*|*\\*|*,*)
      echo "[synapse-ha] ERROR: ${name} must not contain whitespace, quotes, control chars, '%', '\\', or ','." >&2
      exit 1
      ;;
  esac
}

validate_ssh_reverse_config() {
  case "${SSH_REVERSE_HOST}" in
    -*|*[[:space:]]*|*[[:cntrl:]]*|*\"*|*\'*|*%*|*\\*)
      echo "[synapse-ha] ERROR: SYNAPSE_SSH_REVERSE_HOST must not start with '-' or contain whitespace, quotes, control chars, '%', or '\\'." >&2
      exit 1
      ;;
  esac
  validate_port "SYNAPSE_REMOTE_TUNNEL_PORT" "${REMOTE_TUNNEL_PORT}"
  validate_port "SYNAPSE_REMOTE_HTTP_PORT" "${REMOTE_HTTP_PORT}"
  validate_safe_unit_path "SSH known_hosts path" "${SSH_KNOWN_HOSTS}"
  if [ -L "${SSH_KNOWN_HOSTS}" ] || [ ! -f "${SSH_KNOWN_HOSTS}" ]; then
    echo "[synapse-ha] ERROR: SSH known_hosts file must be an existing regular non-symlink file: ${SSH_KNOWN_HOSTS}" >&2
    exit 1
  fi
  local kh_size
  kh_size="$(wc -c < "${SSH_KNOWN_HOSTS}")"
  if [ "${kh_size}" -le 0 ] || [ "${kh_size}" -gt 4194304 ]; then
    echo "[synapse-ha] ERROR: SSH known_hosts file size out of bounds (1..4194304 bytes): ${SSH_KNOWN_HOSTS}" >&2
    exit 1
  fi
  if ! grep -Eq '^[[:space:]]*[^#[:space:]]' -- "${SSH_KNOWN_HOSTS}"; then
    echo "[synapse-ha] ERROR: SSH known_hosts file must contain at least one host key entry: ${SSH_KNOWN_HOSTS}" >&2
    exit 1
  fi
}

validate_safe_unit_path "SYNAPSE_DATA_DIR" "${DATA_DIR}"
if [ -n "${SYNAPSE_SSH_KNOWN_HOSTS:-}" ]; then
  validate_safe_unit_path "SYNAPSE_SSH_KNOWN_HOSTS" "${SSH_KNOWN_HOSTS}"
fi

if [ -n "${SSH_REVERSE_HOST}" ]; then
  validate_ssh_reverse_config
fi

mkdir -p "${SYSTEMD_USER_DIR}"

KNOWN_HOSTS_ENV_LINE=""
if [ -n "${SYNAPSE_SSH_KNOWN_HOSTS:-}" ]; then
  KNOWN_HOSTS_ENV_LINE="Environment=SYNAPSE_SSH_KNOWN_HOSTS=${SSH_KNOWN_HOSTS}"
fi

cat > "${SYSTEMD_USER_DIR}/synapse-core-gateway.service" <<EOF
[Unit]
Description=Synapse Core Gateway (HTTP :8081 & mTLS Yamux Hub :8443)
After=network-online.target

[Service]
Type=simple
WorkingDirectory=${REPO_ROOT}
Environment=SYNAPSE_DATA_DIR=${DATA_DIR}
${KNOWN_HOSTS_ENV_LINE}
Environment=SYNAPSE_ENROLL_HTTP_ADDR=:8081
Environment=SYNAPSE_GATEWAY_HTTP_ADDR=127.0.0.1:8082
Environment=SYNAPSE_AXON_BINARY_PATH=${REPO_ROOT}/bin/axon
ExecStart=${REPO_ROOT}/bin/core-gateway
Restart=always
RestartSec=2s
LimitNOFILE=65535

[Install]
WantedBy=default.target
EOF

cat > "${SYSTEMD_USER_DIR}/synapse-core-web.service" <<EOF
[Unit]
Description=Synapse Core WebUI Control Center (:3000)
After=network-online.target synapse-core-gateway.service

[Service]
Type=simple
WorkingDirectory=${REPO_ROOT}/apps/core-web
Environment=SYNAPSE_DATA_DIR=${DATA_DIR}
Environment=SYNAPSE_VAULT_DIR=${DATA_DIR}/projects
Environment=SYNAPSE_CARTRIDGES_DIR=${REPO_ROOT}/cartridges
Environment=CORE_GATEWAY_URL=http://127.0.0.1:8082
Environment=PORT=3000
ExecStartPre=-/usr/bin/cp -r ${REPO_ROOT}/apps/core-web/.next/static ${REPO_ROOT}/apps/core-web/.next/standalone/.next/
ExecStart=/usr/bin/node ${REPO_ROOT}/apps/core-web/.next/standalone/server.js
Restart=always
RestartSec=2s

[Install]
WantedBy=default.target
EOF

SERVICES_TO_START=("synapse-core-gateway.service" "synapse-core-web.service")

if [ -n "${SSH_REVERSE_HOST}" ]; then
  cat > "${SYSTEMD_USER_DIR}/synapse-reverse-tunnel.service" <<EOF
[Unit]
Description=Self-Healing mTLS Reverse Tunnel (${REMOTE_TUNNEL_PORT} -> 127.0.0.1:8443, ${REMOTE_HTTP_PORT} -> 127.0.0.1:8081)
After=network-online.target synapse-core-gateway.service

[Service]
Type=simple
ExecStartPre=-/usr/bin/ssh -o StrictHostKeyChecking=yes -o UserKnownHostsFile=${SSH_KNOWN_HOSTS} -o GlobalKnownHostsFile=/dev/null -o UpdateHostKeys=no -o VerifyHostKeyDNS=no -o BatchMode=yes -o ConnectTimeout=5 -- ${SSH_REVERSE_HOST} "fuser -k ${REMOTE_TUNNEL_PORT}/tcp ${REMOTE_HTTP_PORT}/tcp 2>/dev/null || true"
ExecStart=/usr/bin/ssh -o StrictHostKeyChecking=yes -o UserKnownHostsFile=${SSH_KNOWN_HOSTS} -o GlobalKnownHostsFile=/dev/null -o UpdateHostKeys=no -o VerifyHostKeyDNS=no -o BatchMode=yes -o ServerAliveInterval=10 -o ServerAliveCountMax=2 -o ExitOnForwardFailure=yes -N -R ${REMOTE_TUNNEL_PORT}:127.0.0.1:8443 -R ${REMOTE_HTTP_PORT}:127.0.0.1:8081 -- ${SSH_REVERSE_HOST}
Restart=always
RestartSec=2s

[Install]
WantedBy=default.target
EOF
  SERVICES_TO_START+=("synapse-reverse-tunnel.service")
fi

systemctl --user daemon-reload
systemctl --user enable "${SERVICES_TO_START[@]}"
systemctl --user restart "${SERVICES_TO_START[@]}"
echo "[synapse-ha] High-Availability systemd --user services (${SERVICES_TO_START[*]}) enabled and active."
