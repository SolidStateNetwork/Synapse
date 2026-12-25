// Playwright/axe loading (from apps/core-web, no new dependencies), Chromium options and browser contexts.
import fs from "node:fs";
import { createRequire } from "node:module";
import path from "node:path";
import { viewportHeight } from "./args.mjs";

/** Reads a dependency version without relying on its package.json being listed in "exports". */
function packageVersion(req, name) {
  for (const dir of req.resolve.paths(name) || []) {
    const file = path.join(dir, name, "package.json");
    if (fs.existsSync(file)) return JSON.parse(fs.readFileSync(file, "utf8")).version ?? null;
  }
  return null;
}

/** Resolves a Chromium executable: explicit Playwright override, default Playwright binary, then CHROME_EXECUTABLE. */
export function resolveChromiumExecutable(chromium, env = process.env) {
  const candidates = [
    env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH,
    chromium?.executablePath?.(),
    env.CHROME_EXECUTABLE,
  ];
  for (const exe of candidates) {
    if (exe && fs.existsSync(exe)) return exe;
  }
  return null;
}

/**
 * Resolves @playwright/test and @axe-core/playwright from apps/core-web/node_modules.
 * Returns { ok:false, reason } instead of throwing so tests can skip with a clear message.
 */
export function probePlaywright(repoRoot, env = process.env) {
  const pkg = path.join(repoRoot, "apps", "core-web", "package.json");
  try {
    const req = createRequire(pkg);
    const { chromium } = req("@playwright/test");
    const axeModule = req("@axe-core/playwright");
    const AxeBuilder = axeModule.AxeBuilder ?? axeModule.default;
    const executablePath = resolveChromiumExecutable(chromium, env);
    if (!executablePath) {
      const expected = chromium.executablePath();
      return { ok: false, reason: `Chromium not installed at ${expected || "(unknown)"}; run: cd apps/core-web && npx playwright install chromium` };
    }
    return {
      ok: true,
      chromium,
      AxeBuilder,
      executablePath,
      playwrightVersion: packageVersion(req, "@playwright/test"),
      axePlaywrightVersion: packageVersion(req, "@axe-core/playwright"),
    };
  } catch (err) {
    return { ok: false, reason: `cannot load Playwright/axe from apps/core-web (${err.code || err.message}); run: cd apps/core-web && npm ci` };
  }
}

export function isProotBrowser(env = process.env) {
  return !env.CI && (env.PROOT_BROWSER === "1" || fs.existsSync("/termux-home"));
}

/** Mirrors scripts/readme/capture-screenshots.mjs: sandbox opt-out and slim proot profile. */
export function chromiumLaunchOptions(env = process.env, overrideExe = null) {
  const proot = isProotBrowser(env);
  const envExe = [env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH, env.CHROME_EXECUTABLE].find((p) => p && fs.existsSync(p)) || null;
  const executablePath = overrideExe && fs.existsSync(overrideExe) ? overrideExe : envExe;
  return {
    headless: true,
    ...(executablePath ? { executablePath } : {}),
    args: [
      "--disable-dev-shm-usage",
      ...(proot || env.SYNAPSE_CHROMIUM_NO_SANDBOX === "1" ? ["--no-sandbox", "--disable-setuid-sandbox"] : []),
      ...(proot
        ? ["--disable-gpu", "--no-zygote", "--renderer-process-limit=1", "--disable-extensions", "--disable-background-networking", "--mute-audio"]
        : []),
    ],
  };
}

/** Fresh context per (width, language, role): dark scheme, reduced motion, UTC, UI language preset via localStorage. */
export async function newViewContext(browser, { width, lang }) {
  const ctx = await browser.newContext({
    viewport: { width, height: viewportHeight(width) },
    deviceScaleFactor: 1,
    colorScheme: "dark",
    reducedMotion: "reduce",
    locale: lang === "de" ? "de-DE" : "en-US",
    timezoneId: "UTC",
  });
  // ui/src/i18n/runtime.ts reads synapse_ui_lang first and mirrors synapse_ui_locale; set both.
  await ctx.addInitScript((l) => {
    try {
      window.localStorage.setItem("synapse_ui_lang", l);
      window.localStorage.setItem("synapse_ui_locale", l);
    } catch {
      // Storage may be unavailable on error pages; the lang check reports the mismatch.
    }
  }, lang);
  return ctx;
}

/** Signs in through the real login form (never via injected cookies) and waits for the tab navigation. */
export async function loginViaForm(h, creds) {
  await h.goto("/");
  await h.page.locator("#login-user").fill(creds.username);
  await h.page.locator("#login-pass").fill(creds.password);
  await h.page.getByRole("button", { name: h.re("login.submit") }).click();
  await h.page.getByRole("navigation", { name: h.re("app.nav_label") }).waitFor();
}
