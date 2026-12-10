import { expect, test } from "@playwright/test";
import {
  completeFirstStartSetupViaUi,
  createUniqueCredentials,
  FROZEN_E2E_CLOCK,
  logoutViaSessionEndpoint,
  resetIsolatedDataDir,
  teardownPageAndResetDataDir,
} from "./test-env";

test.describe("Synapse Core-Web Auth, Session Gate & Operator RBAC E2E Suite", () => {
  test.beforeEach(async ({ page }) => {
    resetIsolatedDataDir();
    await page.clock.setFixedTime(FROZEN_E2E_CLOCK);
  });

  test.afterEach(async ({ page }) => {
    await teardownPageAndResetDataDir(page);
  });

  test("first-start one-time setup token bootstraps admin and rejects token replay with 403", async ({
    page,
    request,
  }) => {
    const creds = createUniqueCredentials();
    const consumedToken = await completeFirstStartSetupViaUi(page, creds);

    const replayRes = await request.post("/api/auth", {
      data: {
        action: "setup",
        setup_token: consumedToken,
        admin_password: creds.adminPassword,
      },
    });
    expect(replayRes.status()).toBe(403);
  });

  test("login and logout lifecycle transitions cleanly between dashboard and sign-in gate", async ({
    page,
  }) => {
    const creds = createUniqueCredentials();
    await completeFirstStartSetupViaUi(page, creds);
    await logoutViaSessionEndpoint(page);

    await page.getByPlaceholder("••••••••••••").fill(creds.adminPassword);
    await page.getByRole("button", { name: "Anmelden" }).click();
    await expect(page.getByRole("button", { name: "AI Copilot" })).toBeVisible();

    await logoutViaSessionEndpoint(page);
    await expect(page.getByRole("button", { name: "AI Copilot" })).toHaveCount(0);
  });

  test("protected UI views and API routes without login enforce the login gate and 401 rejection", async ({
    page,
    browser,
  }) => {
    const creds = createUniqueCredentials();
    await completeFirstStartSetupViaUi(page, creds);

    const anonContext = await browser.newContext();
    try {
      const anonPage = await anonContext.newPage();
      await anonPage.clock.setFixedTime(FROZEN_E2E_CLOCK);
      await anonPage.goto("/?nav=settings");

      await expect(
        anonPage.getByRole("heading", { name: "Synapse Control Center Anmeldung" })
      ).toBeVisible();
      await expect(anonPage.getByRole("button", { name: "AI Copilot" })).toHaveCount(0);
      await expect(anonPage.getByRole("button", { name: "Einstellungen" })).toHaveCount(0);

      for (const protectedApi of ["/api/projects", "/api/firewall", "/api/service-ops"]) {
        const res = await anonContext.request.get(protectedApi);
        expect(res.status()).toBe(401);
      }
    } finally {
      await anonContext.close();
    }
  });

  test("read-only operator role hides admin session count and blocks admin mutations in UI and API", async ({
    page,
  }) => {
    const creds = createUniqueCredentials();
    await completeFirstStartSetupViaUi(page, creds);

    // Admin sees active_sessions_count in /api/auth
    const adminAuthMeta = await page.evaluate(async () => {
      const res = await fetch("/api/auth");
      return (await res.json()) as { role?: string; active_sessions_count?: number };
    });
    expect(adminAuthMeta.role).toBe("admin");
    expect(typeof adminAuthMeta.active_sessions_count).toBe("number");

    // Switch to read-only operator session via real Login UI
    await logoutViaSessionEndpoint(page);
    await page.getByPlaceholder("••••••••••••").fill(creds.operatorPassword);
    await page.getByRole("button", { name: "Anmelden" }).click();
    await expect(page.getByRole("button", { name: "AI Copilot" })).toBeVisible();

    // 1. Operator does NOT receive admin-only active_sessions_count metadata
    const operatorAuthMeta = await page.evaluate(async () => {
      const res = await fetch("/api/auth");
      return (await res.json()) as { role?: string; active_sessions_count?: number };
    });
    expect(operatorAuthMeta.role).toBe("operator");
    expect(operatorAuthMeta.active_sessions_count).toBeUndefined();

    // 2. Attempting RBAC credential update in Settings UI is rejected with Forbidden
    await page.getByRole("button", { name: "Einstellungen" }).click();
    await page.getByRole("button", { name: "Wächter & Login (RBAC)" }).click();
    await page.getByRole("button", { name: "Zugangsdaten speichern" }).click();
    await expect(page.getByText(/Forbidden/i)).toBeVisible();

    // 3. Admin/write API actions (join-token generation, project creation, debug) are blocked for operator
    const blockedStatuses = await page.evaluate(async (projectName) => {
      const tokenRes = await fetch("/api/tokens", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ project_id: "default-project", tier: "TIER_2_WORKSPACE_JAIL" }),
      });
      const projRes = await fetch("/api/projects", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ action: "create_project", name: projectName }),
      });
      const debugRes = await fetch("/api/debug");
      return {
        tokens: tokenRes.status,
        projects: projRes.status,
        debug: debugRes.status,
      };
    }, creds.projectName);

    expect(blockedStatuses.tokens).toBe(403);
    expect(blockedStatuses.projects).toBe(403);
    expect([403, 404]).toContain(blockedStatuses.debug);
  });
});
