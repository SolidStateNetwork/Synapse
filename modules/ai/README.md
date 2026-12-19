# Module: `ai`

- **Status:** `IMPLEMENTED (P5 Slice 1a–1c + 2a–2b + 3: stateless engine, Core 0009, internal/aisvc, opt-in CLI/supervisor, /api/v2/ai/*, full 42-tool Go MCP server, and bilingual embedded SPA AI tab)`
- **Phase:** `P5` ([`ADR-030`](../../docs/adr/ADR-030-p5-go-ai-provider-module-and-fail-isolated-execution.md), TS-to-Go Stage 4; `.mjs` shim retirement follows in `P7` cut-over)
- **Replaces:** Class `(a)` — built-in Go AI provider layer (instead of mandatory `LiteLLM`), embedded chat UI, Go port of the 42-tool MCP server, and port of the legacy sentinel agent ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Implemented in `P5 Slice 1a` (`package ai`)

1. **Module Contract & Process Entrypoint (`ai.go`, `process.go`):** Exposes `ModuleName = "ai"`, `ModuleVersion = "0.1.0"`, `DefaultRights()` (`[]`), `New(Config)`, `Manifest()`, `Handler()`, and `RunProcess(...)` over `0600` Unix sockets and `127.0.0.1` loopback HTTP. Enforces `X-Synapse-Module-Token`, `1 MiB` request body limit, and strict JSON decoding (`DisallowUnknownFields`). Imports strictly Go standard library packages, `internal/modulecontract`, and `internal/probeguard` (`0` cross-module, SQLite, Vault, or external Go dependencies).
2. **OpenAI-Compatible & Native Anthropic Adapters (`providers.go`, `anthropic.go`):** Supports `"openai_compat"` (`POST <base_url>/chat/completions`: OpenAI, Gemini OpenAI-compat, Ollama, xAI, optional external `LiteLLM`/`Bifrost`) and `"anthropic"` (`POST <base_url>/v1/messages`: `x-api-key`, `anthropic-version: 2023-06-01`, top-level `system` separation, `tool_use`/`tool_result` mapping, prompt-cache token counts). Every `base_url` is validated and dialed through `internal/probeguard` (no HTTP redirects, TLS 1.2+, clamped `1000–60000 ms` timeout, `<= 2 MiB` response cap, fixed `error_class` enum without echoing API keys or raw upstream bodies).
3. **Retry, Fallback Chain, Two-Way Scrubbing & Cost Accounting (`complete.go`, `scrub.go`):** `POST /v1/complete` supports ordered fallback chains (`<= 5` targets, `<= 100` messages), bounded retry on transient `429`/`5xx`/timeouts (default `1` retry per provider), immediate failover on `401`/`403` (`auth_error`), outbound and inbound secret scrubbing (longest-first known Vault secrets `len >= 6` plus PEM/Bearer/`syn_*`/`ghp_*`/`github_pat_*`/`sk-*`/`AKIA*`/key=val patterns -> `[REDACTED_SECRET]`), and deterministic token/USD usage estimates from optional per-million rates.
4. **Read-Only Sentinel Triage (`triage.go`):** `POST /v1/triage` accepts `alerts.incident.opened` and `logs.error_burst.detected` payloads, wraps untrusted content inside `<untrusted_telemetry_data>` delimiters (neutralizing breakout tags), instructs the model to suggest only safe read-only checks, scrubs all output fields, and deterministically removes destructive commands from `suggested_readonly_checks`.

## Implemented in `P5 Slice 1b` (`0009_p5_ai.sql` & `internal/aisvc`)

- **Core SQLite Tables (`internal/store/migrations/0009_p5_ai.sql`, `LatestSchemaVersion = 9`):** `ai_conversations` (atomic `500`-row cap), `ai_messages` (`ON DELETE CASCADE`, scrubbed content & tool calls), secret-free `ai_provider_usage` (tokens, USD cost estimate, fixed `error_class` enum), `ai_budgets` (`0` = unlimited dimension), and `ai_mcp_keys` (64-char lowercase `SHA-256` hex digests only, `json:"-"`).
- **Core Service (`internal/aisvc/`):** Vault-encrypted provider registry (`scope = "ai"`, `purpose = "module:ai:providers"`, max `5` enabled providers, secret-free `ProviderStatus`), `"global"` + scoped daily budget & per-minute rate-limit enforcement, scrubbed conversation/message persistence with `ai.tool.invoked` outbox events, read-only sentinel outbox triage (`alerts.incident.opened` / `logs.error_burst.detected` -> `ai.triage.completed` with `ai.*` loop guard and deterministic `ai:triage:<event_id>` idempotency key), and constant-time hashed MCP key lifecycle (`syn_mcp_<hex>`).

## Implemented in `P5 Slice 1c` (`cmd/synapse` & `/api/v2/ai/*`)

