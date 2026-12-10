# Module: `echo` (Reference `module.v1` Contract Probe)

- **Status:** `IMPLEMENTED (P2b Reference Module)`
- **Target Phase:** `P2b`
- **Classification:** Reference & contract-verification module (`module.v1`)

## Responsibilities

- Provides a minimal, zero-dependency `module.v1` child process (`synapse module echo`) supervised by `internal/modules`.
- Exposes `GET /manifest`, `GET /healthz`, idempotent `POST /v1/events` (`X-Synapse-Idempotency-Key` deduplication), and `POST /v1/echo` over a `0600` Unix domain socket (with `127.0.0.1` loopback HTTP fallback).
- Imports exclusively Go standard library packages and `internal/modulecontract` (`N4`: zero cross-module or Core store/vault imports) and receives only its own `HKDF-SHA256` Vault subkey (`vault:subkey:echo`).
