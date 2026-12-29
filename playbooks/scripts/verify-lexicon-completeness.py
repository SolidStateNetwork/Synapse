#!/usr/bin/env python3
"""
verify-lexicon-completeness.py — Single-Repo Clean-Room & Lexicon Verifier for SolidStateNetwork/Synapse
Ensures:
1. All mandatory streamlined governance, memory, architecture, rebuild-doc, rule, skill, and playbook files exist.
2. memory/BLACKBOX.md stays within the 650-line ceiling before archive rotation.
3. Deleted cross-repo bloat and duplicate instruction files do not reappear.
4. Zero leaked infrastructure IPs, internal mesh domains, local workstation paths, or cross-repo sibling references in tracked files.
"""
from __future__ import annotations

import re
import subprocess
import sys
from pathlib import Path

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
if hasattr(sys.stderr, "reconfigure"):
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")

ROOT = Path(__file__).resolve().parents[2]
MAX_BLACKBOX_LINES = 650

REQUIRED_FILES = [
    "README.md", "AGENTS.md", "CLAUDE.md", "GEMINI.md", ".editorconfig",
    ".github/copilot-instructions.md", ".github/repo-settings.json",
    ".github/pull_request_template.md", ".github/release.yml", ".github/CODEOWNERS",
    ".github/ISSUE_TEMPLATE/bug.yml", ".github/ISSUE_TEMPLATE/task.yml", ".github/ISSUE_TEMPLATE/config.yml",
    ".agents/environment.json", ".agents/hooks.json",
    ".agents/scripts/run-lexicon-hook.sh", ".agents/scripts/runtime_env.py", ".agents/scripts/session-start-lexicon.py",
    ".agents/scripts/stop-verify-git.py", ".agents/scripts/test_hooks.py", ".agents/scripts/test_windows_guardrails.py",
    ".agents/scripts/render-agent-files.py", ".agents/scripts/verify-skills-lock.py",
    ".agents/rules/00-core-isolation-and-language.md", ".agents/rules/10-quality-gates.md",
    ".agents/rules/20-clean-room.md", ".agents/rules/30-git-workflow.md",
    ".agents/rules/40-memory-and-handover.md", ".agents/rules/50-architecture-compliance.md",
    ".agents/rules/60-skills-and-rule-precedence.md", ".agents/rules/70-final-report.md",
    ".agents/rules/reference/governance-details.md", "skills-lock.json",
    ".agents/skills/axon-safe-update/SKILL.md", ".agents/skills/blackbox-entry/SKILL.md",
    ".agents/skills/copywriting/SKILL.md", ".agents/skills/panic-runbook/SKILL.md",
    ".agents/skills/synapse-goldfish/SKILL.md", ".agents/skills/synapse-module-contract/SKILL.md", ".agents/skills/synapse-orchestrator/SKILL.md", ".agents/skills/synapse-readme/SKILL.md",
    ".agents/skills/synapse-release/SKILL.md", ".agents/skills/synapse-text/SKILL.md",
    ".agents/skills/synapse-ui/SKILL.md", ".prettierrc", ".prettierignore", ".githooks/pre-commit",
    "memory/PROJECT_STATE.md", "memory/MILESTONES.md", "memory/BLACKBOX.md",
    "architecture/00-product-vision.md", "architecture/01-tech-stack-and-monorepo.md",
    "architecture/02-mtls-tunnel-and-axon-agent.md", "architecture/03-ai-orchestrator-and-mcp-server.md",
    "architecture/04-resilience-security-and-ota.md",
    "docs/README.md", "docs/VISION.md", "docs/ARCHITECTURE.md", "docs/ROADMAP.md", "docs/DECISIONS.md",
    "docs/OPEN-QUESTIONS.md", "docs/TOOL-REPLACEMENT.md", "docs/DEPENDENCIES.md", "docs/RISKS.md",
    "docs/REPORT_TEMPLATE.md", "docs/ENVIRONMENTS.md", "docs/CAPABILITIES.md", "docs/INSTALL.md", "docs/DEVELOPMENT.md",
    "docs/MINISIGN.md", "docs/REPLACEMENT_GATES.md",
    "docs/adr/ADR-019-unify-go-toolchain-on-current-stable.md", "docs/adr/ADR-020-pure-go-sqlite-driver-and-forward-only-migrations.md", "docs/adr/ADR-021-release-binary-signing-with-minisign.md", "docs/adr/ADR-022-go-core-auth-sessions-csrf-totp-and-rbac.md", "docs/adr/ADR-023-embedded-ui-stack-vite-react-spa.md", "docs/adr/ADR-024-strangler-stage-1-front-door-session-bridge-and-acme.md", "docs/adr/ADR-025-deb-rpm-packaging-synapse-install-and-fresh-vm-gate.md", "docs/adr/ADR-028-p4-alerts-engine-and-notify-consolidation.md",
    "docs/adr/ADR-029-p4-readonly-logs-module-and-secret-scrubbing.md", "docs/adr/ADR-030-p5-go-ai-provider-module-and-fail-isolated-execution.md", "docs/adr/ADR-031-p6-backup-orchestration-module-and-pbs-adapter-boundary.md", "docs/adr/ADR-032-p6-break-glass-panic-module-and-no-core-fallback.md", "docs/adr/ADR-033-p11-additive-headless-bff-and-workloads-module.md", "docs/adr/ADR-034-p7-gated-compose-stacks-module-and-docker-boundary.md", "docs/adr/ADR-035-p7-canary-application-deploy-module-and-rollback-contract.md", "docs/adr/ADR-036-p7-edge-control-adapters-and-certificate-monitor.md", "docs/adr/ADR-037-p7-security-posture-fim-and-crowdsec-lapi-boundary.md", "docs/adr/ADR-038-p7c-stage6-blueprints-playbooks-update-and-mcp-bridge.md", "docs/adr/ADR-039-p8-long-term-telemetry-archive-and-compliance-module.md", "docs/adr/ADR-040-p8-core-ab-self-update-and-replacement-gate-verifier.md", "docs/adr/ADR-041-p8-host-cockpit-standard-charts-and-erp-usage-export.md", "docs/adr/ADR-042-opt-in-embedded-mtls-gateway-listeners-in-single-binary-core.md",
    "docs/contracts/module.v1.md", "docs/contracts/workloads.p11.md",
    "docs/readme/hero-banner-light.svg", "docs/readme/hero-banner-dark.svg", "docs/readme/social-preview.svg",
    "docs/readme/diagrams/operator-workflow-light.svg", "docs/readme/diagrams/architecture-light.svg",
    "docs/readme/shots/dashboard-1440-dark.png", "docs/readme/shots/dashboard-390-dark.png",
    "scripts/readme/diagrams/operator-workflow.mmd", "scripts/readme/build-svgs.mjs", "scripts/readme/render-diagrams.mjs",
    "scripts/readme/svg-primitives.mjs", "scripts/readme/svg-diagrams.mjs", "scripts/readme/capture-screenshots.mjs",
    "scripts/repo/github-settings.mjs",
    "modules/README.md", "modules/alerts/README.md", "modules/notify/README.md", "modules/logs/README.md", "modules/ai/README.md", "modules/backup/README.md", "modules/panic/README.md", "modules/stacks/README.md", "modules/deploy/README.md", "modules/edge/README.md", "modules/security/README.md", "modules/archive/README.md", "modules/workloads/README.md",
    "modules/alerts/alerts.go", "modules/alerts/process.go", "modules/alerts/evaluate.go", "modules/alerts/evaluate_validate.go", "modules/alerts/briefing.go", "modules/alerts/deliver.go", "modules/alerts/smtp.go",
    "modules/logs/logs.go", "modules/logs/process.go", "modules/logs/scrub.go", "modules/logs/sources.go", "modules/logs/query.go", "modules/logs/burst.go",
    "modules/ai/ai.go", "modules/ai/process.go", "modules/ai/scrub.go", "modules/ai/providers.go", "modules/ai/anthropic.go", "modules/ai/complete.go", "modules/ai/triage.go",
    "modules/backup/backup.go", "modules/backup/process.go", "modules/backup/schedule.go", "modules/backup/pbs.go", "modules/backup/archive.go", "modules/backup/drill.go",
    "modules/panic/panic.go", "modules/panic/process.go", "modules/panic/totp.go", "modules/panic/transition.go", "modules/panic/breakglass.go",
    "modules/stacks/stacks.go", "modules/stacks/process.go", "modules/stacks/compose_parse.go", "modules/stacks/compose_ast.go", "modules/stacks/validate.go", "modules/stacks/validate_net_deps.go", "modules/stacks/env_plan.go", "modules/stacks/status.go",
    "modules/deploy/deploy.go", "modules/deploy/process.go", "modules/deploy/plan.go", "modules/deploy/canary.go", "modules/deploy/topology_rollback.go", "modules/edge/edge.go", "modules/edge/process.go", "modules/edge/routes.go", "modules/edge/dns.go", "modules/edge/adapters.go", "modules/edge/certs.go", "modules/security/security.go", "modules/security/scrub.go", "modules/security/process.go", "modules/security/lapi.go", "modules/security/fim.go", "modules/security/intrusion.go", "modules/security/blocklist.go", "modules/security/score.go", "modules/archive/archive.go", "modules/archive/process.go", "modules/archive/scrub.go", "modules/archive/scrub_cleanroom.go", "modules/archive/rollup.go", "modules/archive/snapshot.go", "modules/archive/compliance.go",
    "modules/echo/README.md", "modules/echo/echo.go", "go.mod",
    "cmd/synapse/main.go", "cmd/synapse/modules_wiring.go", "cmd/synapse/modules_coordinators.go", "cmd/synapse/stacks_runtime.go", "cmd/synapse/deploy_runtime.go", "cmd/synapse/edge_runtime.go", "cmd/synapse/security_runtime.go", "cmd/synapse/stage6_runtime.go", "cmd/synapse/frontdoor_flags.go", "cmd/synapse/gateway_embed_wiring.go", "cmd/synapse/gateway_streams_test.go", "cmd/synapse/install_cmd.go", "cmd/synapse/verify_cmd.go", "cmd/synapse/mcp_cmd.go", "cmd/synapse/mcp_wiring.go", "cmd/synapse/panic_cmd.go", "cmd/synapse/panic_cmd_state.go", "cmd/synapse/update_cmd.go", "cmd/synapse/update_cmd_helpers.go", "cmd/synapse/gate_cmd.go",
    "internal/minisign/publickey.go", "internal/minisign/verify.go", "internal/minisign/checksums.go", "internal/coreupdate/manifest.go", "internal/coreupdate/fetch.go", "internal/coreupdate/fetch_transport.go", "internal/coreupdate/jail_slots.go", "internal/coreupdate/jail_lock.go", "internal/coreupdate/flock_unix.go", "internal/coreupdate/flock_windows.go", "internal/coreupdate/state.go", "internal/coreupdate/validator_watchdog.go", "internal/coreupdate/manager.go", "internal/coreupdate/manager_ops.go", "internal/gatecheck/wire.go", "internal/gatecheck/tracks_p3_p6.go", "internal/gatecheck/tracks_p7_p8.go", "internal/gatecheck/service.go", "internal/gatecheck/export.go", "internal/cockpitsvc/wire.go", "internal/cockpitsvc/charts.go", "internal/cockpitsvc/charts_query.go", "internal/cockpitsvc/planner.go", "internal/cockpitsvc/gateway_verifier.go", "internal/cockpitsvc/usage_export.go", "internal/cockpitsvc/service.go", "internal/cockpitsvc/services_upgrades.go", "internal/cockpitsvc/gateways_vault.go", "internal/cockpitsvc/usage_service.go",
    "internal/api/server.go", "internal/api/http_helpers.go", "internal/api/handlers_metrics.go", "internal/api/handlers_alerts.go", "internal/api/handlers_alerts_manage.go", "internal/api/handlers_alerts_channels.go", "internal/api/handlers_logs.go", "internal/api/handlers_ai.go", "internal/api/handlers_ai_admin.go", "internal/api/handlers_backups.go", "internal/api/handlers_backups_actions.go", "internal/api/handlers_checkpoints.go", "internal/api/handlers_firewall.go", "internal/api/handlers_panic.go", "internal/api/handlers_panic_actions.go", "internal/api/handlers_stacks.go", "internal/api/handlers_stacks_actions.go", "internal/api/handlers_deploy.go", "internal/api/handlers_deploy_actions.go", "internal/api/handlers_edge.go", "internal/api/handlers_edge_actions.go", "internal/api/handlers_security.go", "internal/api/handlers_security_actions.go", "internal/api/handlers_mcp.go", "internal/api/handlers_debug.go", "internal/api/handlers_debug_prober.go", "internal/api/handlers_service_ops.go", "internal/api/handlers_service_ops_views.go", "internal/api/handlers_projects_tokens.go", "internal/api/handlers_gateway_streams.go", "internal/api/handlers_gateway_preview.go", "internal/api/handlers_gateway_streams_test.go", "internal/api/routes_v2.go", "internal/api/handlers_stage6.go", "internal/api/handlers_stage6_playbooks.go", "internal/api/handlers_stage6_projects.go", "internal/api/handlers_archive.go", "internal/api/handlers_archive_actions.go", "internal/api/handlers_coreupdate.go", "internal/api/handlers_coreupdate_helpers.go", "internal/api/handlers_gates.go",
    "internal/alertsvc/wire.go", "internal/alertsvc/service.go", "internal/alertsvc/validate.go", "internal/alertsvc/channels.go", "internal/alertsvc/engine.go", "internal/alertsvc/briefing.go", "internal/logsvc/wire.go", "internal/logsvc/service.go", "internal/logsvc/validate.go", "internal/aisvc/wire.go", "internal/aisvc/service.go", "internal/aisvc/providers.go", "internal/aisvc/budgets.go", "internal/aisvc/complete.go", "internal/aisvc/triage.go", "internal/aisvc/mcp_keys.go", "internal/backupsvc/wire.go", "internal/backupsvc/service.go", "internal/backupsvc/policies.go", "internal/backupsvc/archive_run.go", "internal/backupsvc/jail.go", "internal/backupsvc/pbs_and_drill.go", "internal/opsguard/service.go", "internal/opsguard/checkpoints.go", "internal/opsguard/firewall.go", "internal/opsguard/firewall_guard.go", "internal/opsguard/legacy_import.go", "internal/panicsvc/wire.go", "internal/panicsvc/service.go", "internal/panicsvc/totp.go", "internal/panicsvc/transition.go", "internal/panicsvc/breakglass.go", "internal/panicsvc/jail.go", "internal/stackssvc/wire.go", "internal/stackssvc/service.go", "internal/stackssvc/crud.go", "internal/stackssvc/deploy.go", "internal/stackssvc/env_jail.go", "internal/stackssvc/status_webhook.go", "internal/stackssvc/legacy_import.go",
    "internal/deploysvc/wire.go", "internal/deploysvc/service.go", "internal/deploysvc/crud.go", "internal/deploysvc/topology.go", "internal/deploysvc/rollout.go", "internal/deploysvc/rollback.go", "internal/edgesvc/wire.go", "internal/edgesvc/service.go", "internal/edgesvc/adapters.go", "internal/edgesvc/routes_dns.go", "internal/edgesvc/certs_events.go", "internal/edgesvc/legacy_import.go", "internal/securitysvc/wire.go", "internal/securitysvc/service.go", "internal/securitysvc/scrub.go", "internal/securitysvc/lapi.go", "internal/securitysvc/fim_scores.go", "internal/securitysvc/blocklist.go", "internal/securitysvc/intrusion_events.go", "internal/stage6svc/wire.go", "internal/stage6svc/service.go", "internal/stage6svc/scrub.go", "internal/stage6svc/blueprints.go", "internal/stage6svc/playbooks.go", "internal/stage6svc/playbook_webhooks.go", "internal/stage6svc/projects_ops.go", "internal/stage6svc/lexicon_docs.go", "internal/stage6svc/cartridges.go", "internal/stage6svc/system_update.go", "internal/archivesvc/wire.go", "internal/archivesvc/service.go", "internal/archivesvc/scrub.go", "internal/archivesvc/scrub_cleanroom.go", "internal/archivesvc/jail.go", "internal/archivesvc/policies_rollups.go", "internal/archivesvc/snapshots.go", "internal/archivesvc/reports_events.go",
    "internal/mcp/protocol.go", "internal/mcp/ratelimit_scrub.go", "internal/mcp/server.go", "internal/mcp/resources.go", "internal/mcp/tools_readonly.go", "internal/mcp/tools_diagnostics.go", "internal/mcp/tools_search.go", "internal/mcp/stdio.go", "internal/mcp/autonomy.go", "internal/mcp/checkpoints.go", "internal/mcp/hmac.go", "internal/mcp/tools_mutating_core.go", "internal/mcp/tools_mutating_vault.go", "internal/mcp/tools_mutating_ops.go", "internal/mcpbridge/wire.go", "internal/mcpbridge/bridge.go", "internal/mcpbridge/ops_tools.go", "internal/mcpbridge/infra_tools.go", "internal/mcpbridge/stage6_tools.go", "internal/mcpbridge/cluster_tools.go",
    "internal/audit/audit.go", "internal/auth/service.go", "internal/auth/audit_redact.go", "internal/events/outbox.go", "internal/frontdoor/proxy.go", "internal/frontdoor/signature.go", "internal/frontdoor/tls.go", "internal/frontdoor/acme.go", "internal/gateway/hub/hub.go", "internal/gateway/pki/pki.go", "internal/gateway/pki/csr_san_test.go", "internal/gateway/proxy/proxy.go", "internal/gatewayembed/config.go", "internal/gatewayembed/token.go", "internal/gatewayembed/ratelimit.go", "internal/gatewayembed/enroll_mux.go", "internal/gatewayembed/control_mux.go", "internal/gatewayembed/pty_stream.go", "internal/gatewayembed/pty_stream_test.go", "internal/gatewayembed/server.go", "internal/install/installer.go", "internal/install/runner.go", "internal/jobs/queue.go", "internal/modulecontract/contract.go", "internal/modules/supervisor.go", "internal/projects/service.go", "internal/projects/tokens.go",
    "internal/store/store.go", "internal/store/alerts_rules.go", "internal/store/alerts_incidents.go", "internal/store/logs_meta.go", "internal/store/ai_conversations.go", "internal/store/ai_usage_budgets.go", "internal/store/backup_policies.go", "internal/store/backup_runs_drills.go", "internal/store/checkpoints_firewall.go", "internal/store/panic_state.go", "internal/store/panic_ledger.go", "internal/store/stacks_definitions.go", "internal/store/stacks_deployments.go", "internal/store/deploy_pipelines.go", "internal/store/deploy_releases.go", "internal/store/edge_routes_dns.go", "internal/store/edge_certificates.go", "internal/store/security_targets_fim.go", "internal/store/security_blocklist_scores.go", "internal/store/stage6_blueprints_playbooks.go", "internal/store/stage6_projects_updates.go", "internal/store/archive_policies_rollups.go", "internal/store/archive_digests_reports.go", "internal/store/coreupdate_gates.go", "internal/store/cockpit_usage.go", "internal/store/cockpit_usage_exports.go", "internal/store/cockpit_telemetry.go", "internal/store/load_r11_test.go",
    "internal/store/migrations/0003_p2c_projects.sql", "internal/store/migrations/0007_p4_alerts.sql", "internal/store/migrations/0008_p4_logs.sql", "internal/store/migrations/0009_p5_ai.sql", "internal/store/migrations/0010_p6_backup.sql", "internal/store/migrations/0011_p6c_checkpoints_firewall.sql", "internal/store/migrations/0012_p6_panic.sql", "internal/store/migrations/0013_p7_stacks.sql", "internal/store/migrations/0014_p7_deploy.sql", "internal/store/migrations/0015_p7_edge.sql", "internal/store/migrations/0016_p7_security.sql", "internal/store/migrations/0017_p7c_stage6.sql", "internal/store/migrations/0018_p8_archive.sql", "internal/store/migrations/0019_p8_coreupdate_gates.sql", "internal/store/migrations/0020_p8_cockpit_usage.sql",
    "internal/ui/ui.go", "internal/vault/vault.go", "ui/LICENSE", "ui/package.json",
    "ui/src/alertsApi.ts", "ui/src/alertsHelpers.ts", "ui/src/components/AlertsViews.tsx", "ui/src/components/AlertsForms.tsx", "ui/src/logsApi.ts", "ui/src/logsHelpers.ts", "ui/src/components/LogsViews.tsx", "ui/src/components/LogsForms.tsx", "ui/src/__tests__/logsHelpers.test.ts", "ui/src/aiApi.ts", "ui/src/aiHelpers.ts", "ui/src/components/AIChatSection.tsx", "ui/src/components/AIViews.tsx", "ui/src/components/AIForms.tsx", "ui/src/__tests__/aiHelpers.test.ts", "ui/src/backupsApi.ts", "ui/src/backupsHelpers.ts", "ui/src/components/BackupsViews.tsx", "ui/src/components/BackupsForms.tsx", "ui/src/__tests__/backupsHelpers.test.ts", "ui/src/panicApi.ts", "ui/src/panicHelpers.ts", "ui/src/components/PanicViews.tsx", "ui/src/components/PanicForms.tsx", "ui/src/__tests__/panicHelpers.test.ts", "ui/src/shadowSnapshot.ts", "ui/src/stacksApi.ts", "ui/src/stacksHelpers.ts", "ui/src/components/StacksViews.tsx", "ui/src/components/StacksForms.tsx", "ui/src/__tests__/stacksHelpers.test.ts",
    "ui/src/components/ConfirmModal.tsx", "ui/src/components/ProjectsAndTokensViews.tsx", "ui/src/deployApi.ts", "ui/src/deployHelpers.ts", "ui/src/components/DeployViews.tsx", "ui/src/components/DeployForms.tsx", "ui/src/components/DeployActionsForms.tsx", "ui/src/__tests__/deployHelpers.test.ts", "ui/src/edgeApi.ts", "ui/src/edgeHelpers.ts", "ui/src/components/EdgeViews.tsx", "ui/src/components/EdgeForms.tsx", "ui/src/components/EdgeActionsForms.tsx", "ui/src/__tests__/edgeHelpers.test.ts", "ui/src/securityApi.ts", "ui/src/securityHelpers.ts", "ui/src/components/SecurityViews.tsx", "ui/src/components/SecurityForms.tsx", "ui/src/components/SecurityActionsForms.tsx", "ui/src/__tests__/securityHelpers.test.ts", "ui/src/stage6Api.ts", "ui/src/stage6Helpers.ts", "ui/src/components/AutomationViews.tsx", "ui/src/components/AutomationForms.tsx", "ui/src/components/AutomationProjectsSection.tsx", "ui/src/components/AppTabPanels.tsx", "ui/src/__tests__/stage6Helpers.test.ts", "ui/src/archiveApi.ts", "ui/src/archiveHelpers.ts", "ui/src/components/ArchiveViews.tsx", "ui/src/components/ArchiveForms.tsx", "ui/src/components/ArchiveActionsForms.tsx", "ui/src/__tests__/archiveHelpers.test.ts", "ui/src/readinessApi.ts", "ui/src/readinessHelpers.ts", "ui/src/components/ReadinessViews.tsx", "ui/src/components/ReadinessTracksTable.tsx", "ui/src/components/ReadinessForms.tsx", "ui/src/__tests__/readinessHelpers.test.ts", "ui/src/cockpitApi.ts", "ui/src/cockpitHelpers.ts", "ui/src/components/CockpitViews.tsx", "ui/src/components/CockpitChartsSection.tsx", "ui/src/components/CockpitForms.tsx", "ui/src/__tests__/cockpitHelpers.test.ts",
    "ui/src/i18n/en.ts", "ui/src/i18n/de.ts", "ui/src/i18n/alertsEn.ts", "ui/src/i18n/alertsDe.ts", "ui/src/i18n/logsEn.ts", "ui/src/i18n/logsDe.ts", "ui/src/i18n/aiEn.ts", "ui/src/i18n/aiDe.ts", "ui/src/i18n/backupsEn.ts", "ui/src/i18n/backupsDe.ts", "ui/src/i18n/panicEn.ts", "ui/src/i18n/panicDe.ts", "ui/src/i18n/stacksEn.ts", "ui/src/i18n/stacksDe.ts", "ui/src/i18n/deployEn.ts", "ui/src/i18n/deployDe.ts", "ui/src/i18n/edgeEn.ts", "ui/src/i18n/edgeDe.ts", "ui/src/i18n/securityEn.ts", "ui/src/i18n/securityDe.ts", "ui/src/i18n/stage6En.ts", "ui/src/i18n/stage6De.ts", "ui/src/i18n/archiveEn.ts", "ui/src/i18n/archiveDe.ts", "ui/src/i18n/readinessEn.ts", "ui/src/i18n/readinessDe.ts", "ui/src/i18n/cockpitEn.ts", "ui/src/i18n/cockpitDe.ts", "ui/src/i18n/runtimeErrors.ts", "ui/src/i18n/index.tsx", "ui/src/i18n/LanguageSwitcher.tsx",
    "apps/core-gateway/enrollment_mux.go", "apps/core-gateway/install_script.go", "apps/core-gateway/internal_auth.go",
    "agents/axon/internal/tunnel/cert_renew.go", "agents/axon/internal/tunnel/cert_renew_test.go", "agents/axon/internal/tunnel/tls_verify.go", "agents/axon/internal/tunnel/tls_verify_pin.go", "agents/axon/internal/tunnel/tls_verify_pin_test.go", "agents/axon/internal/updater/slots.go", "agents/axon/internal/updater/state.go", "agents/axon/internal/updater/fetch.go", "agents/axon/internal/updater/manager.go", "agents/axon/internal/updater/rollback.go", "agents/axon/internal/updater/watchdog.go", "agents/axon/internal/updater/canary.go", "agents/axon/cmd/axon/update_cmd.go", "agents/axon/cmd/axon/update_stage.go", "agents/axon/cmd/axon/update_minisign.go", "agents/axon/cmd/axon/update_transport.go",
    "apps/core-web/LICENSE", "apps/core-web/eslint.config.mjs", "apps/core-web/eslint-baseline.json", "apps/core-web/src/ui/theme.css", "apps/core-web/src/ui/Button.tsx", "apps/core-web/src/ui/ConfirmDialog.tsx", "apps/core-web/src/ui/focusTrap.ts", "apps/core-web/src/ui/index.ts",
    "apps/core-web/tests/architecture.test.ts", "apps/core-web/tests/architecture-baseline.json", "apps/core-web/tests/confirm-dialog.test.ts", "apps/core-web/tests/readme.test.ts", "apps/core-web/tests/readme-visuals.helpers.ts", "apps/core-web/playwright.config.ts", "apps/core-web/tests/e2e/run-e2e.mjs", "apps/core-web/tests/e2e/smoke.spec.ts", "apps/core-web/tests/e2e/auth-and-rbac.spec.ts", "apps/core-web/tests/e2e/axe-a11y.spec.ts", "apps/core-web/tests/e2e/axe-baseline.json",
    "scripts/dev/synapse-browser.sh", "scripts/packaging/build-packages.sh", "packaging/nfpm.yaml", "packaging/synapse.service", "packaging/scripts/postinstall.sh", "packaging/scripts/preremove.sh",
    "apps/core-web/src/lib/enrollmentCommands.ts", "apps/core-web/src/lib/frontDoorTrust.ts", "apps/core-web/src/lib/internalToken.ts", "apps/core-web/src/lib/vault/masterKey.ts", "apps/core-web/src/lib/vault/secretsCrypto.ts", "apps/core-web/src/lib/vault/secretsMigration.ts", "apps/core-web/src/middleware.ts", "apps/core-web/src/__tests__/front-door-trust.test.ts", "packages/mcp-server/LICENSE",
    "playbooks/01-feature-and-milestone-sop.md", "playbooks/02-container-lab-and-release-sop.md", "playbooks/03-shadow-rollout-and-replacement-gate-sop.md", "playbooks/scripts/init-repo.py", "playbooks/scripts/verify-go-coverage.sh", "playbooks/scripts/verify-lexicon-completeness.py",
]

