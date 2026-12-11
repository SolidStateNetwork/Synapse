#!/usr/bin/env node
// Deterministic Light/Dark SVG diagram renderer backed by pinned beautiful-mermaid@1.1.3 in an OS temp dir.
// Zero hex literals: palettes derive exclusively from --syn-* tokens in apps/core-web/src/ui/theme.css.
import { spawnSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { esc, loadThemeTokens } from "./svg-primitives.mjs";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(SCRIPT_DIR, "..", "..");
const DIAGRAMS_SRC_DIR = path.join(SCRIPT_DIR, "diagrams");
const DEFAULT_OUT_DIR = path.join(REPO_ROOT, "docs", "readme", "diagrams");
const THEME_CSS_PATH = path.join(REPO_ROOT, "apps", "core-web", "src", "ui", "theme.css");
const SKILL_DIR = path.join(REPO_ROOT, ".agents", "skills", "pretty-mermaid");
const RENDERER_VERSION = "1.1.3";

function tok(tokens, key) {
  if (!tokens[key]) throw new Error(`Missing required design token ${key} in ${THEME_CSS_PATH}`);
  return tokens[key];
}

function buildDiagramPalettes(t) {
  return {
    dark: {
      bg: tok(t, "--syn-bg-canvas"),
      fg: tok(t, "--syn-text-primary"),
      surface: tok(t, "--syn-bg-card"),
      border: tok(t, "--syn-border-strong"),
      line: tok(t, "--syn-text-muted"),
      muted: tok(t, "--syn-text-secondary"),
      accent: tok(t, "--syn-accent"),
    },
    light: {
      bg: tok(t, "--syn-text-white"),
      fg: tok(t, "--syn-bg-card"),
      surface: tok(t, "--syn-text-bright"),
      border: tok(t, "--syn-text-muted"),
      line: tok(t, "--syn-text-muted"),
      muted: tok(t, "--syn-border-strong"),
      accent: tok(t, "--syn-accent-active"),
    },
  };
}

function parseCliArgs(argv) {
  let outDir = DEFAULT_OUT_DIR;
  let checkOnly = false;
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--out-dir" && argv[i + 1]) outDir = path.resolve(argv[++i]);
    else if (argv[i] === "--check") checkOnly = true;
    else throw new Error(`Unsupported CLI flag: ${argv[i]}`);
  }
  return { outDir, checkOnly };
}

function installPinnedRendererInScratch(scratchDir) {
  const rel = path.relative(REPO_ROOT, scratchDir);
  if (!rel.startsWith("..") && !path.isAbsolute(rel)) {
    throw new Error(`Refusing scratch npm ci inside repository: ${scratchDir}`);
  }
  for (const f of ["package.json", "package-lock.json"]) {
    fs.copyFileSync(path.join(SKILL_DIR, f), path.join(scratchDir, f));
  }
  const npmArgs = ["ci", "--ignore-scripts", "--omit=optional", "--no-audit", "--no-fund"];
  const res =
    process.platform === "win32"
      ? spawnSync("cmd.exe", ["/d", "/s", "/c", `npm.cmd ${npmArgs.join(" ")}`], {
          cwd: scratchDir,
          encoding: "utf8",
        })
      : spawnSync("npm", npmArgs, { cwd: scratchDir, encoding: "utf8" });
  if (res.error || res.status !== 0) {
    throw new Error(`Scratch npm ci failed (${res.status}): ${res.stderr || res.stdout || ""}`);
  }
  const pkgPath = path.join(scratchDir, "node_modules", "beautiful-mermaid", "package.json");
  const pkg = JSON.parse(fs.readFileSync(pkgPath, "utf8"));
  if (pkg.version !== RENDERER_VERSION) {
    throw new Error(`Expected beautiful-mermaid@${RENDERER_VERSION}, found ${pkg.version}`);
  }
  return path.join(scratchDir, "node_modules", "beautiful-mermaid", "dist", "index.js");
}

function extractAccessibilityAndStrip(normalizedMmd, fileName) {
  let accTitle = "";
  let accDescr = "";
  const kept = [];
  for (const rawLine of normalizedMmd.split("\n")) {
    const trimmed = rawLine.trim();
    if (trimmed.startsWith("accTitle:")) accTitle = trimmed.slice(9).trim();
    else if (trimmed.startsWith("accDescr:")) accDescr = trimmed.slice(9).trim();
    else kept.push(rawLine);
  }
  if (!accTitle || !accDescr) {
    throw new Error(`${fileName} must declare non-empty accTitle: and accDescr: lines`);
  }
  return { accTitle, accDescr, renderableMmd: kept.join("\n").trim() };
}

