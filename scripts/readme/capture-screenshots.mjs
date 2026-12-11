#!/usr/bin/env node
// Captures authentic English dark-theme product screenshots for README.md into docs/readme/shots/.
// On Termux (Android), self-delegates into proot-distro Ubuntu under the global workstation flock.
import { spawn, spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import http from "node:http";
import { createRequire } from "node:module";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(SCRIPT_DIR, "..", "..");
const APP_ROOT = path.join(REPO_ROOT, "apps", "core-web");
const OUT_DIR = path.join(REPO_ROOT, "docs", "readme", "shots");
const START_SERVER_SCRIPT = path.join(APP_ROOT, "tests", "e2e", "start-server.mjs");
const MAX_PNG_BYTES = 450 * 1024; // 460,800 bytes
const FROZEN_CLOCK_ISO = "2026-12-10T12:00:00.000Z";
const GERMAN_CHAR_RE = /[äöüÄÖÜß]/g;
const GERMAN_WORD_RE =
  /(?<![\p{L}\p{N}])(?:Übersicht|Einstellungen|Anmelden|Abmelden|Passwort|Speichern|Abbrechen|Hinzufügen|Löschen|Willkommen|Erststart|Einrichtung|Verbindung|Knoten|Nur-Lesen)(?![\p{L}\p{N}])/giu;

async function assertEnglishUi(page, label) {
  const domState = await page.evaluate(() => {
    const htmlLang = document.documentElement.lang || "";
    const storedLocale = window.localStorage.getItem("synapse_ui_locale") || "";
    const samples = [];
    const bodyText = document.body?.innerText || "";
    if (bodyText) {
      samples.push({ source: "innerText", text: bodyText });
    }
    for (const el of document.querySelectorAll("[placeholder], [aria-label], [title]")) {
      for (const attr of ["placeholder", "aria-label", "title"]) {
        const val = el.getAttribute(attr);
        if (val) {
          samples.push({ source: `${el.tagName.toLowerCase()}[${attr}]`, text: val });
        }
      }
    }
    return { htmlLang, storedLocale, samples };
  });

  if (domState.htmlLang !== "en") {
    throw new Error(
      `[${label}] Expected document.documentElement.lang === "en", got "${domState.htmlLang}"`
    );
  }
  if (domState.storedLocale !== "en") {
    throw new Error(
      `[${label}] Expected localStorage.synapse_ui_locale === "en", got "${domState.storedLocale}"`
    );
  }

  const hits = [];
  for (const sample of domState.samples) {
    for (const line of sample.text.split(/\r?\n/)) {
      const trimmed = line.trim();
      if (!trimmed) continue;
      const charMatches = trimmed.match(GERMAN_CHAR_RE) ?? [];
      const wordMatches = trimmed.match(GERMAN_WORD_RE) ?? [];
      if (charMatches.length > 0 || wordMatches.length > 0) {
        const tokens = [...new Set([...charMatches, ...wordMatches])].join(", ");
        hits.push(`${sample.source}: "${trimmed.slice(0, 120)}" (matched: ${tokens})`);
      }
    }
  }
  if (hits.length > 0) {
    throw new Error(
      `[${label}] Residual German UI text detected (${hits.length} hit(s)):\n  - ${hits.join("\n  - ")}`
    );
  }

  const copilotVisible = await page.getByRole("button", { name: "AI Copilot" }).isVisible();
  const overviewVisible = await page.getByRole("button", { name: "Overview" }).isVisible();
  if (!copilotVisible || !overviewVisible) {
    throw new Error(
      `[${label}] Expected English navigation buttons visible (AI Copilot=${copilotVisible}, Overview=${overviewVisible})`
    );
  }
}

const isTermuxHost =
  !process.env.SYNAPSE_IN_PROOT_UBUNTU &&
  Boolean(
    process.env.TERMUX_VERSION || (process.env.PREFIX && process.env.PREFIX.includes("com.termux"))
  );

function runInTermuxProotUbuntu() {
  const homeDir = os.homedir();
  const lockFile =
    process.env.TERMUX_BROWSER_LOCK || path.join(homeDir, ".cache", "termux-proot-browser.lock");
  const lockTimeout = process.env.TERMUX_BROWSER_LOCK_TIMEOUT || "900";
  fs.mkdirSync(path.dirname(lockFile), { recursive: true });
  fs.mkdirSync(OUT_DIR, { recursive: true });

  const relFromHome = path.relative(homeDir, REPO_ROOT);
  const ubuntuWorktree =
    !relFromHome.startsWith("..") && !path.isAbsolute(relFromHome)
      ? path.posix.join("/termux-home", relFromHome.split(path.sep).join("/"))
      : REPO_ROOT;

  const probeLock = spawnSync("flock", ["-n", lockFile, "true"], { stdio: "ignore" });
  if (probeLock.error) {
    console.error(`[readme:shots] flock not available on Termux: ${probeLock.error.message}`);
    process.exit(1);
  }
  if (probeLock.status !== 0) {
    console.error(
      `[browser-lock] Global browser lock (${lockFile}) is active; waiting up to ${lockTimeout}s...`
    );
  }

  const ubuntuScript = `
    set -euo pipefail
    unset CI
    export PROOT_BROWSER=1
    UBUNTU_SHOTS_DIR="/root/synapse-readme-shots"
    mkdir -p "$UBUNTU_SHOTS_DIR"

    find "$UBUNTU_SHOTS_DIR" -mindepth 1 -maxdepth 1 \\
      ! -name 'apps' ! -name '.lock-sha256' -exec rm -rf {} +
    if [ -d "$UBUNTU_SHOTS_DIR/apps/core-web" ]; then
      find "$UBUNTU_SHOTS_DIR/apps/core-web" -mindepth 1 -maxdepth 1 \\
        ! -name 'node_modules' ! -name '.next' -exec rm -rf {} +
    fi

    tar -C "$TERMUX_WORKTREE" \\
      --exclude='.git' \\
      --exclude='node_modules' \\
      --exclude='.next' \\
      --exclude='dist' \\
      --exclude='bin' \\
      --exclude='test-results' \\
      -cf - . | tar -C "$UBUNTU_SHOTS_DIR" -xf -

    LOCK_HASH="$(sha256sum "$UBUNTU_SHOTS_DIR/apps/core-web/package-lock.json" | awk '{print $1}')"
    STAMP_FILE="$UBUNTU_SHOTS_DIR/.lock-sha256"
    PREV_HASH=""
    if [ -f "$STAMP_FILE" ]; then
      PREV_HASH="$(cat "$STAMP_FILE")"
    fi

    cd "$UBUNTU_SHOTS_DIR/apps/core-web"
    if [ "$LOCK_HASH" != "$PREV_HASH" ] || [ ! -d "node_modules" ]; then
      npm ci
      npx playwright install chromium
      printf '%s\\n' "$LOCK_HASH" > "$STAMP_FILE"
    fi

    rm -rf .next
    RAYON_NUM_THREADS=2 UV_THREADPOOL_SIZE=2 NODE_OPTIONS="--max-old-space-size=1536" NEXT_TELEMETRY_DISABLED=1 npm run build
    node ../../scripts/readme/capture-screenshots.mjs

    mkdir -p "$TERMUX_WORKTREE/docs/readme/shots"
    rm -f "$TERMUX_WORKTREE/docs/readme/shots/"*.png
    cp -a "$UBUNTU_SHOTS_DIR/docs/readme/shots/"*.png "$TERMUX_WORKTREE/docs/readme/shots/"
  `;

  const args = [
    "-w",
    lockTimeout,
    "-E",
    "75",
    "-o",
    lockFile,
    "proot-distro",
    "login",
    "ubuntu",
    "--bind",
    `${homeDir}:/termux-home`,
    "--",
    "env",
    "HOME=/root",
    "TMPDIR=/tmp",
    "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
    `TERMUX_WORKTREE=${ubuntuWorktree}`,
    "PROOT_BROWSER=1",
    "SYNAPSE_IN_PROOT_UBUNTU=1",
    "SYNAPSE_CHROMIUM_NO_SANDBOX=1",
    ...(process.env.SYNAPSE_E2E_PORT ? [`SYNAPSE_E2E_PORT=${process.env.SYNAPSE_E2E_PORT}`] : []),
    ...(process.env.E2E_PORT ? [`E2E_PORT=${process.env.E2E_PORT}`] : []),
    "bash",
    "-lc",
    ubuntuScript,
  ];

  const res = spawnSync("flock", args, { stdio: "inherit" });
  if (res.status === 75) {
    console.error(
      `[readme:shots] Timed out waiting for global browser lock (${lockFile}) after ${lockTimeout}s (exit 75).`
    );
  }
  process.exit(res.status ?? 1);
}

function findFreePort() {
  const configured = process.env.SYNAPSE_E2E_PORT || process.env.E2E_PORT;
  if (configured) {
    return Promise.resolve(Number(configured));
  }
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const addr = srv.address();
      const port = typeof addr === "object" && addr ? addr.port : 3190;
      srv.close(() => resolve(port));
    });
  });
}

