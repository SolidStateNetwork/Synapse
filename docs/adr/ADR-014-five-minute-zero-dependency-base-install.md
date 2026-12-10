# ADR-014: Base Installation in Under 5 Minutes, One File, Zero Extra Dependencies (`D7`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D7`, `Z8`

## Context

Today's installation pulls Docker images or requires Node.js/shell scaffolding. For rapid disaster recovery and friction-free customer server provisioning, installing Synapse must be deterministic, verifiable, and independent of language runtimes or container daemons on the target host.

## Decision

Make **"base install in under 5 minutes, one file, no extra dependencies"** (`Z8`) the top-priority engineering constraint across all architectural choices. A fresh Linux host (`amd64` or `arm64`) must go from HTTPS binary download and signature verification through `synapse install` (creating user, directories, `systemd` service, random `0600` master key, and one-time admin token) to first login and a green dashboard in under 5 minutes without pre-installing Node.js, Python, Docker, or PostgreSQL. CI enforces this via an automated fresh-VM timed acceptance test starting in `P2`.

## Consequences

- Directly drives pure-Go embedded SQLite (`ADR-011`), embedded static SPA (`ADR-015`), built-in Go AI provider layer (`ADR-009`), and built-in HTTPS/ACME (`ADR-017`).
- Prohibits any mandatory external runtime dependency in `core` or built-in default modules (`N7`).

## Alternatives Considered

- **Docker-Compose-first installer as the primary supported path:** Rejected because Docker installation and image pulls add failure modes and external runtime coupling; OCI images remain an optional convenience artifact only.
