# Toolchain Matrix & Dependency Inventory

> **Status:** Updated `2026-12-11` (`P2c`, [`ADR-019`](./adr/ADR-019-unify-go-toolchain-on-current-stable.md), [`ADR-025`](./adr/ADR-025-deb-rpm-packaging-synapse-install-and-fresh-vm-gate.md)). Go toolchain unified on `1.27.5`; `nfpm` pinned at `v2.49.1` (`MIT`) as a build-time-only CLI via `GOWORK=off go run`; `go.mod` and npm dependencies remain unchanged.

## 1. Current Toolchain Matrix

| Location | Current Version | Notes |
| :--- | :--- | :--- |
| `go.work`, `go.mod`, `proto/go.mod`, `apps/core-gateway/go.mod`, `agents/axon/go.mod` | `go 1.27.5` | Unified across workspace and all four Go modules (`ADR-019`, `ADR-020`, `ADR-022`). Root `go.mod` (`cmd/synapse` + `internal/*`) adds `modernc.org/sqlite` and `golang.org/x/crypto`. |
| `.github/workflows/ci.yml`, `.github/workflows/release.yml` | Go `1.27.5` | CI and release workflows build and run `-race -cover` under Go `1.27.5`. |
| `apps/core-gateway/Dockerfile`, `containers/core/Dockerfile`, `containers/muscle/Dockerfile` | `golang:1.27.5-alpine` (`alpine:3.20`) | Container Go builder stages pin the exact patch tag matching `go.mod` (`1.27.5`). |
| `.github/workflows/ci.yml`, `apps/core-web/Dockerfile`, `containers/core/Dockerfile` | Node.js `22` (`node:22-alpine`) | `package.json` `engines.node` declares `>=20.0.0`. |
| `ui/package.json` (`internal/ui/static/`) | Vite `^6.2.0`, `@vitejs/plugin-react` `^4.3.4`, React `19.0.0`, TypeScript `^5.7.2` | Build-time-only embedded SPA toolchain (`ADR-023`, `E2`); `0` target-host dependencies (`embed.FS`). |
| `scripts/packaging/build-packages.sh` (`packaging/nfpm.yaml`) | `github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.1` | Build-time-only `.deb` / `.rpm` packager (`MIT`, `ADR-025`); invoked via `GOWORK=off go run` without modifying `go.mod`/`go.sum`. |
| `apps/core-web/package.json` | Next.js `^15.5.28`, React `^19.0.0`, TypeScript `^5.7.2` | Current standalone `v2.5.1` UI + API runtime prior to `P2c`–`P7` migration. |

> **Unified Go `1.27.5` Toolchain (`ADR-019`):** All workspace modules, container builder stages, and GitHub Actions workflows pin the exact patch version `1.27.5` (replacing the former `1.23` vs. `1.24` split from `BB-021`). Bumping Go requires one atomic PR updating every row in this matrix and passing the `>= 90%` Go coverage gate and Docker builds in CI.

## 2. Target Host Baseline Requirements (`Z8`)

To start the rebuilt Synapse Core (`P2`+), a host requires **only**:
- Linux (`amd64` or `arm64`), the single signed `synapse` binary (`CGO_ENABLED=0`), and a writable data directory.
- `systemd` is recommended for service supervision, not mandatory.
- Outbound internet access is needed only when calling external AI APIs, requesting public ACME certificates, or running `synapse update`.

## 3. Planned Dependency & Component Table (Plan Section 4.9)

