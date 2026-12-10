# ADR-022: Go Core Authentication Schema — Argon2id, `__Host-` Sessions, CSRF, Vault TOTP & RBAC

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `E19`, `R9`, `R16`, `R17`, `D9`

## Context

`P1c` (`v2.5.1`) closed unauthenticated access in `core-web` and `core-gateway`, but `apps/core-web/src/lib/auth.ts` still relies on salted single-pass `SHA-256` password hashes and plaintext 2FA PINs in `.synapse-auth.json` (`R17`). For the rebuilt Go Core (`cmd/synapse`), authentication, session management, multi-factor secrets, CSRF protection, and role-based access control must meet modern cryptographic standards without storing plaintext credentials or session tokens in SQLite.

## Decision

Establish the canonical Go authentication and authorization schema in `internal/auth` (backed by `internal/store`, `internal/vault`, and `internal/audit`):

1. **Password Hashing (`Argon2id`):** Hash passwords (`12`–`256` bytes) via `golang.org/x/crypto/argon2` (`BSD-3-Clause`) using OWASP-aligned parameters (`m=65536` KiB / `64 MiB`, `t=3` iterations, `p=4` lanes, 16-byte CSPRNG salt, 32-byte tag) encoded as self-describing PHC strings (`$argon2id$v=19$m=65536,t=3,p=4$<salt>$<hash>`). Verify in constant time (`crypto/subtle.ConstantTimeCompare`), running a dummy Argon2id hash when a username is unknown to prevent timing enumeration, paired with sliding-window login rate limiting (`429 Too Many Requests` + `Retry-After`).
2. **First-Start Bootstrap Token:** When zero users exist, generate an exclusive `0600` `<SYNAPSE_DATA_DIR>/.synapse-setup.token` file. `POST /api/v2/auth/setup` validates it in constant time, unlinks the token file, and returns `403 Forbidden` on any subsequent replay.
3. **Sessions & `__Host-` Cookie:** Issue 256-bit CSPRNG session tokens (`12 h` default TTL) in cookie `__Host-synapse_session` with `Path=/`, no `Domain`, `HttpOnly`, `Secure`, and `SameSite=Lax`. Store only `SHA-256(token)` in SQLite `sessions`.
4. **CSRF Protection:** Bind a per-session CSRF token derived via `HMAC-SHA256` under an `HKDF-SHA256` Vault subkey (`auth-csrf`) over the session ID and token digest. Require `X-CSRF-Token` (verified in constant time, plus `Origin` host check when present) on every authenticated state-changing request (`POST`/`PUT`/`PATCH`/`DELETE`), including `/api/v2/auth/logout` and `/api/v2/auth/totp`.
5. **Vault-Encrypted RFC 6238 TOTP & Recovery Codes:** Encrypt 160-bit TOTP secrets (`HMAC-SHA1`, 6 digits, 30 s step, `±1` skew window, replay-guarded by last accepted time-step counter) inside `internal/vault` under an `HKDF-SHA256` `auth-totp` subkey. Upon TOTP activation, issue 8 single-use CSPRNG recovery codes stored only as Vault-keyed `HMAC-SHA256` digests and consumed atomically on use.
6. **RBAC (`admin` / `operator`):** Enforce two roles: `admin` (full control, user management, `/api/v2/audit`) and `operator` (authenticated read-only inspection such as `/api/v2/nodes` and own session/TOTP management; `403 Forbidden` on admin endpoints).

## Consequences

- Resolves `R9`, `R17`, and the Go Core portion of `E19` with zero plaintext secrets, passwords, TOTP keys, recovery codes, or raw session tokens in SQLite.
- In `P2a`, `cmd/synapse` runs parallel on loopback (`127.0.0.1:8090`); the transitional TypeScript auth in `apps/core-web` remains active until the `P2b` Strangler proxy switch-over.

## Alternatives Considered

- **`bcrypt` (`golang.org/x/crypto/bcrypt`):** Acceptable legacy KDF, but lacks configurable memory hardness against GPU/ASIC cracking and truncates inputs at 72 bytes.
- **Stateless JWT session cookies:** Rejected because immediate server-side revocation on logout, password rotation, or compromise requires stateful session tracking anyway.
