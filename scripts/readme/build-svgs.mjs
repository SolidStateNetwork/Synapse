#!/usr/bin/env node
// Deterministic README hero-banner and social-preview SVG generator reading --syn-* tokens from apps/core-web/src/ui/theme.css.
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { createDarkPalette, createLightPalette, loadThemeTokens } from "./svg-primitives.mjs";
import { renderHeroBannerSvg, renderSocialPreviewSvg } from "./svg-diagrams.mjs";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
export const REPO_ROOT = path.resolve(SCRIPT_DIR, "..", "..");
const DEFAULT_OUT_DIR = path.join(REPO_ROOT, "docs", "readme");
const THEME_CSS_PATH = path.join(REPO_ROOT, "apps", "core-web", "src", "ui", "theme.css");
const CORE_WEB_PKG_PATH = path.join(REPO_ROOT, "apps", "core-web", "package.json");
const REPO_SETTINGS_PATH = path.join(REPO_ROOT, ".github", "repo-settings.json");
const SVG_DIAGRAMS_SRC_PATH = path.join(SCRIPT_DIR, "svg-diagrams.mjs");

export function generateReadmeSvgs(options = {}) {
  const outDir = options.outDir ? path.resolve(options.outDir) : DEFAULT_OUT_DIR;
  const tokens = loadThemeTokens(THEME_CSS_PATH);
  const pkg = JSON.parse(fs.readFileSync(CORE_WEB_PKG_PATH, "utf8"));
  const repoSettings = JSON.parse(fs.readFileSync(REPO_SETTINGS_PATH, "utf8"));
  const version = String(pkg.version || "").trim();
  const description = String(repoSettings.description || "").trim();

  if (!version) {
    throw new Error(`Missing version in ${CORE_WEB_PKG_PATH}`);
  }
  if (!description) {
    throw new Error(`Missing description in ${REPO_SETTINGS_PATH}`);
  }

  const normalizedDiagramsSrc = fs
    .readFileSync(SVG_DIAGRAMS_SRC_PATH, "utf8")
    .replace(/\r\n/g, "\n");
  const sourceSha256 = crypto
    .createHash("sha256")
    .update(normalizedDiagramsSrc, "utf8")
    .digest("hex");

  const dark = createDarkPalette(tokens);
  const light = createLightPalette(tokens);
  const files = {
    "hero-banner-dark.svg": renderHeroBannerSvg({ palette: dark, version, sourceSha256 }),
    "hero-banner-light.svg": renderHeroBannerSvg({ palette: light, version, sourceSha256 }),
    "social-preview.svg": renderSocialPreviewSvg({ palette: dark, version, description }),
  };

  fs.mkdirSync(outDir, { recursive: true });
  const written = [];
  for (const [name, content] of Object.entries(files)) {
    const normalized = content.replace(/\r\n/g, "\n");
    const targetPath = path.join(outDir, name);
    fs.writeFileSync(targetPath, normalized, "utf8");
    written.push(targetPath);
  }
  return written;
}

function parseCliOutDir(argv) {
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--out-dir" && argv[i + 1]) {
      return argv[i + 1];
    }
  }
  return undefined;
}

const isMain = process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url);

if (isMain) {
  const customOutDir = parseCliOutDir(process.argv.slice(2));
  const written = generateReadmeSvgs({ outDir: customOutDir });
  console.log(`Generated ${written.length} deterministic SVG files in ${path.dirname(written[0])}`);
}
