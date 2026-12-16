### [BB-009] 2026-11-01 03:09 (CET) – [BRAIN-VAULT / AI-ORCHESTRATOR / MCP-SERVER / CORE-WEB / v2.3.0] Lexicon-Everywhere: 4-Doc Topology Bundles, Vault Search, MCP Resources, Remote Muscle Workspace Sync & Remote FS Clean-Room Guard
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `FEATURE` | `SECURITY` | `UI` | `RELEASE`
- **Affected Modules:** `BRAIN-VAULT`, `AI-ORCHESTRATOR`, `MCP-SERVER`, `CORE-WEB`, `CONTAINER-LAB`
- **Goal / Context:** Integrate the 4-Document Brain Vault (`Architecture.md`, `Memory.md [BB-XXX]`, `Milestones.md`, `AGENTS.md`) and `public`/`private` Clean-Room governance across Topology Bundles, Vault Search, `@` context mentions, MCP resources, 1-click Muscle workspace synchronization (`sync_lexicon_to_node`), and remote filesystem writes (`node_fs_operation`).
- **Completed Steps:**
  1. Extended `SynapseTopologyBundle` in `topologyAndCanaryTools.ts` with `visibility` and `lexicon_docs`.
  2. Extended `executeCoreVaultSearch`, `expandContextMentions`, and `/api/mcp/route.ts` with `Milestones.md` and `AGENTS.md`.
  3. Implemented `syncLexiconDocsToMuscleNode` in `lexiconGovernance.ts` with Pre-Flight Checkpoint support and wired `sanitizeBrainContentForVisibility` into `node_fs_operation`.
- **Verification:** Go coverage `88.0%`, TS line coverage `>= 91%`, max Go `499` lines, max TS `< 600` lines, `0` `any` types.
