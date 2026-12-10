# ADR-023: Embedded UI Frontend Stack — Vite + React 19 SPA Delivered via Go `embed.FS`

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `E2`, `D8`, `ADR-009`, `ADR-015`, `Z8`

## Context

`ADR-015` (`D8`) decided that the rebuilt single-binary Go Core (`cmd/synapse`) serves its web UI as static assets embedded via standard library `embed.FS` (`go:embed`) with zero Node.js runtime on target hosts (`Z8`), deferring the build-tool choice to a `P2b` time-boxed spike (`E2`). `P2b` evaluates three candidates against bundle size, build time, reusability of the 47 TypeScript/React components in `apps/core-web/src/components/`, and strict Content-Security-Policy (`CSP`) compliance (`script-src 'self'`, `style-src 'self'`, zero `'unsafe-inline'`, zero external CDNs):

| Candidate | Measured Bundle Size | Measured Build Time | `core-web` Component Reuse | Strict CSP (`script-src 'self'`) |
| :--- | :--- | :--- | :--- | :--- |
| **Next.js 15 `output: "export"`** | `~255 kB` First Load JS (`103 kB` shared gzipped; `2.0 MB` `.next/static`) | `36.8 s` (`115.6 s` cold WASM SWC) | Blocked in-place (`18` `/api/*` routes, `middleware.ts`, `headers()`) | **Fails** (emits 7 inline `<script>self.__next_f.push(...)` blocks) |
| **Vite 6 + React 19 SPA (`ui/`)** | **`~186 kB` raw / `~58.7 kB` gzipped** (minimal `P2b` UI `~205 kB` / `~63 kB` gz) | **`1.66 s`** (`vite build`) | **`46 / 47` (`97.9%`)** TSX files have zero `next/*` imports (`1` `next/dynamic` swap) | **Passes** (external `<script type="module" src="/assets/...">` & CSS only) |
| **Server-side Go `html/template`** | `~18 kB` raw / `~6 kB` gzipped | `0 s` extra (`< 1 s` in `go build`) | **`0 / 47` (`0%`)** — loses React topology canvas, `@xterm/xterm`, and `P5` React chat | Passes (if inline handlers are avoided) |

## Decision

Adopt **Vite + React 19 + TypeScript (`ui/`)** compiled into deterministic static assets (`internal/ui/static/`) and embedded into `cmd/synapse` via Go `embed.FS`:

1. **Build-Time-Only Toolchain (`Z8`):** Keep `react@19.0.0`, `react-dom@19.0.0`, and `typescript@5.7.2` aligned with `apps/core-web`, adding only build-time devDependencies `vite` (`MIT`) and `@vitejs/plugin-react` (`MIT`) inside `ui/package.json` (`0` target-host runtime dependencies; `CGO_ENABLED=0` static Go binaries remain self-contained).
2. **Deterministic `embed.FS` Assets:** Configure `ui/vite.config.ts` to emit deterministic asset paths (`internal/ui/static/index.html`, `assets/app.js`, `assets/app.css`) tracked in Git so `go build ./cmd/synapse` and `go test ./...` succeed in pure-Go environments (`release.yml`, container builders) while `ci.yml` runs `npm ci`, `npm audit --audit-level=high`, `npx tsc --noEmit`, and `npm run build` to verify compilation and supply-chain integrity.
3. **Strict CSP & `/api/v2` Isolation:** Serve all embedded UI responses with `Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; font-src 'self'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'`, zero external fonts/CDNs, and exclusive `/api/v2/*` communication using `__Host-synapse_session` cookies and `X-CSRF-Token`.

## Consequences

- Resolves `OPEN E2` with `22x` faster frontend builds than Next.js, strict non-inline CSP enforcement, and direct portability for `46/47` `core-web` React 19 components plus `P5` `MIT`/`Apache-2.0` chat primitives (`ADR-009`, `E12`).
- Keeps `apps/core-web` (`v2.5.1`) 100% untouched during parallel Strangler Stage 1 operation (`P2b`).

## Alternatives Considered

- **Next.js `output: "export"`:** Rejected because App Router static HTML embeds inline RSC hydration scripts incompatible with `script-src 'self'` without `'unsafe-inline'`, and cannot coexist in-place with `apps/core-web` dynamic routes/middleware during `P2b`–`P7`.
- **Server-rendered Go `html/template`:** Rejected (confirming `ADR-015`) because `0%` of existing React 19 canvas, terminal, studio, and planned `P5` chat components could be reused.
