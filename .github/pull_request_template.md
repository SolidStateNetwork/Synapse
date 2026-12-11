## Summary

- **Blackbox Entry:** `[BB-XXX]`
- **Change Overview:** Briefly describe what changed and why.

## Verification Gates Checklist

- [ ] `gofmt -l` empty and `go vet ./...` passes across all 4 Go workspace modules
- [ ] `cd apps/core-web && npm run lint` and `npm run format:check` (on touched/formatted files) pass
- [ ] `python3 playbooks/scripts/verify-lexicon-completeness.py` (`0` clean-room leaks)
- [ ] `python3 .agents/scripts/render-agent-files.py --check` and `python3 .agents/scripts/verify-skills-lock.py`
- [ ] `bash playbooks/scripts/verify-go-coverage.sh` (`>= 90.0%` per Go package; `-race` verified in Linux CI)
- [ ] `cd ui && npm ci && npm test && npm run build && git diff --exit-code ../internal/ui/static` (`UI-Drift-Check`)
- [ ] `cd apps/core-web && npx tsc --noEmit && npm test && npm run build` (`architecture.test.ts` + `readme.test.ts` included)
- [ ] UI changes only: before/after screenshots inspected at `390x844` and `1440x900` px (`test-results/shots/`, never committed) + `npm run e2e:smoke` / `npm run e2e`

## Governance & Repository Metadata Checks

- **README-Check (`synapse-readme` — product-showcase prose, Light/Dark diagram SVGs `readme:diagrams`, hero-banner & social-preview SVGs `readme:svgs`, and docs UI screenshots `readme:shots` verified):** `updated: yes (<reason>)` / `updated: no (<reason>)`
- **GitHub-Settings-Check (`cd apps/core-web && npm run repo:check`):** `pass` / `pending post-merge repo:apply`
- [ ] **Taboo Boundaries Confirmed:** Zero unapproved edits to Vault/crypto, Auth/middleware, PKI/hub/enrollment/installers, Audit chain, `.github/workflows/release.yml`, `verify-oci-attestations.py`, `LICENSE` copies, `ADR-020`–`ADR-023`, third-party skills, or taboo GitHub settings (Branch Protection/Rulesets, visibility, secrets/variables, Actions permissions, collaborators, webhooks, deploy keys, Pages).
