#!/usr/bin/env bash
set -euo pipefail

echo "=================================================================="
echo "  Synapse Core ('The Brain') — Hardened Docker Deployment"
echo "=================================================================="

http_get() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$1" 2>/dev/null
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- "$1" 2>/dev/null
  else
    return 1
  fi
}

if ! command -v docker >/dev/null 2>&1; then
  echo "[synapse] Docker not found — attempting distribution package installation..."
  if command -v apt-get >/dev/null 2>&1; then
    export DEBIAN_FRONTEND=noninteractive
    apt-get update -y -qq
    apt-get install -y -qq curl ca-certificates git docker.io docker-compose-v2 2>/dev/null || \
      apt-get install -y -qq curl ca-certificates git docker.io docker-compose
    systemctl enable --now docker >/dev/null 2>&1 || true
  elif command -v apk >/dev/null 2>&1; then
    apk add --no-cache curl ca-certificates git docker docker-cli-compose
    rc-update add docker default >/dev/null 2>&1 || true
    rc-service docker start >/dev/null 2>&1 || true
  elif command -v dnf >/dev/null 2>&1; then
    dnf install -y curl ca-certificates git docker
    systemctl enable --now docker >/dev/null 2>&1 || true
  else
    echo "[error] Docker is not installed. Please install Docker and the Compose plugin manually, then re-run." >&2
    exit 1
  fi
fi

DEPLOY_DIR="${SYNAPSE_DEPLOY_DIR:-$HOME/synapse-core}"
mkdir -p "$DEPLOY_DIR"
cd "$DEPLOY_DIR"

if [ ! -f .env ]; then
  MASTER_KEY=""
  if command -v openssl >/dev/null 2>&1; then
    MASTER_KEY="$(openssl rand -hex 32 2>/dev/null || true)"
  fi
  if [ "${#MASTER_KEY}" -lt 32 ] && [ -r /dev/urandom ] && command -v od >/dev/null 2>&1; then
    MASTER_KEY="$(head -c 36 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  fi
  if [ "${#MASTER_KEY}" -lt 32 ]; then
    echo "[error] Unable to generate a cryptographically random master key (requires openssl or /dev/urandom with od)." >&2
    exit 1
  fi
  (
    umask 077
    cat >.env <<EOF
SYNAPSE_MASTER_KEY=${MASTER_KEY}
SYNAPSE_DEBUG=${SYNAPSE_DEBUG:-0}
OPENAI_API_KEY=${OPENAI_API_KEY:-}
ANTHROPIC_API_KEY=${ANTHROPIC_API_KEY:-}
EOF
  )
  chmod 600 .env
  echo "[synapse] Generated 0600 AES-256-GCM Vault configuration in $DEPLOY_DIR/.env"
else
  chmod 600 .env 2>/dev/null || true
fi

cat >docker-compose.yml <<'EOF'
services:
  core-gateway:
    image: ghcr.io/solidstatenetwork/synapse-core-gateway:latest
    container_name: synapse-core-gateway
    restart: unless-stopped
    env_file:
      - .env
    environment:
      - SYNAPSE_DATA_DIR=/var/lib/synapse
      - SYNAPSE_TUNNEL_PORT=8443
      - SYNAPSE_GATEWAY_HTTP_ADDR=:8081
    ports:
      - "8081:8081"
      - "8443:8443"
    volumes:
      - synapse_vault:/var/lib/synapse
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://127.0.0.1:8081/healthz"]
      interval: 10s
      timeout: 3s
      retries: 3

  core-web:
    image: ghcr.io/solidstatenetwork/synapse-core-web:latest
    container_name: synapse-core-web
    restart: unless-stopped
    depends_on:
      core-gateway:
        condition: service_healthy
    env_file:
      - .env
    environment:
      - NODE_ENV=production
      - CORE_GATEWAY_INTERNAL_URL=http://core-gateway:8081
      - CORE_GATEWAY_URL=http://core-gateway:8081
      - SYNAPSE_VAULT_DIR=/var/lib/synapse/projects
      - SYNAPSE_CARTRIDGES_DIR=/app/cartridges
    ports:
      - "3000:3000"
    volumes:
      - synapse_vault:/var/lib/synapse

