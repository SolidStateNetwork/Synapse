// Vector layout definitions for docs/readme/hero-banner-{light,dark}.svg and social-preview.svg (Node built-ins only).
import { esc, FONT_MONO, FONT_SANS, svgShell } from "./svg-primitives.mjs";

function wrapDescriptionLines(text, maxChars) {
  const words = text.trim().split(/\s+/);
  const lines = [];
  let cur = "";
  for (const word of words) {
    if (!cur) {
      cur = word;
    } else if (cur.length + 1 + word.length <= maxChars) {
      cur += ` ${word}`;
    } else {
      lines.push(cur);
      cur = word;
    }
  }
  if (cur) lines.push(cur);
  return lines;
}

export function renderHeroBannerSvg({ palette, version, sourceSha256 }) {
  const width = 900;
  const height = 220;
  const idPrefix = `hero-${palette.mode}`;
  const dividerOpacityAttr = palette.dividerOpacity
    ? ` stroke-opacity="${palette.dividerOpacity}"`
    : "";
  const subtitleLead =
    "Manage Linux fleets over outbound mTLS 1.3 without opening inbound admin ports.";
  const subtitleDetail =
    "42 shared Copilot and MCP tools, deterministic autonomy tiers, and checkpointed rollbacks.";

  const body = [
    `  <rect x="40" y="42" width="58" height="58" rx="8" fill="${palette.brandTileBg}" stroke="${palette.brandTileBorder}" stroke-width="1.5" />`,
    `  <line x1="57" y1="59" x2="69" y2="71" stroke="${palette.brandMarkAccent}" stroke-width="2.2" stroke-linecap="round" />`,
    `  <line x1="81" y1="59" x2="69" y2="71" stroke="${palette.brandMarkAccent}" stroke-width="2.2" stroke-linecap="round" />`,
    `  <line x1="69" y1="86" x2="69" y2="71" stroke="${palette.brandMarkAccent}" stroke-width="2.2" stroke-linecap="round" />`,
    `  <circle cx="57" cy="59" r="3.6" fill="${palette.brandMarkNode}" />`,
    `  <circle cx="81" cy="59" r="3.6" fill="${palette.brandMarkNode}" />`,
    `  <circle cx="69" cy="86" r="3.6" fill="${palette.brandMarkNode}" />`,
    `  <circle cx="69" cy="71" r="6.4" fill="${palette.brandMarkAccent}" />`,
    `  <circle cx="69" cy="71" r="2.6" fill="${palette.brandTileBg}" />`,
    `  <text x="116" y="56" font-family="${FONT_MONO}" font-size="11.5" font-weight="600" letter-spacing="0.7" fill="${palette.textSecondary}">SELF-HOSTED LINUX INFRASTRUCTURE CONTROL PLANE</text>`,
    `  <text x="115" y="94" font-family="${FONT_SANS}" font-size="38" font-weight="800" fill="${palette.textStrong}">Synapse</text>`,
    `  <rect x="284" y="68" width="74" height="29" rx="8" fill="${palette.badgeBg}" stroke="${palette.badgeBorder}" stroke-width="1.25" />`,
    `  <text x="321" y="87" text-anchor="middle" font-family="${FONT_MONO}" font-size="13" font-weight="700" fill="${palette.badgeText}">v${esc(version)}</text>`,
    `  <line x1="40" y1="122" x2="${width - 40}" y2="122" stroke="${palette.dividerStroke}" stroke-width="1"${dividerOpacityAttr} />`,
    `  <text x="40" y="155" font-family="${FONT_SANS}" font-size="17" font-weight="600" fill="${palette.textStrong}">${esc(subtitleLead)}</text>`,
    `  <text x="40" y="183" font-family="${FONT_SANS}" font-size="14.5" fill="${palette.textSecondary}">${esc(subtitleDetail)}</text>`,
  ].join("\n");

  const stamp = `<!-- source: svg-diagrams.mjs sha256:${sourceSha256} generator: build-svgs.mjs variant: ${palette.mode} -->`;

  return svgShell({
    width,
    height,
    title: `Synapse v${version} Hero Banner (${palette.mode} theme)`,
    desc: `${subtitleLead} ${subtitleDetail}`,
    palette,
    idPrefix,
    body,
    frameRx: 8,
    styleVars: true,
    stamp,
  });
}

