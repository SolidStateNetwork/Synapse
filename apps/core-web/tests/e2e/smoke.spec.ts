import fs from "node:fs";
import path from "node:path";
import { expect, test } from "@playwright/test";
import {
  completeFirstStartSetupViaUi,
  createUniqueCredentials,
  FROZEN_E2E_CLOCK,
  logoutViaSessionEndpoint,
  resetIsolatedDataDir,
  saveViewportShot,
  SHOTS_DIR,
  teardownPageAndResetDataDir,
} from "./test-env";

test.describe("Synapse Core-Web Smoke Suite (@smoke)", () => {
  test.beforeEach(async ({ page }) => {
    resetIsolatedDataDir();
    await page.clock.setFixedTime(FROZEN_E2E_CLOCK);
  });

  test.afterEach(async ({ page }) => {
    await teardownPageAndResetDataDir(page);
  });

  test("loads initial start gate, login screen, and authenticated dashboard with 390px and 1440px screenshots", async ({
    page,
  }) => {
    const creds = createUniqueCredentials();

    // 1. Initial start gate (First-Start Setup screen)
    await page.goto("/");
    await expect(
      page.getByRole("heading", { name: "Synapse Erststart-Einrichtung" })
    ).toBeVisible();
    await saveViewportShot(page, "smoke-start-390.png", 390, 844);
    await saveViewportShot(page, "smoke-start-1440.png", 1440, 900);

    // 2. Complete setup -> authenticated Dashboard -> capture 390 & 1440 px screenshots
    await completeFirstStartSetupViaUi(page, creds);
    await expect(page.getByRole("button", { name: "Übersicht" })).toBeVisible();
    await saveViewportShot(page, "smoke-dashboard-390.png", 390, 844);
    await saveViewportShot(page, "smoke-dashboard-1440.png", 1440, 900);

    // 3. Logout -> Login screen loads cleanly -> capture 390 & 1440 px screenshots
    await logoutViaSessionEndpoint(page);
    await expect(page.getByRole("button", { name: "Anmelden" })).toBeVisible();
    await saveViewportShot(page, "smoke-login-390.png", 390, 844);
    await saveViewportShot(page, "smoke-login-1440.png", 1440, 900);

    for (const shot of [
      "smoke-start-390.png",
      "smoke-start-1440.png",
      "smoke-dashboard-390.png",
      "smoke-dashboard-1440.png",
      "smoke-login-390.png",
      "smoke-login-1440.png",
    ]) {
      expect(fs.existsSync(path.join(SHOTS_DIR, shot))).toBe(true);
    }
  });
});