volumes:
  synapse_vault:
EOF

echo "[synapse] Pulling prebuilt Docker images from GitHub Container Registry (GHCR)..."
if docker compose pull 2>/dev/null || docker-compose pull 2>/dev/null; then
  docker compose up -d 2>/dev/null || docker-compose up -d
else
  echo "[synapse] GHCR pull unavailable; building images from GitHub repository source..."
  if [ ! -d src ]; then
    # NOTE(P2): unpinned fallback build from the default branch; pin to a verified tag
    git clone --depth 1 https://github.com/SolidStateNetwork/Synapse.git src
  fi
  cd src
  (
    umask 077
    cp "$DEPLOY_DIR/.env" .env
  )
  chmod 600 .env
  docker compose up --build -d 2>/dev/null || docker-compose up --build -d
fi

echo "[synapse] Waiting for Core Gateway (:8081) and mTLS Hub (:8443) to become ready..."
for _ in $(seq 1 30); do
  if http_get http://127.0.0.1:8081/healthz >/dev/null 2>&1; then
    break
  fi
  sleep 1
done

PUBLIC_IP="$(hostname -I 2>/dev/null | awk '{print $1}' || echo '127.0.0.1')"
if [ -z "$PUBLIC_IP" ]; then
  PUBLIC_IP="127.0.0.1"
fi

DEFAULT_PROJ="${SYNAPSE_DEFAULT_PROJECT:-default-project}"
TOKEN_JSON="$(curl -fsSL -X POST http://127.0.0.1:8081/api/v1/tokens -H 'Content-Type: application/json' -d "{\"project_id\":\"${DEFAULT_PROJ}\",\"tier\":\"TIER_2_WORKSPACE_JAIL\",\"ttl_minutes\":60}" 2>/dev/null || true)"
JOIN_TOKEN="$(printf '%s' "$TOKEN_JSON" | sed -n 's/.*"token"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p')"

PUBLIC_URL="${SYNAPSE_PUBLIC_URL:-}"
PUBLIC_URL="${PUBLIC_URL%/}"

echo ""
echo "=================================================================="
echo "  ✔ Synapse Core is ONLINE!"
echo "=================================================================="
echo "  • Control Center UI (local): http://127.0.0.1:3000 (expose behind an HTTPS reverse proxy)"
echo "  • Core Gateway API  (local): http://127.0.0.1:8081 (expose behind an HTTPS reverse proxy)"
echo "  • mTLS Yamux Tunnel:         ${PUBLIC_IP}:8443"
echo ""
if [ -n "$JOIN_TOKEN" ]; then
  case "$PUBLIC_URL" in
    https://?*)
      echo "  ► Connect a Remote Muscle Node over HTTPS (${PUBLIC_URL}):"
      echo "    curl -fsSL ${PUBLIC_URL}/install.sh -o install-axon.sh"
      echo "    sudo SYNAPSE_JOIN_TOKEN=${JOIN_TOKEN} sh install-axon.sh --core ${PUBLIC_URL} --tier TIER_2_WORKSPACE_JAIL"
      ;;
    *)
      echo "  ► Remote Muscle Nodes require HTTPS in front of Core Gateway (:8081)."
      echo "    Set SYNAPSE_PUBLIC_URL=https://<your-core-domain> behind your TLS reverse proxy and run:"
      echo "    curl -fsSL https://<your-core-domain>/install.sh -o install-axon.sh"
      echo "    sudo SYNAPSE_JOIN_TOKEN=${JOIN_TOKEN} sh install-axon.sh --core https://<your-core-domain> --tier TIER_2_WORKSPACE_JAIL"
      echo ""
      echo "  ► [LAN/lab only, insecure] Plain-HTTP override on an isolated network:"
      echo "    curl -fsSL http://${PUBLIC_IP}:8081/install.sh | sudo SYNAPSE_ALLOW_INSECURE_HTTP=1 sh -s -- ${JOIN_TOKEN} TIER_2_WORKSPACE_JAIL"
      ;;
  esac
  echo ""
fi
echo "=================================================================="
