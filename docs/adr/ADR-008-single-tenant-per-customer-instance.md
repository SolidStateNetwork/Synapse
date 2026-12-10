# ADR-008: Single-Tenant Instance per Customer (`D1`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D1`, `Z2`

## Context

Synapse will be deployed both for the project owner's fleet and for external customers. The `v2.5.0` codebase has project workspaces (`project_id`) but no multi-tenant isolation boundaries across untrusted organizations. Shared multi-tenant SaaS control planes expand blast radius for secrets, mTLS node enrollment, and AI tool execution.

## Decision

Every customer receives a dedicated hosted server running its own isolated, single-tenant Synapse instance (defaulting to the single binary with embedded SQLite). Shared multi-tenant instances are not offered. Nevertheless, `tenant_id` is kept in the database schema from day one (one identifier per customer/instance).

## Consequences

- Strong infrastructure, secret-vault, and PKI blast-radius isolation between customers without complex row-level multi-tenancy in `P2`.
- Consistent `tenant_id` tagging enables clean audit trails, AI token/cost export to the project owner's ERP (`N2`), and an optional read-only cross-instance status overview later (`[OPEN E9]`).
- Requires update channels (`stable`/`beta`/`canary`) and a lightweight customer EULA (`[OPEN E7]`) by `P10`.

## Alternatives Considered

- **Shared multi-tenant control plane:** Rejected due to high security complexity and blast radius across customer nodes and secrets.
- **Omit `tenant_id` completely:** Rejected because retrofitting instance identity into audit logs and ERP usage exports later is more expensive than carrying `tenant_id` from the start.
