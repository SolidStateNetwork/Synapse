### [BB-015] 2026-11-02 22:55 (CET) – [ARCH-LEXICON / CORE-WEB / v2.5.0] UI/UX Design Token Audit for the Synapse Canvas Layout
- **Actor:** Antigravity AI & Project Lead
- **Type:** `ARCHITECTURE` | `UI` | `ARCH-LEXICON`
- **Affected Modules:** `ARCH-LEXICON`, `CORE-WEB`
- **Goal / Context:** Document the dark control-plane canvas tokens (`#14161a` `.nb-canvas-grid`, `228px`/`68px` collapsible sidebar, and `380px` inspector drawer) used by the Synapse WebUI.
- **Completed Steps:**
  1. Verified dark-mode color hierarchy and layout geometry across `apps/core-web/src/app/globals.css` and `tailwind.config.ts`.
- **Verification:** Pre-commit guardrail and TypeScript build passed with `EXIT 0`.
