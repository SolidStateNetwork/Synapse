## 3. Public Clean-Room Policy

- **Zero Private Infrastructure or Secrets:** Never commit API tokens, private keys (`*.key`), `Secrets.enc`, `ca.key`, `.env` files, local workstation user paths (`/home/<username>/...`), real server IP addresses or private subnets, internal fleet hostnames or domains, legacy private script filenames, or personal names and email addresses (refer only to `"the project owner"`).
- **Multi-Layer Enforcement:** Every change must pass all clean-room checks before push:
  1. `python playbooks/scripts/verify-lexicon-completeness.py` (scans all tracked text files, including `.agents/skills/**`, for forbidden patterns and bloat paths).
  2. `.githooks/pre-commit` (blocks staged keys, bearer tokens, `/home/$USER`, internal IPs/domains/hostnames, and oversized `.go`/`.ts`/`.tsx` files; enable locally via `git config core.hooksPath .githooks`).
  3. The repository `git grep` clean-room test in `apps/core-web/src/__tests__/synapse.test.ts` and the CI secret/leak scan in `.github/workflows/ci.yml`.
