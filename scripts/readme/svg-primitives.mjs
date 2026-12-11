// Deterministic SVG theme-token loader and shell primitive for social-preview.svg (Node built-ins only, zero hex literals).
import fs from "node:fs";

const TOKEN_DECL_RE = /(--syn-[a-z0-9-]+)\s*:\s*([^;]+);/g;

export function loadThemeTokens(themeCssPath) {
  const css = fs.readFileSync(themeCssPath, "utf8");
  const tokens = {};
  for (const match of css.matchAll(TOKEN_DECL_RE)) {
    tokens[match[1]] = match[2].trim();
  }
  const required = [
    "--syn-bg-void",
    "--syn-bg-canvas",
    "--syn-bg-elevated",
    "--syn-border-grid",
    "--syn-border-default",
    "--syn-border-strong",
    "--syn-text-white",
    "--syn-text-primary",
    "--syn-text-secondary",
    "--syn-accent",
    "--syn-accent-surface",
    "--syn-success",
    "--syn-success-soft",
    "--syn-success-surface",
    "--syn-info",
    "--syn-info-soft",
  ];
  for (const key of required) {
    if (!tokens[key]) {
      throw new Error(`Missing required design token ${key} in ${themeCssPath}`);
    }
  }
  return tokens;
}

export function createDarkPalette(tokens) {
  return {
    mode: "dark",
    canvasBg: tokens["--syn-bg-canvas"],
    frameBorder: tokens["--syn-border-default"],
    gridStroke: tokens["--syn-border-grid"],
    gridOpacity: "0.35",
    cardAltBg: tokens["--syn-bg-elevated"],
    cardBorder: tokens["--syn-border-strong"],
    textStrong: tokens["--syn-text-white"],
    textPrimary: tokens["--syn-text-primary"],
    accent: tokens["--syn-accent"],
    accentStroke: tokens["--syn-accent"],
    accentFill: tokens["--syn-accent-surface"],
    accentText: tokens["--syn-accent"],
    infoStroke: tokens["--syn-info"],
    infoFill: tokens["--syn-info"],
    infoFillOpacity: "0.14",
    infoText: tokens["--syn-info-soft"],
    success: tokens["--syn-success"],
    successStroke: tokens["--syn-success"],
    successFill: tokens["--syn-success-surface"],
    successText: tokens["--syn-success-soft"],
    connector: tokens["--syn-text-secondary"],
    voidBg: tokens["--syn-bg-void"],
  };
}

export function esc(value) {
  return String(value)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;");
}

export const FONT_SANS =
  "ui-sans-serif, system-ui, -apple-system, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif";
export const FONT_MONO = "'SFMono-Regular', Consolas, 'Liberation Mono', Menlo, monospace";

export function svgShell({ width, height, title, desc, palette, idPrefix, body }) {
  return [
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-labelledby="${idPrefix}-title ${idPrefix}-desc">`,
    `  <title id="${idPrefix}-title">${esc(title)}</title>`,
    `  <desc id="${idPrefix}-desc">${esc(desc)}</desc>`,
    `  <defs>`,
    `    <pattern id="${idPrefix}-grid" width="24" height="24" patternUnits="userSpaceOnUse">`,
    `      <path d="M 24 0 L 0 0 0 24" fill="none" stroke="${palette.gridStroke}" stroke-width="1" stroke-opacity="${palette.gridOpacity}" />`,
    `    </pattern>`,
    `    <marker id="${idPrefix}-arrow" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6.5" markerHeight="6.5" orient="auto-start-reverse">`,
    `      <path d="M 0 1.5 L 9 5 L 0 8.5 z" fill="${palette.connector}" />`,
    `    </marker>`,
    `    <marker id="${idPrefix}-arrow-accent" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6.5" markerHeight="6.5" orient="auto-start-reverse">`,
    `      <path d="M 0 1.5 L 9 5 L 0 8.5 z" fill="${palette.accent}" />`,
    `    </marker>`,
    `    <marker id="${idPrefix}-arrow-success" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6.5" markerHeight="6.5" orient="auto-start-reverse">`,
    `      <path d="M 0 1.5 L 9 5 L 0 8.5 z" fill="${palette.success}" />`,
    `    </marker>`,
    `  </defs>`,
    `  <rect x="1" y="1" width="${width - 2}" height="${height - 2}" rx="14" fill="${palette.canvasBg}" stroke="${palette.frameBorder}" stroke-width="1.5" />`,
    `  <rect x="2" y="2" width="${width - 4}" height="${height - 4}" rx="13" fill="url(#${idPrefix}-grid)" />`,
    body,
    `</svg>`,
    "",
  ].join("\n");
}
