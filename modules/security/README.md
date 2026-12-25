# Module: `security`

- **Status:** `IN PROGRESS (P7 Slice 4a–4d: stateless module.v1 engine, Core 0016_p7_security.sql, taboo-safe internal/securitysvc, opt-in CLI/supervisor, closed-by-default SecurityApplier, /api/v2/security/* shadow API & bilingual embedded SecOps UI per ADR-037; P7 Replacement Gate pending)`
- **Phase:** `P7` (building alongside the delivered `P6c` / Stage 5 declarative firewall port)
- **Replaces / Integrates:** Class `(c)` read-only LAPI adapter for `CrowdSec` (`[DO NOT BUILD]`, `ADR-018`) + Class `(a)` shadow evaluators/planners for legacy security-audit posture scoring, SHA-256 file-integrity monitoring (FIM), SSH/anomaly intrusion bursts, and `ADR-002`-guarded threat blocklists ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md), [`ADR-037`](../../docs/adr/ADR-037-p7-security-posture-fim-and-crowdsec-lapi-boundary.md)).

## Purpose

Surfaces host security posture scores, SSH login and node-anomaly intrusion evaluation, SHA-256 file-integrity monitoring (FIM), `ADR-002`-guarded declarative threat blocklists, and read-only `CrowdSec` LAPI decision/alert inspection across standalone and `axon`-connected hosts.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with `package security`, `ModuleName = "security"`, `ModuleVersion = "0.1.0"`, and `rights: []` (imports strictly Go stdlib, `internal/modulecontract`, and `internal/probeguard`; zero `os/exec`, zero Vault/SQLite access):

- `GET /healthz` and `GET /manifest` (`rights: []`, `ui_entries: [{"id":"secops","title":"SecOps","route":"/modules/security","category":"security"}]`; `"secops"` avoids colliding with the existing `"security"` 2FA/TOTP tab)
- `POST /v1/lapi-status` — SSRF- and DNS-rebinding-guarded read-only `CrowdSec` LAPI inspector (`/v1/decisions`, `/v1/alerts`) with fixed `error_class` enums and zero token/URL/IP echoes
- `POST /v1/evaluate-fim` — deterministic SHA-256/mode drift evaluator (`unchanged`, `modified`, `added`, `removed`)
- `POST /v1/evaluate-intrusion` — secret-scrubbed SSH auth-failure and node-anomaly burst/severity evaluator
- `POST /v1/plan-blocklist` — `net/netip` CIDR/IP planner with strict `ADR-002` Anti-Lockout Guard, `TIER_3_SUPERVISED` gating, canonical `plan_sha256`, and `remove` remediation relaxation
- `POST /v1/evaluate-score` — deterministic host security posture score (`0..100` and grade `A`–`F`)

## Data / Events

- **Tables (`Slice 4b`, delivered, `0016_p7_security.sql`):** Secret-free `security_lapi_targets`, `security_fim_baselines`, `security_findings` (`ON DELETE CASCADE`), `security_blocklist_entries`, `security_audit_scores` via taboo-safe `internal/securitysvc` (public Vault APIs with `scope = "security"`, `purpose = "module:security:crowdsec"`, `N4` production imports strictly stdlib + `internal/{audit,events,modulecontract,probeguard,store}`).
- **Events (`Slice 4b–4c`, delivered):** Core `internal/securitysvc` consumes both `core.node.anomaly` and the existing `health.node.anomaly` topic in-process via `"module:security"` when `--modules ...,security` is enabled (keeping `modules/security` `rights: []`, `security.*` loop guard) and emits `security.intrusion.detected`, `security.blocklist.updated`, and `security.score.changed` (`alertsvc`-compatible `info`/`warning`/`critical` severity and IP/URL-free summaries).
- **Opt-In Runtime & API (`Slice 4c`, delivered):** `cmd/synapse/security_runtime.go` stays closed by default (zero `os/exec`) unless `SYNAPSE_SECURITY_LOCAL_MANIFEST_DIR` (`0700`/`0600` symlink-jailed manifests) or loopback-pinned `SYNAPSE_SECURITY_FAKE_RUNTIME_URL` is configured (both together fail closed); `SYNAPSE_SECURITY_ALLOW_LOOPBACK_HTTP=1` opts in loopback HTTP LAPI probing. Authenticated `"mode": "shadow"` endpoints live under `/api/v2/security` and `/api/v2/security/*`.

## Verification

- `go test -race -cover ./modules/security ./internal/probeguard ./internal/modulecontract` (`>= 93%` coverage on `modules/security`, `modulecontract.RunTestSuite` over `0600` Unix socket & loopback TCP).
- `gofmt -l modules/security`, every `modules/security/*.go` `<= 450` lines, and 4-module `go vet`.

## Non-Goals

- Does not replace `CrowdSec`'s behavioral intrusion-prevention engine, bouncers, or community threat intelligence network (`ADR-018`), and never bypasses `axon` firewall anti-lockout guards.
