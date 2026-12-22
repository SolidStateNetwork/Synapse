# Module: `stacks`

- **Status:** `IMPLEMENTED (P7 Slice 1a–1d: stateless engine + Core 0013 & internal/stackssvc + opt-in CLI/API/webhook + bilingual embedded Stacks shadow UI)`
- **Phase:** `P7` (followed by Replacement Gate for Dockge)
- **ADR:** [`ADR-034`](../../docs/adr/ADR-034-p7-gated-compose-stacks-module-and-docker-boundary.md)
- **Replaces / Integrates:** Class `(a)` — replaces Dockge and the legacy TypeScript `gitopsDeployer.ts` control layer; integrates with optional external Docker Engine (`(c)` `[DO NOT BUILD]`, [`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Provides the stateless, shell-free, fail-isolated `module.v1` Docker Compose stacks engine (`package stacks`, `rights: []`, Go standard library + `internal/modulecontract` only, `0` `os/exec`, `0` `/var/run/docker.sock` reads, `0` SQLite/Vault access, `0` third-party YAML deps). Because Docker control is root-equivalent on Linux hosts, every Compose spec, `.env` payload, and revision plan passes deterministic container-escape, secret-leak, checkpoint (`ADR-004`), and autonomy-tier (`ADR-002`) guardrails.

## Contract & Endpoints

Implements [`module.v1`](../../docs/contracts/module.v1.md) with `Cache-Control: no-store` on every response, constant-time `X-Synapse-Module-Token` checks, strict `DisallowUnknownFields()` decoding (`413` over `1 MiB`), and `0600` Unix domain socket (`--listen-unix` / `--socket`) or loopback-only TCP (`--listen-tcp` / `--listen`) transport:

- `GET /healthz` and `GET /manifest` (`rights: []`, `ui_entries: [{"id":"stacks","title":"Stacks","route":"/modules/stacks","category":"operations"}]`)
- `POST /v1/validate-compose` — parses canonical JSON or a strict indentation-based Compose YAML subset (rejecting tabs, anchors, aliases, merge keys, custom tags, multi-doc markers, duplicate sibling keys, and unknown keys with line-numbered issues), enforces root-equivalence guardrails (`privileged`, host namespaces, forbidden sockets/system/ancestor bind mounts, `cap_add`/`devices`/`unconfined`, unpinned images, inline secrets with zero value echoes, port conflicts, dependency cycles while allowing validated `network_mode: "service:<peer>"` sidecars), emits non-blocking warnings, and returns deterministic `startup_order`, `referenced_vars`, and `normalized_sha256`.
- `POST /v1/render-env` — validates `stack_id`, env keys (`<= 128`), rejects loader/shell keys (`LD_PRELOAD`, `PATH`, `IFS`, `BASH_ENV`, `ENV`, `PROMPT_COMMAND`, `SYNAPSE_STACK_ID`) and NUL/CR/LF/control chars, escapes `\`, `"`, and `$`, and returns `rendered_env`, `env_sha256`, `injected_secret_keys`, and `[REDACTED_SECRET]` `scrubbed_preview`.
- `POST /v1/plan-revision` — computes desired-vs-current diff (`create` | `noop` | `update` | `remove` | `invalid`), sets `requires_checkpoint: true` on every mutating action, and assigns `TIER_3_SUPERVISED` for `remove`, bind mounts, host ports, or removed services (otherwise `TIER_2_WORKSPACE_JAIL`).
- `POST /v1/evaluate-status` — returns `status: "disabled"`, `reason: "docker_engine_unavailable"`, `degraded: false` when Docker is absent (`ADR-010`, `N7`); otherwise classifies per-service and overall health (`deployed` | `starting` | `stopped` | `degraded`, `emit_event: "stacks.degraded"`).

## Core Integration & Delivered Slices (`Slice 1a`–`1d`)

- **Core (`Slice 1b`, delivered):** Forward-only SQLite migration `0013_p7_stacks.sql` (`LatestSchemaVersion = 13`: secret-free, `rendered_env`-free, `start_command`-free `stacks_definitions`, `stacks_revisions`, `stacks_deployments`) and fail-isolated `internal/stackssvc` (`49`th first-party Go package; zero `modules/*`/`internal/vault`/`internal/auth`/`os/exec` production imports per `N4`), enforcing `INFO-01` (atomic `0600` `.env` staging inside `0700` `<DataDir>/stacks/<stack_id>/`, zero `rendered_env` persistence/logging), `INFO-02` (read-only symlink-jailed `GitStacks.json` import stripping `start_command` and raw webhook hashes), `ADR-002` approval gates, `ADR-004` Pre-Flight Checkpoints, transition-only `stacks.degraded` emission, and constant-time hashed `syn_whk_` webhook redeploys.
- **Events (`Slice 1b`, delivered):** `stacks.deployed`, `stacks.redeployed`, `stacks.removed`, `stacks.degraded`.
- **CLI/API (`Slice 1c`, delivered):** opt-in `synapse module stacks` CLI/supervisor, closed-by-default runtime adapter (`SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER=1` / loopback-only `SYNAPSE_STACKS_FAKE_RUNTIME_URL`), authenticated `"mode": "shadow"` `/api/v2/stacks/*` shadow API, and header-only `syn_whk_` webhook redeploy endpoint (default `--modules` stays `echo`).
- **Embedded UI (`Slice 1d`, delivered):** bilingual (`de`/`en`, informal `"du"`, `0` formal `"Sie"`) Stacks shadow tab in `ui/` (`shadowSnapshot.ts`, `stacksApi.ts`, `stacksHelpers.ts`, `i18n/stacks{En,De}.ts`, `components/Stacks{Forms,Views}.tsx`), deterministically rebuilt into `internal/ui/static/` and verified across the `260/260` `scripts/ui-check/` Playwright + WCAG 2.1 AA `axe` matrix with a loopback fake Docker runtime.

## Non-Goals

- Never makes Docker a prerequisite for base Synapse installation, startup, or CI (`Z8`, `N7`), and never builds a container runtime.