| Component / Library | Purpose | License | Verified | Requirement Tier | Planned Phase |
| :--- | :--- | :--- | :---: | :--- | :---: |
| **Go stdlib + `embed` (`go:embed`)** | Core HTTP/TLS, SMTP client, static SPA embedding | `BSD-3-Clause` | Yes | Required (Built-in) | `P2` |
| **`golang.org/x/crypto`** | `Argon2id`, `HKDF-SHA256`, `PBKDF2-SHA256` (`P2a`, `ADR-022`), and built-in HTTPS/ACME (`D10`) | `BSD-3-Clause` | Yes *(in `go.mod`)* | Required (Built-in) | `P2a` / `P2b` |
| **`modernc.org/sqlite`** | Pure-Go embedded SQLite engine (`CGO_ENABLED=0`, WAL `_pragma` verified in `P2a`, `ADR-020`) | `BSD-3-Clause` | Yes *(in `go.mod`)* | Required (Built-in) | `P2a` |
| **`hashicorp/yamux` + `creack/pty`** | Existing `core-gateway` / `axon` mTLS stream multiplexing & node PTYs | `MPL-2.0` / `MIT` | Yes *(in `go.mod`)* | Required (Built-in / `axon`) | Existing (`v2.5.0`) |
| **Built-in SQL migrator** *(ref: `pressly/goose`)* | Dual-tested SQLite/PostgreSQL schema migrations (~200-line runner first) | Own (`goose`: `MIT`) | Yes | Required (Built-in) | `P2` |
| **Built-in Go AI provider client** *(opt. `openai-go`, `anthropic-sdk-go`, `go-genai`)* | OpenAI-compatible, Anthropic Messages, Gemini, Ollama, xAI (`[UNVERIFIED]` xAI docs) | Own (SDKs: `Apache-2.0`) | Yes *(xAI `[UNVERIFIED]`)* | Required (Built-in; SDKs optional) | `P5` |
| **Chat UI primitives** (`assistant-ui` / `LibreChat` / `vercel/chatbot`) | Permissive UI building blocks if reused (`[OPEN E12]`, zero Open WebUI code) | `MIT` / `Apache-2.0` | Yes *(re-check per file)* | Optional (Build-time UI) | `P5` |
| **`nfpm` (`v2.49.1`)** | Packaging zero-dependency `.deb` and `.rpm` artifacts (`scripts/packaging/build-packages.sh`, `ADR-025`) | `MIT` | Yes *(pinned `v2.49.1`, build-time only)* | Build/CI tool | `P2c` *(Done)* |
| **`GoReleaser`** | Multi-arch release automation (`[UNVERIFIED]`: detailed pipeline fit) | `MIT` | Partial `[UNVERIFIED]` | Optional Build/Release tool | `P2` |
| **`minisign` (`Ed25519`)** | Cryptographic release signature verification (`ADR-021`, rollout in `P3`) | `ISC` | Yes | Build/Release + pure-Go verifier | `P3` |
| **`axon` node binary** | Optional outbound-mTLS Linux remote execution & telemetry agent | Repo license | Yes | Optional Add-on | Existing / `P3` (`v3`) |
| **PostgreSQL driver & server** | Optional shared database for active/passive HA or high node counts (`D4`) | Permissive / `PostgreSQL` | Yes | Optional Add-on | `P2` *(store)* / `P8` *(HA)* |
| **Transitional `legacy` Next.js server** | Interim proxy target for unported `/api/*` routes during Strangler port (`D9`, retired in `P7`) | Repo license | Yes | Optional Transitional Add-on | `P2`–`P7` |
| **NATS JetStream** | High-scale event transport for very large node fleets | `Apache-2.0` | Yes | Optional Future Add-on | `P8`+ |
| **`LiteLLM` or `Bifrost`** | Optional external OpenAI-compatible AI gateway (`Bifrost` OSS/Enterprise boundary `[UNVERIFIED]`, `core` needs Go `1.27.4`) | `MIT`+Ent. / `Apache-2.0` | Partial `[UNVERIFIED]` | Optional Add-on | `P8` |
| **Ollama** | Local on-host LLM inference via OpenAI-compatible endpoint | `MIT` | Yes | Optional Add-on | `P5` |
| **Docker Engine** | Workload container runtime for `stacks` and optional `FROM scratch` OCI image | `Apache-2.0` | Yes | Optional Add-on | `P7` |
| **External fleet adapters** (`Traefik`, `ntfy`, `Grafana`/`Loki`, `CrowdSec`, `PBS`, `Proxmox`, `AdGuard`, `NetBird`) | Retained class `(b)`/`(c)` services controlled via APIs or linked via `widgets` | Upstream licenses | Yes | Optional Add-ons | `P3`–`P7` |
| **External providers & systems** | Model APIs (OpenAI, Anthropic, Gemini, xAI), ACME CA, DNS API, SMTP relay, kernel WireGuard, customer apps & ERP, GitHub/GHCR | External terms | — | External Services | `P2`–`P10` |
