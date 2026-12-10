import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { describe, it } from "node:test";
import { buildControlCenterSidebarItems } from "../src/hooks/controlCenterDerivations.ts";

interface ArchitectureBaseline {
  themeTokenFile: string;
  hexColorsTotal: number;
  hexColorsPerFile: Record<string, number>;
  confirmCallsTotal: number;
  confirmCallsPerFile: Record<string, number>;
  maxLinesTs: number;
  uiBudgets: {
    maxMainNavItems: number;
    maxTabsPerView: number;
    tabsPerViewFile: Record<string, number>;
  };
  uiImports: {
    legacyComponentFiles: string[];
    legacyDesignSystemImportsPerFile: Record<string, number>;
  };
}

const APP_ROOT = path.resolve(import.meta.dirname, "..");
const BASELINE_PATH = path.join(APP_ROOT, "tests", "architecture-baseline.json");
const HEX_COLOR_RE =
  /(?<![A-Za-z0-9_-])#(?:[0-9a-fA-F]{3,4}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})(?![0-9a-fA-F_-])/g;
const CONFIRM_CALL_RE = /\b(?:window\.)?confirm\s*\(/g;
const LEGACY_UI_IMPORT_RE = /from\s+["'][^"']*components\/ui\/[^"']*["']/g;
const RAW_BUTTON_OR_DIALOG_RE = /<(?:button|dialog)\b/g;

function loadBaseline(): ArchitectureBaseline {
  return JSON.parse(fs.readFileSync(BASELINE_PATH, "utf8")) as ArchitectureBaseline;
}

function walkRelativeFiles(subDir: string, extensions: readonly string[]): string[] {
  const absRoot = path.join(APP_ROOT, subDir);
  if (!fs.existsSync(absRoot)) {
    return [];
  }
  const results: string[] = [];
  function visit(currentAbs: string): void {
    for (const entry of fs.readdirSync(currentAbs, { withFileTypes: true })) {
      const fullPath = path.join(currentAbs, entry.name);
      if (entry.isDirectory()) {
        visit(fullPath);
      } else if (extensions.some((ext) => entry.name.endsWith(ext))) {
        results.push(path.relative(APP_ROOT, fullPath).split(path.sep).join("/"));
      }
    }
  }
  visit(absRoot);
  return results.sort();
}

function countLines(text: string): number {
  if (text.length === 0) return 0;
  const parts = text.split("\n");
  return text.endsWith("\n") ? parts.length - 1 : parts.length;
}

function assertRatchetCeiling(
  metric: string,
  target: string,
  oldLimit: number,
  newActual: number
): void {
  assert.ok(
    newActual <= oldLimit,
    `[Architecture Ratchet: ${metric}] Regression in ${target} (old=${oldLimit}, new=${newActual}). Metric may only decrease.`
  );
}

function extractSynapseSubTabCounts(source: string): number[] {
  const counts: number[] = [];
  let cursor = 0;
  while (cursor < source.length) {
    const tagIdx = source.indexOf("<SynapseSubTabs", cursor);
    if (tagIdx === -1) break;
    const tabsPropIdx = source.indexOf("tabs={[", tagIdx);
    if (tabsPropIdx === -1) {
      cursor = tagIdx + 15;
      continue;
    }
    let depth = 0;
    let endIdx = tabsPropIdx + 6;
    for (let i = tabsPropIdx + 6; i < source.length; i++) {
      if (source[i] === "[") {
        depth++;
      } else if (source[i] === "]") {
        depth--;
        if (depth === 0) {
          endIdx = i;
          break;
        }
      }
    }
    const arrayBody = source.slice(tabsPropIdx + 7, endIdx);
    const idMatches = arrayBody.match(/\bid\s*:\s*["'][^"']+["']/g) ?? [];
    counts.push(idMatches.length);
    cursor = endIdx + 1;
  }
  return counts;
}

describe("Synapse G1 Architecture Ratchet Suite", () => {
  const baseline = loadBaseline();

  it("1. Hex color literals only live in src/ui/theme.css (--syn-* tokens) or within frozen per-file baselines", () => {
    const themeAbs = path.join(APP_ROOT, baseline.themeTokenFile);
    assert.ok(fs.existsSync(themeAbs), `Missing design token file ${baseline.themeTokenFile}`);
    const themeCss = fs.readFileSync(themeAbs, "utf8");
    const synTokens = themeCss.match(/--syn-[a-z0-9-]+\s*:/g) ?? [];
    assert.ok(
      synTokens.length >= 20,
      `Expected ${baseline.themeTokenFile} to declare --syn-* tokens, found ${synTokens.length}`
    );

    const files = walkRelativeFiles("src", [".css", ".ts", ".tsx"]);
    let totalHex = 0;
    for (const relFile of files) {
      if (relFile === baseline.themeTokenFile) {
        continue;
      }
      const content = fs.readFileSync(path.join(APP_ROOT, relFile), "utf8");
      const matches = content.match(HEX_COLOR_RE) ?? [];
      const actualCount = matches.length;
      const oldCount = baseline.hexColorsPerFile[relFile] ?? 0;
      totalHex += actualCount;
      assertRatchetCeiling("hex-colors", relFile, oldCount, actualCount);
    }
    assertRatchetCeiling(
      "hex-colors-total",
      "apps/core-web/src",
      baseline.hexColorsTotal,
      totalHex
    );
  });

  it("2. Native window.confirm / confirm() calls do not exceed frozen per-file baselines", () => {
    const files = walkRelativeFiles("src", [".ts", ".tsx"]);
    let totalConfirm = 0;
    for (const relFile of files) {
      const content = fs.readFileSync(path.join(APP_ROOT, relFile), "utf8");
      const matches = content.match(CONFIRM_CALL_RE) ?? [];
      const actualCount = matches.length;
      const oldCount = baseline.confirmCallsPerFile[relFile] ?? 0;
      totalConfirm += actualCount;
      assertRatchetCeiling("window-confirm", relFile, oldCount, actualCount);
    }
    assertRatchetCeiling(
      "window-confirm-total",
      "apps/core-web/src",
      baseline.confirmCallsTotal,
      totalConfirm
    );
  });

  it("3. Every TypeScript/TSX module stays strictly below the 600-line ceiling", () => {
    const tsFiles = [
      ...walkRelativeFiles("src", [".ts", ".tsx"]),
      ...walkRelativeFiles("tests", [".ts", ".tsx"]),
    ];
    for (const relFile of tsFiles) {
      const content = fs.readFileSync(path.join(APP_ROOT, relFile), "utf8");
      const lines = countLines(content);
      assertRatchetCeiling("file-line-budget", relFile, baseline.maxLinesTs, lines);
    }
  });

  it("4. UI complexity budgets (main navigation items and maximum tabs per view) do not grow", () => {
    const sidebarItems = buildControlCenterSidebarItems({
      isDe: true,
      unhealthyServicesCount: 0,
      pendingApprovalsCount: 0,
      activeProject: null,
      primaryNode: "local-node",
    });
    assertRatchetCeiling(
      "main-nav-items",
      "src/hooks/controlCenterDerivations.ts",
      baseline.uiBudgets.maxMainNavItems,
      sidebarItems.length
    );

    const viewFiles = walkRelativeFiles("src/components/views", [".ts", ".tsx"]);
    let observedMaxTabs = 0;
    for (const relFile of viewFiles) {
      const content = fs.readFileSync(path.join(APP_ROOT, relFile), "utf8");
      const tabCounts = extractSynapseSubTabCounts(content);
      const fileMaxTabs = tabCounts.length > 0 ? Math.max(...tabCounts) : 0;
      if (fileMaxTabs > observedMaxTabs) {
        observedMaxTabs = fileMaxTabs;
      }
      if (fileMaxTabs > 0) {
        const oldFileMax =
          baseline.uiBudgets.tabsPerViewFile[relFile] ?? baseline.uiBudgets.maxTabsPerView;
        assertRatchetCeiling("tabs-per-view-file", relFile, oldFileMax, fileMaxTabs);
      }
    }
    assertRatchetCeiling(
      "max-tabs-per-view",
      "src/components/views",
      baseline.uiBudgets.maxTabsPerView,
      observedMaxTabs
    );
  });

  it("5. New UI components outside src/ui import UI primitives exclusively from src/ui", () => {
    const legacySet = new Set(baseline.uiImports.legacyComponentFiles);
    const candidateFiles = [
      ...walkRelativeFiles("src/components", [".ts", ".tsx"]),
      ...walkRelativeFiles("src/app", [".tsx"]).filter(
        (relFile) => !relFile.startsWith("src/app/api/")
      ),
    ];

    for (const relFile of candidateFiles) {
      const content = fs.readFileSync(path.join(APP_ROOT, relFile), "utf8");
      const legacyUiImports = (content.match(LEGACY_UI_IMPORT_RE) ?? []).length;

      if (legacySet.has(relFile)) {
        const oldLegacyCount = baseline.uiImports.legacyDesignSystemImportsPerFile[relFile] ?? 0;
        assertRatchetCeiling("legacy-ui-imports", relFile, oldLegacyCount, legacyUiImports);
      } else {
        assertRatchetCeiling("new-component-legacy-ui-import", relFile, 0, legacyUiImports);
        if (relFile.endsWith(".tsx")) {
          const rawPrimitives = (content.match(RAW_BUTTON_OR_DIALOG_RE) ?? []).length;
          assertRatchetCeiling(
            "new-component-raw-button-or-dialog (use @/ui)",
            relFile,
            0,
            rawPrimitives
          );
        }
      }
    }
  });
});
