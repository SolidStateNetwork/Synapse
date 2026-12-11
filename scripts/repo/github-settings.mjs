#!/usr/bin/env node
// GitHub repository metadata checker and applier backed exclusively by .github/repo-settings.json.
// Uses Node.js built-ins and authenticated `gh` CLI only. Never runs in CI and never touches taboo settings.
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(SCRIPT_DIR, "..", "..");
const SETTINGS_PATH = path.join(REPO_ROOT, ".github", "repo-settings.json");
const DEFAULT_REPO = "SolidStateNetwork/Synapse";

const TABOO_KEYS = new Set([
  "visibility",
  "private",
  "branch_protection",
  "rulesets",
  "secrets",
  "variables",
  "actions_permissions",
  "collaborators",
  "webhooks",
  "deploy_keys",
  "pages",
]);

function runGh(args, inputJson) {
  const opts = {
    cwd: REPO_ROOT,
    encoding: "utf8",
    input: inputJson !== undefined ? JSON.stringify(inputJson) : undefined,
  };
  const res = spawnSync("gh", args, opts);
  return {
    status: res.status ?? 1,
    stdout: (res.stdout || "").trim(),
    stderr: (res.stderr || "").trim(),
  };
}

function loadDesiredSettings() {
  const raw = JSON.parse(fs.readFileSync(SETTINGS_PATH, "utf8"));
  for (const key of Object.keys(raw)) {
    if (TABOO_KEYS.has(key)) {
      throw new Error(`Taboo GitHub setting key '${key}' is prohibited in ${SETTINGS_PATH}`);
    }
  }
  return raw;
}

function isFeatureUnavailable(output) {
  return /not available|not supported|upgrade|plan|422|403.*feature/i.test(output);
}

function fetchActualState(repoSlug) {
  const repoRes = runGh(["api", `repos/${repoSlug}`]);
  if (repoRes.status !== 0) {
    throw new Error(`Failed to query repos/${repoSlug}: ${repoRes.stderr || repoRes.stdout}`);
  }
  const repo = JSON.parse(repoRes.stdout);

  // Vulnerability alerts (Dependabot alerts): 204 = enabled, 404 = disabled
  const vulnRes = runGh(["api", "-i", `repos/${repoSlug}/vulnerability-alerts`]);
  const firstLine = (vulnRes.stdout.split("\n")[0] || "").trim();
  let dependabotAlerts = "unavailable";
  if (/204/.test(firstLine)) {
    dependabotAlerts = true;
  } else if (/404/.test(firstLine) || /404/.test(vulnRes.stderr)) {
    dependabotAlerts = false;
  }

  // Automated security fixes (Dependabot security update PRs)
  const autoFixRes = runGh(["api", `repos/${repoSlug}/automated-security-fixes`]);
  let dependabotSecurityUpdates =
    repo.security_and_analysis?.dependabot_security_updates?.status === "enabled";
  if (autoFixRes.status === 0 && autoFixRes.stdout) {
    const parsed = JSON.parse(autoFixRes.stdout);
    if (typeof parsed.enabled === "boolean") {
      dependabotSecurityUpdates = parsed.enabled;
    }
  } else if (isFeatureUnavailable(`${autoFixRes.stdout}\n${autoFixRes.stderr}`)) {
    dependabotSecurityUpdates = "unavailable";
  }

  // Private vulnerability reporting
  const pvrRes = runGh(["api", `repos/${repoSlug}/private-vulnerability-reporting`]);
  let privateVulnReporting = "unavailable";
  if (pvrRes.status === 0 && pvrRes.stdout) {
    const parsed = JSON.parse(pvrRes.stdout);
    if (typeof parsed.enabled === "boolean") {
      privateVulnReporting = parsed.enabled;
    }
  } else if (/404/.test(pvrRes.stderr) && !isFeatureUnavailable(pvrRes.stderr)) {
    privateVulnReporting = false;
  }

  const sec = repo.security_and_analysis || {};
  const secretScanning = sec.secret_scanning
    ? sec.secret_scanning.status === "enabled"
    : "unavailable";
  const pushProtection = sec.secret_scanning_push_protection
    ? sec.secret_scanning_push_protection.status === "enabled"
    : "unavailable";

  const labelsRes = runGh([
    "label",
    "list",
    "--repo",
    repoSlug,
    "--limit",
    "100",
    "--json",
    "name,color,description",
  ]);
  if (labelsRes.status !== 0) {
    throw new Error(`Failed to list labels: ${labelsRes.stderr || labelsRes.stdout}`);
  }
  const labelsList = JSON.parse(labelsRes.stdout);
  const labelsByName = new Map(
    labelsList.map((item) => [
      item.name,
      {
        color: String(item.color || "").toLowerCase(),
        description: String(item.description || ""),
      },
    ])
  );

  return {
    description: String(repo.description || ""),
    homepage: String(repo.homepage || ""),
    topics: [...(repo.topics || [])].sort(),
    has_issues: Boolean(repo.has_issues),
    has_wiki: Boolean(repo.has_wiki),
    has_projects: Boolean(repo.has_projects),
    has_discussions: Boolean(repo.has_discussions),
    allow_merge_commit: Boolean(repo.allow_merge_commit),
    allow_squash_merge: Boolean(repo.allow_squash_merge),
    allow_rebase_merge: Boolean(repo.allow_rebase_merge),
    delete_branch_on_merge: Boolean(repo.delete_branch_on_merge),
    security: {
      secret_scanning: secretScanning,
      secret_scanning_push_protection: pushProtection,
      dependabot_alerts: dependabotAlerts,
      dependabot_security_updates: dependabotSecurityUpdates,
      private_vulnerability_reporting: privateVulnReporting,
    },
    labelsByName,
  };
}

