// Deterministic SVG theme-token loader and shell primitives for hero-banner and social-preview SVGs (Node built-ins only, zero hex literals).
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
    "--syn-bg-card",
    "--syn-bg-elevated",
    "--syn-border-grid",
    "--syn-border-default",
    "--syn-border-strong",
    "--syn-text-white",
    "--syn-text-bright",
    "--syn-text-primary",
    "--syn-text-secondary",
    "--syn-text-muted",
    "--syn-accent",
    "--syn-accent-active",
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
    dividerStroke: tokens["--syn-border-grid"],
    gridStroke: tokens["--syn-border-grid"],
    gridOpacity: "0.35",
    cardAltBg: tokens["--syn-bg-elevated"],
    cardBorder: tokens["--syn-border-strong"],
    brandTileBg: tokens["--syn-bg-card"],
    brandTileBorder: tokens["--syn-border-strong"],
    brandMarkAccent: tokens["--syn-accent"],
    brandMarkNode: tokens["--syn-info-soft"],
    textStrong: tokens["--syn-text-white"],
    textPrimary: tokens["--syn-text-primary"],
    textSecondary: tokens["--syn-text-secondary"],
    accent: tokens["--syn-accent"],
    accentStroke: tokens["--syn-accent"],
    accentFill: tokens["--syn-accent-surface"],
    accentText: tokens["--syn-accent"],
    badgeBg: tokens["--syn-accent-surface"],
    badgeBorder: tokens["--syn-accent"],
    badgeText: tokens["--syn-accent"],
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

export function createLightPalette(tokens) {
  return {
    mode: "light",
    canvasBg: tokens["--syn-text-white"],
    frameBorder: tokens["--syn-text-muted"],
    dividerStroke: tokens["--syn-text-muted"],
    dividerOpacity: "0.3",
    gridStroke: tokens["--syn-text-muted"],
    gridOpacity: "0.12",
    cardAltBg: tokens["--syn-text-bright"],
    cardBorder: tokens["--syn-text-muted"],
    brandTileBg: tokens["--syn-text-bright"],
    brandTileBorder: tokens["--syn-text-muted"],
    brandMarkAccent: tokens["--syn-accent-active"],
    brandMarkNode: tokens["--syn-border-default"],
    textStrong: tokens["--syn-bg-void"],
    textPrimary: tokens["--syn-bg-card"],
    textSecondary: tokens["--syn-border-strong"],
    accent: tokens["--syn-accent-active"],
    accentStroke: tokens["--syn-accent-active"],
    accentFill: tokens["--syn-text-bright"],
    accentText: tokens["--syn-accent-surface"],
    badgeBg: tokens["--syn-text-bright"],
    badgeBorder: tokens["--syn-text-muted"],
    badgeText: tokens["--syn-accent-surface"],
    infoStroke: tokens["--syn-border-strong"],
    infoFill: tokens["--syn-text-bright"],
    infoFillOpacity: "1",
    infoText: tokens["--syn-bg-card"],
    success: tokens["--syn-success-surface"],
    successStroke: tokens["--syn-success-surface"],
    successFill: tokens["--syn-text-bright"],
    successText: tokens["--syn-success-surface"],
    connector: tokens["--syn-border-strong"],
    voidBg: tokens["--syn-text-bright"],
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

export function svgShell({
  width,
  height,
  title,
  desc,
  palette,
  idPrefix,
  body,
  frameRx = 14,
  styleVars = false,
  stamp = "",
}) {
  const styleAttr = styleVars
    ? ` style="--bg:${palette.canvasBg};--fg:${palette.textPrimary};--muted:${palette.textSecondary};background:var(--bg)"`
    : "";
  const innerRx = Math.max(frameRx - 1, 7);
  const lines = [
    `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}"${styleAttr} role="img" aria-labelledby="${idPrefix}-title ${idPrefix}-desc">`,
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
    `  <rect x="1" y="1" width="${width - 2}" height="${height - 2}" rx="${frameRx}" fill="${palette.canvasBg}" stroke="${palette.frameBorder}" stroke-width="1.5" />`,
    `  <rect x="2" y="2" width="${width - 4}" height="${height - 4}" rx="${innerRx}" fill="url(#${idPrefix}-grid)" />`,
    body,
    `</svg>`,
  ];
  if (stamp) {
    lines.push(stamp);
  }
  lines.push("");
  return lines.join("\n");
}
