# ADR-042: Opt-In In-Process Embedded mTLS Gateway Listeners in Single-Binary Core (`internal/gatewayembed`, `--embed-gateway`)

- **Status:** Accepted
- **Date:** 2026-12-27
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z8`, `D3`, `D7`, `D9`, `E19`, `R15`, `R19`, `R21`, `R24`, `ADR-001`, `ADR-010`, `ADR-014`, `ADR-016`, `ADR-022`, `ADR-024`, `docs/ROADMAP.md` (`P2c`), `docs/OPEN-QUESTIONS.md` (`E19`)

## Context

In Strangler Stage 1 (`P2c`, `ADR-024`), `cmd/synapse` runs alongside the separate `apps/core-gateway` process (`:8081` public enrollment, `127.0.0.1:8082` authenticated control plane, `:8443` mTLS 1.3 + Yamux hub). `docs/ROADMAP.md` (`P2c`) and `docs/OPEN-QUESTIONS.md` (`E19`) deferred merging those gateway listeners in-process into `cmd/synapse`.

Under explicit authorization from the project owner, Wave 3D introduces an **additive, opt-in** in-process gateway listener engine (`internal/gatewayembed`, 63rd first-party Go package) and CLI wiring (`--embed-gateway` / `SYNAPSE_EMBED_GATEWAY=1`, default `false`). Existing Stage 1 behavior with an external `core-gateway` remains 100% preserved, and `internal/gateway/{pki,hub,proxy}`, `apps/core-gateway/**`, `internal/{vault,auth,audit}/**`, `agents/axon/**`, `cmd/synapse/modules_wiring.go`, `internal/mcp/server.go`, and all other protected taboo paths stay at zero diff.

## Decision

Deliver Wave 3D across two sequential pull requests: PR 1 adds `ADR-042` and the `internal/gatewayembed` package; PR 2 wires `--embed-gateway` into `cmd/synapse` with a compiled `CGO_ENABLED=0` standalone binary E2E smoke test.

### 1. Package Boundary & Zero-Regression Guarantees

- `internal/gatewayembed` is the **63rd** first-party Go package and imports strictly Go stdlib plus `internal/gateway/{hub,pki,proxy}` and `proto` (`tunnelv1`).
- Zero `os/exec` calls, zero new `go.mod`/`go.sum` dependencies, and zero edits to `internal/gateway/**`, `apps/core-gateway/**`, `cmd/synapse/modules_wiring.go`, `apps/core-web/**`, `ui/**`, or `internal/ui/static/**`.
- Default `cmd/synapse` mode (`--embed-gateway=false`, `SYNAPSE_EMBED_GATEWAY` unset/`0`/`false`) creates zero extra listeners, zero PKI files, and zero `.synapse-internal.token` files.

### 2. PKI, `0600` `.synapse-internal.token` Bootstrap & Shared `*hub.Hub` (`R15`)

- **`ResolveOrCreateInternalToken(dataDir string) (string, error)`:**
  1. Uses `os.LookupEnv("SYNAPSE_INTERNAL_TOKEN")`: if set and non-empty (including whitespace-only), validates length `32..4096`, strictly printable non-whitespace ASCII (`0x21..0x7e`), and no foreign token prefixes (`syn_sess_`, `syn_mcp_`, `syn_join_`, `syn_setup_`), failing closed without falling back to disk.
  2. Otherwise requires non-empty `dataDir`, creates it with `0700` if absent, validates `dataDir` via `os.Lstat` (directory, not a symlink), and opens `dataDir` via `os.OpenRoot(dataDir)`.
  3. Checks `<dataDir>/.synapse-internal.token` via `root.Lstat` (rejecting symlinks and non-regular files). If present, opens via `root.Open`, verifies `f.Stat().Mode().IsRegular()`, reads at most `4098` bytes (trimming trailing `\r\n`), validates `32..4096` printable non-whitespace ASCII chars and no foreign prefixes, attempts fd-only `f.Chmod(0o600)` (never path-based `os.Chmod`), re-stats the open fd, and fails closed if `mode.Perm()&0o077 != 0`.
  4. If absent, generates 48 CSPRNG bytes (`base64.RawURLEncoding`, 64 chars), creates via `root.OpenFile(..., os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)`, writes token + `\n`, calls `Sync()`, `Chmod(0o600)`, and `Close()`, and handles `os.ErrExist` races via the same `Lstat` + `Open` + regular-file validation path.
- **PKI Pre-Validation & Shared Hub Wiring:**
  - Before calling `pki.NewAuthority(dataDir)`, validates via `os.Lstat` that `<dataDir>/pki` (if present) is a non-symlink directory and that existing `pki/ca.crt`, `pki/ca.key`, `pki/CRL.json`, and `CRL.json` are regular non-symlink files.
  - Initializes `authority, err := pki.NewAuthority(dataDir)` and `nodeHub := hub.NewHub(filepath.Join(dataDir, "projects"))` (or reuses non-nil `Config.Hub` for unit tests), attaching `nodeHub.SetCertRenewer(authority.CACertPEM, authority.RenewClientCert)` after all listeners are bound cleanly.
  - Shares a `sync.RWMutex` (`tokenMu`) across `GET /api/v1/tokens`, `POST /api/v1/tokens`, and `POST /api/v1/bootstrap/csr` to guard live `*pki.JoinTokenEntry` pointers (`Used`, `UsedBy`) returned by `authority.ListTokens()`.
  - **Inherited Zero-Diff `pki` Limitations:** Because `internal/gateway/pki` stays at zero diff, CA write errors are ignored inside `generateRootCA`, `RevokeCertSerial` writes `pki/CRL.json` and `CRL.json` non-atomically, `loadCRL()` stops at the first valid file, and `a.tokens` is in-memory only (lost on restart). Hardening those requires a separate owner-authorized PKI task.
- **Constant-Time Internal Control Auth (`R15`, `R21`):**
  - Accepts credentials strictly via `X-Synapse-Internal-Token` or `Authorization: Bearer <token>` (never query parameters).
  - Explicitly rejects empty values, tokens `> 4096` bytes (preventing `int32` truncation), and foreign prefixes (`syn_sess_`, `syn_mcp_`, `syn_join_`, `syn_setup_`).
  - Compares `SHA-256` digests with `subtle.ConstantTimeCompare` bitwise-ANDed with `subtle.ConstantTimeEq(int32(len(expected)), int32(len(candidate)))`.
  - Returns `401 Unauthorized` with `Cache-Control: no-store` and static JSON (`{"ok":false,"error":"unauthorized"}`) without echoing tokens.

### 3. Strict `R15` Split Enrollment HTTP Plane (`DefaultEnrollListenAddr = ":8081"`)

The enrollment mux serves **exclusively** public node-enrollment routes (`--enroll-listen` / `SYNAPSE_ENROLL_HTTP_ADDR`) with `X-Content-Type-Options: nosniff`, `Referrer-Policy: strict-origin-when-cross-origin`, and `Cache-Control: no-store`:

| Route | Methods | Auth | Contract & Security Bounds |
| :--- | :--- | :--- | :--- |
| `/healthz` | `GET`, `HEAD` | Public | `200 OK` JSON (`status`, `service`, `version`, `uptime_sec`, `tunnel_port`, `connected_nodes`); zero paths, IPs, or tokens. Non-`GET`/`HEAD` returns `405` (`Allow: GET, HEAD`). |
| `/api/v1/bootstrap/csr` | `POST` | One-time `join_token` | Pre-body per-IP 60s sliding-window rate limiter (`DefaultCSRRateLimitPerMin = 30`, bounded `1024`-bucket LRU map, IPv6 `/64` prefix bucketing, ignoring untrusted `X-Forwarded-For`/`X-Real-IP`) and non-blocking concurrency cap (`DefaultCSRMaxConcurrent = 8`) returning `429 Too Many Requests` + `Retry-After` with zero IP literals in errors or events. `64 KiB` `http.MaxBytesReader` (`413` on overflow), `DisallowUnknownFields()` + trailing-token check (`400`), pre-trim control-char checks on `node_id` and `join_token`, validates `node_id` (`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`, no `..`), `join_token` (`1..256` printable non-whitespace ASCII chars), and optional `req.Tier` (full enum or `""`/`UNSPECIFIED`). **Pre-validates `req.CSRPerm` (PEM `CERTIFICATE REQUEST` block type, `x509.ParseCertificateRequest`, `csr.CheckSignature()`, and minimum key strength `>= 256` bit ECDSA / `>= 2048` bit RSA / Ed25519) before calling `authority.SignNodeCSR`** (`400` on invalid CSR so valid tokens are never burned). **Prevents tier self-escalation without a consumed/expired token oracle:** under `tokenMu`, checks matching active (`!Used && !Expired`) token in `authority.ListTokens()` and returns `403` without burning it if non-empty `req.Tier` differs from `entry.Tier`, and always clears `req.Tier = ""` before calling `authority.SignNodeCSR(req)`. On `SignNodeCSR` error returns `401` static error without echoing raw `join_token`. Re-validates `projectID` with `projectIDPattern` before `nodeHub.EnsureNodeAssignedToProject(projectID, req.NodeID, tier)`. Returns `200 OK` `tunnelv1.CSRBootstrapResponse` with live bound `TunnelPort`. Non-`POST` returns `405` (`Allow: POST`). |
| `/metrics` | `GET` | `Config.MetricsToken` > `SYNAPSE_METRICS_TOKEN` (captured at `Start()`) | **`404 Not Found` by default** when unset (`R24`). When set (including whitespace-only), `Start()` validates via `ValidateInternalToken` (`32..4096` printable non-whitespace ASCII, no foreign prefixes `syn_sess_`/`syn_mcp_`/`syn_join_`/`syn_setup_`) and fails closed. Non-`GET` returns `405` (`Allow: GET`). Rejects any request where `r.URL.Query().Has("token")` with `401` even if a valid header is also sent (`R21`). Requires constant-time header match (`X-Synapse-Metrics-Token` or `Authorization: Bearer`) and rejects foreign prefixes else `401`. OpenMetrics `0.0.4` text emits `synapse_gateway_uptime_seconds`, `synapse_connected_nodes_total`, `synapse_crl_revoked_certificates_total`, `synapse_node_active_streams{node_id,tier}`, `synapse_node_cpu_percent{node_id}`, `synapse_node_ram_percent{node_id}`, `synapse_node_disk_percent{node_id}`, and `synapse_node_anomaly_alerts_total{node_id}` (escaping `\`, `\r`, `\n`, `"` in OpenMetrics labels; zero `hostname`, IPs, or secrets). `Accept: application/json` returns `{"ok":true,"service":"synapse-gatewayembed","version":...,"uptime_sec":...,"connected_nodes":...,"revoked_certs":...,"issued_tokens":...}` with zero `nodes` array or IPs. |
| `/install.sh`, `/dl/*`, `/api/v1/metrics`, all control routes | Any | Denied | **`404 Not Found`**. Zero dynamic shell script synthesis or binary downloads on the embedded mux; all Control/RPC/Preview routes return `404` even with a valid internal token. |

- **Loopback Transport & Front-Door Defense-in-Depth (`[BB-138]`):** `internal/frontdoor/proxy.go` constructs a fresh `&http.Transport{Proxy: nil, ...}` while internal control HTTP clients (`internal/projects/tokens.go`, `internal/healthsvc/gateway_source.go`, `internal/api/handlers_debug_prober.go`) clone `http.DefaultTransport` with `Proxy: nil` (preventing `HTTP_PROXY` leakage of `X-Synapse-Internal-Token` or `X-Synapse-FD-*` unless an explicit custom `Transport` is injected). Front-Door public enrollment forwarding strips `Authorization`, `Proxy-Authorization`, `Cookie`, `X-CSRF-Token`, `X-Synapse-Internal-Token`, `X-Synapse-Metrics-Token`, `X-Synapse-FD-*`, and `X-Synapse-Module-Token`. Because `gatewayembed` derives rate-limit keys strictly from `r.RemoteAddr`, deployments proxying `/api/v1/bootstrap/csr` through Front-Door share a single loopback bucket unless rate limiting is also enforced upstream. `projects.NewTokenIssuer` treats `"off"`/`"none"` consistently as disabled (failing closed with `ErrGatewayTokenFailed` and zero fallback tokens), disables redirects, validates `project_id`, and rejects invalid token/response inputs using `os.OpenRoot` + `os.SameFile`.

### 4. Loopback-Only Control HTTP Plane (`DefaultControlListenAddr = "127.0.0.1:8082"`)

- **Default Loopback Bind Guard (`ValidateControlListenAddr`):** Parses `net.SplitHostPort(addr)` and requires `netip.ParseAddr(host)` where `ip.IsLoopback() && !ip.Is4In6() && ip.Zone() == ""` (accepts IPv4 loopback such as `127.0.0.1` and bare IPv6 `::1`; rejects empty host `:8082`, `0.0.0.0`, `::`, `::ffff:127.0.0.1`, IPv6 zone IDs, non-loopback IPs, and DNS hostnames) unless `Config.AllowNonLoopbackControl = true` is explicitly set in Go code.
- **Intentional Route Distinction:** `POST /api/v1/nodes/evict` is an embedded-only route (distinct from legacy `core-gateway`'s `/api/v1/nodes/revoke` and `/api/v1/crl`, keeping `apps/core-gateway` and `core-web` unaffected).
- **Routes (all except `/healthz` enforce constant-time internal token auth and `Cache-Control: no-store`):**

| Route | Methods | Auth | Contract & Security Bounds |
| :--- | :--- | :--- | :--- |
| `/healthz` | `GET`, `HEAD` | Public | `200 OK` JSON health summary matching enrollment `/healthz`. Non-`GET`/`HEAD` returns `405` (`Allow: GET, HEAD`). |
| `/api/v1/nodes` | `GET` | Internal Token | `200 OK` `{"ok":true,"nodes":[...]}` (always non-nil slice), wire-compatible with `healthsvc.GatewayHostSource` and `api.HTTPGatewayDebugProber` (note pre-existing `uint64` in `proto/tunnel.pb.go` vs `int64` in `gateway_source.go` for RAM/disk byte counters). Non-`GET` returns `405` (`Allow: GET`). |
| `/api/v1/tokens` | `GET`, `POST` | Internal Token | `POST` (`64 KiB` `413`, `DisallowUnknownFields` `400`, trailing-token check) validates `project_id` (default `"default"`, regex `^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`, no `..`, pre-trim control-char check), `tier` (default `TIER_2_WORKSPACE_JAIL`; full enums `TIER_1_UNLEASHED`, `TIER_2_WORKSPACE_JAIL`, `TIER_3_SUPERVISED` only), and `ttl_minutes` (`0 -> 30`, `< 0 || > 1440` -> `400`). Under `tokenMu`, calls `authority.CreateJoinToken` and returns `201 Created` (`token`, `project_id`, `tier`, UTC RFC3339 `expires_at`) once for `projects.TokenIssuer`. `GET` (under `tokenMu.RLock()`) returns `200 OK` `{"ok":true,"tokens":[...]}` (non-nil slice) with `{token_prefix:"syn_join_...",project_id,tier,expires_at,used,used_by?}` **never exposing plaintext `syn_join_*` hex bytes**. Non-`GET`/`POST` returns `405` (`Allow: GET, POST`). |
| `/api/v1/nodes/evict` | `POST` | Internal Token | `64 KiB` `413`, `DisallowUnknownFields` `400`, trailing-token check. Validates `node_id` (same regex if present), `serial_hex` (pre-trim control-char check, strict hex `^[0-9a-fA-F]{1,64}$`, canonicalized via `big.Int.SetString(_, 16)` -> lowercase `.Text(16)` matching `pki/crl.go:147`, rejecting zero), and `reason` (pre-trim `<= 256` UTF-8 bytes without control characters). Requires at least one of `node_id` or `serial_hex`. Resolves active `serial_hex` via `nodeHub.GetNodeCertSerial(nodeID)` when omitted. Calls `authority.RevokeCertSerial(serial, nodeID, reason)` (`CRL.json`) and `nodeHub.EvictNode(nodeID, entry.Reason)` (when `nodeID` is non-empty, permanently revoking `nodeID` CN even if offline with `session_evicted: false`). Returns `200 OK` `{"ok":true,"success":true,"revoked_entry":entry,"session_evicted":evicted}`. Non-`POST` returns `405` (`Allow: POST`). |
| `/preview/` | Any | Internal Token | Clears per-request write deadline via `http.NewResponseController(w).SetWriteDeadline(time.Time{})` so streaming/slow previews are not cut off by `WriteTimeout`, then delegates to `proxy.NewLivePreviewHandler(nodeHub)`. Note: `internal/gateway/proxy/proxy.go:110-117` unescaped HTML 502 error card is pre-existing zero-diff debt. |

- Unmatched paths on the control mux return `404 Not Found` (`{"ok":false,"error":"not found"}`).
- HTTP servers set `ReadHeaderTimeout: 10s`, `ReadTimeout: 30s`, `WriteTimeout: 30s`, and `IdleTimeout: 120s`.

### 5. mTLS 1.3 Tunnel Listener, Reverse Yamux Role & Deterministic LIFO `Shutdown(ctx)`

- Opens `rawLn, err := net.Listen("tcp", cfg.TunnelListenAddr)` (`DefaultTunnelListenAddr = ":8443"`, `--tunnel-listen` / `SYNAPSE_TUNNEL_LISTEN_ADDR`), wraps with `tls.NewListener(rawLn, authority.ServerTLSConfig())` (TLS 1.3 only, `RequireAndVerifyClientCert`, `X25519`/`P-256`, real-time `CRL.json` check), and serves via `nodeHub.ServeMTLS(mtlsLn)`.
- **Reverse Yamux Role Inversion:** `internal/gateway/hub/hub.go:215` calls `yamux.Client(tlsConn, ymCfg)` on accepted mTLS connections while `agents/axon/internal/tunnel/tunnel.go:172` calls `yamux.Server(rawConn, ymCfg)` on dialed connections. Simulated Axon clients in tests MUST act as the Yamux server.
- **Partial-Start Cleanup & Idempotent LIFO `Shutdown(ctx)`:** Any error during PKI/token/listener startup closes all already-opened listeners synchronously before returning. `Shutdown(ctx)` (guarded by `sync.Once`) executes: `enrollSrv.Shutdown(ctx)` -> `mtlsLn.Close()` -> `nodeHub.Close()` -> `controlSrv.Shutdown(ctx)` -> `nodeHub.Wait()` -> `wg.Wait()` (closing `mtlsLn` and `nodeHub` before `controlSrv.Shutdown` prevents streaming `/preview/` requests from stalling control shutdown), returning any joined errors.
- **Accessors for Ephemeral (`:0`) Binding:** `ControlAddr()`, `ControlHTTPURL()`, `EnrollAddr()`, `LocalEnrollHTTPURL()`, `TunnelAddr()`, `TunnelPort()`, `Hub()`, `Authority()`, and `InternalToken()`. URL helpers unmap IPv4-mapped IPv6 addresses (`netip.Addr.Unmap()`), map wildcard `0.0.0.0`/`::` to `127.0.0.1`/`::1`, and format with `net.JoinHostPort`.

### 6. PR 2 CLI Flags & Automatic Loopback Wiring Contract

- Flags (and env vars) live in `cmd/synapse/gateway_embed_wiring.go` with minimal dispatch in `cmd/synapse/main.go` (`385` lines -> strictly `< 420` lines, `0` diff in `cmd/synapse/modules_wiring.go`):
  - `--embed-gateway` / `SYNAPSE_EMBED_GATEWAY` (`"1"`/`"true"` -> `true`; `""`/`"0"`/`"false"` -> `false`; invalid values fail closed; default `false`).
  - `--enroll-listen` / `SYNAPSE_ENROLL_HTTP_ADDR` (default `":8081"`).
  - `--gateway-control-listen` / `SYNAPSE_GATEWAY_CONTROL_ADDR` (fallback `SYNAPSE_GATEWAY_HTTP_ADDR`, default `"127.0.0.1:8082"`).
  - `--tunnel-listen` / `SYNAPSE_TUNNEL_LISTEN_ADDR` (default `":8443"`).
  - `--gateway-url` registered as an alias for `--gateway-control-url` (`CORE_GATEWAY_URL`); conflicting values passed simultaneously fail startup. When `--embed-gateway` is enabled, explicitly empty `--gateway-control-url`, `--gateway-url`, `--enroll-listen`, `--gateway-control-listen`, or `--tunnel-listen` flags fail closed, and invalid `SYNAPSE_EMBED_GATEWAY` errors omit raw values.
- Explicit flag/env detection uses `fs.Visit` and `hasNonEmptyEnv` (`os.LookupEnv` + `strings.TrimSpace(val) != ""`, not string emptiness, since `frontdoor_flags.go` pre-populates `defaultControl`).
- When `--embed-gateway` is active:
  - Emits a warning to `stderr` whenever the bound enrollment listener is non-loopback plain HTTP (terminate TLS via reverse proxy or bind `127.0.0.1`).
  - Starts **after** `cmd/synapse/main.go:178` (`EnsureSetupToken`) and **before** `initSupervisorAndModules`, registering `defer stopEmbedGW()` using a fresh `context.WithTimeout(context.Background(), 5*time.Second)` (never the canceled signal `ctx`) so LIFO defer unwinds `httpSrv.Shutdown` -> `cleanupFD()` -> `domain.stop()` -> `outbox.Stop()`/`sup.Shutdown()` -> `stopEmbedGW()` -> `st.Close()`. Shutdown errors are logged to `stderr`.
  - Unless `--gateway-control-url`, `--gateway-url`, or `CORE_GATEWAY_URL` was explicitly set, sets `fdFlags.gatewayControlURL = rt.ControlHTTPURL()` (wiring `tokIssuer`, `domainServicesConfig.gatewayControlURL` / `healthsvc.GatewayHostSource`, and `GatewayDebug`).
  - Unless `--gateway-enroll-url` or `SYNAPSE_GATEWAY_ENROLL_URL` was explicitly set (and `"off"`/`"none"` stays opted out), sets `fdFlags.gatewayEnrollURL = rt.LocalEnrollHTTPURL()` for `frontdoor` enrollment allowlist forwarding (`/api/v1/bootstrap/csr`).
  - Shares `rt.Hub()` directly as `nodeHub` with `api.NewServer` and `buildMCPBridge`.

## Verification

- **PR 1 (`internal/gatewayembed`):**
  - `gofmt -l internal/gatewayembed` (empty) and `go test -p 1 -race -cover -count=1 ./internal/gatewayembed` (`>= 90.0%` statement coverage): token env/file/whitespace/length/symlink/race, `R15` split mux (`404` on control/install/dl/api-v1-metrics on enrollment mux), CSR pre-validation without token burn, `req.Tier` self-escalation rejection (`403`), `project_id` traversal rejection, `serial_hex` canonicalization & offline CN revocation, `/metrics` default `404`, `?token=` `401` even with valid header, IP-free/hostname-free OpenMetrics & JSON schemas, `GET /api/v1/tokens` secret redaction (`"syn_join_..."`), loopback bind guard (incl. IPv4-mapped IPv6 rejection), `/preview/` write deadline clearing, partial-start cleanup, idempotent LIFO `Shutdown(ctx)`, and real mTLS 1.3 + reverse Yamux handshake/heartbeat/revocation (rejecting timeout false positives).
  - 4-module `go vet`, 4-platform `CGO_ENABLED=0 go build ./cmd/synapse`, lexicon/inventory/render/skills/unittest, CI zero-secret grep, zero-diff taboo check, and `cd apps/core-web && npm test`.
- **PR 2 (`cmd/synapse`):**
  - `cmd/synapse/gateway_embed_wiring_test.go` (default-off helper zero-listener/zero-file behavior, `SYNAPSE_EMBED_GATEWAY=1` & redacted invalid env failure, explicit `fs.Visit`/`hasNonEmptyEnv` incl. whitespace-only env overrides, `--gateway-enroll-url=off`, conflicting alias error, empty visited flag rejection, non-loopback control refusal, non-loopback plain-HTTP enroll warning).
  - `cmd/synapse/gateway_embed_smoke_test.go` (`CGO_ENABLED=0` standalone `synapse --embed-gateway` binary on ephemeral loopback ports, setup+login, `POST /api/v2/tokens`, ECDSA P-256 CSR bootstrap + `404` control/`install.sh` on enroll port + `401` replay via frontdoor, real mTLS 1.3 + reverse Yamux heartbeat, visible in `GET /api/v2/nodes`, `POST /api/v2/mcp`, `GET /api/v2/debug`, and `GET /api/v2/health/hosts`, revoke/evict -> `CRL.json` containing `smoke-node-01` + non-timeout reconnect rejection, explicit `SIGINT` exit `0`, `--verify-audit` `"valid":true`, and zero token/key leaks across stdout, stderr, `--verify-audit` stdout/stderr, HTTP responses, `CRL.json`, and SQLite).

## Consequences

- Operators can run a single static `CGO_ENABLED=0` `synapse --embed-gateway` binary with full PKI, CSR enrollment, mTLS 1.3 + Yamux hub, CRL revocation/eviction, and live preview support without a separate `core-gateway` process (`Z8`, `D3`, `P2c`, `E19`).
- Existing Stage 1 deployments keep 100% identical behavior because `--embed-gateway` defaults to `false`.
- Dynamic shell script synthesis (`/install.sh`) and unauthenticated control routes remain strictly excluded from the embedded enrollment mux (`R15`, `R21`, `R24`).
- Plaintext join tokens are returned only once on `POST /api/v1/tokens` and redacted on `GET /api/v1/tokens`.

## Alternatives Considered

- **Modifying `apps/core-gateway` directly or moving it into `internal/`:** Rejected to preserve zero diff on `apps/core-gateway/**` and `internal/gateway/**` and keep Stage 1 regressions impossible.
- **Enabling `--embed-gateway` by default immediately:** Rejected to preserve Stage 1 Compose compatibility until owner-approved cut-over (`P9`).
- **Merging enrollment and control routes onto one mux with path-based auth:** Rejected as a direct violation of `R15` (`P1c` split-plane invariant).
- **Exposing dynamic `/install.sh` synthesis inside the Go Core binary:** Rejected to reduce unauthenticated attack surface on the enrollment listener.