function buildComparisonRows(desired, actual) {
  const rows = [];
  const pushRow = (name, exp, act) => {
    if (act === "unavailable") {
      rows.push({ setting: name, expected: String(exp), actual: "nicht verfügbar", ok: "n/a" });
      return;
    }
    const expStr = Array.isArray(exp) ? exp.join(", ") : String(exp);
    const actStr = Array.isArray(act) ? act.join(", ") : String(act);
    const match = expStr === actStr;
    rows.push({ setting: name, expected: expStr, actual: actStr, ok: match ? "yes" : "NO" });
  };

  pushRow("description", desired.description, actual.description);
  pushRow("homepage", desired.homepage, actual.homepage);
  pushRow("topics", [...desired.topics].sort(), actual.topics);
  for (const field of [
    "has_issues",
    "has_wiki",
    "has_projects",
    "has_discussions",
    "allow_merge_commit",
    "allow_squash_merge",
    "allow_rebase_merge",
    "delete_branch_on_merge",
  ]) {
    pushRow(field, desired[field], actual[field]);
  }
  for (const secKey of [
    "secret_scanning",
    "secret_scanning_push_protection",
    "dependabot_alerts",
    "dependabot_security_updates",
    "private_vulnerability_reporting",
  ]) {
    pushRow(`security.${secKey}`, desired.security[secKey], actual.security[secKey]);
  }
  for (const lbl of desired.labels) {
    const expSpec = `#${lbl.color.toLowerCase()} — ${lbl.description}`;
    const found = actual.labelsByName.get(lbl.name);
    const actSpec = found ? `#${found.color} — ${found.description}` : "(missing)";
    pushRow(`label:${lbl.name}`, expSpec, actSpec);
  }
  return rows;
}

function printTable(rows) {
  console.log("| Einstellung | Soll | Ist | ok |");
  console.log("| :--- | :--- | :--- | :--- |");
  for (const r of rows) {
    console.log(`| ${r.setting} | ${r.expected} | ${r.actual} | ${r.ok} |`);
  }
}