- **Opt-In CLI, Supervisor & Sentinel Outbox Consumer (`cmd/synapse/main.go`, `cmd/synapse/modules_wiring.go`):** Dispatches `synapse module ai` to `ai.RunProcess(...)`, registers `modules/ai` (`AllowedRights: []`) only when `ai` is listed in `--modules` / `SYNAPSE_ENABLED_MODULES` (default `--modules` stays `echo`), passes an untyped `nil` `ModuleCaller` when disabled (`Z5` fail-isolation so `CompleteChat` and `ConsumeEnvelope` return `ErrModuleUnavailable` / `503` even with zero providers configured), and registers durable outbox consumer `"module:ai"` invoking `aisvc.Service.ConsumeEnvelope` for read-only sentinel triage (`ai.*` self-events ignored in O(1)).
- **Authenticated Shadow API (`internal/api/handlers_ai.go`, `internal/api/handlers_ai_admin.go`):** Exposes `"mode": "shadow"` endpoints under `/api/v2/ai/*` with `Cache-Control: no-store`, session + RBAC + CSRF enforcement, `DisallowUnknownFields` (rejecting external `redact_secrets`), empty `[]` serialization, and clean error mapping (`400`/`404`/`409`/`429`/`503`):
  - `GET/PUT/DELETE /api/v2/ai/providers` (`<id>` admin writes, write-only `api_key`, secret-free `ProviderStatus`)
  - `GET/PUT/DELETE /api/v2/ai/budgets` (`<scope>` admin writes) and `GET /api/v2/ai/usage` (`?scope=...&limit=1..500`)
  - `GET/POST /api/v2/ai/conversations`, `GET /api/v2/ai/conversations/<id>/messages`, `DELETE /api/v2/ai/conversations/<id>` (`admin`), and `POST /api/v2/ai/chat`
  - `GET/POST /api/v2/ai/mcp-keys` and `DELETE /api/v2/ai/mcp-keys/<id>` (`admin` only; `plaintext_key` shown once on `201`, zero plaintext keys or SHA-256 hashes on `GET` or audit)

## Implemented in `P5 Slice 2a–2b` (`internal/mcp`, `/api/v2/mcp`, `synapse mcp stdio`)

- **Slice 2a:** Pure-Go MCP JSON-RPC 2.0 protocol engine (`internal/mcp`), `POST /api/v2/mcp`, air-gapped `synapse mcp stdio`, all 6 symlink-jailed lexicon resources, and the 8 read-only tools (`readOnlyHint: true`).
- **Slice 2b:** Full **42-tool parity** with `registered{,Extended}Tools.ts` (34 mutating tools with strict `execute`/`admin` scopes, zero `widgets` mutation `D5`), 3-tier Autonomy Interceptor (`TIER_1_UNLEASHED`, `TIER_2_WORKSPACE_JAIL` default path containment, `TIER_3_SUPERVISED` non-bypassable `apr-...` approval queue bound to `(tool, args_hash)` + `core_manage_approvals`), automatic Pre-Flight Checkpoints (`chk-...` + `core_manage_checkpoint`), native Go Core execution for `alerts`/`mcp_keys`/`projects`/`brain_doc`/`cartridges`/`secrets` (zero plaintext secret leaks), fail-closed `MutationBridge` (`bridge_unavailable`) for deferred `P6`/`P7` domains, and optional HMAC-SHA256 request signing + bounded nonce replay protection (`SYNAPSE_MCP_HMAC_SECRET`, `X-Synapse-MCP-{Timestamp,Nonce,Signature}`) on `POST /api/v2/mcp`.

## Implemented in `P5 Slice 3` (`ui/` & `scripts/ui-check/`)

- **100% First-Party Bilingual Embedded AI Tab (`ADR-009`, `N6`, `0` new npm dependencies):** Added `ui/src/aiApi.ts` (`0` `any`, full `/api/v2/ai/*` wrappers stripping `redact_secrets`), `ui/src/aiHelpers.ts` (validators, write-only `api_key` preservation & `clear_api_key`, budget checks, MCP scope helpers, locale-aware formatters, plain-text `summarizeToolCallChip`), `ui/src/i18n/ai{De,En}.ts` (`188` matching keys, informal `"du"`, `882` total UI keys), and `ui/src/components/{AIChatSection,AIViews,AIForms}.tsx` wired into `ui/src/App.tsx` and deterministically rebuilt into `internal/ui/static/`.
- **Security, RBAC & Verification:** Enforces plain-text assistant rendering (zero HTML injection), wrapped tool-call chips (`.syn-chat-chip` for `390` px viewports), `Z5` offline/no-provider notices, write-only provider `api_key` inputs, budget CRUD, read-only usage/cost log, strict `admin`-only MCP API key loading (`operator` never fetches `/api/v2/ai/mcp-keys`, avoiding `403`), one-time `plaintext_key` banner cleared on dismiss/unmount, and `ConfirmModal` delete/revoke gating. Verified via `ui/` tests (`154/154`, `99.13%` UI-only / `91.05%` combined line coverage) and `scripts/ui-check/` (`212/212 clean`, `0` WCAG 2.1 AA `axe` violations, `0` warnings, `ai-role-rbac` green, loopback fake OpenAI-compatible server covering chat + triage).

## Remaining in `P5`

- `.mjs` shim retirement after `P7` cut-over approval and the owner-activated legacy sentinel Replacement Gate.

## Non-Goals & Safety Boundaries

- Failure isolation (`Z5`): if `ai` crashes or upstream LLMs fail, Core and all non-AI modules keep running.
- Does not implement customer invoicing (`N2`), never copies Open WebUI code (`N6`), never bypasses autonomy tiers or Pre-Flight Checkpoints (`R3`), and never mutates `widgets` (`D5`).