export function renderSocialPreviewSvg({ palette, version, description }) {
  const width = 1280;
  const height = 640;
  const idPrefix = "social-dark";
  const wrapped = wrapDescriptionLines(description, 68);
  const pills = [
    { label: "Outbound mTLS 1.3 + Yamux", tone: "success" },
    { label: "42-Tool MCP Server", tone: "info" },
    { label: "Supervised Go Core (module.v1)", tone: "accent" },
    { label: "SQLite WAL + AES-256-GCM Vault", tone: "neutral" },
  ];

  const descSvg = wrapped
    .map(
      (line, idx) =>
        `  <text x="88" y="${308 + idx * 42}" font-family="${FONT_SANS}" font-size="27" fill="${palette.textPrimary}">${esc(line)}</text>`
    )
    .join("\n");

  let cursorX = 88;
  const pillsSvg = pills
    .map((p) => {
      const w = Math.round(p.label.length * 8.4 + 28);
      const stroke =
        p.tone === "success"
          ? palette.successStroke
          : p.tone === "info"
            ? palette.infoStroke
            : p.tone === "accent"
              ? palette.accentStroke
              : palette.cardBorder;
      const fill =
        p.tone === "success"
          ? palette.successFill
          : p.tone === "info"
            ? palette.infoFill
            : p.tone === "accent"
              ? palette.accentFill
              : palette.cardAltBg;
      const opacity = p.tone === "info" ? palette.infoFillOpacity : "0.9";
      const textFill =
        p.tone === "success"
          ? palette.successText
          : p.tone === "info"
            ? palette.infoText
            : p.tone === "accent"
              ? palette.accentText
              : palette.textPrimary;
      const svg = [
        `  <rect x="${cursorX}" y="476" width="${w}" height="42" rx="21" fill="${fill}" fill-opacity="${opacity}" stroke="${stroke}" stroke-width="1.5" />`,
        `  <text x="${cursorX + w / 2}" y="502" text-anchor="middle" font-family="${FONT_MONO}" font-size="13.5" font-weight="600" fill="${textFill}">${esc(p.label)}</text>`,
      ].join("\n");
      cursorX += w + 14;
      return svg;
    })
    .join("\n");

  const body = [
    `  <rect x="44" y="44" width="${width - 88}" height="${height - 88}" rx="22" fill="${palette.voidBg}" fill-opacity="0.55" stroke="${palette.cardBorder}" stroke-width="1.5" />`,
    `  <rect x="88" y="96" width="12" height="76" rx="6" fill="${palette.accent}" />`,
    `  <text x="118" y="156" font-family="${FONT_SANS}" font-size="68" font-weight="800" fill="${palette.textStrong}">Synapse</text>`,
    `  <rect x="424" y="112" width="122" height="42" rx="21" fill="${palette.accentFill}" stroke="${palette.accentStroke}" stroke-width="1.5" />`,
    `  <text x="485" y="139" text-anchor="middle" font-family="${FONT_MONO}" font-size="20" font-weight="700" fill="${palette.accentText}">v${esc(version)}</text>`,
    `  <text x="88" y="226" font-family="${FONT_MONO}" font-size="18" font-weight="600" fill="${palette.accent}">SolidStateNetwork/Synapse</text>`,
    `  <line x1="88" y1="252" x2="${width - 88}" y2="252" stroke="${palette.frameBorder}" stroke-width="1.5" />`,
    descSvg,
    pillsSvg,
  ].join("\n");

  return svgShell({
    width,
    height,
    title: `Synapse v${version} — Social Preview`,
    desc: description,
    palette,
    idPrefix,
    body,
  });
}
