# Module: `security`

- **Status:** `PLANNED, no code in this directory`
- **Phase:** `P7` (alongside firewall port in `P6` / Stage 5)
- **Replaces / Integrates:** Class `(c)` LAPI adapter for `CrowdSec` (`[DO NOT BUILD]`) + Class `(a)` port of legacy security-audit, file-integrity, SSH-observer, and simple threat-blocklist scripts ([`docs/TOOL-REPLACEMENT.md`](../../docs/TOOL-REPLACEMENT.md)).

## Purpose

Surfaces host security posture scores, SSH login observation, file-integrity monitoring (FIM), declarative threat blocklists, and `CrowdSec` LAPI decision inspection/control across standalone and `axon`-connected hosts.

## Contract

Implements [`module.v1`](../../docs/contracts/module.v1.md) with its own `/healthz`, `/manifest`, and version.

## Data / Events

- **Tables:** `security_findings`, `security_fim_baselines`, `security_blocklist_entries`, `security_audit_scores`.
- **Events:** Consumes `core.node.anomaly`; emits `security.intrusion.detected`, `security.blocklist.updated`, `security.score.changed`.

## Non-Goals

- Does not replace `CrowdSec`'s behavioral intrusion-prevention engine or community threat intelligence network (`ADR-018`), and never bypasses `axon` firewall anti-lockout guards.
