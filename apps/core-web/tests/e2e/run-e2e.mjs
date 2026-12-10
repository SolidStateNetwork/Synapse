#!/usr/bin/env node
import { spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const appRoot = path.resolve(__dirname, "../..");

const rawArgs = process.argv.slice(2);
const mode = rawArgs[0] === "smoke" || rawArgs[0] === "e2e" ? rawArgs[0] : "e2e";
const extraArgs = rawArgs[0] === "smoke" || rawArgs[0] === "e2e" ? rawArgs.slice(1) : rawArgs;

const isTermuxHost =
  !process.env.SYNAPSE_IN_PROOT_UBUNTU &&
  Boolean(
    process.env.TERMUX_VERSION || (process.env.PREFIX && process.env.PREFIX.includes("com.termux"))
  );

if (isTermuxHost) {
  const helperPath = path.join(os.homedir(), "bin", "synapse-browser");
  if (!fs.existsSync(helperPath)) {
    console.error(
      `[run-e2e] Missing Termux browser helper at ${helperPath}. Copy scripts/dev/synapse-browser.sh to ~/bin/synapse-browser (see docs/ENVIRONMENTS.md).`
    );
    process.exit(1);
  }
  const result = spawnSync(helperPath, [mode, ...extraArgs], {
    stdio: "inherit",
    env: process.env,
  });
  process.exit(result.status ?? 1);
}

const playwrightCli = path.join(appRoot, "node_modules", "@playwright", "test", "cli.js");
if (!fs.existsSync(playwrightCli)) {
  console.error(
    `[run-e2e] Playwright CLI not found at ${playwrightCli}. Run 'npm ci' inside apps/core-web.`
  );
  process.exit(1);
}

const pwArgs =
  mode === "smoke"
    ? [playwrightCli, "test", "tests/e2e/smoke.spec.ts", ...extraArgs]
    : [playwrightCli, "test", ...extraArgs];

const result = spawnSync(process.execPath, pwArgs, {
  cwd: appRoot,
  stdio: "inherit",
  env: process.env,
});
process.exit(result.status ?? 1);
