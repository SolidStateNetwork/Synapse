import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { expect, type Page } from "@playwright/test";

export const REPO_ROOT = path.resolve(__dirname, "../../../..");
export const SHOTS_DIR = path.join(REPO_ROOT, "test-results", "shots");
export const FROZEN_E2E_CLOCK = new Date("2026-12-10T12:00:00.000Z");

export interface RunCredentials {
  runId: string;
  adminPassword: string;
  operatorPassword: string;
  projectName: string;
}

export function getIsolatedDataDir(): string {
  const dir = process.env.SYNAPSE_E2E_DATA_DIR || process.env.SYNAPSE_DATA_DIR || "";
  if (!dir || !dir.includes("synapse-e2e-data-")) {
    throw new Error(`Refusing E2E state mutation outside isolated temp dir: '${dir}'`);
  }
  return dir;
}

export function resetIsolatedDataDir(): void {
  const dataDir = getIsolatedDataDir();
  fs.mkdirSync(dataDir, { recursive: true, mode: 0o700 });
  for (const entry of fs.readdirSync(dataDir)) {
    // Preserve .synapse-master.key and .synapse-internal.token across tests while resetting users, sessions, tokens & projects
    if (entry === ".synapse-master.key" || entry === ".synapse-internal.token") {
      continue;
    }
    fs.rmSync(path.join(dataDir, entry), {
      recursive: true,
      force: true,
      maxRetries: 5,
      retryDelay: 50,
    });
  }
  fs.mkdirSync(path.join(dataDir, "projects"), { recursive: true, mode: 0o700 });
}

export async function teardownPageAndResetDataDir(page: Page): Promise<void> {
  if (!page.isClosed()) {
    await page.goto("about:blank");
  }
  resetIsolatedDataDir();
}

export function createUniqueCredentials(): RunCredentials {
  const runId = crypto.randomUUID().slice(0, 8);
  return {
    runId,
    adminPassword: `Adm!n-E2E-${runId}-2026`,
    operatorPassword: `Op3r!ator-${runId}-2026`,
    projectName: `e2e-proj-${runId}`,
  };
}

export async function waitForFirstStartSetupToken(): Promise<string> {
  const tokenPath = path.join(getIsolatedDataDir(), ".synapse-setup.token");
  let token = "";
  await expect
    .poll(
      () => {
        if (!fs.existsSync(tokenPath)) {
          return "";
        }
        token = fs.readFileSync(tokenPath, "utf8").trim();
        return token;
      },
      {
        message: "Expected .synapse-setup.token to be written by first-start /api/auth check",
        timeout: 15_000,
      }
    )
    .toMatch(/^syn_setup_[0-9a-f]{32,}$/);
  return token;
}

export async function completeFirstStartSetupViaUi(
  page: Page,
  creds: RunCredentials
): Promise<string> {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Synapse Erststart-Einrichtung" })).toBeVisible();

  const setupToken = await waitForFirstStartSetupToken();
  await page.getByPlaceholder("syn_setup_...").fill(setupToken);
  await page.getByPlaceholder("••••••••••••").fill(creds.adminPassword);
  await page.getByPlaceholder("Optional…").first().fill(creds.operatorPassword);
  await page.getByRole("button", { name: "Admin einrichten & anmelden" }).click();

  await expect(page.getByRole("button", { name: "AI Copilot" })).toBeVisible();
  await expect(page.getByRole("combobox").first()).toHaveValue("default-project");
  return setupToken;
}

export async function logoutViaSessionEndpoint(page: Page): Promise<void> {
  const status = await page.evaluate(async () => {
    const res = await fetch("/api/auth", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ action: "logout" }),
    });
    return res.status;
  });
  expect(status).toBe(200);
  await page.reload();
  await expect(
    page.getByRole("heading", { name: "Synapse Control Center Anmeldung" })
  ).toBeVisible();
}

export async function saveViewportShot(
  page: Page,
  fileName: string,
  width: 390 | 1440,
  height: number
): Promise<void> {
  fs.mkdirSync(SHOTS_DIR, { recursive: true });
  await page.setViewportSize({ width, height });
  await page.screenshot({
    path: path.join(SHOTS_DIR, fileName),
    fullPage: false,
  });
}