FORBIDDEN_PATHS = [
    "README.de.md",
    "bridge",
    "design",
    "templates",
    ".cursorrules",
    ".windsurfrules",
    ".cursor",
]

FORBIDDEN_PATTERNS = [
    (re.compile(r"\b10\.[2]0\.20\.\d+\b"), "Internal WireGuard IP"),
    (re.compile(r"\b10\.1[0]\.\d+\.\d+\b"), "Internal LXC Subnet IP"),
    (re.compile(r"\b217\.1[56][04]\.\d+\.\d+\b"), "Public Server IP (217.x)"),
    (re.compile(r"\b212\.227\.\d+\.\d+\b"), "Public Server IP (212.x)"),
    (re.compile(r"\b82\.165\.\d+\.\d+\b"), "Public Server IP (82.x)"),
    (re.compile(r"/home/[a-zA-Z0-9_-]+/"), "Local Workstation Path (/home/<user>/)"),
    (re.compile(r"-----BEGIN (?:RSA |OPENSSH |EC )?PRIVATE KEY-----"), "Private Key Material"),
    (re.compile(r"\b(?:Werkblick|Template_Signal|Strata|ssn-bridge|theme-bridge\.css)\b"), "Cross-Repo Sibling Reference"),
    (re.compile(r"\bREADME\.de\.md\b"), "Deleted German README Reference"),
    (re.compile(r"(?i)\b[a-z0-9._%+-]+@gmail\.com\b"), "Personal Gmail Address"),
    (re.compile(r"\bInsync\b"), "Personal Insync Cloud Path"),
    (re.compile(r"\b07-workstation-recovery\b"), "Private Workstation Recovery Vault Path"),
    (
        re.compile(r"(?:\.config[/\\]ssn[/\\]github_token|[\"']ssn[\"']\s*/\s*[\"']github_token[\"'])"),
        "Legacy Workstation Token Path",
    ),
]