function applySettings(repoSlug, desired, actual) {
  // 1. General & merge fields via gh repo edit + PATCH repos/<slug>
  const patchPayload = {
    description: desired.description,
    homepage: desired.homepage,
    has_issues: desired.has_issues,
    has_wiki: desired.has_wiki,
    has_projects: desired.has_projects,
    has_discussions: desired.has_discussions,
    allow_merge_commit: desired.allow_merge_commit,
    allow_squash_merge: desired.allow_squash_merge,
    allow_rebase_merge: desired.allow_rebase_merge,
    delete_branch_on_merge: desired.delete_branch_on_merge,
  };
  const secAnalysis = {};
  if (actual.security.secret_scanning !== "unavailable") {
    secAnalysis.secret_scanning = {
      status: desired.security.secret_scanning ? "enabled" : "disabled",
    };
  }
  if (actual.security.secret_scanning_push_protection !== "unavailable") {
    secAnalysis.secret_scanning_push_protection = {
      status: desired.security.secret_scanning_push_protection ? "enabled" : "disabled",
    };
  }
  if (Object.keys(secAnalysis).length > 0) {
    patchPayload.security_and_analysis = secAnalysis;
  }

  const patchRes = runGh(["api", "-X", "PATCH", `repos/${repoSlug}`, "--input", "-"], patchPayload);
  if (patchRes.status !== 0) {
    throw new Error(`PATCH repos/${repoSlug} failed: ${patchRes.stderr || patchRes.stdout}`);
  }

  // 2. Topics via PUT repos/<slug>/topics (atomically replaces topic list)
  const topicsRes = runGh(["api", "-X", "PUT", `repos/${repoSlug}/topics`, "--input", "-"], {
    names: [...desired.topics].sort(),
  });
  if (topicsRes.status !== 0) {
    throw new Error(`PUT repos/${repoSlug}/topics failed: ${topicsRes.stderr || topicsRes.stdout}`);
  }

  // 3. Dependabot vulnerability alerts
  if (actual.security.dependabot_alerts !== "unavailable") {
    const method = desired.security.dependabot_alerts ? "PUT" : "DELETE";
    const res = runGh(["api", "-X", method, `repos/${repoSlug}/vulnerability-alerts`]);
    if (res.status !== 0 && !isFeatureUnavailable(`${res.stdout}\n${res.stderr}`)) {
      throw new Error(`vulnerability-alerts (${method}) failed: ${res.stderr}`);
    }
  }

  // 4. Dependabot automated security update PRs (keep OFF)
  if (
    actual.security.dependabot_security_updates !== "unavailable" &&
    actual.security.dependabot_security_updates !== desired.security.dependabot_security_updates
  ) {
    const method = desired.security.dependabot_security_updates ? "PUT" : "DELETE";
    const res = runGh(["api", "-X", method, `repos/${repoSlug}/automated-security-fixes`]);
    if (res.status !== 0 && !isFeatureUnavailable(`${res.stdout}\n${res.stderr}`)) {
      throw new Error(`automated-security-fixes (${method}) failed: ${res.stderr}`);
    }
  }

  // 5. Private vulnerability reporting
  if (actual.security.private_vulnerability_reporting !== "unavailable") {
    const method = desired.security.private_vulnerability_reporting ? "PUT" : "DELETE";
    const res = runGh(["api", "-X", method, `repos/${repoSlug}/private-vulnerability-reporting`]);
    if (res.status !== 0 && !isFeatureUnavailable(`${res.stdout}\n${res.stderr}`)) {
      throw new Error(`private-vulnerability-reporting (${method}) failed: ${res.stderr}`);
    }
  }

  // 6. Managed labels (create or edit only; never delete existing standard labels)
  for (const lbl of desired.labels) {
    const existing = actual.labelsByName.get(lbl.name);
    const subcmd = existing ? "edit" : "create";
    const res = runGh([
      "label",
      subcmd,
      lbl.name,
      "--repo",
      repoSlug,
      "--color",
      lbl.color.toLowerCase(),
      "--description",
      lbl.description,
    ]);
    if (res.status !== 0) {
      throw new Error(`gh label ${subcmd} ${lbl.name} failed: ${res.stderr || res.stdout}`);
    }
  }
}

function main() {
  const args = process.argv.slice(2);
  const doApply = args.includes("--apply");
  const doCheck = args.includes("--check") || !doApply;
  const repoIdx = args.indexOf("--repo");
  const repoSlug = repoIdx !== -1 && args[repoIdx + 1] ? args[repoIdx + 1] : DEFAULT_REPO;

  const desired = loadDesiredSettings();
  let actual = fetchActualState(repoSlug);

  if (doApply) {
    applySettings(repoSlug, desired, actual);
    actual = fetchActualState(repoSlug);
  }

  if (doCheck || doApply) {
    const rows = buildComparisonRows(desired, actual);
    printTable(rows);
    const failed = rows.filter((r) => r.ok === "NO");
    if (failed.length > 0) {
      console.error(`\nGitHub repository settings drift detected (${failed.length} item(s)).`);
      process.exit(1);
    }
    console.log(`\nAll ${rows.length} managed GitHub repository settings match ${SETTINGS_PATH}.`);
  }
}

main();
