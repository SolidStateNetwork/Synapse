### [BB-008] 2026-11-01 02:45 (CET) – [BRAIN-VAULT / AI-ORCHESTRATOR / MCP-SERVER / AXON-AGENT / v2.2.0] 4-Doc AI Lexicon, Public/Private Clean-Room Governance, Scoped MCP Key Tool & 100% Ephemeral PTY GC
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `UI` | `RELEASE`
- **Affected Modules:** `BRAIN-VAULT`, `AI-ORCHESTRATOR`, `MCP-SERVER`, `AXON-AGENT`, `CORE-WEB`, `CONTAINER-LAB`
- **Goal / Context:** Embed the 5-step engineering protocol directly into the internal Synapse AI with `PUBLIC (Clean-Room)` vs. `PRIVATE (Infrastructure)` project governance, programmatic MCP key management (`core_manage_mcp_keys`), and 100% Ephemeral PTY Garbage Collection in the Axon agent.
- **Completed Steps:**
  1. Created `apps/core-web/src/lib/vault/lexiconGovernance.ts` for the 4-Document Brain Vault and `sanitizeBrainContentForVisibility`.
  2. Added `cartridges/solidstate-public-cleanroom.md` and `cartridges/solidstate-private-infra.md`.
  3. Implemented `core_manage_mcp_keys` (`list`, `create`, `revoke`) and added `deep-search-`, `self-heal-`, and `link-probe-` to `IsEphemeralSessionID` in `pty_discovery.go`.
- **Verification:** Go coverage `88.0%`, TS line coverage `>= 91%`, max Go `499` lines, max TS `< 600` lines, `0` `any` types.