def main() -> int:
    errors: list[str] = []

    for rel in REQUIRED_FILES:
        if not (ROOT / rel).exists():
            errors.append(f"Missing required file: {rel}")

    blackbox_path = ROOT / "memory" / "BLACKBOX.md"
    if blackbox_path.is_file():
        bb_lines = len(blackbox_path.read_text(encoding="utf-8").splitlines())
        if bb_lines > MAX_BLACKBOX_LINES:
            errors.append(
                f"memory/BLACKBOX.md has {bb_lines} lines (limit {MAX_BLACKBOX_LINES}); "
                "rotate oldest entries to memory/archive/"
            )

    for rel in FORBIDDEN_PATHS:
        if (ROOT / rel).exists():
            errors.append(f"Forbidden bloat file/directory present: {rel}")

    root_lic = ROOT / "LICENSE"
    ui_lic = ROOT / "ui" / "LICENSE"
    if root_lic.is_file() and ui_lic.is_file():
        if root_lic.read_bytes() != ui_lic.read_bytes():
            errors.append("ui/LICENSE does not match root LICENSE")

    for go_file in (ROOT / "modules").rglob("*.go"):
        if len(go_file.read_text(encoding="utf-8").splitlines()) >= 500:
            errors.append(f"Go file in modules/ exceeds 500-line limit: {go_file.relative_to(ROOT)}")

    ui_src = ROOT / "ui" / "src"
    if ui_src.is_dir():
        for ext in ("*.ts", "*.tsx"):
            for ts_file in ui_src.rglob(ext):
                if len(ts_file.read_text(encoding="utf-8").splitlines()) >= 600:
                    errors.append(f"TS/TSX file in ui/src/ exceeds 600-line limit: {ts_file.relative_to(ROOT)}")

    for py_dir in (ROOT / ".agents" / "scripts", ROOT / "playbooks" / "scripts"):
        for py_file in py_dir.glob("*.py"):
            if len(py_file.read_text(encoding="utf-8").splitlines()) >= 300:
                errors.append(f"Python script exceeds 300-line limit: {py_file.relative_to(ROOT)}")

    if (ROOT / ".git").exists():
        res = subprocess.run(
            ["git", "-c", f"safe.directory={ROOT.as_posix()}", "-C", str(ROOT), "ls-files"],
            stdin=subprocess.DEVNULL,
            capture_output=True,
            text=True,
            check=False,
        )
        if res.returncode != 0:
            errors.append(f"git ls-files failed (exit {res.returncode}): {res.stderr.strip()}")
        tracked = [line.strip() for line in res.stdout.splitlines() if line.strip()]
        for rel in tracked:
            if rel in {
                "playbooks/scripts/verify-lexicon-completeness.py",
                ".githooks/pre-commit",
                ".github/workflows/ci.yml",
            }:
                continue
            fpath = ROOT / rel
            if not fpath.is_file():
                continue
            try:
                content = fpath.read_text(encoding="utf-8")
            except UnicodeDecodeError:
                continue
            for pat, label in FORBIDDEN_PATTERNS:
                if pat.search(content):
                    errors.append(f"Clean-room violation ({label}) in {rel}")

    if errors:
        print("❌ [SYNAPSE VERIFICATION FAILED]")
        for err in errors:
            print(f"  - {err}")
        return 1

    print(
        f"✅ [SYNAPSE LEXICON & CLEAN-ROOM OK] All {len(REQUIRED_FILES)} mandatory artifacts verified, "
        f"{len(FORBIDDEN_PATHS)} bloat paths absent, 0 infrastructure/cross-repo leaks."
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
