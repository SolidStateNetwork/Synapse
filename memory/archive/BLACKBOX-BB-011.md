### [BB-011] 2026-11-02 13:45 (CET) – [MCP-SERVER / ARCH-LEXICON / v2.3.0] M8ven Verified Badge Claim (`solidstatenetwork-synapse-rv3on4`), Hardened MCP Sliding-Window Rate Limiting, Centralized `process.env` Resolution & `PRIVACY.md` Directory Compliance
- **Actor:** Antigravity AI & Project Lead
- **Type:** `SECURITY` | `FEATURE` | `TEST` | `ARCH-LEXICON`
- **Affected Modules:** `MCP-SERVER`, `ARCH-LEXICON`, `CORE-WEB`, `BRAIN-VAULT`
- **Goal / Context:** Embed the official M8ven Verified Badge in `README.md`, add hardened sliding-window rate limiting (`checkMcpRateLimit`, `429 Too Many Requests`, `Retry-After`, `X-RateLimit-Limit`), centralize `getCoreGatewayUrl()` and `resolveVaultBaseDir()`, and provide `PRIVACY.md` for MCP directory compliance.
- **Completed Steps:**
  1. Added M8ven Verified Badge to `README.md` and created `PRIVACY.md` (root & `apps/core-web/PRIVACY.md`).
  2. Added sliding-window rate limiting (`120 req/min` per `clientId`, `MCP_RATE_LIMIT_MAX_BUCKETS = 512`) in `apps/core-web/src/app/api/mcp/route.ts` and extracted `isReadOnlyMcpToolCall` to `src/lib/vault/auditChatAndMcp.ts`.
  3. Centralized `getCoreGatewayUrl()` in `src/lib/gatewayClient.ts` and `resolveVaultBaseDir()` in `src/lib/vault.ts`.
- **Verification:** M8ven Score = `89/100` (`Grade B`, `sub_scores.code: 100/100`), `npm audit` = `0 vulnerabilities`, `npx tsc --noEmit` = `0 errors`, `npm test` = `33/33 passed`.
