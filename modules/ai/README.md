# Module: `ai`

- **Status:** `IMPLEMENTED (P5 Slice 1a stateless engine + Slice 1b Core 0009 & internal/aisvc; Slice 1c API/CLI, 42-tool Go MCP & embedded SPA chat follow in Slice 1c–3)`
- **Phase:** `P5` ([`ADR-030`](../../docs/adr/ADR-030-p5-go-ai-provider-module-and-fail-isolated-execution.md), TS-to-Go Stage 4; resolves duplicated MCP `.mjs` files and gates legacy sentinel replacement)
- **Replaces:** Class `(a)` — built-in Go AI provider layer (instead of mandatory `LiteLLM`), embedded chat UI, Go port of the 42-tool MCP server, and port of the legacy sentinel agent ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Implemented in `P5 Slice 1a` (`package ai`)

1. **Module Contract & Process Entrypoint (`ai.go`, `process.go`):** Exposes `ModuleName = "ai"`, `ModuleVersion = "0.1.0"`, `DefaultRights()` (`[]`), `New(Config)`, `Manifest()`, `Handler()`, and `RunProcess(...)` over `0600` Unix sockets and `127.0.0.1` loopback HTTP. Enforces `X-Synapse-Module-Token`, `1 MiB` request body limit, and strict JSON decoding (`DisallowUnknownFields`). Imports strictly Go standard library packages, `internal/modulecontract`, and `internal/probeguard` (`0` cross-module, SQLite, Vault, or external Go dependencies).
2. **OpenAI-Compatible & Native Anthropic Adapters (`providers.go`, `anthropic.go`):** Supports `"openai_compat"` (`POST <base_url>/chat/completions`: OpenAI, Gemini OpenAI-compat, Ollama, xAI, optional external `LiteLLM`/`Bifrost`) and `"anthropic"` (`POST <base_url>/v1/messages`: `x-api-key`, `anthropic-version: 2023-06-01`, top-level `system` separation, `tool_use`/`tool_result` mapping, prompt-cache token counts). Every `base_url` is validated and dialed through `internal/probeguard` (no HTTP redirects, TLS 1.2+, clamped `1000–60000 ms` timeout, `<= 2 MiB` response cap, fixed `error_class` enum without echoing API keys or raw upstream bodies).
3. **Retry, Fallback Chain, Two-Way Scrubbing & Cost Accounting (`complete.go`, `scrub.go`):** `POST /v1/complete` supports ordered fallback chains (`<= 5` targets, `<= 100` messages), bounded retry on transient `429`/`5xx`/timeouts (default `1` retry per provider), immediate failover on `401`/`403` (`auth_error`), outbound and inbound secret scrubbing (longest-first known Vault secrets `len >= 6` plus PEM/Bearer/`syn_*`/`ghp_*`/`github_pat_*`/`sk-*`/`AKIA*`/key=val patterns -> `[REDACTED_SECRET]`), and deterministic token/USD usage estimates from optional per-million rates.
4. **Read-Only Sentinel Triage (`triage.go`):** `POST /v1/triage` accepts `alerts.incident.opened` and `logs.error_burst.detected` payloads, wraps untrusted content inside `<untrusted_telemetry_data>` delimiters (neutralizing breakout tags), instructs the model to suggest only safe read-only checks, scrubs all output fields, and deterministically removes destructive commands from `suggested_readonly_checks`.

## Implemented in `P5 Slice 1b` (`0009_p5_ai.sql` & `internal/aisvc`)

- **Core SQLite Tables (`internal/store/migrations/0009_p5_ai.sql`, `LatestSchemaVersion = 9`):** `ai_conversations` (atomic `500`-row cap), `ai_messages` (`ON DELETE CASCADE`, scrubbed content & tool calls), secret-free `ai_provider_usage` (tokens, USD cost estimate, fixed `error_class` enum), `ai_budgets` (`0` = unlimited dimension), and `ai_mcp_keys` (64-char lowercase `SHA-256` hex digests only, `json:"-"`).
- **Core Service (`internal/aisvc/`):** Vault-encrypted provider registry (`scope = "ai"`, `purpose = "module:ai:providers"`, max `5` enabled providers, secret-free `ProviderStatus`), `"global"` + scoped daily budget & per-minute rate-limit enforcement, scrubbed conversation/message persistence with `ai.tool.invoked` outbox events, read-only sentinel outbox triage (`alerts.incident.opened` / `logs.error_burst.detected` -> `ai.triage.completed` with `ai.*` loop guard and deterministic `ai:triage:<event_id>` idempotency key), and constant-time hashed MCP key lifecycle (`syn_mcp_<hex>`).

## Planned in Subsequent `P5` Slices

- **`Slice 1c`:** Authenticated `/api/v2/ai/*` HTTP routes, opt-in `synapse module ai` CLI/supervisor wiring (default `--modules` stays `echo`), and built-binary smoke test.
- **`Slice 2`:** Go MCP server porting all **42 tools** (read-only first, then mutating via sibling module APIs under autonomy tiers, Pre-Flight Checkpoints, and audit chaining).
- **`Slice 3`:** Embedded SPA chat UI (`ADR-009`, strictly `MIT`/`Apache-2.0` sources with `THIRD_PARTY_NOTICES`, zero Open WebUI code `N6`).

## Non-Goals & Safety Boundaries

- Failure isolation (`Z5`): if `ai` crashes or upstream LLMs fail, Core and all non-AI modules keep running.
- Does not implement customer invoicing (`N2`), never copies Open WebUI code (`N6`), never bypasses autonomy tiers or Pre-Flight Checkpoints (`R3`), and never mutates `widgets` (`D5`).
