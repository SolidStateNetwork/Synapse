#!/usr/bin/env bash
set -euo pipefail

CONTAINERS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${CONTAINERS_DIR}/.." && pwd)"
export PATH="${HOME}/.local/go/bin:${PATH}"

CORE_DIR="${CONTAINERS_DIR}/core"
MUSCLE_DIR="${CONTAINERS_DIR}/muscle"
CORE_UNIT="synapse-core-container"
MUSCLE_UNIT="synapse-muscle-container"

has_docker_compose() {
  if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1 && docker compose version >/dev/null 2>&1; then
    return 0
  fi
  return 1
}

stop_local_containers() {
  if has_docker_compose; then
    docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" down 2>/dev/null || true
  fi
  systemctl --user stop "$MUSCLE_UNIT" "$CORE_UNIT" 2>/dev/null || true
  systemctl --user reset-failed "$MUSCLE_UNIT" "$CORE_UNIT" 2>/dev/null || true
  rm -f "${CORE_DIR}/container.pid" "${MUSCLE_DIR}/container.pid"
}

mint_lab_join_token() {
  local tok_file="${CORE_DIR}/data/.synapse-internal.token"
  if [ ! -r "$tok_file" ]; then
    return 1
  fi
  local internal_tok
  internal_tok="$(tr -d '[:space:]' < "$tok_file")"
  local token_json
  token_json="$(curl -fsS -X POST http://127.0.0.1:8082/api/v1/tokens \
    -H "Authorization: Bearer ${internal_tok}" \
    -H "Content-Type: application/json" \
    -d '{"project_id":"default-project","tier":"TIER_1_UNLEASHED","ttl_minutes":30}' 2>/dev/null || true)"
  printf '%s' "$token_json" | sed -n 's/.*"token"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p'
}

docker_core_token_ready() {
  docker exec synapse-core node -e '
    const fs = require("node:fs");
    try {
      const envTok = (process.env.SYNAPSE_INTERNAL_TOKEN || "").trim();
      if (envTok) process.exit(envTok.length >= 32 ? 0 : 1);
      const p = "/var/lib/synapse/.synapse-internal.token";
      const st = fs.lstatSync(p);
      if (!st.isFile() || st.isSymbolicLink() || st.size <= 0 || st.size > 8192) process.exit(1);
      process.exit(fs.readFileSync(p, "utf8").trim().length >= 32 ? 0 : 1);
    } catch {
      process.exit(1);
    }
  ' >/dev/null 2>&1
}

docker_muscle_has_cert() {
  if docker exec synapse-muscle sh -c 'test -s /etc/axon/config.json && test -s /etc/axon/node.crt && test -s /etc/axon/node.key && test -s /etc/axon/ca.crt' >/dev/null 2>&1; then
    return 0
  fi
  SYNAPSE_JOIN_TOKEN="" docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" run --rm --no-deps \
    --entrypoint /bin/sh synapse-muscle -c 'test -s /etc/axon/config.json && test -s /etc/axon/node.crt && test -s /etc/axon/node.key && test -s /etc/axon/ca.crt' >/dev/null 2>&1
}

mint_docker_join_token() {
  docker exec synapse-core node -e '
    const fs = require("node:fs");
    const envTok = (process.env.SYNAPSE_INTERNAL_TOKEN || "").trim();
    const tok = envTok || fs.readFileSync("/var/lib/synapse/.synapse-internal.token", "utf8").trim();
    if (!tok) {
      process.stderr.write("missing_token\n");
      process.exit(1);
    }
    fetch("http://127.0.0.1:8082/api/v1/tokens", {
      method: "POST",
      headers: {
        "Authorization": "Bearer " + tok,
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ project_id: "default-project", tier: "TIER_1_UNLEASHED", ttl_minutes: 30 }),
      signal: AbortSignal.timeout(10000),
    })
      .then(async (r) => {
        if (!r.ok) {
          process.stderr.write("http_" + r.status + "\n");
          process.exit(1);
        }
        const d = await r.json();
        const jt = typeof d.token === "string" ? d.token.trim() : "";
        if (!/^syn_join_[0-9a-f]{32}$/.test(jt)) {
          process.stderr.write("bad_format\n");
          process.exit(1);
        }
        process.stdout.write(jt);
      })
      .catch(() => {
        process.stderr.write("fetch_failed\n");
        process.exit(1);
      });
  '
}