function httpGetStatus(url) {
  return new Promise((resolve) => {
    const req = http.get(url, (res) => {
      res.resume();
      resolve(res.statusCode ?? 0);
    });
    req.on("error", () => resolve(0));
    req.setTimeout(2500, () => {
      req.destroy();
      resolve(0);
    });
  });
}

async function waitForHealth(baseUrl, timeoutMs = 120_000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const code = await httpGetStatus(`${baseUrl}/api/health`);
    if (code === 200) {
      return;
    }
    await new Promise((r) => setTimeout(r, 350));
  }
  throw new Error(`Timed out waiting for ${baseUrl}/api/health after ${timeoutMs}ms`);
}

async function waitForSetupToken(dataDir, timeoutMs = 15_000) {
  const tokenPath = path.join(dataDir, ".synapse-setup.token");
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    if (fs.existsSync(tokenPath)) {
      const token = fs.readFileSync(tokenPath, "utf8").trim();
      if (/^syn_setup_[0-9a-f]{32,}$/.test(token)) {
        return token;
      }
    }
    await new Promise((r) => setTimeout(r, 150));
  }
  throw new Error(`Timed out waiting for valid first-start token at ${tokenPath}`);
}

function ensureStandaloneBuild() {
  const standaloneServer = path.join(APP_ROOT, ".next", "standalone", "server.js");
  if (fs.existsSync(standaloneServer)) {
    return;
  }
  console.log("[readme:shots] Building production standalone bundle in apps/core-web ...");
  const npmCmd = process.platform === "win32" ? "npm.cmd" : "npm";
  const res = spawnSync(npmCmd, ["run", "build"], {
    cwd: APP_ROOT,
    stdio: "inherit",
    shell: process.platform === "win32",
    env: {
      ...process.env,
      NEXT_TELEMETRY_DISABLED: "1",
    },
  });
  if ((res.status ?? 1) !== 0) {
    process.exit(res.status ?? 1);
  }
}

