### [BB-010] 2026-11-02 12:35 (CET) – [MCP-SERVER / AI-ORCHESTRATOR / CORE-WEB / v2.3.0] M8ven Security Audit Remediation, 42-Tool MCP Safety Annotations & Cross-Platform Test Hardening
- **Actor:** Antigravity AI & Project Lead
- **Type:** `SECURITY` | `FEATURE` | `TEST` | `ARCH-LEXICON`
- **Affected Modules:** `MCP-SERVER`, `AI-ORCHESTRATOR`, `CORE-WEB`, `ARCH-LEXICON`
- **Goal / Context:** Remediate all findings reported in the M8ven Security Audit: upgrade pinned `Next.js` and `PostCSS` dependencies, add explicit MCP Safety Annotations (`readOnlyHint`, `destructiveHint`, `idempotentHint`, `openWorldHint`) for all 42 integrated MCP tools, and harden `llm-and-ota.test.ts` for cross-platform execution on Linux and Windows.
- **Completed Steps:**
  1. Upgraded `next` and `eslint-config-next` to `^15.5.28` and `postcss` to `^8.5.23` in `apps/core-web/package.json` (`npm audit`: `0 vulnerabilities`).
  2. Added `getMcpToolSafetyAnnotations(toolName)` and explicit `annotations` literals across `toolSchemas.ts`, `extendedToolSchemas.ts`, and `/api/mcp/route.ts` for all 42 tools.
  3. Added cross-platform `go.cmd`/`systemctl.cmd` shims and `path.delimiter` support in `apps/core-web/src/__tests__/llm-and-ota.test.ts`.
- **Verification:** `npm audit` = `0 vulnerabilities`, `npx tsc --noEmit` = `0 errors`, `npm test` = `33/33 passed`.