start_local_containers() {
  if has_docker_compose; then
    echo "[containers] Docker daemon detected -> launching synapse-core first to initialize 0600 credentials..."
    docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" up -d --build synapse-core
    for _ in $(seq 1 45); do
      if docker_core_token_ready && curl -fsS http://127.0.0.1:8081/healthz >/dev/null 2>&1 && curl -fsS http://127.0.0.1:3000/api/health >/dev/null 2>&1; then
        break
      fi
      sleep 1
    done
    if ! docker_core_token_ready || ! curl -fsS http://127.0.0.1:8081/healthz >/dev/null 2>&1 || ! curl -fsS http://127.0.0.1:3000/api/health >/dev/null 2>&1; then
      echo "[containers] ERROR: synapse-core did not become ready (token, :8081/healthz, or :3000/api/health)." >&2
      return 1
    fi

    docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" build synapse-muscle
    if docker_muscle_has_cert; then
      docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" up -d synapse-muscle
    else
      local join_tok="${SYNAPSE_JOIN_TOKEN:-}"
      if [ -z "$join_tok" ]; then
        if ! join_tok="$(mint_docker_join_token)"; then
          echo "[containers] ERROR: failed to mint one-time join token inside synapse-core." >&2
          return 1
        fi
      fi
      if [[ ! "$join_tok" =~ ^syn_join_[0-9a-f]{32}$ ]]; then
        echo "[containers] ERROR: invalid SYNAPSE_JOIN_TOKEN format (expected syn_join_<32-hex>)." >&2
        return 1
      fi
      SYNAPSE_JOIN_TOKEN="$join_tok" docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" up -d synapse-muscle
    fi

    for _ in $(seq 1 30); do
      local hz_json=""
      hz_json="$(curl -fsS http://127.0.0.1:8081/healthz 2>/dev/null || true)"
      if grep -Eq '"connected_nodes":[[:space:]]*[1-9]' <<< "$hz_json"; then
        return 0
      fi
      sleep 1
    done
    echo "[containers] ERROR: synapse-muscle did not establish mTLS tunnel (connected_nodes < 1)." >&2
    return 1
  fi

  mkdir -p "${CORE_DIR}/data/projects" "${MUSCLE_DIR}/config" "${MUSCLE_DIR}/workspaces"
  echo "[containers] Using rootless Linux Namespace Containers in ${CONTAINERS_DIR}/{core,muscle}..."
  stop_local_containers

  mkdir -p "${CORE_DIR}/runtime/bin" "${MUSCLE_DIR}/runtime/bin" \
           "${MUSCLE_DIR}/runtime/usr-local-bin" \
           "${MUSCLE_DIR}/runtime/opt/axon/workspaces" \
           "${MUSCLE_DIR}/runtime/opt/synapse-src" \
           "${REPO_ROOT}/bin"

  echo "[1/3] Building Core & Muscle binaries into ${CONTAINERS_DIR}/{core,muscle}/runtime..."
  (
    cd "$REPO_ROOT"
    CGO_ENABLED=0 go build -ldflags="-s -w -X main.version=v2.5.1" -o "${CORE_DIR}/runtime/bin/core-gateway" ./apps/core-gateway
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w -X main.version=v2.5.1" -o "${MUSCLE_DIR}/runtime/bin/axon" ./agents/axon/cmd/axon
    cp -f "${MUSCLE_DIR}/runtime/bin/axon" "${CORE_DIR}/runtime/bin/axon"
    cp -f "${MUSCLE_DIR}/runtime/bin/axon" "${CORE_DIR}/runtime/bin/axon-linux-amd64"
    cp -f "${MUSCLE_DIR}/runtime/bin/axon" "${MUSCLE_DIR}/runtime/usr-local-bin/axon"
  )

  if [ ! -f "${CORE_DIR}/runtime/web/server.js" ] || [ "${REPO_ROOT}/apps/core-web/src/lib/version.ts" -nt "${CORE_DIR}/runtime/web/server.js" ]; then
    echo "[2/3] Building Next.js 15 standalone bundle for synapse-core container..."
    (
      cd "${REPO_ROOT}/apps/core-web"
      npm run build >/dev/null
    )
    rm -rf "${CORE_DIR}/runtime/web"
    mkdir -p "${CORE_DIR}/runtime/web"
    cp -R "${REPO_ROOT}/apps/core-web/.next/standalone/." "${CORE_DIR}/runtime/web/"
    mkdir -p "${CORE_DIR}/runtime/web/.next"
    cp -R "${REPO_ROOT}/apps/core-web/.next/static" "${CORE_DIR}/runtime/web/.next/static"
    rm -rf "${REPO_ROOT}/apps/core-web/.next"
  else
    echo "[2/3] Reusing built Next.js 15 standalone bundle in ${CORE_DIR}/runtime/web..."
  fi

  echo "[3/3] Starting Container 1 (${CORE_UNIT}) and Container 2 (${MUSCLE_UNIT})..."
  WEB_SERVER_JS="${CORE_DIR}/runtime/web/server.js"

  systemd-run --user --collect --unit="$CORE_UNIT" \
    --property=Restart=always \
    --property=RestartSec=2 \
    --working-directory="${CORE_DIR}" \
    /usr/bin/unshare --user --map-root-user --uts --mount --fork /usr/bin/bash -c "
      exec >>'${CORE_DIR}/container.log' 2>&1
      hostname synapse-core 2>/dev/null || true
      mount --bind '${CORE_DIR}/runtime/bin' '${REPO_ROOT}/bin' 2>/dev/null || true
      export SYNAPSE_DATA_DIR='${CORE_DIR}/data'
      export SYNAPSE_VAULT_DIR='${CORE_DIR}/data/projects'
      export SYNAPSE_CARTRIDGES_DIR='${REPO_ROOT}/cartridges'
      export SYNAPSE_REPO_ROOT='${REPO_ROOT}'
      export SYNAPSE_ENROLL_HTTP_ADDR=':8081'
      export SYNAPSE_GATEWAY_HTTP_ADDR='127.0.0.1:8082'
      export CORE_GATEWAY_URL='http://127.0.0.1:8082'
      export CORE_GATEWAY_INTERNAL_URL='http://127.0.0.1:8082'
      '${CORE_DIR}/runtime/bin/core-gateway' &
      GW_PID=\$!
      env HOSTNAME=0.0.0.0 PORT=3000 node '${WEB_SERVER_JS}' &
      WEB_PID=\$!
      trap 'kill -TERM \$GW_PID \$WEB_PID 2>/dev/null || true' INT TERM EXIT
      wait -n \$GW_PID \$WEB_PID
    "

  for _ in $(seq 1 30); do
    if curl -fsS http://127.0.0.1:8081/healthz >/dev/null 2>&1 && curl -fsS http://127.0.0.1:3000/api/health >/dev/null 2>&1; then
      break
    fi
    sleep 0.5
  done

  LAB_JOIN_TOKEN=""
  local id_ok=1
  for id_file in config.json node.crt node.key ca.crt; do
    if [ ! -f "${MUSCLE_DIR}/config/${id_file}" ] || [ -L "${MUSCLE_DIR}/config/${id_file}" ] || [ ! -s "${MUSCLE_DIR}/config/${id_file}" ]; then
      id_ok=0
      break
    fi
  done
  if [ "$id_ok" -eq 0 ]; then
    LAB_JOIN_TOKEN="$(mint_lab_join_token || true)"
  fi

  systemd-run --user --collect --unit="$MUSCLE_UNIT" \
    --property=Restart=always \
    --property=RestartSec=2 \
    --working-directory="${MUSCLE_DIR}" \
    /usr/bin/unshare --user --map-root-user --uts --mount --fork /usr/bin/bash -c "
      exec >>'${MUSCLE_DIR}/container.log' 2>&1
      hostname synapse-muscle 2>/dev/null || true
      mount --bind '${MUSCLE_DIR}/runtime/usr-local-bin' /usr/local/bin 2>/dev/null || true
      mount --bind '${MUSCLE_DIR}/runtime/opt' /opt 2>/dev/null || true
      mount --bind '${MUSCLE_DIR}/workspaces' /opt/axon/workspaces 2>/dev/null || true
      mount --bind '${REPO_ROOT}' /opt/synapse-src 2>/dev/null || true
      export AXON_CONFIG_DIR='${MUSCLE_DIR}/config'
      export AXON_WORKSPACE_DIR='/opt/axon/workspaces'
      export SYNAPSE_CORE_HTTP_URL='http://127.0.0.1:8081'
      export SYNAPSE_CORE_TUNNEL_ADDR='127.0.0.1:8443'
      export SYNAPSE_JOIN_TOKEN='${LAB_JOIN_TOKEN}'
      export AXON_NODE_ID='local-muscle'
      export AXON_TIER='TIER_1_UNLEASHED'
      export AXON_BIN_PATH='/usr/local/bin/axon'
      exec '${MUSCLE_DIR}/entrypoint.sh'
    "

  for _ in $(seq 1 20); do
    local hz_json=""
    hz_json="$(curl -fsS http://127.0.0.1:8081/healthz 2>/dev/null || true)"
    if grep -q '"connected_nodes":1' <<< "$hz_json"; then
      break
    fi
    sleep 0.5
  done
}

