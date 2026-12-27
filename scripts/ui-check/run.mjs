#!/usr/bin/env node
// Reusable browser verification for the embedded Synapse Go Core UI (ui/ -> internal/ui/static).
// Usage: node scripts/ui-check/run.mjs [--help]. Exit codes: 0 clean, 1 findings, 2 usage/start/setup errors.
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { UsageError, helpText, parseArgs } from "./args.mjs";
import {
  SeedError,
  bootstrapInstance,
  seedInstance,
  startTargetServer,
  waitForHostMetrics,
  waitForModules,
} from "./bootstrap.mjs";
import { chromiumLaunchOptions, probePlaywright } from "./browser.mjs";
import { loadCatalogs } from "./catalog.mjs";
import {
  alertsRoleCheck,
  aiRoleCheck,
  archiveRoleCheck,
  automationRoleCheck,
  backupsRoleCheck,
  cockpitRoleCheck,
  deployRoleCheck,
  edgeRoleCheck,
  ensureDir,
  healthRoleCheck,
  logsRoleCheck,
  panicRoleCheck,
  readinessRoleCheck,
  runGroup,
  secopsRoleCheck,
  stacksRoleCheck,
  widgetRoleCheck,
} from "./matrix.mjs";
import { buildResult, consoleLine, exitCodeFor, renderSummary, utcStamp } from "./report.mjs";
import {
  StartupError,
  binaryName,
  buildBinary,
  buildUi,
  checkUiDrift,
  startFakeAIServer,
  startFakeCockpitRuntimeServer,
  startFakeCoreUpdateServer,
  startFakeDeployRuntimeServer,
  startFakeEdgeRuntimeServer,
  startFakeGatewayServer,
  startFakeLiteLLMServer,
  startFakePBSServer,
  startFakeSecurityRuntimeServer,
  startFakeStacksRuntimeServer,
  startFakeStage6ApplierServer,
  startServer,
} from "./server.mjs";
import { VIEWS, planViews } from "./views.mjs";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");
const LATEST_DIR = path.join(REPO_ROOT, "test-results", "ui-check");

const STATIC_NOT_COVERED = [
  "Light theme: the embedded UI ships a single dark theme (color-scheme: dark, no theme switch); only dark is checked.",
  "TOTP-enabled state (disable form, recovery codes) and TOTP/recovery-code sign-in: would require enrolling TOTP on the checked account.",
  "Issued join-token panel: POST /api/v2/tokens needs a reachable core-gateway (502 otherwise); only the confirmation dialog is checked.",
  "Populated nodes table: nodes register through the mTLS hub with a real agent; the empty state is checked.",
  "Populated jobs table: no /api/v2 endpoint enqueues jobs; the empty state is checked.",
  "Module failure states (crashed module, open circuit breaker) are not provoked.",
  "No pixel diffing: screenshots are measured, not compared; time stamps and probe latencies vary between runs.",
];

function git(args) {
  const res = spawnSync("git", args, { cwd: REPO_ROOT, encoding: "utf8" });
  return res.status === 0 ? res.stdout.trim() : "unknown";
}

function log(msg) {
  process.stderr.write(`${msg}\n`);
}

function groupSkipped(skipped) {
  const byReason = new Map();
  for (const s of skipped) {
    const key = s.reason;
    if (!byReason.has(key)) byReason.set(key, new Set());
    byReason.get(key).add(s.role === "anonymous" ? s.id : `${s.id} (${s.role})`);
  }
  return [...byReason].map(([reason, ids]) => `Skipped — ${reason}: ${[...ids].join(", ")}`);
}

