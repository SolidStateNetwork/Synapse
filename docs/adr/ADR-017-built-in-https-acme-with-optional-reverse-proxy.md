# ADR-017: Built-In HTTPS/ACME Allowed; Reverse Proxy Retained in Fleet (`D10`)

- **Status:** Accepted
- **Date:** 2026-12-10
- **Deciders:** the project owner
- **Plan Reference:** `D10`, `E18`, `R14`

## Context

A single-binary customer server (`Z8`) should be reachable securely over HTTPS right after `synapse install` without forcing the customer to install and configure Nginx, Caddy, or Traefik first. At the same time, the project owner's multi-service fleet already terminates edge traffic through a dedicated reverse proxy (`Traefik`).

## Decision

Allow built-in HTTPS termination and automatic certificate management in the Go Core using `golang.org/x/crypto/acme/autocert` (`BSD-3-Clause`, supporting Let's Encrypt and any ACME CA) as well as internal CA certificates. Support running behind an external reverse proxy as a first-class mode: in the project owner's fleet, the existing reverse proxy remains in front of Synapse, whereas standalone customer hosts without a proxy terminate HTTPS directly in Synapse. Synapse does not become a general-purpose reverse proxy for third-party apps.

## Consequences

- Fulfils zero-dependency secure startup on standalone customer VMs (`Z8`) while preserving established edge security in the owner's fleet.
- Slightly widens internet-facing HTTP surface when exposed directly (`R14`), mitigated by using Go's standard `crypto/tls`, strict timeouts, security headers from Go, and keeping reverse-proxy mode available.

## Alternatives Considered

- **Require an external reverse proxy on every installation:** Rejected because it breaks the one-file `< 5 min` zero-dependency install (`Z8`).
- **Replace the fleet edge reverse proxy with a custom Go proxy inside Synapse:** Rejected (`ADR-018`, `[DO NOT BUILD]`).