status_containers() {
  echo "=== Synapse 2-Container Local Lab (${CONTAINERS_DIR}) ==="
  if has_docker_compose; then
    docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" ps
  else
    for unit_dir in "${CORE_UNIT}:${CORE_DIR}" "${MUSCLE_UNIT}:${MUSCLE_DIR}"; do
      u="${unit_dir%%:*}"
      d="${unit_dir#*:}"
      if systemctl --user is-active --quiet "$u"; then
        pid="$(systemctl --user show -p MainPID --value "$u")"
        echo "  [RUNNING] ${u} (PID ${pid}) -> ${d}/"
      else
        echo "  [STOPPED] ${u}"
      fi
    done
  fi
  echo ""
  echo "=== Core Gateway Enrollment Health (:8081/healthz) ==="
  curl -fsS http://127.0.0.1:8081/healthz || echo "Gateway offline"
  echo ""
  echo "=== Core WebUI Health (:3000/api/health) ==="
  curl -fsS http://127.0.0.1:3000/api/health || echo "WebUI offline"
  echo ""
}

case "${1:-status}" in
  up|start)
    start_local_containers
    status_containers
    ;;
  down|stop)
    stop_local_containers
    echo "[containers] Both containers (${CORE_UNIT} & ${MUSCLE_UNIT}) stopped."
    ;;
  restart)
    stop_local_containers
    start_local_containers
    status_containers
    ;;
  status|ps)
    status_containers
    ;;
  logs)
    if has_docker_compose; then
      docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" logs --tail=30
    else
      tail -n 30 "${CORE_DIR}/container.log" "${MUSCLE_DIR}/container.log" 2>/dev/null || true
    fi
    ;;
  clean)
    if has_docker_compose; then
      docker compose -f "${CONTAINERS_DIR}/docker-compose.yml" down -v --remove-orphans 2>/dev/null || true
    fi
    stop_local_containers
    rm -rf "${CORE_DIR}/data" "${CORE_DIR}/runtime" "${CORE_DIR}/container.log" \
           "${MUSCLE_DIR}/config" "${MUSCLE_DIR}/workspaces" "${MUSCLE_DIR}/runtime" "${MUSCLE_DIR}/container.log"
    echo "[containers] Runtime data, named volumes, and build artifacts inside ${CONTAINERS_DIR} cleaned."
    ;;
  *)
    echo "Usage: $0 {up|down|restart|status|logs|clean}"
    exit 1
    ;;
esac
