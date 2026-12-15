import fs from "node:fs";
import path from "node:path";
import AxeBuilder from "@axe-core/playwright";
import { expect, test, type Page } from "@playwright/test";
import {
  completeFirstStartSetupViaUi,
  createUniqueCredentials,
  FROZEN_E2E_CLOCK,
  logoutViaSessionEndpoint,
  resetIsolatedDataDir,
  teardownPageAndResetDataDir,
} from "./test-env";

interface AxeBaseline {
  login: Record<string, number>;
  dashboard: Record<string, number>;
}

const BASELINE_FILE = path.join(__dirname, "axe-baseline.json");
const WCAG_21_AA_TAGS = ["wcag2a", "wcag2aa", "wcag21a", "wcag21aa"];

function loadAxeBaseline(): AxeBaseline {
  return JSON.parse(fs.readFileSync(BASELINE_FILE, "utf8")) as AxeBaseline;
}

async function scanWcag21Aa(
  page: Page,
  viewName: "login" | "dashboard",
  allowedPerRule: Record<string, number>
): Promise<{ actualPerRule: Record<string, number>; regressions: string[] }> {
  const results = await new AxeBuilder({ page }).withTags(WCAG_21_AA_TAGS).analyze();
  const actualPerRule: Record<string, number> = {};
  for (const violation of results.violations) {
    actualPerRule[violation.id] = violation.nodes.length;
  }

  const regressions: string[] = [];
  for (const [ruleId, actualCount] of Object.entries(actualPerRule).sort()) {
    const oldCount = allowedPerRule[ruleId] ?? 0;
    if (actualCount > oldCount) {
      regressions.push(
        `[WCAG 2.1 AA Ratchet: ${viewName}] Rule '${ruleId}' regressed (old=${oldCount}, new=${actualCount})`
      );
    }
  }
  return { actualPerRule, regressions };
}

test.describe("Synapse Core-Web WCAG 2.1 AA Accessibility Ratchet Suite", () => {
  test.beforeEach(async ({ page }) => {
    resetIsolatedDataDir();
    await page.clock.setFixedTime(FROZEN_E2E_CLOCK);
  });

  test.afterEach(async ({ page }) => {
    await teardownPageAndResetDataDir(page);
  });

  test("Login view and authenticated Dashboard do not exceed frozen WCAG 2.1 AA axe baselines", async ({
    page,
  }) => {
    const baseline = loadAxeBaseline();
    const creds = createUniqueCredentials();

    await completeFirstStartSetupViaUi(page, creds);
    const dashboardScans = [];
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      if (width === 390) {
        await expect
          .poll(() => page.locator("main").evaluate((el) => el.clientWidth))
          .toBeGreaterThanOrEqual(320);
      }
      const scan = await scanWcag21Aa(page, "dashboard", baseline.dashboard);
      dashboardScans.push({ width, ...scan });
    }
    console.log(`Dashboard axe findings: ${JSON.stringify(dashboardScans)}`);

    await logoutViaSessionEndpoint(page);
    const loginScan = await scanWcag21Aa(page, "login", baseline.login);

    const allRegressions = [
      ...dashboardScans.flatMap((scan) => scan.regressions),
      ...loginScan.regressions,
    ];
    expect(
      allRegressions,
      `${allRegressions.join("; ")} | Observed=${JSON.stringify({
        login: loginScan.actualPerRule,
        dashboard: dashboardScans,
      })}`
    ).toEqual([]);
  });
});
