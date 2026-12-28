# 🚀 Playbook 02 — Local 2-Container Lab & Release Rollout (SOP)

This playbook describes the workflow for live testing in the local **2-Container Lab (`containers/`)** and the standardized GitHub release process.

---

## 1. Local 2-Container Lab (`containers/manage.sh`)

Synapse includes an isolated 2-container environment under [`containers/`](../containers/):
- **Container 1 (`synapse-core`):** Runs `core-gateway` (`:8081` HTTP enrollment, `127.0.0.1:8082` control API, `:8443` mTLS) and the Next.js 15 standalone WebUI (`:3000`) as `UID/GID 10001` in Docker Compose mode.
- **Container 2 (`synapse-muscle`):** Runs the `axon` agent (`node_id: "local-muscle"`, `TIER_1_UNLEASHED`) as `UID/GID 10001` in Docker Compose mode, automatically requests a one-time enrollment token inside `synapse-core` without exposing tokens in host or container CLI arguments, and connects over mTLS 1.3 (`:8443`).
- **Rootless Fallback (`synapse-core-container` / `synapse-muscle-container`):** When Docker is unavailable, `manage.sh` falls back to `systemd-run --user` with `/usr/bin/unshare --user --map-root-user` (mapped UID `0` inside the user namespace) and host-side `LAB_JOIN_TOKEN` passing.
- **Named Docker Volumes (`containers/docker-compose.yml`):** Persistent state uses named volumes (`synapse_lab_core_data:/var/lib/synapse`, `synapse_lab_muscle_config:/etc/axon`, `synapse_lab_muscle_workspaces:/opt/axon/workspaces`) so Docker automatically initializes `0700` `10001:10001` ownership.

### Key Commands:
```bash
# Build, start/restart, and verify live container health
bash containers/manage.sh up
bash containers/manage.sh restart

# Inspect status of Core-Gateway (:8081/healthz), WebUI (:3000/api/health) & Muscle nodes
bash containers/manage.sh status

# Tail container logs (via Docker Compose logs --tail=30 when Docker is active)
bash containers/manage.sh logs

# Stop containers while preserving named volumes
bash containers/manage.sh stop

# Stop containers and remove named volumes plus local namespace artifacts
bash containers/manage.sh clean
```

---

## 2. Single-Source Version Bump (Release Preparation)

When preparing a new release (`vX.Y.Z`), synchronize all version references across the repository:
1. `apps/core-web/src/lib/version.ts` (`SYNAPSE_SEMVER = "X.Y.Z"`)
2. `apps/core-web/package.json` & `packages/mcp-server/package.json` (`"version": "X.Y.Z"`)
3. `apps/core-gateway/main.go` (`gatewayVersion = "vX.Y.Z"`)
4. `agents/axon/cmd/axon/main.go` (`version = "vX.Y.Z"`)
5. `containers/core/Dockerfile`, `containers/muscle/Dockerfile`, `containers/docker-compose.yml` & `containers/manage.sh`
6. `SECURITY.md` (`X.Y.x` supported series checked by `apps/core-web/src/__tests__/api-routes.test.ts`), `CHANGELOG.md`, and `apps/core-web/src/__tests__/api-routes.test.ts` (`vX.Y.Z` assertions)
7. `memory/PROJECT_STATE.md`, `memory/MILESTONES.md`, and `memory/BLACKBOX.md` (`[BB-XXX]`)

---

## 3. Clean-Room Check, Git Tag, Container Rollout & CI Verification

```bash
# 1. Run Pre-Commit & Lexicon Clean-Room verification
bash .githooks/pre-commit
python3 playbooks/scripts/verify-lexicon-completeness.py

# 2. Commit & push annotated release tag
git add -A
git commit -m "feat(vX.Y.Z): <concise English release summary>"
git tag -a vX.Y.Z -m "Synapse vX.Y.Z — <Release Title>"
git push origin main
git push origin vX.Y.Z

# 3. Update local containers to vX.Y.Z
bash containers/manage.sh restart

# 4. Verify GitHub Actions CI & Release workflows complete with 0 errors
#    Pull requests run the same docker-container builder, provenance, and SBOM as a publish,
#    then export OCI archives instead of pushing to GHCR. The workflow does not create git tags.
#    Publishing happens when an existing `vX.Y.Z` tag is pushed, or via workflow_dispatch of that tag.
```
