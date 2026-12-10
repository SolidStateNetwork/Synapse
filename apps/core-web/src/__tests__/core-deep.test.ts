import { describe, it, before, after } from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import http from "node:http";
import { NextRequest } from "next/server";

const tmpRoot = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-deep-test-"));
const vaultRoot = path.join(tmpRoot, "vault");
const cartridgesRoot = path.join(tmpRoot, "cartridges");
fs.mkdirSync(vaultRoot, { recursive: true });
fs.mkdirSync(cartridgesRoot, { recursive: true });

process.env.SYNAPSE_VAULT_DIR = vaultRoot;
process.env.SYNAPSE_CARTRIDGES_DIR = cartridgesRoot;
process.env.SYNAPSE_MASTER_KEY = "synapse-deep-test-master-key-32bytes!";

import { createMcpApiKey, ensureProjectVault, recordRollbackSnapshot, setSecret, withProjectStateTransaction } from "../lib/vault";
import { deleteCustomCartridge, listCartridges, saveCustomCartridge } from "../lib/cartridges";
import { loadOffsiteBackups } from "../lib/orchestrator/disasterRecoveryTools";
import { executeCoreVaultSearch, executeNodeDeepSearch } from "../lib/orchestrator/searchEngine";
import { executeServiceAction } from "../lib/projects/serviceActionRunner";
import { resetBackgroundCronCooldown } from "../lib/projects/projectTelemetrySync";
import { deleteGitStackOnMuscle, deployGitStackOnMuscle, loadGitStacks, triggerGitOpsWebhookRedeploy } from "../lib/projects/gitopsDeployer";
import { fetchNodeTelemetryHistory, tailServiceLogs } from "../lib/self-healing";
import { parseCronIntervalMinutes, runDueCronJobsOnMuscle, saveCronJobs } from "../lib/v070-studio";
import { loadAlertConfig } from "../lib/alerts";
import { runDeterministicAutonomousWorkflow } from "../lib/orchestrator/autonomousFallback";
import * as projectsRoute from "../app/api/projects/route";
import * as mcpRoute from "../app/api/mcp/route";
import * as serviceOpsRoute from "../app/api/service-ops/route";

function makeReq(
  urlPath: string,
  method = "GET",
  body?: unknown,
  headers?: Record<string, string>
): NextRequest {
  const init: { method: string; headers: Record<string, string>; body?: string } = {
    method,
    headers: { "content-type": "application/json", ...(headers || {}) },
  };
  if (body !== undefined) {
    init.body = typeof body === "string" ? body : JSON.stringify(body);
  }
  return new NextRequest(`http://127.0.0.1:3000${urlPath}`, init);
}

