## 6. Architecture Compliance (`v2.5.1` Runtime & Planned Rebuild)

- **Running `v2.5.1` System (`architecture/`):** Modifications to active `apps/`, `agents/`, or `proto/` code must adhere to:
  - [`architecture/00-product-vision.md`](./architecture/00-product-vision.md) — Core ("The Brain") & Muscle ("The Hands") separation and the 3 Autonomy Tiers (`TIER_1`–`TIER_3`).
  - [`architecture/01-tech-stack-and-monorepo.md`](./architecture/01-tech-stack-and-monorepo.md) — Go workspace, Next.js 15 / React 19 / TypeScript stack, and modularization/coverage gates.
  - [`architecture/02-mtls-tunnel-and-axon-agent.md`](./architecture/02-mtls-tunnel-and-axon-agent.md) — ECDSA P-256 mTLS 1.3 PKI, CRL revocation, Yamux multiplexing, Ephemeral PTY GC, and Self-Lockout Guard.
  - [`architecture/03-ai-orchestrator-and-mcp-server.md`](./architecture/03-ai-orchestrator-and-mcp-server.md) — 42-tool parity across WebUI, AI Orchestrator, and `/api/mcp` (`JSON-RPC 2.0`).
  - [`architecture/04-resilience-security-and-ota.md`](./architecture/04-resilience-security-and-ota.md) — `AES-256-GCM` `Secrets.enc`, `SHA-256` hash-chained `Audit.jsonl`, Pre-Flight Checkpoints (`chk-...`), Self-Healing, and OTA updates.
- **Rebuild Track (`docs/` & `modules/`):** All work toward the single-binary rebuild (`P1`–`P10`) must align with [`docs/VISION.md`](./docs/VISION.md), [`docs/ARCHITECTURE.md`](./docs/ARCHITECTURE.md), [`docs/ROADMAP.md`](./docs/ROADMAP.md), [`docs/DECISIONS.md`](./docs/DECISIONS.md) (`ADR-007`–`ADR-023`), and [`modules/README.md`](./modules/README.md).
  - Every new rebuild module must conform to [`docs/contracts/module.v1.md`](./docs/contracts/module.v1.md) (process isolation, `/healthz`, `/manifest`, `N`/`N-1` compatibility, timeouts + circuit breaker, zero cross-module Go imports).
  - Every newly proposed built-in tool replacement requires an ADR in `docs/adr/` before implementation (`ADR-013`).
