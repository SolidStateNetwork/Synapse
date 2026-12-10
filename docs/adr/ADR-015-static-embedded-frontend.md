# ADR-015: Static Frontend Build Embedded via `go:embed` (`D8`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D8`, `E1`, `E2`

## Context

`apps/core-web` currently runs Next.js 15 with `output: "standalone"`, requiring a Node.js server in production. Inspection of `apps/core-web` confirms that the UI entrypoint (`src/app/page.tsx`) is already a client component (`"use client"`), while Next.js static export (`output: "export"`) cannot include request-dependent `/api/*` route handlers, server rewrites, or Next-configured HTTP headers.

## Decision

Build the web UI purely as static SPA assets in CI and embed them directly into the Go binary using the Go standard library `embed` package (`go:embed`). All HTTP security headers and `/api/*` backend endpoints move to the Go server. Whether the static bundle is produced via Next.js `output: "export"` (lowest component churn) or Vite + React is decided by a time-boxed spike in `P2` (`[OPEN E2]`).

## Consequences

- Node.js is completely eliminated from target servers (`Z8`) and retained only in CI / developer builds.
- Requires porting the 15 server route handlers and `src/lib` backend logic from TypeScript to Go (`ADR-016`, `R10`).

## Alternatives Considered

- **Bundle a Node.js runtime or standalone Next.js server alongside Go:** Rejected because shipping two runtimes violates the single-file zero-dependency architecture (`Z8`).
- **Server-rendered Go HTML templates replacing React:** Rejected to preserve the existing interactive React 19 topology canvas, terminal, and studio components.