describe("Synapse Core-Web Deep Coverage Suite (SearchEngine, ServiceRunner, Cartridges, Projects & MCP)", () => {
  let mockServer: http.Server;
  let mockBaseUrl = "";

  before(async () => {
    fs.writeFileSync(
      path.join(cartridgesRoot, "docker-first.md"),
      "---\nname: Docker First\ndescription: Built-in Docker rule\ncategory: containers\n---\n# Docker First\nAlways use containers.\n",
      "utf8"
    );

    mockServer = http.createServer((req, res) => {
      if (req.url === "/api/v1/nodes") {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(
          JSON.stringify({
            nodes: [
              {
                node_id: "local-node",
                history: [
                  { timestamp_unix: 1730000000, cpu_percent: 12.5, ram_percent: 44.2, disk_percent: 31.0 },
                  { timestamp_unix: 1730000005, cpu_percent: 14.1, ram_percent: 44.5, disk_percent: 31.0 },
                ],
              },
            ],
          })
        );
        return;
      }
      if (req.url === "/api/v1/rpc/fs") {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ success: true }));
        return;
      }
      if (req.url === "/api/v1/rpc/pty") {
        const chunks: Buffer[] = [];
        req.on("data", (c: Buffer) => chunks.push(c));
        req.on("end", () => {
          const raw = Buffer.concat(chunks).toString("utf8");
          let output = '{"db_path":"/tmp/test.db","rows_count":1,"rows":[{"id":1}]}';
          if (raw.includes("GITOPS_RESULT")) {
            output = "Cloned stack\nGITOPS_RESULT|a1b2c3d|0\n";
          } else if (raw.includes("fail-cron-cmd")) {
            output = "CRON_START\nDisk check failed: /var full\nCRON_EXIT|2\n";
          } else if (raw.includes("CRON_")) {
            output = "CRON_START\nCron OK\nCRON_EXIT|0\n";
          } else if (raw.includes("LOG_")) {
            output = "LOG_START\n2026-10-31 INFO Ready\n2026-10-31 ERROR Connection timeout\nLOG_END\n";
          }
          res.writeHead(200, { "Content-Type": "application/json" });
          res.end(JSON.stringify({ cmd_id: "mock-cmd", exit_code: 0, output, cwd: "/workspace" }));
        });
        return;
      }
      if (req.url?.startsWith("/preview/")) {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ proxied: true, path: req.url }));
        return;
      }
      res.writeHead(500, { "Content-Type": "text/plain" });
      res.end("error");
    });

    await new Promise<void>((resolve) => {
      mockServer.listen(0, "127.0.0.1", () => {
        const addr = mockServer.address();
        if (addr && typeof addr === "object") {
          mockBaseUrl = `http://127.0.0.1:${addr.port}`;
        }
        resolve();
      });
    });
  });

  after(async () => {
    await new Promise<void>((resolve) => mockServer.close(() => resolve()));
    fs.rmSync(tmpRoot, { recursive: true, force: true });
  });

  it("24. searchEngine.ts: executeCoreVaultSearch & executeNodeDeepSearch cover all scopes, regex fallbacks, and RPC paths", async () => {
    const projectId = "proj-search-deep";
    const state = ensureProjectVault(projectId, "Search Project");

    for (const [query, scope] of [
      ["Architecture|Synapse", "all"],
      ["[unclosed-regex", "architecture"],
      ["", "all"],
    ]) {
      const res = executeCoreVaultSearch(projectId, state, "core_vault_search", { query, scope });
      assert.equal(res.status, "executed");
    }

    const deepOk = await executeNodeDeepSearch(
      mockBaseUrl,
      projectId,
      state,
      "node-search-1",
      "TIER_1_UNLEASHED",
      "node_deep_search",
      { search_mode: "content_grep", query: "listen", target_dir: "/workspace", file_glob: "*.py", context_lines: 3 }
    );
    assert.equal(deepOk.status, "executed");

    const deepFail = await executeNodeDeepSearch(
      `${mockBaseUrl}/fail`,
      projectId,
      state,
      "node-search-1",
      "TIER_1_UNLEASHED",
      "node_deep_search",
      { search_mode: "log_scan" }
    );
    assert.equal(deepFail.status, "error");
  });

  it("25. cartridges.ts & serviceActionRunner.ts: custom cartridge CRUD and SQL/HTTP service actions", async () => {
    const saved = saveCustomCartridge({
      name: "Zero Downtime Blue-Green",
      description: "Blue-green deployment rules",
      category: "deployment",
      content: "Ensure healthchecks pass before switching traffic.",
    });
    assert.equal(saved.id, "zero-downtime-blue-green");
    assert.ok(saved.content.startsWith("# Zero Downtime Blue-Green"));

    const all = listCartridges();
    assert.ok(all.some((c) => c.id === "zero-downtime-blue-green"));
    assert.ok(all.some((c) => c.id === "docker-first"));

    assert.equal(deleteCustomCartridge("docker-first"), false);
    assert.equal(deleteCustomCartridge("zero-downtime-blue-green"), true);
    assert.equal(deleteCustomCartridge("zero-downtime-blue-green"), false);

    const projectId = "proj-svc-runner";
    ensureProjectVault(projectId);
    await withProjectStateTransaction(projectId, (draft) => {
      draft.assigned_nodes = [{ node_id: "node-sql-1", tier: "TIER_1_UNLEASHED", online: true }];
    });

    const sqlRes = await executeServiceAction({
      projectId,
      nodeId: "node-sql-1",
      port: 4050,
      method: "SQL",
      rawPath: "custom.db",
      payload: "SELECT 1;",
    });
    assert.equal(sqlRes.method, "SQL");
    assert.ok(sqlRes.proxy_url.includes("sqlite://node-sql-1"));

    const httpRes = await executeServiceAction({
      projectId,
      nodeId: "node-sql-1",
      port: 4050,
      method: "POST",
      rawPath: "api/items",
      payload: JSON.stringify({ title: "item-1" }),
    });
    assert.equal(httpRes.method, "POST");
  });

  it("26. /api/projects route: exercises all 19 POST actions and approval lifecycle", async () => {
    const projectId = "proj-api-full";
    ensureProjectVault(projectId);
    setSecret(projectId, "LLM_API_KEY", "sk-test-secret-value");
    const nowIso = new Date().toISOString();
    await withProjectStateTransaction(projectId, (draft) => {
      draft.ai_settings = {
        provider: "openai-compatible",
        base_url: "https://api.openai.com/v1",
        model: "gpt-4o",
        api_key_secret_name: "LLM_API_KEY",
        enable_prompt_caching: true,
        enable_auto_watchdog: true,
      };
      draft.registered_services.push({
        service_id: "svc-heal-1",
        name: "Heal Target",
        node_id: "node-1",
        protocol: "http",
        port: 4050,
        auto_heal: true,
        registered_at: nowIso,
      });
      draft.pending_approvals.push(
        {
          approval_id: "appr-reject-1",
          tool_name: "core_update_brain_doc",
          node_id: "node-1",
          arguments: { document: "Memory.md", mode: "append", content: "x" },
          created_at: nowIso,
          status: "pending",
        },
        {
          approval_id: "appr-approve-1",
          tool_name: "core_update_brain_doc",
          node_id: "node-1",
          arguments: { document: "Memory.md", mode: "append", content: "Approved entry" },
          created_at: nowIso,
          status: "pending",
        }
      );
    });

    assert.equal((await projectsRoute.GET(makeReq(`/api/projects?project_id=${projectId}&light=1`))).status, 200);
    assert.equal(
      (await projectsRoute.POST(makeReq("/api/projects", "POST", { project_id: projectId, action: "assign_node", node_id: "" }))).status,
      400
    );

    for (const payload of [
      { action: "create_project", new_project_id: "proj-cloned-1", name: "Cloned Project" },
      { action: "clear_chat" },
      { action: "assign_node", node_id: "node-p1", tier: "TIER_2_WORKSPACE_JAIL" },
      { action: "assign_node", node_id: "node-p1", tier: "TIER_1_UNLEASHED" },
      { action: "unassign_node", node_id: "node-p1" },
      { action: "toggle_cartridge", cartridge_id: "docker-first" },
      { action: "toggle_cartridge", cartridge_id: "docker-first" },
      { action: "create_custom_cartridge", name: "My Custom Rule", content: "# Rule\nStrict mode." },
      { action: "delete_custom_cartridge", cartridge_id: "my-custom-rule" },
      { action: "upsert_playbook", playbook_id: "pb-1", name: "Nightly Audit" },
      { action: "delete_playbook", playbook_id: "pb-1" },
      { action: "upsert_mesh_link", source_node_id: "node-a", target_node_id: "node-b", remote_port: 5432 },
      { action: "remove_mesh_link", link_id: "mesh-node-a-node-b-5432" },
      { action: "toggle_service_auto_heal", service_id: "svc-heal-1" },
      { action: "save_doc", document: "Memory.md", content: "- Entry", mode: "append" },
      { action: "save_doc", document: "Milestones.md", content: "# Milestones\n- [x] M1", mode: "overwrite" },
      { action: "save_doc", document: "AGENTS.md", content: "# AGENTS\nStrict mode", mode: "overwrite" },
      { action: "set_project_visibility", visibility: "public" },
      { action: "set_project_visibility", visibility: "private" },
      { action: "set_secret", key: "API_TOKEN", value: "tok-123" },
      { action: "delete_secret", key: "API_TOKEN" },
      { action: "save_ai_settings", provider: "openai-compatible", model: "gpt-4o-mini", api_key: "sk-new-key" },
      { action: "invoke_service_action", node_id: "node-1", port: 4050, method: "GET", path: "/health" },
      { action: "resolve_approval", approval_id: "appr-reject-1", decision: "reject" },
      { action: "resolve_approval", approval_id: "appr-approve-1", decision: "approve" },
      { action: "export_topology_bundle" },
      { action: "import_topology_bundle", bundle: { schema_version: "synapse-stack/v2.0", active_cartridges: ["docker-first"] } },
      { action: "verify_fleet_health" },
      { action: "canary_rollout", command: "echo CANARY_OK" },
    ]) {
      const r = await projectsRoute.POST(makeReq("/api/projects", "POST", { project_id: projectId, ...payload }));
      assert.equal(r.status, 200);
    }

    assert.equal(
      (await projectsRoute.POST(makeReq("/api/projects", "POST", { project_id: projectId, action: "resolve_approval", approval_id: "missing" }))).status,
      404
    );
    assert.equal(
      (await projectsRoute.POST(makeReq("/api/projects", "POST", { project_id: projectId, action: "unknown_action_xyz" }))).status,
      400
    );
  });

  it("27. /api/mcp route & autonomousFallback.ts: JSON-RPC 2.0 tools/call, resources/read, scopes & deterministic workflows", async () => {
    const projectId = "proj-mcp-deep";
    ensureProjectVault(projectId);
    const snap = recordRollbackSnapshot(projectId, {
      snapshot_id: "snap-mcp-1",
      node_id: "node-mcp-1",
      path: "app.py",
      existed: true,
      previous_content: "print('v1')\n",
      file_mode: "0644",
      created_at: new Date().toISOString(),
    });

    const adminKey = createMcpApiKey(projectId, "Deep Admin Key", ["read", "execute", "admin"]);
    const adminHeaders = { "x-synapse-api-key": adminKey.plaintext_token };

    const roKeyRes = await mcpRoute.POST(
      makeReq("/api/mcp", "POST", { project_id: projectId, action: "create_key", name: "RO Key", scopes: ["read"] }, adminHeaders)
    );
    const roKeyData = (await roKeyRes.json()) as { plaintext_token: string; key: { key_id: string } };

    const roCallRes = await mcpRoute.POST(
      makeReq(
        "/api/mcp",
        "POST",
        { project_id: projectId, jsonrpc: "2.0", id: 10, method: "tools/call", params: { name: "synapse_create_join_token", arguments: {} } },
        { "x-synapse-api-key": roKeyData.plaintext_token }
      )
    );
    const roCallJson = (await roCallRes.json()) as { result: { isError: boolean } };
    assert.equal(roCallJson.result.isError, true);

    for (const rpcBody of [
      { jsonrpc: "2.0", id: 1, method: "initialize" },
      { jsonrpc: "2.0", id: 2, method: "ping" },
      { jsonrpc: "2.0", id: 3, method: "tools/list" },
      { jsonrpc: "2.0", id: 4, method: "resources/list" },
      { jsonrpc: "2.0", id: 5, method: "prompts/list" },
      { jsonrpc: "2.0", id: 6, method: "unsupported/method" },
      { jsonrpc: "2.0", id: 7, method: "resources/read", params: { uri: `synapse://${projectId}/Architecture.md` } },
      { jsonrpc: "2.0", id: 8, method: "resources/read", params: { uri: `synapse://${projectId}/Memory.md` } },
      { jsonrpc: "2.0", id: 9, method: "resources/read", params: { uri: `synapse://${projectId}/Audit.jsonl` } },
      { jsonrpc: "2.0", id: 10, method: "resources/read", params: { uri: `synapse://${projectId}/State.json` } },
      { jsonrpc: "2.0", id: 11, method: "tools/call", params: { name: "synapse_list_peers", arguments: {} } },
      { jsonrpc: "2.0", id: 12, method: "tools/call", params: { name: "synapse_get_project_state", arguments: {} } },
      { jsonrpc: "2.0", id: 13, method: "tools/call", params: { name: "synapse_create_join_token", arguments: { tier: "TIER_2_WORKSPACE_JAIL" } } },
      { jsonrpc: "2.0", id: 14, method: "tools/call", params: { name: "synapse_rollback_snapshot", arguments: { snapshot_id: "missing-snap" } } },
      { jsonrpc: "2.0", id: 15, method: "tools/call", params: { name: "synapse_rollback_snapshot", arguments: { snapshot_id: snap.snapshot_id } } },
      { tool: "core_vault_search", arguments: { query: "Synapse", scope: "all" } },
    ]) {
      const r = await mcpRoute.POST(makeReq("/api/mcp", "POST", { project_id: projectId, ...rpcBody }, adminHeaders));
      assert.equal(r.status, 200);
    }

    await mcpRoute.POST(makeReq("/api/mcp", "POST", { project_id: projectId, action: "revoke_key", key_id: roKeyData.key.key_id }, adminHeaders));
    assert.equal((await mcpRoute.POST(makeReq("/api/mcp", "POST", { project_id: projectId }, adminHeaders))).status, 400);

    await withProjectStateTransaction(projectId, (draft) => {
      draft.planning_only = false;
      draft.assigned_nodes = [{ node_id: "node-wf-1", tier: "TIER_1_UNLEASHED", online: true }];
    });
    const promptParts = { staticPrefix: "System Prefix", dynamicSuffix: "Dynamic Suffix", fullPrompt: "System Prefix\nDynamic Suffix" };

    for (const prompt of [
      "deploy microservice 4050",
      "diagnose 4050",
      "exec: uname -a",
      "ls",
      "journal: verified deployment",
      "register service 4060",
      "checksystem",
      "checkopsec",
      "skillsearch",
      "status probe",
    ]) {
      const wf = await runDeterministicAutonomousWorkflow(projectId, prompt, undefined, promptParts);
      assert.ok(wf.reply.length > 0);
    }

      const visionWf = await runDeterministicAutonomousWorkflow(projectId, "inspect architecture screenshot", [{ id: "att-1", name: "arch.png", mime_type: "image/png", data_url: "data:image/png;base64,AA==" }], promptParts);
      assert.ok(visionWf.reply.includes("Multimodal Vision Analysis"));
  });

  it("29. v0.6.0 Option A/B/C: tailServiceLogs, fetchNodeTelemetryHistory, gitopsDeployer & runDueCronJobsOnMuscle", async () => {
    const projectId = "proj-v060-milestone";
    ensureProjectVault(projectId, "v0.6.0 Milestone Project");
    setSecret(projectId, "API_TOKEN", "sec-v060-value");
    const prevGw = process.env.CORE_GATEWAY_URL;
    process.env.CORE_GATEWAY_URL = mockBaseUrl;

    try {
      // Option A: tailServiceLogs & fetchNodeTelemetryHistory
      const logDocker = await tailServiceLogs({ projectId, containerName: "synapse-api", port: 4010 });
      assert.equal(logDocker.ok, true);
      assert.equal(logDocker.has_error, true);

      const logUnit = await tailServiceLogs({ projectId, unitName: "axon.service", port: 4011 });
      assert.equal(logUnit.ok, true);

      const logSqlite = await tailServiceLogs({ projectId, serviceId: "sqlite-db", port: 3001 });
      assert.equal(logSqlite.ok, true);

      const logDefault = await tailServiceLogs({ projectId, serviceId: "web-app", port: 4012 });
      assert.equal(logDefault.ok, true);

      const histRes = await fetchNodeTelemetryHistory({ projectId, nodeId: "local-node" });
      assert.equal(histRes.ok, true);
      assert.equal(histRes.sample_count, 2);

      // Option B: GitOps & Docker-Compose Stack-Deployer
      assert.equal((await deployGitStackOnMuscle({ projectId, name: "bad", repoUrl: "https://example.com/repo.git; rm -rf /", port: 4080 })).ok, false);
      assert.equal((await deployGitStackOnMuscle({ projectId, name: "bad-port", repoUrl: "https://github.com/example/stack.git", port: 80 })).ok, false);

      const deployed = await deployGitStackOnMuscle({ projectId, name: "Analytics Stack", repoUrl: "https://github.com/example/analytics.git", branch: "main", port: 4085, category: "backend" });
      assert.equal(deployed.ok, true);
      assert.ok(deployed.webhook_token?.startsWith("syn_git_"));
      assert.ok(deployed.checkpoint_id?.startsWith("chk-"));
      assert.equal(deployed.stack?.last_commit, "a1b2c3d");
      assert.ok(deployed.stack?.injected_secret_keys.includes("API_TOKEN"));
      assert.equal(loadGitStacks(projectId).length, 1);

      assert.equal((await triggerGitOpsWebhookRedeploy({ projectId, stackId: deployed.stack!.stack_id, webhookToken: "wrong-token" })).ok, false);
      assert.equal((await triggerGitOpsWebhookRedeploy({ projectId, stackId: "missing-stack" })).ok, false);
      const goodHook = await triggerGitOpsWebhookRedeploy({ projectId, stackId: deployed.stack!.stack_id, webhookToken: deployed.webhook_token });
      assert.equal(goodHook.ok, true);
      assert.equal(goodHook.redeployed, true);

      // Option C: Cron Due-Scheduler & Forensic Alerts
      assert.equal(parseCronIntervalMinutes("*/10 * * * *"), 10);
      assert.equal(parseCronIntervalMinutes("0 */2 * * *"), 120);
      assert.equal(parseCronIntervalMinutes("30 * * * *"), 60);
      assert.equal(parseCronIntervalMinutes("0 4 * * *"), 1440);
      assert.equal(parseCronIntervalMinutes("invalid"), 15);

      saveCronJobs(projectId, [
        { id: "cron-ok-1", name: "Health Check", cron_expression: "*/5 * * * *", node_id: "local-node", command: "uptime", enabled: true },
        { id: "cron-fail-1", name: "Disk Forensic Audit", cron_expression: "*/5 * * * *", node_id: "local-node", command: "fail-cron-cmd", enabled: true },
      ]);

      const dueRes = await runDueCronJobsOnMuscle({ projectId, forceAll: true });
      assert.equal(dueRes.evaluated_count, 2);
      assert.equal(dueRes.executed_count, 2);
      assert.equal(dueRes.failed_count, 1);
      const alerts = loadAlertConfig(projectId).events;
      assert.ok(alerts.some((a) => a.severity === "CRITICAL" && a.title.includes("Disk Forensic Audit")));

      for (const payload of [
        { action: "tail_service_logs", service_id: "web-app", port: 4012 },
        { action: "node_telemetry_history", node_id: "local-node" },
        { action: "list_git_stacks" },
        { action: "deploy_git_stack", name: "Route Stack", repo_url: "https://github.com/example/route.git", port: 4086 },
        { action: "gitops_webhook", stack_id: deployed.stack!.stack_id, webhook_token: deployed.webhook_token },
        { action: "delete_git_stack", stack_id: deployed.stack!.stack_id },
        { action: "run_due_cron_jobs" },
      ]) {
        const res = await serviceOpsRoute.POST(makeReq("/api/service-ops", "POST", { project_id: projectId, ...payload }));
        assert.equal(res.status, 200);
      }
      assert.equal((await deleteGitStackOnMuscle({ projectId, stackId: "missing-stack" })).ok, false);

      await withProjectStateTransaction(projectId, (draft) => {
        draft.pending_approvals.push(
          { approval_id: "appr-mcp-1", tool_name: "core_vault_search", node_id: "local-node", arguments: { query: "test" }, created_at: new Date().toISOString(), status: "pending" },
          { approval_id: "appr-mcp-2", tool_name: "core_vault_search", node_id: "local-node", arguments: { query: "test" }, created_at: new Date().toISOString(), status: "pending" }
        );
      });

      const v060Key = createMcpApiKey(projectId, "v060 Admin Key", ["read", "execute", "admin"]);
      const v060Headers = { "x-synapse-api-key": v060Key.plaintext_token };
      for (const toolCall of [
        { name: "core_deploy_git_stack", arguments: { name: "MCP Stack", repo_url: "https://github.com/example/mcp.git", port: 4087 } },
        { name: "core_tail_service_logs", arguments: { service_id: "web-app", port: 4012, lines: 50 } },
        { name: "core_get_node_telemetry_history", arguments: { node_id: "local-node" } },
        { name: "core_delete_git_stack", arguments: { stack_id: "missing-stack" } },
        { name: "core_run_due_cron_jobs", arguments: { force_all: true } },
        { name: "core_manage_backup", arguments: { action: "list" } },
        { name: "core_manage_backup", arguments: { action: "create", title: "MCP Backup" } },
        { name: "core_manage_backup", arguments: { action: "restore", backup_id: "missing-bkp" } },
        { name: "core_manage_checkpoint", arguments: { action: "list" } },
        { name: "core_manage_checkpoint", arguments: { action: "create", title: "MCP Checkpoint" } },
        { name: "core_manage_checkpoint", arguments: { action: "rollback", checkpoint_id: deployed.checkpoint_id } },
        { name: "core_manage_checkpoint", arguments: { action: "rollback", checkpoint_id: "missing-chk" } },
        { name: "core_manage_alerts", arguments: { action: "inspect" } },
        { name: "core_manage_alerts", arguments: { action: "configure", enabled: true, cpu_threshold: 80, ram_threshold: 80, disk_threshold: 85, alert_on_service_down: true } },
        { name: "core_manage_alerts", arguments: { action: "test_alert", title: "MCP Test Alert", severity: "INFO" } },
        { name: "core_manage_alerts", arguments: { action: "evaluate" } },
        { name: "core_intrusion_scan", arguments: { action: "scan", node_id: "local-node" } },
        { name: "core_intrusion_scan", arguments: { action: "block_ip", node_id: "local-node", ip: "198.51.100.44" } },
        { name: "core_hot_reload_service_code", arguments: { action: "inspect", port: 4050 } },
        { name: "core_hot_reload_service_code", arguments: { action: "hot_reload", port: 4050, code: "print('ok')" } },
        { name: "core_hot_reload_service_code", arguments: { action: "hot_reload", port: 4050, code: "" } },
        { name: "core_sqlite_studio", arguments: { table: "metrics", insert_row: { key: "k1", value: "v1" } } },
        { name: "core_manage_cron_jobs", arguments: { action: "list" } },
        { name: "core_manage_cron_jobs", arguments: { action: "save", id: "cron-mcp-1", name: "MCP Cron", command: "uptime" } },
        { name: "core_manage_cron_jobs", arguments: { action: "run_now", id: "cron-mcp-1" } },
        { name: "core_manage_cron_jobs", arguments: { action: "delete", id: "cron-mcp-1" } },
        { name: "core_manage_self_healing", arguments: { action: "inspect" } },
        { name: "core_manage_self_healing", arguments: { action: "configure", enabled: true, max_latency_ms: 1200, failure_threshold: 2, cooldown_seconds: 10 } },
        { name: "core_manage_self_healing", arguments: { action: "heal_now", port: 4050, service_id: "web-app" } },
        { name: "core_manage_self_healing", arguments: { action: "simulate_crash", port: 4050, service_id: "web-app" } },
        { name: "core_probe_service_mesh", arguments: { action: "probe_service", port: 4050, service_id: "web-app" } },
        { name: "core_probe_service_mesh", arguments: { action: "probe_link", from_port: 4050, to_port: 4012 } },
        { name: "core_probe_service_mesh", arguments: { action: "deploy_custom_service", name: "MCP Custom Svc", port: 4096, category: "backend", runtime: "python_http" } },
        { name: "core_probe_service_mesh", arguments: { action: "deploy_custom_service", name: "Bad Port", port: 80 } },
        { name: "core_manage_blueprint", arguments: { action: "list" } },
        { name: "core_manage_blueprint", arguments: { action: "deploy", blueprint_id: "bp-4060" } },
        { name: "core_manage_blueprint", arguments: { action: "undeploy", blueprint_id: "bp-4060" } },
        { name: "core_manage_blueprint", arguments: { action: "deploy", blueprint_id: "missing-bp" } },
        { name: "core_manage_domain_tls", arguments: { action: "list" } },
        { name: "core_manage_domain_tls", arguments: { action: "bind", service_id: "web-app", port: 4050, domain: "app.example.com", auto_tls: true } },
        { name: "core_manage_domain_tls", arguments: { action: "unbind", service_id: "web-app" } },
        { name: "core_system_ota_status", arguments: { inspect_nodes: false } },
        { name: "core_manage_firewall", arguments: { action: "inspect" } },
        { name: "core_manage_firewall", arguments: { action: "toggle_port_shield", port: 4050 } },
        { name: "core_manage_firewall", arguments: { action: "toggle_port_shield", port: 4050, shielded: false } },
        { name: "core_manage_firewall", arguments: { action: "apply_profile", profile: "zero_trust_tunnel" } },
        { name: "core_manage_firewall", arguments: { action: "apply_profile", profile: "web_standard" } },
        { name: "core_manage_firewall", arguments: { action: "add_ip_rule", ip_or_cidr: "198.51.100.77", rule_action: "block" } },
        { name: "core_manage_firewall", arguments: { action: "remove_ip_rule", rule_id: "fw-ip-none" } },
        { name: "core_manage_firewall", arguments: { action: "shield_port", port: 22 } },
        { name: "core_manage_cartridges", arguments: { action: "list" } },
        { name: "core_manage_cartridges", arguments: { action: "activate", cartridge_id: "docker-first" } },
        { name: "core_manage_cartridges", arguments: { action: "toggle", cartridge_id: "docker-first" } },
        { name: "core_manage_cartridges", arguments: { action: "deactivate", cartridge_id: "docker-first" } },
        { name: "core_manage_cartridges", arguments: { action: "toggle", cartridge_id: "" } },
        { name: "core_manage_cluster_nodes", arguments: { action: "list" } },
        { name: "core_manage_cluster_nodes", arguments: { action: "create_join_token", tier: "TIER_1_UNLEASHED", ttl_minutes: 15 } },
        { name: "core_manage_cluster_nodes", arguments: { action: "assign_node", node_id: "edge-node-2" } },
        { name: "core_manage_cluster_nodes", arguments: { action: "unassign_node", node_id: "edge-node-2" } },
        { name: "core_manage_cluster_nodes", arguments: { action: "assign_node", node_id: "" } },
        { name: "core_manage_projects", arguments: { action: "list" } },
        { name: "core_manage_projects", arguments: { action: "create", new_project_id: "mcp-sub-proj", name: "MCP Sub Project", planning_only: true } },
        { name: "core_manage_projects", arguments: { action: "set_planning_only", planning_only: false } },
        { name: "core_manage_projects", arguments: { action: "set_visibility", visibility: "public" } },
        { name: "core_manage_projects", arguments: { action: "audit_trail", limit: 10 } },
        { name: "core_manage_mcp_keys", arguments: { action: "list" } },
        { name: "core_manage_mcp_keys", arguments: { action: "create", name: "CI Token", scopes: ["read", "execute"] } },
        { name: "core_manage_mcp_keys", arguments: { action: "revoke", key_id: "mcp-none" } },
        { name: "core_manage_mcp_keys", arguments: { action: "revoke", key_id: "" } },
        { name: "core_run_platform_self_test", arguments: { action: "self_test" } },
        { name: "core_run_platform_self_test", arguments: { action: "toggle_debug", enabled: true } },
        { name: "core_manage_playbooks", arguments: { action: "list" } },
        { name: "core_manage_playbooks", arguments: { action: "upsert", playbook_id: "pb-mcp-1", name: "Nightly Audit", cron_expression: "0 2 * * *", prompt: "Check system" } },
        { name: "core_manage_playbooks", arguments: { action: "delete", playbook_id: "pb-mcp-1" } },
        { name: "core_manage_playbooks", arguments: { action: "create_custom_cartridge", name: "MCP Custom Rule", content: "# Rule\n" } },
        { name: "core_manage_playbooks", arguments: { action: "delete_custom_cartridge", cartridge_id: "custom-mcp-custom-rule" } },
        { name: "core_manage_approvals", arguments: { action: "list" } },
        { name: "core_manage_approvals", arguments: { action: "approve", approval_id: "appr-mcp-1" } },
        { name: "core_manage_approvals", arguments: { action: "reject", approval_id: "appr-mcp-2" } },
        { name: "core_manage_approvals", arguments: { action: "approve", approval_id: "appr-missing" } },
        { name: "core_invoke_service_action", arguments: { port: 4050, method: "GET", path: "/health" } },
        { name: "core_invoke_service_action", arguments: { port: 4050, method: "POST", path: "/api/items", payload: '{"k":"v"}' } },
        { name: "core_invoke_service_action", arguments: { port: 3001, method: "SQL", path: "/tmp/app.db", payload: "SELECT 1;" } },
        { name: "core_manage_auth_and_ai", arguments: { action: "inspect_auth" } },
        { name: "core_manage_auth_and_ai", arguments: { action: "revoke_sessions" } },
        { name: "core_manage_auth_and_ai", arguments: { action: "configure_ai_endpoint", provider: "openai-compatible", base_url: "https://api.openai.com/v1", model: "gpt-4o", enable_prompt_caching: true, enable_auto_watchdog: true } },
        { name: "core_manage_topology_bundle", arguments: { action: "export" } },
        { name: "core_manage_topology_bundle", arguments: { action: "import", bundle: { schema_version: "synapse-stack/v2.0", registered_services: [{ service_id: "svc-bundle-4050", name: "Bundle API", node_id: "local-node", category: "backend", port: 4050, protocol: "http", path: "/", healthy: true, registered_at: new Date().toISOString() }], active_cartridges: ["docker-first"], cron_jobs: [{ id: "cron-b1", name: "Bundle Cron", cron_expression: "*/15 * * * *", node_id: "local-node", command: "uptime", enabled: true }], custom_domains: {} } } },
        { name: "core_manage_topology_bundle", arguments: { action: "import", bundle: '{"schema_version":"synapse-stack/v2.0","active_cartridges":["docker-first"]}' } },
        { name: "core_manage_topology_bundle", arguments: { action: "import", bundle: "{invalid_json" } },
        { name: "core_manage_topology_bundle", arguments: { action: "import" } },
        { name: "core_cluster_canary_exec", arguments: { action: "verify_fleet_health", node_ids: ["local-node", "edge-node-2"] } },
        { name: "core_cluster_canary_exec", arguments: { action: "canary_rollout", command: "echo CANARY_OK", node_ids: ["local-node", "edge-node-2"] } },
      ]) {
        const r = await mcpRoute.POST(
          makeReq("/api/mcp", "POST", { project_id: projectId, jsonrpc: "2.0", id: 99, method: "tools/call", params: toolCall }, v060Headers)
        );
        assert.equal(r.status, 200);
      }
      const realBkpId = loadOffsiteBackups(projectId)[0]?.id;
      for (const act of ["restore", "delete"]) {
        await mcpRoute.POST(makeReq("/api/mcp", "POST", { project_id: projectId, jsonrpc: "2.0", id: 100, method: "tools/call", params: { name: "core_manage_backup", arguments: { action: act, backup_id: realBkpId } } }, v060Headers));
      }

      const promptParts = { staticPrefix: "System", dynamicSuffix: "Suffix", fullPrompt: "System\nSuffix" };
      for (const chatCmd of [
        "gitops: https://github.com/example/auto.git 4088", "delete git stack gitops-auto-4088", "telemetry history", "logs: 4088",
        "cron-due", "backup: pre-flight", "checkpoint: pre-flight", "alerts: evaluate", "intrusion: scan ssh", "hot-reload: 4050",
        "sqlite: studio", "cron-jobs: list", "self-heal: 4050", "probe-mesh: 4050", "blueprint: list", "domain-tls: list",
        "ota-status: check", "firewall: inspect", "cartridges: list", "cluster-nodes: list", "projects: list", "self-test: run",
        "playbooks: list", "approvals: list", "workbench: 4050", "auth-status: check", "topology-bundle: export", "canary-rollout: check", "mcp-keys: list",
      ]) {
        const wf = await runDeterministicAutonomousWorkflow(projectId, chatCmd, undefined, promptParts);
        assert.ok(wf.reply.length > 0);
      }
      resetBackgroundCronCooldown(projectId);
      resetBackgroundCronCooldown();
    } finally {
      process.env.CORE_GATEWAY_URL = prevGw;
    }
  });
});
