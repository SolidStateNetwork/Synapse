# Tool Replacement Classification ("Build Over Buy", `Z0`)

> **Status:** Accepted (`2026-12-10`, [`ADR-013`](./adr/ADR-013-build-over-buy-principle.md) & [`ADR-018`](./adr/ADR-018-do-not-build-security-and-storage-cores.md)).

## 1. Classification & Effort Key

- **Class `(a)` — Replace with Built-In Synapse Module:** Realistic, non-crypto operational capability where native integration reduces moving parts. Subject to the **Replacement Gate**.
- **Class `(b)` — Keep for Now via Adapter or Widget Link:** Controlled or linked from Synapse; candidate for partial replacement later or permanent external link.
- **Class `(c)` — Keep Permanently (`[DO NOT BUILD]`):** Custom re-implementation would be unsafe or unwise (cryptography, proxy data plane, VPN, DNS, deduplicating storage, password manager). Synapse provides adapters or widget tiles only.
- **Effort (`[Estimate]`, module work excluding `P2` foundation):** `S` = up to ~1 week · `M` = ~1–4 weeks · `L` = > 1 month · `–` = no custom replacement built.

## 2. Complete Tool & Capability Matrix

| Current Tool / Capability | Function & Rationale | Class | Effort | Phase | Replacement Gate |
| :--- | :--- | :---: | :---: | :---: | :---: |
| **Uptime Kuma** | HTTP/TCP/TLS checks, uptime history, and alerting (~20–26 monitors today) absorbed by `health`. | `(a)` | `M` | `P3` | Yes |
| **Beszel + Agent** | Host & container metrics; `axon` already collects `procfs` health, extended with DB history and Docker stats in `health`. | `(a)` | `M` | `P3` | Yes |
| **Dozzle** | Read-only live `journald` and Docker log streaming over `axon` in `logs`. | `(a)` | `S` | `P4` | Yes |
| **Dockge** | Docker Compose stack management; ports Synapse's existing TS GitOps deployer into `stacks` (high privilege: requires approval tier + audit). | `(a)` | `M` | `P7` | Yes |
| **Legacy public-status exporter** | Already custom code; becomes built-in `status` module. | `(a)` | `S` | `P3` | Yes |
| **Legacy alert & morning-briefing scripts** | Rules, escalation, quiet hours, and daily summary become `alerts` (`notify`). | `(a)` | `S–M` | `P4` | Yes |
| **Outbound mail from Synapse** | Built-in Go standard-library SMTP client in `alerts` (not a full mail server). | `(a)` | `S` | `P4` | No *(new capability)* |
| **Linux Cockpit (host web GUI)** | Interactive PTY, service control, and safe host upgrades via `axon` + core UI (low priority). | `(a)` | `M` | `P8` | Yes |
| **LiteLLM (evaluated, not deployed)** | Replaced for base installs by thin Go AI provider layer in `ai`; `LiteLLM`/`Bifrost` stay optional external add-ons. | `(a)` | `S–M` | `P5` | No *(not deployed)* |
| **Legacy sentinel AI agent** | Ported into `ai` module (read-only default). | `(a)` | `M` | `P5` | Yes |
| **Legacy operations scripts (~35 Python/Bash)** | Ported step-by-step into `health`, `alerts`, `backup`, `panic`, `security`, `edge`, `status`, and `archive` by value/risk order. | `(a)` | `L` *(total)* | `P3`–`P7` | Yes *(per script group)* |
| **Legacy deploy CLIs (customer web app, web, ERP)** | Canary and rollback orchestration become `deploy` module; target applications themselves remain unchanged. | `(a)` | `M` | `P7` | Yes |
| **ntfy (push server)** | Mobile push delivery infrastructure; Synapse dispatches notifications to it (`[UNVERIFIED]`: mobile push delivery details). | `(b)` | `–` | `P4` | No |
| **Postfix (host mail relay)** | Delivers OS-level host mail; never required for Synapse to start; potentially removable later. | `(b)` | `–` | `P4` | No |
| **Grafana** | Synapse renders fixed standard metric charts (`M`), while ad-hoc custom dashboards stay in Grafana (cloning Grafana would be `L` without benefit). | `(b)` | `M` *(std views)* | `P5`+ | No |
| **Loki + Promtail** | Live logs move to `logs`; long-term high-volume full-text indexing stays Loki (`L`, optional SQLite FTS for small setups `[UNVERIFIED]`; re-evaluate after `P5`). | `(b)` | `L` | `P5`+ | No |
| **IT-Tools, LibreSpeed** | Linked via `widgets` (or retired if unused); rebuilding adds zero cockpit value. | `(b)` | `–` | `P3` | No |
| **Umami (web analytics)** | Customer-facing web analytics, outside operations cockpit scope; linked via `widgets`. | `(b)` | `–` | `P3` | No |
| **CrowdSec (IPS, community lists, bouncers)** | **`[DO NOT BUILD]`** Behavioral detection + community threat feed; controlled via LAPI adapter in `security` alongside existing simple blocklists. | `(c)` | `L` | `P7` | No |
| **Traefik (reverse proxy, TLS, HTTP/3)** | **`[DO NOT BUILD]`** Security-critical proxy core (request smuggling, TLS, rate limits). Retained for fleet and controlled via `edge` (`M`); standalone Synapse only terminates its own HTTPS (`D10`). | `(c)` | `L` *(core)* / `M` *(adapter)* | `P7` | No |
| **NetBird (overlay mesh VPN, OIDC IdP)** | **`[DO NOT BUILD]`** VPN/identity data plane. `axon` mTLS replaces it only for management RPCs, not human user access (re-evaluate only after `P9`). | `(c)` | `L` | `P7` | No |
| **WireGuard (`wg0`, Linux kernel)** | **`[DO NOT BUILD]`** Kernel tunnel and independent break-glass access; stays strictly independent of Synapse. | `(c)` | `–` | — | No |
| **AdGuard Home (DNS filter, DoH/DoT/DNSSEC)** | **`[DO NOT BUILD]`** Security-critical DNS server; Synapse manages rules via API adapter in `edge` (`S–M`). | `(c)` | `L` | `P7` | No |
| **Proxmox VE + ZFS** | **`[DO NOT BUILD]`** Hypervisor and storage subsystem; inspected/controlled via API adapter (`M`). | `(c)` | `M` *(adapter)* | `P7` | No |
| **Proxmox Backup Server (PBS)** | **`[DO NOT BUILD]`** Deduplicating, encrypted backup storage engine. Synapse only orchestrates schedules, verification, and restore drills in `backup` (`M`). | `(c)` | `L` *(engine)* / `M` *(orch.)* | `P6` | No |
| **Vaultwarden** | **`[DO NOT BUILD]`** Human password manager with client apps and audited crypto. Synapse Vault stores machine secrets only. | `(c)` | `L` | `P3` *(widget)* | No |
| **Docker Engine** | **`[DO NOT BUILD]`** External container runtime for workloads; needed only by `stacks` when present, never for base install. | `(c)` | `–` | `P7` | No |
| **Custom Cryptography** | **`[DO NOT BUILD]`** Strictly prohibited (`N1`); use Go `crypto/*` and `golang.org/x/crypto` only, with external review of Vault KDF (`R9`). | `(c)` | `–` | `P2` | No |

## 3. Governing Rules

1. **Clear Utility & Non-Criticality Test:** A third-party tool enters class `(a)` only when native integration removes moving parts or operational friction **and** custom implementation is not security-critical.
2. **Mandatory Replacement Gate:** Every class `(a)` cut-over requires `>= 14` days (`[Estimate, OPEN E16]`) of matching parallel shadow operation, at least one alert/fault drill caught by both tools, a rollback plan, explicit sign-off by the project owner, `30` days warm standby with snapshot, and a `[BB-XXX]` Blackbox record.
3. **Honest Red List (`[DO NOT BUILD]`):** Proxies, VPNs, DNS servers, cryptographic primitives, deduplicating storage engines, human password managers, and IPS engines are never rewritten; Synapse builds adapters and visibility only.
4. **Maintenance Discipline (`R12`):** Every custom module adds long-term maintenance surface. Any newly proposed built-in replacement requires a concise ADR documenting benefit, effort, and fallback before coding starts.
