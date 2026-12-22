# ADR-034: P7 Gated Docker Compose Stacks Module and Optional Docker Engine Boundary

- **Status:** Accepted (`Slice 1a–1d`)
- **Date:** 2026-12-21
- **Deciders:** the project owner
- **Plan Reference:** `Z0`, `Z3`, `Z5`, `Z8`, `N4`, `N7`, `ADR-002`, `ADR-004`, `ADR-010`, `ADR-013`, `ADR-018`, `ADR-026`–`ADR-033`, `docs/contracts/module.v1.md`

## Context

Phase `P7` begins the replacement of Dockge (Class `(a)`) and the legacy TypeScript GitOps Compose deployer (`apps/core-web/src/lib/projects/gitopsDeployer.ts`), which concatenated shell commands directly inside `TIER_1_UNLEASHED` PTY calls. On Linux hosts, Docker socket access and Compose configuration are effectively root-equivalent: privileged containers, host namespaces, sensitive bind mounts, unpinned images, inline secrets, or newline-injected `.env` files can compromise the host or leak credentials. At the same time, base Synapse installations, startup, and CI must never depend on Docker (`Z8`, `N7`), and Docker Engine itself remains permanently an optional external Class `(c)` `[DO NOT BUILD]` runtime (`ADR-010`, `ADR-013`, `ADR-018`).

## Decision

1. **Class `(a)` replacement / Class `(c)` optional Docker boundary (`ADR-010`, `ADR-013`, `ADR-018`, `N7`, `Z8`):** `modules/stacks` replaces Dockge and the legacy TS `gitopsDeployer.ts` control layer while treating Docker Engine strictly as an optional external Class `(c)` runtime. Synapse base installation, startup, and CI never require Docker. When Docker is unavailable (`docker_available == false`), status evaluation cleanly returns `status: "disabled"`, `reason: "docker_engine_unavailable"`, and `degraded: false` without failing or slowing Core (`Z5`).
2. **Root-equivalence security isolation inside a stateless `module.v1` engine (`ADR-002`, `ADR-004`, `N4`):** Pure-Go stdlib Compose parsing (JSON and a strict indentation-based YAML subset), container-escape rejection (`privileged`, host namespaces, forbidden sockets/system/ancestor bind mounts, `cap_add`/`devices`/`unconfined`, unpinned images, inline secrets without echoing values, port overlaps, dependency cycles while permitting validated `network_mode: "service:<peer>"` healthcheck sidecars), `0600`-ready `.env` rendering (loader-var and NUL/CR/LF injection rejection, `[REDACTED_SECRET]` preview), revision diff planning, and container health evaluation execute inside a stateless `module.v1` engine (`modules/stacks`, `package stacks`, `rights: []`, `Cache-Control: no-store`, `X-Synapse-Module-Token`). Production code imports **only** Go standard library packages and `internal/modulecontract` (`0` third-party YAML deps, `0` cross-module Go imports, `0` `os/exec`, `0` `/var/run/docker.sock` reads, `0` outbound network clients, `0` SQLite/Vault access). Every mutating plan sets `requires_checkpoint: true` (`ADR-004`) and computes `required_autonomy_tier` (`TIER_3_SUPERVISED` for `remove`, bind mounts, host ports, or removed services; otherwise `TIER_2_WORKSPACE_JAIL`).
3. **4-slice `P7` vertical delivery plan & `ADR-033` (`P11`) compatibility:**
   - **`Slice 1a`:** `ADR-034` and the stateless `modules/stacks` engine (`48`th first-party Go package; default `--modules` stays `echo`).
   - **`Slice 1b`:** Forward-only SQLite migration `0013_p7_stacks.sql` (`stacks_definitions`, `stacks_revisions`, `stacks_deployments`) and taboo-safe `internal/stackssvc` emitting `stacks.{deployed,redeployed,removed,degraded}` plus read-only symlink-jailed `GitStacks.json` import.
   - **`Slice 1c`:** Opt-in `synapse module stacks` CLI/supervisor wiring, closed-by-default runtime adapter (`SYNAPSE_STACKS_ENABLE_LOCAL_DOCKER=1` / loopback-only `SYNAPSE_STACKS_FAKE_RUNTIME_URL`), authenticated `"mode": "shadow"` `/api/v2/stacks/*` API with header-only `syn_whk_` webhook redeploy, and compiled-binary smoke test.
   - **`Slice 1d`:** Bilingual (`de`/`en`, informal `"du"`) embedded Stacks shadow tab (`ui/` -> `internal/ui/static/`, extracting small `App.tsx` tab/loader helpers first because `App.tsx` is at `558/599` lines).
   - **Post-`P10` `ADR-033` (`P11`) compatibility:** `modules/stacks` governs single-host/node declarative Compose stacks inside standalone Synapse without conflicting with `P11` `modules/workloads`, which orchestrates L2/L3-isolated DMZ LXCs top-down via configurable `image_tag_env` and direct `/sbin/zfs snapshot`.

## Consequences

- `Slice 1a–1d` deliver the offline-testable `48`th and `49`th first-party Go packages (`modules/stacks`, `internal/stackssvc`), Core SQLite migration `0013_p7_stacks.sql`, opt-in `synapse module stacks` CLI/supervisor wiring, closed-by-default runtime adapter (`0` `-v`/`--volumes`, atomic `0600` compose/`.env` staging), authenticated `/api/v2/stacks/*` shadow API + header-only webhook redeploy, and the bilingual (`de`/`en`, informal `"du"`) embedded Stacks shadow tab (`ui/` -> `internal/ui/static/`, `260/260` `scripts/ui-check/` Playwright + WCAG 2.1 AA `axe` checks with loopback fake Docker runtime) with zero `go.mod`/`go.sum`, `ui/src/styles.css`, or taboo-path changes; default `--modules` stays `echo`.
- Running Dockge remains untouched until `P7` passes the mandatory Replacement Gate (parallel shadow run, fault drill, rollback plan, explicit sign-off by the project owner, warm standby, and `[BB-XXX]` record).

## Alternatives Considered

- **Pulling in a third-party YAML library:** Rejected to keep zero new dependencies in `go.mod`/`go.sum` and enforce a fail-closed Compose subset without anchors, aliases, merge keys, custom tags, or multi-document traps.
- **Executing `docker compose` via `os/exec` or reading `/var/run/docker.sock` inside `modules/stacks`:** Rejected (`ADR-018`, `N4`, `Z5`); root-equivalent runtime execution belongs behind explicit Core approval, checkpoints, and future host/`axon` adapters.
- **Retaining legacy `TIER_1_UNLEASHED` shell string concatenation from `gitopsDeployer.ts`:** Rejected due to shell-injection and unchecked root-equivalence risks.
- **Making Docker Engine a base Synapse dependency:** Rejected (`ADR-010`, `Z8`, `N7`).