function postProcessSvg(rawSvg, name, variant, accTitle, accDescr, sha256) {
  let svg = rawSvg.replace(/\r\n/g, "\n").trim();
  const noImport = svg.replace(/^\s*@import\s+url\([^)]*\);\s*\n/m, "");
  if (noImport === svg || /@import\b/i.test(noImport)) {
    throw new Error(`[${name}-${variant}] Expected external @import font rule to strip cleanly`);
  }
  svg = noImport;
  if (!/\brx="0"\s+ry="0"/.test(svg)) {
    throw new Error(`[${name}-${variant}] Expected node rectangles with rx="0" ry="0"`);
  }
  svg = svg.replaceAll('rx="0" ry="0"', 'rx="8" ry="8"');
  if (!/\brx="2"\s+ry="2"/.test(svg)) {
    throw new Error(`[${name}-${variant}] Expected edge-label rectangles with rx="2" ry="2"`);
  }
  svg = svg.replaceAll('rx="2" ry="2"', 'rx="6" ry="6"');
  svg = svg.replace(/(?<![0-9.])(\d+\.\d{2,})(?![0-9.])/g, (n) =>
    Number(n).toFixed(1).replace(/\.0$/, "")
  );

  const openTag = svg.match(/^<svg\b[^>]*>/)?.[0];
  if (!openTag) throw new Error(`[${name}-${variant}] Missing root <svg> tag`);
  const titleId = `${name}-title`;
  const descId = `${name}-desc`;
  const header = [
    openTag.replace(/>$/, ` role="img" aria-labelledby="${esc(titleId)} ${esc(descId)}">`),
    `<title id="${esc(titleId)}">${esc(accTitle)}</title>`,
    `<desc id="${esc(descId)}">${esc(accDescr)}</desc>`,
  ].join("\n");
  const stamp = `<!-- source: ${name}.mmd sha256:${sha256} renderer: beautiful-mermaid@${RENDERER_VERSION} variant: ${variant} -->`;
  return `${header}${svg.slice(openTag.length)}\n${stamp}\n`;
}

async function renderAllToMap() {
  const palettes = buildDiagramPalettes(loadThemeTokens(THEME_CSS_PATH));
  const mmdFiles = fs
    .readdirSync(DIAGRAMS_SRC_DIR)
    .filter((f) => f.endsWith(".mmd"))
    .sort();
  if (mmdFiles.length === 0) throw new Error(`No .mmd files in ${DIAGRAMS_SRC_DIR}`);

  const scratchDir = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-pretty-mermaid-"));
  try {
    const { renderMermaidSVG } = await import(
      pathToFileURL(installPinnedRendererInScratch(scratchDir)).href
    );
    const outputs = new Map();
    for (const fileName of mmdFiles) {
      const name = fileName.slice(0, -4);
      const norm = fs
        .readFileSync(path.join(DIAGRAMS_SRC_DIR, fileName), "utf8")
        .replace(/\r\n/g, "\n");
      const sha256 = crypto.createHash("sha256").update(norm, "utf8").digest("hex");
      const { accTitle, accDescr, renderableMmd } = extractAccessibilityAndStrip(norm, fileName);
      for (const variant of ["light", "dark"]) {
        const rawSvg = renderMermaidSVG(renderableMmd, {
          ...palettes[variant],
          font: "Inter",
          padding: 24,
          nodeSpacing: 44,
          layerSpacing: 56,
          componentSpacing: 32,
          transparent: false,
        });
        outputs.set(
          `${name}-${variant}.svg`,
          postProcessSvg(rawSvg, name, variant, accTitle, accDescr, sha256)
        );
      }
    }
    return outputs;
  } finally {
    fs.rmSync(scratchDir, { recursive: true, force: true, maxRetries: 5, retryDelay: 100 });
  }
}

async function main() {
  const { outDir, checkOnly } = parseCliArgs(process.argv.slice(2));
  const outputs = await renderAllToMap();
  if (checkOnly) {
    const existing = fs.existsSync(outDir) ? fs.readdirSync(outDir).sort() : [];
    const expected = [...outputs.keys()].sort();
    if (existing.join(",") !== expected.join(",")) {
      throw new Error(`Diagram file mismatch in ${outDir}: [${existing}] vs [${expected}]`);
    }
    for (const [outName, expectedText] of outputs) {
      if (
        Buffer.compare(fs.readFileSync(path.join(outDir, outName)), Buffer.from(expectedText)) !== 0
      ) {
        throw new Error(`Diagram drift detected in ${outName}. Run 'npm run readme:diagrams'.`);
      }
    }
    console.log(`[readme:diagrams] Verified ${outputs.size} deterministic Light/Dark SVGs.`);
    return;
  }
  fs.mkdirSync(outDir, { recursive: true });
  for (const f of fs.readdirSync(outDir)) {
    if (f.endsWith(".svg") && !outputs.has(f)) fs.rmSync(path.join(outDir, f));
  }
  for (const [outName, content] of outputs) {
    fs.writeFileSync(path.join(outDir, outName), content, "utf8");
  }
  console.log(`[readme:diagrams] Generated ${outputs.size} Light/Dark SVGs in ${outDir}`);
}

main().catch((err) => {
  console.error(`[readme:diagrams] ERROR: ${err?.stack || err}`);
  process.exit(1);
});
