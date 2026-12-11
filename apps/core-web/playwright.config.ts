import crypto from "node:crypto";
import fs, { existsSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { defineConfig } from "@playwright/test";

const e2ePort = process.env.SYNAPSE_E2E_PORT || process.env.E2E_PORT || "3100";
const baseURL = `http://127.0.0.1:${e2ePort}`;

const isProotBrowser =
  !process.env.CI && (process.env.PROOT_BROWSER === "1" || existsSync("/termux-home"));

const dataDir =
  process.env.SYNAPSE_E2E_DATA_DIR ||
  path.join(os.tmpdir(), `synapse-e2e-data-${crypto.randomUUID()}`);
const vaultDir = path.join(dataDir, "projects");

fs.mkdirSync(vaultDir, { recursive: true, mode: 0o700 });
process.env.SYNAPSE_E2E_DATA_DIR = dataDir;
process.env.SYNAPSE_DATA_DIR = dataDir;
process.env.SYNAPSE_VAULT_DIR = vaultDir;
process.env.SYNAPSE_GATEWAY_URL = "http://127.0.0.1:59999";

const chromiumArgs = [
  "--disable-dev-shm-usage",
  ...(isProotBrowser || process.env.SYNAPSE_CHROMIUM_NO_SANDBOX === "1"
    ? ["--no-sandbox", "--disable-setuid-sandbox"]
    : []),
  ...(isProotBrowser
    ? [
        "--disable-gpu",
        "--no-zygote",
        "--renderer-process-limit=1",
        "--disable-extensions",
        "--disable-background-networking",
        "--mute-audio",
      ]
    : []),
];

export default defineConfig({
  testDir: "./tests/e2e",
  outputDir: "../../test-results/playwright",
  fullyParallel: false,
  workers: 1,
  retries: 0,
  timeout: 45_000,
  expect: {
    timeout: 15_000,
  },
  reporter: [["list"]],
  globalTeardown: "./tests/e2e/global-teardown.ts",
  use: {
    baseURL,
    headless: true,
    viewport: { width: 1280, height: 720 },
    trace: "retain-on-failure",
    browserName: "chromium",
    launchOptions: {
      args: chromiumArgs,
    },
  },
  webServer: {
    command: "node ./tests/e2e/start-server.mjs",
    url: `${baseURL}/api/health`,
    timeout: 300_000,
    stdout: "pipe",
    stderr: "pipe",
    reuseExistingServer: !process.env.CI && !isProotBrowser,
    env: {
      ...process.env,
      SYNAPSE_E2E_PORT: e2ePort,
      SYNAPSE_E2E_DATA_DIR: dataDir,
      SYNAPSE_DATA_DIR: dataDir,
      SYNAPSE_VAULT_DIR: vaultDir,
      SYNAPSE_GATEWAY_URL: "http://127.0.0.1:59999",
      NEXT_TELEMETRY_DISABLED: "1",
    },
  },
});