async function stopChildProcess(child) {
  if (!child || child.exitCode !== null) {
    return;
  }
  await new Promise((resolve) => {
    const timer = setTimeout(() => {
      try {
        child.kill("SIGKILL");
      } catch {}
      resolve();
    }, 4000);
    child.once("exit", () => {
      clearTimeout(timer);
      resolve();
    });
    try {
      child.kill("SIGTERM");
    } catch {
      clearTimeout(timer);
      resolve();
    }
  });
}

async function captureAll() {
  if (isTermuxHost) {
    runInTermuxProotUbuntu();
    return;
  }

  const requireFromApp = createRequire(path.join(APP_ROOT, "package.json"));
  const { chromium } = requireFromApp("@playwright/test");

  ensureStandaloneBuild();

  const port = await findFreePort();
  const baseURL = `http://127.0.0.1:${port}`;
  const dataDir = path.join(os.tmpdir(), `synapse-e2e-data-${crypto.randomUUID()}`);
  const vaultDir = path.join(dataDir, "projects");
  fs.mkdirSync(vaultDir, { recursive: true, mode: 0o700 });

  const isProotBrowser =
    !process.env.CI && (process.env.PROOT_BROWSER === "1" || fs.existsSync("/termux-home"));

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

  const serverChild = spawn(process.execPath, [START_SERVER_SCRIPT], {
    cwd: APP_ROOT,
    stdio: "pipe",
    env: {
      ...process.env,
      SYNAPSE_E2E_PORT: String(port),
      SYNAPSE_E2E_DATA_DIR: dataDir,
      SYNAPSE_DATA_DIR: dataDir,
      SYNAPSE_VAULT_DIR: vaultDir,
      SYNAPSE_GATEWAY_URL: "http://127.0.0.1:59999",
      NEXT_TELEMETRY_DISABLED: "1",
    },
  });

  let browser = null;
  try {
    await waitForHealth(baseURL);

    browser = await chromium.launch({
      headless: true,
      args: chromiumArgs,
    });

    const context = await browser.newContext({
      baseURL,
      viewport: { width: 1440, height: 900 },
      deviceScaleFactor: 1,
      colorScheme: "dark",
      reducedMotion: "reduce",
      locale: "en-US",
      extraHTTPHeaders: { "Accept-Language": "en-US,en;q=0.9" },
      timezoneId: "UTC",
    });

    // apps/core-web/src/lib/i18n.tsx selects its UI locale exclusively via
    // localStorage["synapse_ui_locale"] (default "de"); browser locale and
    // Accept-Language headers are ignored by the app and set defensively only.
    await context.addInitScript(() => {
      window.localStorage.setItem("synapse_ui_locale", "en");
    });

    const page = await context.newPage();
    await page.clock.setFixedTime(new Date(FROZEN_CLOCK_ISO));

    await page.goto("/");
    await page.getByRole("heading", { name: "Synapse First-Start Admin Setup" }).waitFor({
      state: "visible",
      timeout: 15_000,
    });

    const setupToken = await waitForSetupToken(dataDir);
    await page.getByPlaceholder("syn_setup_...").fill(setupToken);
    await page.getByPlaceholder("••••••••••••").fill("DemoAdm!n-2026-Synapse");
    await page.getByPlaceholder("Optional…").first().fill("DemoOp3r!ator-2026-Synapse");
    await page.getByRole("button", { name: "Complete Setup & Sign In" }).click();

    await page.getByRole("button", { name: "AI Copilot" }).waitFor({
      state: "visible",
      timeout: 15_000,
    });
    await page.getByRole("button", { name: "Overview" }).waitFor({
      state: "visible",
      timeout: 15_000,
    });

    // Freeze CSS animations/transitions/carets without altering any colors or theme styles.
    await page.addStyleTag({
      content:
        "*, *::before, *::after { animation-duration: 0s !important; animation-delay: 0s !important; transition-duration: 0s !important; caret-color: transparent !important; }",
    });

    fs.mkdirSync(OUT_DIR, { recursive: true });

    const targets = [
      { file: "dashboard-1440-dark.png", width: 1440, height: 900 },
      { file: "dashboard-390-dark.png", width: 390, height: 844 },
    ];

    for (const target of targets) {
      await page.setViewportSize({ width: target.width, height: target.height });
      await page.waitForTimeout(200);
      await assertEnglishUi(page, target.file);
      const outPath = path.join(OUT_DIR, target.file);
      await page.screenshot({
        path: outPath,
        fullPage: false,
      });
      const size = fs.statSync(outPath).size;
      if (size > MAX_PNG_BYTES) {
        throw new Error(
          `Screenshot ${target.file} (${size} bytes) exceeds 450 KB limit (${MAX_PNG_BYTES} bytes)`
        );
      }
      console.log(
        `[readme:shots] Wrote ${target.file} (${target.width}x${target.height}, ${size} bytes)`
      );
    }

    await page.close();
    await context.close();
  } finally {
    if (browser) {
      await browser.close().catch(() => {});
    }
    await stopChildProcess(serverChild);
    fs.rmSync(dataDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
  }
}

captureAll().catch((err) => {
  console.error(`[readme:shots] ERROR: ${err?.stack || err}`);
  process.exit(1);
});
