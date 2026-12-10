# ADR-009: Built-In Embedded Chat UI and Thin Go AI Provider Layer (`D2`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D2`, `Z6`, `N6`

## Context

Earlier drafts considered running Open WebUI as a separate chat service and placing Python-based `LiteLLM` in front of all model calls. However, `LiteLLM` requires a Python runtime (violating `Z8`), and Open WebUI introduced a branding restriction (`v0.6.6+`) covering forks and deployments above 50 users in 30 days without clear permission to copy partial source files.

## Decision

Synapse ships its own chat UI inside the `ai` module as part of the embedded SPA in the single binary, backed by a thin built-in Go AI provider layer (OpenAI-compatible, native Anthropic Messages, Ollama, Gemini, xAI `[UNVERIFIED]`). No source code may be copied from Open WebUI (`N6`); conceptual UX patterns may be studied, while any reused UI components must come exclusively from permissive `MIT` or `Apache-2.0` projects (`assistant-ui`, `LibreChat`, `vercel/chatbot`, `[OPEN E12]`) with attribution in `THIRD_PARTY_NOTICES`. `LiteLLM` and `Bifrost` remain optional external OpenAI-compatible add-ons.

## Consequences

- Preserves the zero-dependency single-binary install (`Z8`) while keeping token metering, rate limits, secret scrubbing, and audit logging inside Synapse.
- Eliminates licensing and rebranding exposure from Open WebUI (`R5`).
- Requires maintaining a focused Go HTTP provider adapter layer in `P5`.

## Alternatives Considered

- **Separate Open WebUI deployment:** Rejected due to extra container/runtime overhead and the `v0.6.6+` branding license clause.
- **Mandatory `LiteLLM` or embedded `Bifrost` gateway:** Rejected for base installs because `LiteLLM` requires Python and `Bifrost` HTTP transports pull in `cgo` while `bifrost/core` demands Go `1.27.4` (`[OPEN E14]`).