async function main() {
  let opts;
  try {
    opts = parseArgs(process.argv.slice(2), process.env);
  } catch (err) {
    if (err instanceof UsageError) {
      log(`[ui-check] ${err.message}`);
      return 2;
    }
    throw err;
  }
  if (opts.help) {
    process.stdout.write(helpText());
    return 0;
  }

  const startedAt = Date.now();
  const t0 = performance.now();
  const phases = {};
  const mark = (name, since) => {
    phases[name] = Math.round(performance.now() - since);
    return performance.now();
  };
  const mode = opts.url ? "url" : "spawned";
  const pw = probePlaywright(REPO_ROOT);
  if (!pw.ok) {
    log(`[ui-check] ${pw.reason}`);
    return 2;
  }
  const catalogs = loadCatalogs(REPO_ROOT);
  let plan;
  try {
    plan = planViews(VIEWS, {
      views: opts.views,
      roles: opts.roles,
      mode,
      haveCreds: mode === "url" ? { admin: Boolean(opts.admin), operator: Boolean(opts.operator) } : { admin: true, operator: true },
    });
  } catch (err) {
    log(`[ui-check] ${err.message}`);
    return 2;
  }

  const outDir = path.resolve(REPO_ROOT, opts.out ?? path.join("test-results", "ui-check", utcStamp()));
  const shotsDir = ensureDir(path.join(outDir, "shots"));
  const cleanups = [];
  const ctxPending = { server: null, target: null, gateway: null, dataDir: null };
  let tmpDir = null;
  let keepInfo = null;
  const runCleanups = async () => {
    while (cleanups.length) await cleanups.pop()().catch(() => {});
  };
  const SIGNAL_EXIT = { SIGINT: 130, SIGTERM: 143, SIGHUP: 129 };
  const onSignal = (sig) => {
    log(`[ui-check] ${sig} received; stopping browser and server`);
    void runCleanups().finally(() => process.exit(SIGNAL_EXIT[sig] ?? 1));
  };
  for (const sig of Object.keys(SIGNAL_EXIT)) process.once(sig, onSignal);

  const meta = {
    timestamp: new Date(startedAt).toISOString(),
    gitSha: git(["rev-parse", "--short", "HEAD"]),
    branch: git(["rev-parse", "--abbrev-ref", "HEAD"]),
    mode,
    baseUrl: mode === "url" ? opts.url : null,
    widths: opts.widths,
    langs: opts.langs,
    roles: opts.roles,
    modules: mode === "spawned" ? opts.modules : [],
    viewsFilter: opts.views,
    versions: { node: process.version, playwright: pw.playwrightVersion, axePlaywright: pw.axePlaywrightVersion },
  };

  try {
    let base = opts.url;
    let creds = { admin: opts.admin, operator: opts.operator };
    let seedFacts = null;
    let tPhase = performance.now();
    if (mode === "url") {
      try {
        await fetch(`${base}/`, { signal: AbortSignal.timeout(10000) });
      } catch (err) {
        const cause = err?.cause?.code ?? err?.cause?.errors?.[0]?.code ?? err?.cause?.message;
        throw new StartupError(`cannot reach --url ${base}: ${cause || err?.message || err}`);
      }
    }
    if (mode === "spawned") {
      const drift = checkUiDrift(REPO_ROOT);
      if (opts.buildUi) {
        log("[ui-check] building embedded UI (cd ui && npm ci && npm run build)");
        await buildUi(REPO_ROOT);
        meta.uiDrift = { stale: false, rebuilt: true };
      } else {
        meta.uiDrift = drift;
        if (drift.stale) log(`[ui-check] WARNING: ${drift.hint}`);
      }
      tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-ui-check-"));
      cleanups.push(async () => fs.rmSync(tmpDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 }));
      let binary = opts.binary ? path.resolve(opts.binary) : null;
      if (!binary && opts.build) {
        log("[ui-check] building synapse (CGO_ENABLED=0 go build ./cmd/synapse)");
        binary = await buildBinary(REPO_ROOT, tmpDir);
        tPhase = mark("buildMs", tPhase);
      } else if (!binary) {
        binary = path.join(REPO_ROOT, binaryName());
      }
      if (!fs.existsSync(binary)) throw new StartupError(`synapse binary not found at ${binary} (use --binary <path> or drop --no-build)`);
      meta.binary = path.basename(binary);
      const dataDir = path.join(tmpDir, "data");
      fs.mkdirSync(dataDir, { recursive: true, mode: 0o700 });
      const target = await startTargetServer();
      cleanups.push(target.close);
      const gateway = await startFakeGatewayServer();
      cleanups.push(gateway.close);
      const fakeAi = opts.modules.includes("ai") ? await startFakeAIServer() : null;
      if (fakeAi) cleanups.push(fakeAi.close);
      const fakePbs = opts.modules.includes("backup") ? await startFakePBSServer() : null;
      if (fakePbs) cleanups.push(fakePbs.close);
      const fakeStacks = opts.modules.includes("stacks") ? await startFakeStacksRuntimeServer() : null;
      if (fakeStacks) cleanups.push(fakeStacks.close);
      const fakeDeploy = opts.modules.includes("deploy") ? await startFakeDeployRuntimeServer() : null;
      if (fakeDeploy) cleanups.push(fakeDeploy.close);
      const fakeEdge = opts.modules.includes("edge") ? await startFakeEdgeRuntimeServer() : null;
      if (fakeEdge) cleanups.push(fakeEdge.close);
      const fakeSecurity = opts.modules.includes("security") ? await startFakeSecurityRuntimeServer() : null;
      if (fakeSecurity) cleanups.push(fakeSecurity.close);
      const fakeStage6 = await startFakeStage6ApplierServer();
      cleanups.push(fakeStage6.close);
      const fakeCoreUpdate = await startFakeCoreUpdateServer();
      cleanups.push(fakeCoreUpdate.close);
      const fakeCockpit = await startFakeCockpitRuntimeServer();
      cleanups.push(fakeCockpit.close);
      const fakeLiteLLM = await startFakeLiteLLMServer();
      cleanups.push(fakeLiteLLM.close);
      const server = await startServer({
        binary,
        dataDir,
        modules: opts.modules,
        gatewayControlUrl: gateway.url,
        internalToken: gateway.internalToken,
        stacksFakeRuntimeUrl: fakeStacks?.url ?? "",
        deployFakeRuntimeUrl: fakeDeploy?.url ?? "",
        edgeFakeRuntimeUrl: fakeEdge?.url ?? "",
        securityFakeRuntimeUrl: fakeSecurity?.url ?? "",
        stage6FakeApplierUrl: fakeStage6.url,
        coreUpdatePubKey: fakeCoreUpdate.pubKey,
        cockpitFakeRuntimeUrl: fakeCockpit.url,
      });
      cleanups.push(server.stop);
      base = server.base;
      log(`[ui-check] synapse listening on ${base}`);
      tPhase = mark("startMs", tPhase);
      ctxPending.server = server;
      ctxPending.target = target;
      ctxPending.gateway = gateway;
      ctxPending.fakeAi = fakeAi;
      ctxPending.fakePbs = fakePbs;
      ctxPending.fakeStacks = fakeStacks;
      ctxPending.fakeDeploy = fakeDeploy;
      ctxPending.fakeEdge = fakeEdge;
      ctxPending.fakeSecurity = fakeSecurity;
      ctxPending.fakeStage6 = fakeStage6;
      ctxPending.fakeCoreUpdate = fakeCoreUpdate;
      ctxPending.fakeCockpit = fakeCockpit;
      ctxPending.fakeLiteLLM = fakeLiteLLM;
      ctxPending.dataDir = dataDir;
    }

    const browser = await pw.chromium.launch(chromiumLaunchOptions(process.env, pw.executablePath));
    cleanups.push(() => browser.close());
    meta.versions.chromium = browser.version();
    const hostsSeeded = mode === "spawned" && opts.modules.includes("health");
    const alertsSeeded = mode === "spawned" && opts.modules.includes("alerts");
    const logsSeeded = mode === "spawned" && opts.modules.includes("logs");
    const aiSeeded = mode === "spawned" && opts.modules.includes("ai");
    const backupsSeeded = mode === "spawned" && opts.modules.includes("backup");
    const panicSeeded = mode === "spawned" && opts.modules.includes("panic");
    const stacksSeeded = mode === "spawned" && opts.modules.includes("stacks");
    const deploySeeded = mode === "spawned" && opts.modules.includes("deploy");
    const edgeSeeded = mode === "spawned" && opts.modules.includes("edge");
    const securitySeeded = mode === "spawned" && opts.modules.includes("security");
    const archiveSeeded = mode === "spawned" && opts.modules.includes("archive");
    const stage6Seeded = mode === "spawned";
    let seededPanicSecrets = [];
    let seededStacksSecrets = [];
    let seededDeploySecrets = [];
    let seededEdgeSecrets = [];
    let seededSecuritySecrets = [];
    let seededArchiveSecrets = [];
    let seededStage6Secrets = [];
    let seededReadinessSecrets = [];
    let seededCockpitSecrets = [];
    const checkBackupSecretLeak = (text) => {
      const pbs = ctxPending.fakePbs;
      return Boolean(pbs && (text.includes(pbs.authSecret) || text.includes(pbs.authId) || /PBSAPIToken=/i.test(text)));
    };
    const checkPanicSecretLeak = (text) => seededPanicSecrets.some((s) => Boolean(s && text.includes(s)));
    const checkStacksSecretLeak = (text) =>
      seededStacksSecrets.some((s) => Boolean(s && text.includes(s))) || /\bsyn_whk_[0-9a-f]{16,}\b/i.test(text);
    const checkDeploySecretLeak = (text) =>
      seededDeploySecrets.some((s) => Boolean(s && text.includes(s))) || /\bBearer\s+[A-Za-z0-9._-]{16,}/.test(text);
    const checkEdgeSecretLeak = (text) =>
      seededEdgeSecrets.some((s) => Boolean(s && text.includes(s))) ||
      Boolean(ctxPending.fakeEdge && text.includes(ctxPending.fakeEdge.url)) ||
      /\bBearer\s+[A-Za-z0-9._-]{16,}/.test(text);
    const checkSecuritySecretLeak = (text) =>
      seededSecuritySecrets.some((s) => Boolean(s && text.includes(s))) ||
      Boolean(ctxPending.fakeSecurity && text.includes(ctxPending.fakeSecurity.url)) ||
      /\bBearer\s+[A-Za-z0-9._-]{16,}/.test(text) ||
      /\bX-Api-Key\s*:\s*\S+/i.test(text);
    const checkStage6SecretLeak = (text) =>
      seededStage6Secrets.some((s) => Boolean(s && text.includes(s))) ||
      Boolean(ctxPending.fakeStage6 && text.includes(ctxPending.fakeStage6.url)) ||
      /\bsyn_pwh_[0-9a-f]{16,}\b/i.test(text) ||
      /\bsyn_bp_[0-9a-f]{16,}\b/i.test(text);
    const checkArchiveSecretLeak = (text) => seededArchiveSecrets.some((s) => Boolean(s && text.includes(s)));
    const checkReadinessSecretLeak = (text) =>
      seededReadinessSecrets.some((s) => Boolean(s && text.includes(s))) ||
      Boolean(ctxPending.fakeCoreUpdate && text.includes(ctxPending.fakeCoreUpdate.url)) ||
      /\b[0-9a-f]{64}\b/i.test(text);
    const checkCockpitSecretLeak = (text) =>
      seededCockpitSecrets.some((s) => Boolean(s && text.includes(s))) ||
      Boolean(ctxPending.fakeLiteLLM && (text.includes(ctxPending.fakeLiteLLM.url) || text.includes(ctxPending.fakeLiteLLM.apiKey))) ||
      Boolean(ctxPending.fakeCockpit && text.includes(ctxPending.fakeCockpit.url)) ||
      /\b[0-9a-f]{64}\b/i.test(text);
    const ctx = {
      browser,
      AxeBuilder: pw.AxeBuilder,
      base,
      catalogs,
      shotsDir,
      repoRoot: REPO_ROOT,
      seeded: mode === "spawned",
      hostsSeeded,
      alertsSeeded,
      logsSeeded,
      aiSeeded,
      backupsSeeded,
      panicSeeded,
      stacksSeeded,
      deploySeeded,
      edgeSeeded,
      securitySeeded,
      archiveSeeded,
      stage6Seeded,
      checkBackupSecretLeak,
      checkPanicSecretLeak,
      checkStacksSecretLeak,
      checkDeploySecretLeak,
      checkEdgeSecretLeak,
      checkSecuritySecretLeak,
      checkArchiveSecretLeak,
      checkStage6SecretLeak,
      checkReadinessSecretLeak,
      checkCockpitSecretLeak,
      log,
      versions: meta.versions,
    };
    const rows = [];
    const expectedAbsent = [];
    const pick = (phase, role) => plan.planned.filter((p) => p.view.phase === phase && p.role === role);

    const preSetup = pick("pre-setup", "anonymous");
    for (const width of opts.widths) {
      for (const lang of opts.langs) {
        if (preSetup.length) rows.push(...(await runGroup(ctx, { width, lang, role: "anonymous", items: preSetup })).rows);
      }
    }

    if (mode === "spawned") {
      tPhase = mark("preSetupCapturesMs", tPhase);
      const boot = await bootstrapInstance({ base, setupTokenPath: ctxPending.server.setupTokenPath });
      creds = { admin: boot.admin, operator: boot.operator };
      await waitForModules(boot.api, opts.modules);
      if (opts.modules.includes("health") && ctxPending.gateway) {
        await waitForHostMetrics(boot.api, ctxPending.gateway.nodeCount);
      }
      if (opts.modules.includes("widgets") && opts.modules.includes("status")) {
        seedFacts = await seedInstance(boot.api, {
          targetUrl: ctxPending.target.url,
          dataDir: ctxPending.dataDir,
          modules: opts.modules,
          expectedHosts: ctxPending.gateway ? ctxPending.gateway.nodeCount : 0,
          aiBaseUrl: ctxPending.fakeAi?.url ?? "",
          aiApiKey: ctxPending.fakeAi?.apiKey ?? "",
          pbsBaseUrl: ctxPending.fakePbs?.url ?? "",
          pbsAuthId: ctxPending.fakePbs?.authId ?? "",
          pbsAuthSecret: ctxPending.fakePbs?.authSecret ?? "",
          fakeDeployUrl: ctxPending.fakeDeploy?.url ?? "",
          fakeEdgeUrl: ctxPending.fakeEdge?.url ?? "",
          fakeSecurityUrl: ctxPending.fakeSecurity?.url ?? "",
          fakeStage6Url: ctxPending.fakeStage6?.url ?? "",
          coreUpdateUrl: ctxPending.fakeCoreUpdate?.url ?? "",
          coreUpdateManifestUrl: ctxPending.fakeCoreUpdate?.manifestUrl ?? "",
          coreUpdatePubKey: ctxPending.fakeCoreUpdate?.pubKey ?? "",
          fakeCockpitUrl: ctxPending.fakeCockpit?.url ?? "",
          fakeLiteLLMUrl: ctxPending.fakeLiteLLM?.url ?? "",
          fakeLiteLLMApiKey: ctxPending.fakeLiteLLM?.apiKey ?? "",
          operatorCreds: boot.operator,
          onPanicSecrets: (secrets) => { seededPanicSecrets = secrets; },
          onStacksSecrets: (secrets) => { seededStacksSecrets = secrets; },
          onDeploySecrets: (secrets) => { seededDeploySecrets = secrets; },
          onEdgeSecrets: (secrets) => { seededEdgeSecrets = secrets; },
          onSecuritySecrets: (secrets) => { seededSecuritySecrets = secrets; },
          onArchiveSecrets: (secrets) => { seededArchiveSecrets = secrets; },
          onStage6Secrets: (secrets) => { seededStage6Secrets = secrets; },
          onReadinessSecrets: (secrets) => { seededReadinessSecrets = secrets; },
          onCockpitSecrets: (secrets) => { seededCockpitSecrets = secrets; },
        });
        log(
          `[ui-check] seeded ${seedFacts.widgets} widgets, ${seedFacts.healthMonitors} health monitors, ${seedFacts.healthHosts} host telemetry snapshots, ${seedFacts.alertRules} alert rules, ${seedFacts.logQueries} saved log queries, ${seedFacts.logBookmarks} log bookmarks, ${seedFacts.aiProviders} AI provider(s), ${seedFacts.aiBudgets} AI budget(s), ${seedFacts.aiMcpKeys} MCP key(s), ${seedFacts.backupPolicies} backup policy(ies) (${seedFacts.backupRuns} run, ${seedFacts.backupVerifyResults} PBS verify, ${seedFacts.backupDrills} drill), ${seedFacts.panicStates} panic state(s) (${seedFacts.panicActions} action, ${seedFacts.panicDrills} drill, ${seedFacts.panicVerifications} verify), ${seedFacts.stacks} stack(s), ${seedFacts.deployPipelines} deploy pipeline(s), ${seedFacts.edgeAdapters} edge adapter(s), ${seedFacts.edgeRoutes} edge route(s), ${seedFacts.edgeDnsRecords} DNS record(s), ${seedFacts.edgeCertificates} cert(s), ${seedFacts.securityLapiTargets} LAPI target(s), ${seedFacts.securityFimBaselines} FIM baseline(s), ${seedFacts.securityBlocklist} blocklist entry(ies), ${seedFacts.securityFindings} security finding(s), ${seedFacts.securityScores} posture score(s), archive(${seedFacts.archivePolicies}p/${seedFacts.archiveRollups}r/${seedFacts.archiveSnapshots}s/${seedFacts.archiveReports}rep), stage6(${seedFacts.stage6 ? `${seedFacts.stage6.blueprints}bp/${seedFacts.stage6.playbooks}pb/${seedFacts.stage6.updatePlans}upd/${seedFacts.stage6.projectNodes}n/${seedFacts.stage6.cartridges}c/${seedFacts.stage6.lexiconDocs}d` : "off"}), cockpit(${seedFacts.cockpitServices}svc/${seedFacts.cockpitUpgrades}upg/${seedFacts.cockpitGateways}gw/${seedFacts.cockpitExports}exp), 2 status pages, projects`
        );
      } else {
        ctx.seeded = false;
        log("[ui-check] widgets/status modules disabled: seeding skipped, seeded views will fail visibly");
      }
      keepInfo = { base, dataDir: ctxPending.dataDir, creds };
      tPhase = mark("setupAndSeedMs", tPhase);
    }

    for (const width of opts.widths) {
      for (const lang of opts.langs) {
        const anon = pick("anonymous", "anonymous");
        if (anon.length) rows.push(...(await runGroup(ctx, { width, lang, role: "anonymous", items: anon })).rows);
        for (const role of opts.roles) {
          const items = pick("session", role);
          if (!items.length) continue;
          const res = await runGroup(ctx, { width, lang, role, items, creds: creds[role] });
          rows.push(...res.rows);
          expectedAbsent.push(...res.expectedAbsent);
        }
      }
    }

    const roleChecks = [
      widgetRoleCheck(rows, seedFacts),
      healthRoleCheck(rows, seedFacts),
      alertsRoleCheck(rows, seedFacts),
      logsRoleCheck(rows, seedFacts),
      aiRoleCheck(rows, seedFacts),
      backupsRoleCheck(rows, seedFacts),
      panicRoleCheck(rows, seedFacts),
      stacksRoleCheck(rows, seedFacts),
      deployRoleCheck(rows, seedFacts),
      edgeRoleCheck(rows, seedFacts),
      secopsRoleCheck(rows, seedFacts),
      automationRoleCheck(rows, seedFacts),
      archiveRoleCheck(rows, seedFacts),
      readinessRoleCheck(rows, seedFacts),
      cockpitRoleCheck(rows, seedFacts),
    ].filter(Boolean);
    mark("capturesMs", tPhase);
    meta.durationMs = Math.round(performance.now() - t0);
    meta.phasesMs = phases;
    meta.browser = `Chromium ${meta.versions.chromium}, Playwright ${meta.versions.playwright}, axe-core ${meta.versions.axeCore ?? "n/a"}`;
    const result = buildResult({ meta, rows, expectedAbsent, roleChecks, notCovered: [...STATIC_NOT_COVERED, ...groupSkipped(plan.skipped)] });
    ensureDir(LATEST_DIR);
    const json = `${JSON.stringify(result, null, 2)}\n`;
    const md = renderSummary(result);
    fs.writeFileSync(path.join(outDir, "result.json"), json);
    fs.writeFileSync(path.join(outDir, "summary.md"), md);
    fs.writeFileSync(path.join(LATEST_DIR, "latest.json"), json);
    fs.writeFileSync(path.join(LATEST_DIR, "latest.md"), md);
    const summaryPath = path.relative(REPO_ROOT, path.join(outDir, "summary.md")).split(path.sep).join("/");
    process.stdout.write(`${consoleLine(result, summaryPath.startsWith("..") ? path.join(outDir, "summary.md") : summaryPath)}\n`);
    if (opts.warnOnly && exitCodeFor(result, { warnOnly: false }) !== 0) log("[ui-check] --warn-only: findings reported above, exiting 0 (this is not a passing result)");
    return exitCodeFor(result, { warnOnly: opts.warnOnly });
  } catch (err) {
    if (err instanceof StartupError || err instanceof SeedError) {
      log(`[ui-check] setup failed: ${err.message}`);
      return 2;
    }
    log(`[ui-check] unexpected error: ${err?.stack || err}`);
    return 2;
  } finally {
    if (opts.keepServer && keepInfo) {
      const credFile = path.join(tmpDir, "ui-check-credentials.json");
      fs.writeFileSync(credFile, `${JSON.stringify(keepInfo.creds, null, 2)}\n`, { mode: 0o600 });
      log(`[ui-check] --keep-server: ${keepInfo.base} (data dir ${keepInfo.dataDir}); credentials in ${credFile} (0600). Stop with Ctrl+C.`);
      // Keep only the browser cleanup; the server, probe target and temp dir stay up until the process is interrupted.
      const browserClose = cleanups.pop();
      await browserClose?.().catch(() => {});
      for (const [sig, code] of Object.entries(SIGNAL_EXIT)) {
        process.removeAllListeners(sig);
        process.once(sig, () => void runCleanups().finally(() => process.exit(code)));
      }
      await new Promise(() => {});
    }
    await runCleanups();
  }
}

main().then(
  (code) => process.exit(code),
  (err) => {
    log(`[ui-check] fatal: ${err?.stack || err}`);
    process.exit(2);
  }
);
