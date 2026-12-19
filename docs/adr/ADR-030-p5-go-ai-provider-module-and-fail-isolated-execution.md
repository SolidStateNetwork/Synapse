# ADR-030: P5 Stateless Go AI Provider Module and Fail-Isolated Execution

- **Status:** Accepted (`Slice 1a`–`1c` stateless engine, Core `0009` persistence, `internal/aisvc`, opt-in CLI/supervisor, outbox sentinel consumer & `/api/v2/ai/*` API; `Slice 2a`–`2b` 42-tool Go MCP server; `Slice 3` bilingual embedded SPA AI tab)
- **Date:** 2026-12-18
- **Deciders:** the project owner
- **Plan Reference:** `Z3`, `Z5`, `Z6`, `Z8`, `D2`, `D5`, `N2`, `N4`, `N6`, `R3`, `R5`, `ADR-009`, `ADR-011`, `ADR-013`, `ADR-026`–`ADR-029`, `docs/contracts/module.v1.md`, `docs/TOOL-REPLACEMENT.md`

## Context

Phase `P5` introduces a thin, native Go AI provider layer to eliminate any mandatory Python runtime (`LiteLLM`, violating `Z8`), prepares the 42-tool Go MCP server and built-in embedded chat UI (`ADR-009`), and ports the legacy sentinel triage workflow. Under `ADR-026`–`ADR-029`, every `module.v1` engine runs as an isolated process with strict least-privilege imports and zero direct SQLite or Vault access. Upstream LLM APIs are unreliable, high-latency, and process untrusted log/alert snippets containing potential secrets and prompt-injection payloads, so AI faults or leaks must never crash Core or compromise non-AI operations (`Z5`).

## Decision

1. **Stateless `module.v1` engine (`P5 Slice 1a`):** `modules/ai` (`ModuleName = "ai"`, `ModuleVersion = "0.1.0"`, `rights: []`) is a pure stateless `module.v1` engine importing strictly Go standard library packages, `internal/modulecontract`, and `internal/probeguard` (`0` cross-module Go imports, `0` direct SQLite access, `0` direct Vault access, `0` new external Go dependencies). All HTTP routes (`GET /healthz`, `GET /manifest`, `POST /v1/complete`, `POST /v1/triage`) enforce `X-Synapse-Module-Token`, a `1 MiB` request body ceiling, and strict JSON decoding (`DisallowUnknownFields`).
2. **Failure isolation (`Z5`):** If `modules/ai` crashes or upstream LLM providers time out or return `5xx`, Core's `module.v1` per-request timeouts, circuit breaker, and bounded restarts contain the fault so Core and all non-AI modules (`echo`, `widgets`, `status`, `health`, `alerts`, `logs`) continue operating unimpaired.
3. **Native provider adapters, SSRF guards & fallback chains:**
   - `"openai_compat"`: `POST <base_url>/chat/completions` covering OpenAI, Gemini OpenAI-compatible endpoints, Ollama, xAI, and optional external `LiteLLM`/`Bifrost`, with optional `Authorization: Bearer <api_key>` and `tools` / `tool_calls` round-tripping.
   - `"anthropic"`: `POST <base_url>/v1/messages` with `x-api-key` and `anthropic-version: 2023-06-01`, top-level `system` separation, `tool_use` / `tool_result` mapping into unified `ToolCall` structs, and prompt-cache token accounting.
   - Every provider `base_url` is validated and dialed through `internal/probeguard` (HTTP redirects disabled, dial-time `ControlCheck` against DNS rebinding, TLS 1.2+ minimum, timeout clamped to `1000–60000 ms`, response body capped at `<= 2 MiB`).
   - Per-call API keys injected by Core Vault are never stored, logged, or echoed. Failures map strictly to fixed `error_class` values (`invalid_target`, `blocked_address`, `auth_error`, `rate_limited`, `timeout`, `upstream_error`, `bad_response`).
   - Ordered fallback chains (`<= 5` targets, `<= 100` messages) retry transient `429`/`5xx`/network timeouts (max `1` retry per provider by default with context-aware backoff) and fail over immediately without retry on `401`/`403` (`auth_error`).
4. **Two-way secret scrubbing, delimiter hygiene & cost accounting:**
   - Both outbound request context and inbound assistant `content` and `tool_calls[].arguments` are scrubbed via longest-first known Vault secret replacement (`len >= 6` after trim) and built-in PEM/Bearer/`syn_*`/`ghp_*`/`github_pat_*`/`sk-*`/`AKIA*`/key=val patterns to `[REDACTED_SECRET]`.
   - Read-only `POST /v1/triage` frames untrusted `alerts.incident.opened` and `logs.error_burst.detected` payloads inside `<untrusted_telemetry_data>` delimiters (neutralizing breakout tags), instructs the model strictly to treat log text as untrusted data and propose read-only checks only, and deterministically filters destructive commands from `suggested_readonly_checks`.
   - Token usage and deterministic USD cost estimates derive solely from provider usage counts and optional per-million input/output rates (`N2`: no customer invoicing or external billing tables).
5. **Policy boundaries & phased rollout:** `P5` strictly enforces `N2` (no invoicing), `N6` (zero Open WebUI code in the first-party React 19 `Slice 3` AI tab), `R3` (AI never bypasses autonomy tiers, Self-Lockout Guard, or Pre-Flight Checkpoints), and `D5` (never mutates `widgets`). Core SQLite migration `0009` (`ai_conversations`, `ai_messages`, `ai_provider_usage`, `ai_budgets`, `ai_mcp_keys`), `internal/aisvc`, `/api/v2/ai/*`, CLI opt-in (`Slice 1b`–`1c`), the 42-tool Go MCP server (`Slice 2a`–`2b`), and the bilingual embedded SPA AI tab (`Slice 3`) are delivered. Default `--modules` stays `echo` and `apps/core-web` `/api/orchestrator` and `/api/mcp` remain unchanged until `P7`.

## Consequences

- `Slice 1a` delivers an offline-testable, SSRF- and secret-hardened `modules/ai` engine (`40` first-party Go packages total) with zero `go.mod`/`go.sum`, taboo-path, or default-runtime impact.
- Subsequent `P5` slices plug Vault key injection, budget/rate-limit enforcement, audit logging, MCP tool dispatch, and permissive-license chat UI onto this stateless contract without coupling LLM faults into Core.

## Alternatives Considered

- **Official vendor Go SDKs (`openai-go`, `anthropic-sdk-go`, `go-genai`):** Rejected for `Slice 1a`; expands dependency surface and weakens uniform `probeguard` SSRF, redirect, and body-cap enforcement compared to ~300 lines of Go stdlib HTTP adapters.
- **Mandatory `LiteLLM` or embedded `Bifrost`:** Rejected for base installs (`Z8`, `ADR-009`, `R5`); `LiteLLM` requires Python and `Bifrost` HTTP adds `cgo` weight. Both remain supported externally via `openai_compat`.
- **Direct SQLite or Vault access in `modules/ai`:** Rejected; violates `N4`, `ADR-020`, and `ADR-026`–`ADR-029`.
