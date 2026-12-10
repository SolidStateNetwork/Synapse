# ADR-016: Stepwise TypeScript-to-Go Backend Migration with Transitional Server (`D9`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D9`, `E3`, `R10`

## Context

`apps/core-web` contains 15 `/api/*` route handlers plus substantial server-side TypeScript logic (Vault, AI Orchestrator, 42 MCP tools, Self-Healing, GitOps, DAG Playbooks). Porting all of it to Go in a single big-bang step is the largest work item of the rebuild (effort `L`, `R10`) and risks stalling delivery or breaking parity.

## Decision

Apply the **Strangler pattern**: the Go Core immediately serves the embedded static UI and replaces `/api/*` routes in six ordered stages aligned with `P2`–`P7` ([`../ROADMAP.md`](../ROADMAP.md)). While unported routes remain, the legacy Next.js server runs as an optional transitional add-on behind the Go Core reverse proxy; Go Core handles ported endpoints directly and forwards unported `/api/*` requests. Single data ownership stays in the Go Core `Store` (SQLite/PostgreSQL; `[UNVERIFIED]` whether legacy TS JSON stores bridge over internal HTTP or file export). Once all 15 routes and the 42-tool MCP server run natively in Go and pass parallel verification in `P7`, the transitional Next.js add-on is shut down and removed.

## Consequences

- Keeps the system shippable and verifiable at every phase (`P2`–`P7`) while enforcing the `>= 90%` Go coverage gate on each newly ported package.
- Base standalone installs never require the transitional Next.js add-on (`N7`); unported legacy features remain gated until their phase lands.

## Alternatives Considered

- **Big-bang rewrite of all 15 routes and 42 MCP tools before shipping `P2`:** Rejected due to schedule and regression risk (`N5`, `R10`).
- **Maintain separate permanent databases for Go and TypeScript:** Rejected to prevent split-brain state.
