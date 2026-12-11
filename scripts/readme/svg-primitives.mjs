// Deterministic SVG theme-token loader and vector primitives (Node built-ins only, zero hex literals).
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
    "--syn-bg-deep",
    "--syn-bg-canvas",
    "--syn-bg-panel",
    "--syn-bg-card",
    "--syn-bg-elevated",
    "--syn-bg-hover",
    "--syn-border-grid",
    "--syn-border-subtle",
    "--syn-border-default",
    "--syn-border-strong",
    "--syn-text-white",
    "--syn-text-bright",
    "--syn-text-primary",
    "--syn-text-secondary",
    "--syn-text-muted",
    "--syn-accent",
    "--syn-accent-hover",
    "--syn-accent-active",
    "--syn-accent-surface",
    "--syn-success",
    "--syn-success-soft",
    "--syn-success-surface",
    "--syn-info",
    "--syn-info-soft",
    "--syn-info-tint",
    "--syn-cyan",
    "--syn-danger",
    "--syn-danger-hover",
    "--syn-danger-surface",
  ];
  for (const key of required) {
    if (!tokens[key]) {
      throw new Error(`Missing required design token ${key} in ${themeCssPath}`);
    }
  }
  return tokens;
}

export function createPalette(tokens, mode) {
  if (mode === "dark") {
    return {
      mode: "dark",
      canvasBg: tokens["--syn-bg-canvas"],
      frameBorder: tokens["--syn-border-default"],
      gridStroke: tokens["--syn-border-grid"],
      gridOpacity: "0.35",
      groupBg: tokens["--syn-bg-panel"],
      groupBorder: tokens["--syn-border-default"],
      cardBg: tokens["--syn-bg-card"],
      cardAltBg: tokens["--syn-bg-elevated"],
      cardBorder: tokens["--syn-border-strong"],
      textStrong: tokens["--syn-text-white"],
      textPrimary: tokens["--syn-text-primary"],
      textSecondary: tokens["--syn-text-secondary"],
      textMuted: tokens["--syn-text-muted"],
      accent: tokens["--syn-accent"],
      accentStroke: tokens["--syn-accent"],
      accentFill: tokens["--syn-accent-surface"],
      accentFillOpacity: "0.85",
      accentText: tokens["--syn-accent"],
      info: tokens["--syn-info"],
      infoStroke: tokens["--syn-info"],
      infoFill: tokens["--syn-info"],
      infoFillOpacity: "0.14",
      infoText: tokens["--syn-info-soft"],
      success: tokens["--syn-success"],
      successStroke: tokens["--syn-success"],
      successFill: tokens["--syn-success-surface"],
      successFillOpacity: "0.85",
      successText: tokens["--syn-success-soft"],
      danger: tokens["--syn-danger"],
      dangerStroke: tokens["--syn-danger"],
      dangerFill: tokens["--syn-danger-surface"],
      dangerFillOpacity: "0.85",
      dangerText: tokens["--syn-danger"],
      connector: tokens["--syn-text-secondary"],
      voidBg: tokens["--syn-bg-void"],
    };
  }
  return {
    mode: "light",
    canvasBg: tokens["--syn-text-bright"],
    frameBorder: tokens["--syn-text-secondary"],
    gridStroke: tokens["--syn-text-primary"],
    gridOpacity: "0.7",
    groupBg: tokens["--syn-text-white"],
    groupBorder: tokens["--syn-text-secondary"],
    cardBg: tokens["--syn-text-white"],
    cardAltBg: tokens["--syn-text-bright"],
    cardBorder: tokens["--syn-text-muted"],
    textStrong: tokens["--syn-bg-void"],
    textPrimary: tokens["--syn-bg-elevated"],
    textSecondary: tokens["--syn-border-strong"],
    textMuted: tokens["--syn-border-strong"],
    accent: tokens["--syn-accent-active"],
    accentStroke: tokens["--syn-accent-active"],
    accentFill: tokens["--syn-accent"],
    accentFillOpacity: "0.14",
    accentText: tokens["--syn-accent-surface"],
    info: tokens["--syn-info"],
    infoStroke: tokens["--syn-info"],
    infoFill: tokens["--syn-info-tint"],
    infoFillOpacity: "1",
    infoText: tokens["--syn-bg-void"],
    success: tokens["--syn-success-surface"],
    successStroke: tokens["--syn-success-surface"],
    successFill: tokens["--syn-success"],
    successFillOpacity: "0.18",
    successText: tokens["--syn-success-surface"],
    danger: tokens["--syn-danger-hover"],
    dangerStroke: tokens["--syn-danger-hover"],
    dangerFill: tokens["--syn-danger"],
    dangerFillOpacity: "0.14",
    dangerText: tokens["--syn-danger-surface"],
    connector: tokens["--syn-border-strong"],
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

export function renderHeader({ title, subtitle, badgeText, width, palette }) {
  const pillW = Math.max(110, badgeText.length * 7.4 + 24);
  const pillX = width - 28 - pillW;
  return [
    `  <text x="28" y="38" font-family="${FONT_SANS}" font-size="19" font-weight="700" fill="${palette.textStrong}">${esc(title)}</text>`,
    `  <text x="28" y="58" font-family="${FONT_SANS}" font-size="12.5" fill="${palette.textSecondary}">${esc(subtitle)}</text>`,
    `  <rect x="${pillX}" y="22" width="${pillW}" height="26" rx="13" fill="${palette.accentFill}" fill-opacity="${palette.accentFillOpacity}" stroke="${palette.accentStroke}" stroke-width="1.2" />`,
    `  <text x="${pillX + pillW / 2}" y="39" text-anchor="middle" font-family="${FONT_MONO}" font-size="11.5" font-weight="600" fill="${palette.accentText}">${esc(badgeText)}</text>`,
    `  <line x1="28" y1="72" x2="${width - 28}" y2="72" stroke="${palette.frameBorder}" stroke-width="1" stroke-opacity="0.6" />`,
  ].join("\n");
}

export function renderCard({ x, y, w, h, title, tag, lines, tone = "neutral", palette }) {
  const toneMap = {
    neutral: {
      border: palette.cardBorder,
      bar: palette.frameBorder,
      pillFill: palette.cardAltBg,
      pillOpacity: "1",
      pillStroke: palette.cardBorder,
      pillText: palette.textSecondary,
    },
    accent: {
      border: palette.accentStroke,
      bar: palette.accent,
      pillFill: palette.accentFill,
      pillOpacity: palette.accentFillOpacity,
      pillStroke: palette.accentStroke,
      pillText: palette.accentText,
    },
    info: {
      border: palette.infoStroke,
      bar: palette.info,
      pillFill: palette.infoFill,
      pillOpacity: palette.infoFillOpacity,
      pillStroke: palette.infoStroke,
      pillText: palette.infoText,
    },
    success: {
      border: palette.successStroke,
      bar: palette.success,
      pillFill: palette.successFill,
      pillOpacity: palette.successFillOpacity,
      pillStroke: palette.successStroke,
      pillText: palette.successText,
    },
    danger: {
      border: palette.dangerStroke,
      bar: palette.danger,
      pillFill: palette.dangerFill,
      pillOpacity: palette.dangerFillOpacity,
      pillStroke: palette.dangerStroke,
      pillText: palette.dangerText,
    },
  };
  const style = toneMap[tone] ?? toneMap.neutral;
  const tagW = tag ? Math.max(54, Math.round(tag.length * 6.6 + 16)) : 0;
  const inlineFits = !tag || title.length * 7.7 + tagW + 36 <= w;
  const titleY = tag && !inlineFits ? y + 43 : y + 24;
  const linesStartY = tag && !inlineFits ? y + 63 : y + 46;
  const lineStep = tag && !inlineFits && lines.length >= 4 ? 16.5 : 17.5;

  const out = [
    `  <g>`,
    `    <rect x="${x}" y="${y}" width="${w}" height="${h}" rx="10" fill="${palette.cardBg}" stroke="${style.border}" stroke-width="1.3" />`,
    `    <rect x="${x}" y="${y}" width="5" height="${h}" rx="2.5" fill="${style.bar}" />`,
  ];
  if (tag) {
    const tagX = inlineFits ? x + w - tagW - 12 : x + 16;
    const tagY = inlineFits ? y + 10 : y + 9;
    out.push(
      `    <rect x="${tagX}" y="${tagY}" width="${tagW}" height="18" rx="9" fill="${style.pillFill}" fill-opacity="${style.pillOpacity}" stroke="${style.pillStroke}" stroke-width="1" />`,
      `    <text x="${tagX + tagW / 2}" y="${tagY + 12.5}" text-anchor="middle" font-family="${FONT_MONO}" font-size="10" font-weight="600" fill="${style.pillText}">${esc(tag)}</text>`
    );
  }
  out.push(
    `    <text x="${x + 16}" y="${titleY}" font-family="${FONT_SANS}" font-size="13" font-weight="700" fill="${palette.textStrong}">${esc(title)}</text>`
  );
  lines.forEach((line, idx) => {
    const isCode = line.startsWith("`") && line.endsWith("`");
    const raw = isCode ? line.slice(1, -1) : line;
    const clean = raw.replaceAll("`", "");
    out.push(
      `    <text x="${x + 16}" y="${linesStartY + idx * lineStep}" font-family="${isCode ? FONT_MONO : FONT_SANS}" font-size="${isCode ? "10.8" : "11.4"}" fill="${isCode ? palette.textPrimary : palette.textSecondary}">${esc(clean)}</text>`
    );
  });
  out.push(`  </g>`);
  return out.join("\n");
}
