# Module: `ai`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P5` (TS-to-Go Stage 4; resolves duplicated MCP `.mjs` files and gates legacy sentinel replacement)
- **Replaces:** Class `(a)` — built-in Go AI provider layer (instead of mandatory `LiteLLM`), embedded chat UI, Go port of the 42-tool MCP server, and port of the legacy sentinel agent ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

1. **Go Provider Layer:** Streaming chat, tool calls, retries, fallback chains, per-instance/module budgets & rate limits, token/cost usage table, Vault secret resolution, output secret scrubbing, and audit logging across OpenAI-compatible (OpenAI, Gemini compat, Ollama, xAI `[UNVERIFIED]`), native Anthropic Messages, and optional external `LiteLLM`/`Bifrost`.
2. **Embedded Chat (`ADR-009`):** Serves chat inside the embedded SPA; any reused UI code comes strictly from `MIT`/`Apache-2.0` sources (`THIRD_PARTY_NOTICES`), zero Open WebUI code (`N6`).
3. **Go MCP Server (`42` Tools):** Ports all **42 MCP tools** — **read-only tools first** (search, logs, telemetry, status), then mutating tools invoking sibling modules via API under the 3 autonomy tiers, Pre-Flight Checkpoints, and prompt-injection filtering.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version. If `ai` or upstream LLMs fail, all non-AI modules keep running (`Z5`).

## Data / Events

- **Tables:** `ai_conversations`, `ai_messages`, `ai_provider_usage`, `ai_budgets`, `ai_mcp_keys`.
- **Events:** Consumes `alerts.incident.opened`, `logs.error_burst.detected`; emits `ai.triage.completed`, `ai.tool.invoked`.

## Non-Goals

- Does not implement customer invoicing (`N2`), never bypasses autonomy tiers or checkpoints (`R3`), and never modifies `widgets` (`D5`).
