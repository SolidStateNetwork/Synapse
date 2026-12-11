import assert from "node:assert/strict";
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";

export const PNG_MAGIC = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
export const MAX_SCREENSHOT_BYTES = 450 * 1024;
export const MAX_DIAGRAM_SVG_BYTES = 30 * 1024;

const FORBIDDEN_LABEL_FILE_EXT_RE =
  /\.(?:go|ts|tsx|js|mjs|cjs|md|json|ya?ml|sh|py|sql|css|html|svg|png|toml|lock)\b/i;
const FORBIDDEN_LABEL_IPV4_RE = /\b\d{1,3}(?:\.\d{1,3}){3}\b/;
const FORBIDDEN_LABEL_URL_RE = /\b(?:https?:|www\.)/i;
const FORBIDDEN_EMOJI_RE = /\p{Extended_Pictographic}/u;

export interface ParsedMermaidBlock {
  sourceFile: string;
  index: number;
  direction: "LR" | "TB";
  accTitle: string;
  accDescr: string;
  nodes: Map<string, string>;
  edgeLabels: string[];
}

export function extractMermaidBlocks(markdown: string): string[] {
  const blocks: string[] = [];
  const fenceRe = /^```mermaid[ \t]*\r?\n([\s\S]*?)^```[ \t]*$/gm;
  for (const match of markdown.matchAll(fenceRe)) {
    blocks.push(match[1]);
  }
  return blocks;
}

function assertCleanDiagramLabel(label: string, kind: "node" | "edge", ctx: string): void {
  const trimmed = label.trim();
  assert.ok(trimmed.length > 0, `${ctx}: empty ${kind} label`);
  assert.equal(trimmed, label, `${ctx}: ${kind} label '${label}' has leading/trailing spaces`);
  assert.equal(trimmed.includes("/"), false, `${ctx}: '/' path separator prohibited in '${label}'`);
  assert.equal(/:\d+/.test(trimmed), false, `${ctx}: ':port' number prohibited in '${label}'`);
  assert.equal(
    FORBIDDEN_LABEL_FILE_EXT_RE.test(trimmed),
    false,
    `${ctx}: file extension prohibited in '${label}'`
  );
  assert.equal(
    FORBIDDEN_LABEL_IPV4_RE.test(trimmed),
    false,
    `${ctx}: IP address prohibited in '${label}'`
  );
  assert.equal(FORBIDDEN_LABEL_URL_RE.test(trimmed), false, `${ctx}: URL prohibited in '${label}'`);
  assert.equal(trimmed.includes("`"), false, `${ctx}: backticks prohibited in '${label}'`);
  assert.equal(
    /[.,;:!?]$/.test(trimmed),
    false,
    `${ctx}: trailing punctuation prohibited in '${label}'`
  );
  assert.equal(FORBIDDEN_EMOJI_RE.test(trimmed), false, `${ctx}: emoji prohibited in '${label}'`);

  const wordCount = trimmed.split(/\s+/).length;
  if (kind === "node") {
    assert.ok(
      wordCount >= 2 && wordCount <= 4,
      `${ctx}: node label '${label}' must have 2..4 words (found ${wordCount})`
    );
    assert.ok(
      trimmed.length <= 32,
      `${ctx}: node label '${label}' must be <= 32 chars (found ${trimmed.length})`
    );
  } else {
    assert.ok(
      wordCount >= 1 && wordCount <= 2,
      `${ctx}: edge label '${label}' must have 1..2 words (found ${wordCount})`
    );
  }
}

function consumeNodeToken(
  rest: string,
  declaredNodes: Map<string, string>,
  referencedIds: Set<string>,
  ctx: string
): { rest: string } {
  const declMatch = rest.match(/^([A-Za-z][A-Za-z0-9_]*)\["([^"]+)"\]/);
  if (declMatch) {
    const [, id, label] = declMatch;
    assertCleanDiagramLabel(label, "node", ctx);
    const prev = declaredNodes.get(id);
    assert.ok(
      prev === undefined || prev === label,
      `${ctx}: node '${id}' redeclared with conflicting label '${label}' vs '${prev}'`
    );
    declaredNodes.set(id, label);
    referencedIds.add(id);
    return { rest: rest.slice(declMatch[0].length).trimStart() };
  }
  const refMatch = rest.match(/^([A-Za-z][A-Za-z0-9_]*)(?=\s|$|-)/);
  if (refMatch) {
    referencedIds.add(refMatch[1]);
    return { rest: rest.slice(refMatch[0].length).trimStart() };
  }
  assert.fail(`${ctx}: unsupported or malformed Mermaid node syntax near '${rest}'`);
}

export function validateMermaidBlock(
  rawBlock: string,
  sourceFile: string,
  index: number,
  minNodes: number,
  maxNodes: number
): ParsedMermaidBlock {
  const ctx = `${sourceFile} [mermaid #${index + 1}]`;
  assert.equal(rawBlock.includes("`"), false, `${ctx}: backticks prohibited in Mermaid block`);
  assert.equal(
    FORBIDDEN_EMOJI_RE.test(rawBlock),
    false,
    `${ctx}: emojis prohibited in Mermaid block`
  );
  assert.equal(
    /\b(?:subgraph|classDef|linkStyle|style)\b/.test(rawBlock),
    false,
    `${ctx}: subgraph, style, classDef, and linkStyle are prohibited by the Mermaid diet`
  );

  const lines = rawBlock
    .split(/\r?\n/)
    .map((l) => l.trim())
    .filter((l) => l.length > 0 && !l.startsWith("%%"));

  assert.ok(lines.length >= 4, `${ctx}: Mermaid block is incomplete`);

  const headerMatch = lines[0].match(/^flowchart\s+(LR|TB)$/);
  assert.ok(
    headerMatch,
    `${ctx}: first statement must be 'flowchart LR' or 'flowchart TB' (got '${lines[0]}')`
  );
  const direction = headerMatch[1] as "LR" | "TB";

  let accTitle = "";
  let accDescr = "";
  const declaredNodes = new Map<string, string>();
  const referencedIds = new Set<string>();
  const edgeLabels: string[] = [];

  for (let i = 1; i < lines.length; i++) {
    const line = lines[i];
    const lineCtx = `${ctx} line ${i + 1}`;

    if (line.startsWith("accTitle:")) {
      assert.equal(accTitle, "", `${lineCtx}: duplicate accTitle`);
      accTitle = line.slice("accTitle:".length).trim();
      assert.ok(accTitle.length >= 5, `${lineCtx}: accTitle must be non-empty`);
      continue;
    }
    if (line.startsWith("accDescr:")) {
      assert.equal(accDescr, "", `${lineCtx}: duplicate accDescr`);
      accDescr = line.slice("accDescr:".length).trim();
      assert.ok(accDescr.length >= 10, `${lineCtx}: accDescr must be a descriptive short sentence`);
      continue;
    }

    let cursor = consumeNodeToken(line, declaredNodes, referencedIds, lineCtx).rest;
    let edgeCountOnLine = 0;
    while (cursor.length > 0) {
      const edgeMatch = cursor.match(/^(-->|-\.->)(?:\|([^|]+)\|)?\s*/);
      assert.ok(
        edgeMatch,
        `${lineCtx}: unsupported Mermaid edge syntax near '${cursor}' (allowed: --> or -.->)`
      );
      if (edgeMatch[2] !== undefined) {
        assertCleanDiagramLabel(edgeMatch[2], "edge", lineCtx);
        edgeLabels.push(edgeMatch[2]);
      }
      cursor = cursor.slice(edgeMatch[0].length).trimStart();
      assert.ok(cursor.length > 0, `${lineCtx}: trailing edge operator without target node`);
      cursor = consumeNodeToken(cursor, declaredNodes, referencedIds, lineCtx).rest;
      edgeCountOnLine++;
    }
    assert.ok(edgeCountOnLine >= 1, `${lineCtx}: standalone disconnected node line '${line}'`);
  }

  assert.ok(accTitle.length > 0, `${ctx}: missing mandatory 'accTitle:' accessibility title`);
  assert.ok(accDescr.length > 0, `${ctx}: missing mandatory 'accDescr:' accessibility description`);

  for (const id of referencedIds) {
    assert.ok(
      declaredNodes.has(id),
      `${ctx}: node '${id}' is referenced without an explicit ${id}["Label"] declaration`
    );
  }

  assert.ok(
    declaredNodes.size >= minNodes && declaredNodes.size <= maxNodes,
    `${ctx}: expected ${minNodes}..${maxNodes} unique nodes, found ${declaredNodes.size}`
  );

  return {
    sourceFile,
    index,
    direction,
    accTitle,
    accDescr,
    nodes: declaredNodes,
    edgeLabels,
  };
}

export function inspectPngFile(filePath: string): {
  sizeBytes: number;
  width: number;
  height: number;
} {
  const buf = fs.readFileSync(filePath);
  assert.ok(
    buf.length >= 24,
    `PNG file ${path.basename(filePath)} is truncated (${buf.length} bytes)`
  );
  assert.equal(
    Buffer.compare(buf.subarray(0, 8), PNG_MAGIC),
    0,
    `${path.basename(filePath)} does not start with valid PNG magic bytes (89 50 4E 47 0D 0A 1A 0A)`
  );
  assert.ok(
    buf.length <= MAX_SCREENSHOT_BYTES,
    `${path.basename(filePath)} (${buf.length} bytes) exceeds 450 KB ceiling (${MAX_SCREENSHOT_BYTES} bytes)`
  );
  const chunkType = buf.subarray(12, 16).toString("ascii");
  assert.equal(
    chunkType,
    "IHDR",
    `${path.basename(filePath)} missing IHDR header at bytes 12..16 (found '${chunkType}')`
  );
  const width = buf.readUInt32BE(16);
  const height = buf.readUInt32BE(20);
  assert.ok(height > 0, `${path.basename(filePath)} reported invalid height ${height}`);
  return { sizeBytes: buf.length, width, height };
}

export function escapeRegExp(literal: string): string {
  return literal.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

export function loadForbiddenPhrasesFromSkill(skillPath: string): string[] {
  assert.ok(fs.existsSync(skillPath), `Missing synapse-readme skill at ${skillPath}`);
  const text = fs.readFileSync(skillPath, "utf8");
  const startMarker = "<!-- FORBIDDEN_PHRASES_START -->";
  const endMarker = "<!-- FORBIDDEN_PHRASES_END -->";
  const startIdx = text.indexOf(startMarker);
  const endIdx = text.indexOf(endMarker);
  assert.ok(
    startIdx !== -1 && endIdx > startIdx,
    "synapse-readme/SKILL.md must declare FORBIDDEN_PHRASES_START/END markers"
  );
  const phrases = [
    ...text.slice(startIdx + startMarker.length, endIdx).matchAll(/^\s*-\s*`([^`]+)`\s*$/gm),
  ].map((m) => m[1].trim());
  assert.ok(phrases.length >= 11, `Expected >= 11 forbidden phrases, found ${phrases.length}`);
  return phrases;
}

export function extractFirstSentenceAfterTitle(readme: string): string {
  let seenH1 = false;
  for (const rawLine of readme.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;
    if (!seenH1) {
      if (line.startsWith("# ")) seenH1 = true;
      continue;
    }
    if (line.startsWith("[![") || line.startsWith("<") || line.startsWith("#")) continue;
    return line;
  }
  return "";
}

export function slugifyHeading(headingText: string): string {
  return headingText
    .trim()
    .toLowerCase()
    .replace(/[`*_~]/g, "")
    .replace(/[^\p{L}\p{N}\s-]/gu, "")
    .trim()
    .replace(/\s+/g, "-");
}

export function loadThemeTokenMap(themeCssPath: string): Map<string, string> {
  const css = fs.readFileSync(themeCssPath, "utf8");
  const map = new Map<string, string>();
  for (const match of css.matchAll(/(--syn-[a-z0-9-]+)\s*:\s*([^;]+);/g)) {
    map.set(match[1], match[2].trim().toLowerCase());
  }
  return map;
}

function parseHexToRgb(hex: string, ctx: string): [number, number, number] {
  const clean = hex.trim().toLowerCase();
  if (/^#[0-9a-f]{3}$/.test(clean)) {
    return [
      parseInt(clean[1] + clean[1], 16),
      parseInt(clean[2] + clean[2], 16),
      parseInt(clean[3] + clean[3], 16),
    ];
  }
  assert.match(clean, /^#[0-9a-f]{6}$/, `${ctx}: expected 3- or 6-digit hex color, got '${hex}'`);
  return [
    parseInt(clean.slice(1, 3), 16),
    parseInt(clean.slice(3, 5), 16),
    parseInt(clean.slice(5, 7), 16),
  ];
}

function relativeLuminance(rgb: [number, number, number]): number {
  const [r, g, b] = rgb.map((v) => {
    const s = v / 255;
    return s <= 0.04045 ? s / 12.92 : Math.pow((s + 0.055) / 1.055, 2.4);
  });
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

export function computeWcagContrast(hexA: string, hexB: string, ctx: string): number {
  const lumA = relativeLuminance(parseHexToRgb(hexA, ctx));
  const lumB = relativeLuminance(parseHexToRgb(hexB, ctx));
  const lighter = Math.max(lumA, lumB);
  const darker = Math.min(lumA, lumB);
  return (lighter + 0.05) / (darker + 0.05);
}

export function validateScreenshotPictureBlock(
  block: string,
  shotsDir: string,
  ctx: string,
  expectedPrefix = "./docs/readme/shots/"
): string {
  const escPrefix = escapeRegExp(expectedPrefix);
  const mobileMatch = block.match(
    new RegExp(
      `<source\\s+media="\\(max-width:\\s*640px\\)"\\s+srcset="${escPrefix}([a-z0-9-]+)-390-dark\\.png"\\s*\\/?>`
    )
  );
  assert.ok(
    mobileMatch,
    `${ctx}: screenshot <picture> must declare a mobile (max-width: 640px) source pointing to ${expectedPrefix}<view>-390-dark.png`
  );
  const viewName = mobileMatch[1];
  const imgMatch = block.match(
    new RegExp(`<img\\s+[^>]*src="${escPrefix}${escapeRegExp(viewName)}-1440-dark\\.png"[^>]*>`)
  );
  assert.ok(
    imgMatch,
    `${ctx}: screenshot <picture> for '${viewName}' must include <img src="${expectedPrefix}${viewName}-1440-dark.png">`
  );
  const altMatch = imgMatch[0].match(/alt="([^"]+)"/);
  assert.ok(
    altMatch && altMatch[1].trim().length >= 25,
    `${ctx}: screenshot <img> for '${viewName}' must have alt >= 25 chars`
  );
  assert.ok(
    altMatch[1].toLowerCase().includes("dark theme"),
    `${ctx}: screenshot <img> alt for '${viewName}' must mention 'dark theme'`
  );

  const lightMobileExists = fs.existsSync(path.join(shotsDir, `${viewName}-390-light.png`));
  const lightDesktopExists = fs.existsSync(path.join(shotsDir, `${viewName}-1440-light.png`));
  if (lightMobileExists || lightDesktopExists) {
    assert.ok(
      lightMobileExists && lightDesktopExists,
      `${ctx}: light screenshot pair for '${viewName}' must include both 390 and 1440 files`
    );
    assert.ok(
      block.includes(`${viewName}-390-light.png`) && block.includes(`${viewName}-1440-light.png`),
      `${ctx}: existing light screenshot pair for '${viewName}' must be wired into <picture>`
    );
  }
  return viewName;
}

export function validateDiagramPictureBlock(
  block: string,
  expectedPrefix: string,
  ctx: string
): string {
  const escPrefix = escapeRegExp(expectedPrefix);
  const darkMatch = block.match(
    new RegExp(
      `<source\\s+media="\\(prefers-color-scheme:\\s*dark\\)"\\s+srcset="${escPrefix}([a-z0-9-]+)-dark\\.svg"\\s*\\/?>`
    )
  );
  assert.ok(
    darkMatch,
    `${ctx}: diagram <picture> must declare <source media="(prefers-color-scheme: dark)" srcset="${expectedPrefix}<name>-dark.svg">`
  );
  const diagramName = darkMatch[1];
  const imgMatch = block.match(
    new RegExp(`<img\\s+[^>]*src="${escPrefix}${escapeRegExp(diagramName)}-light\\.svg"[^>]*>`)
  );
  assert.ok(
    imgMatch,
    `${ctx}: diagram <picture> for '${diagramName}' must include <img src="${expectedPrefix}${diagramName}-light.svg">`
  );
  const altMatch = imgMatch[0].match(/alt="([^"]+)"/);
  assert.ok(
    altMatch && altMatch[1].trim().length >= 25,
    `${ctx}: diagram <img> for '${diagramName}' must have descriptive alt >= 25 chars`
  );
  return diagramName;
}

export function extractDiagramPicturesFromMarkdown(
  markdown: string,
  expectedPrefix: string,
  sourceLabel: string
): string[] {
  const names: string[] = [];
  let idx = 0;
  for (const pic of markdown.matchAll(/<picture>([\s\S]*?)<\/picture>/g)) {
    const block = pic[1];
    if (!block.includes("/readme/diagrams/")) continue;
    idx++;
    names.push(
      validateDiagramPictureBlock(block, expectedPrefix, `${sourceLabel} [diagram #${idx}]`)
    );
  }
  return names;
}

export function assertSvgPresentationHygiene(options: {
  svgPath: string;
  label: string;
  allowedHexSet: Set<string>;
  maxBytes?: number;
}): { svg: string; width: number; height: number; sizeBytes: number } {
  const { svgPath, label, allowedHexSet, maxBytes = MAX_DIAGRAM_SVG_BYTES } = options;
  const rawBytes = fs.readFileSync(svgPath);
  assert.ok(
    rawBytes.length <= maxBytes,
    `${label} (${rawBytes.length} bytes) exceeds ${maxBytes} byte limit`
  );
  const svg = rawBytes.toString("utf8");
  assert.equal(svg.includes("\r"), false, `${label}: CRLF line endings prohibited in SVG`);
  assert.ok(svg.startsWith("<svg "), `${label}: must start with '<svg '`);
  assert.ok(/\brole="img"/.test(svg), `${label}: root <svg> must declare role="img"`);
  assert.ok(/<title\b[^>]*>[^<]+<\/title>/.test(svg), `${label}: must include non-empty <title>`);
  assert.ok(/<desc\b[^>]*>[^<]+<\/desc>/.test(svg), `${label}: must include non-empty <desc>`);
  assert.equal(/@import\b/i.test(svg), false, `${label}: external @import rules are prohibited`);
  assert.equal(/<script\b/i.test(svg), false, `${label}: <script> elements are prohibited`);
  assert.equal(/<image\b/i.test(svg), false, `${label}: raster <image> embeds are prohibited`);
  assert.equal(
    /<foreignObject\b/i.test(svg),
    false,
    `${label}: <foreignObject> elements are prohibited`
  );
  assert.equal(
    /\bon[a-z]+\s*=/i.test(svg),
    false,
    `${label}: inline event handlers are prohibited`
  );
  for (const urlMatch of svg.matchAll(/https?:\/\/[^\s"'<>)]+/gi)) {
    assert.equal(
      urlMatch[0],
      "http://www.w3.org/2000/svg",
      `${label}: external URL '${urlMatch[0]}' is prohibited in SVG`
    );
  }
  for (const hex of svg.match(/#[0-9a-fA-F]{3,8}\b/g) ?? []) {
    assert.ok(
      allowedHexSet.has(hex.toLowerCase()),
      `${label}: color ${hex} is not a --syn-* token from apps/core-web/src/ui/theme.css`
    );
  }
  const vbMatch = svg.match(/\bviewBox="0 0 (\d+(?:\.\d+)?) (\d+(?:\.\d+)?)"/);
  assert.ok(vbMatch, `${label}: missing or malformed viewBox="0 0 <w> <h>"`);
  const width = Number(vbMatch[1]);
  const height = Number(vbMatch[2]);
  assert.ok(width >= 150 && width <= 900, `${label}: viewBox width (${width}) must stay 150..900`);
  assert.ok(height > 0, `${label}: invalid viewBox height (${height})`);
  assert.ok(/\brx="8"/.test(svg), `${label}: expected rounded corners (rx="8")`);

  const openTag = svg.match(/^<svg\b[^>]*>/)?.[0] ?? "";
  const styleAttr = openTag.match(/\bstyle="([^"]+)"/)?.[1] ?? "";
  const cssVars = new Map<string, string>();
  for (const decl of styleAttr.split(";")) {
    const idx = decl.indexOf(":");
    if (idx === -1) continue;
    cssVars.set(decl.slice(0, idx).trim(), decl.slice(idx + 1).trim());
  }
  const bg = cssVars.get("--bg") ?? "";
  const fg = cssVars.get("--fg") ?? "";
  const muted = cssVars.get("--muted") ?? "";
  assert.ok(bg && fg && muted, `${label}: root style must declare --bg, --fg, and --muted`);
  const fgContrast = computeWcagContrast(fg, bg, `${label} --fg/--bg`);
  assert.ok(fgContrast >= 4.5, `${label}: --fg/--bg WCAG contrast ${fgContrast.toFixed(2)} < 4.5`);
  const mutedContrast = computeWcagContrast(muted, bg, `${label} --muted/--bg`);
  assert.ok(
    mutedContrast >= 4.5,
    `${label}: --muted/--bg WCAG contrast ${mutedContrast.toFixed(2)} < 4.5`
  );
  return { svg, width, height, sizeBytes: rawBytes.length };
}

export function assertHeroBannerSvg(options: {
  svgPath: string;
  variant: "light" | "dark";
  expectedSourceSha256: string;
  allowedHexSet: Set<string>;
}): { width: number; height: number; sizeBytes: number } {
  const { svgPath, variant, expectedSourceSha256, allowedHexSet } = options;
  const label = `docs/readme/hero-banner-${variant}.svg`;
  const { svg, width, height, sizeBytes } = assertSvgPresentationHygiene({
    svgPath,
    label,
    allowedHexSet,
  });
  assert.equal(width, 900, `${label}: expected viewBox width 900, got ${width}`);
  assert.equal(height, 220, `${label}: expected viewBox height 220, got ${height}`);
  const stampRe = new RegExp(
    `<!-- source: svg-diagrams\\.mjs sha256:([0-9a-f]{64}) generator: build-svgs\\.mjs variant: ${variant} -->\\s*$`
  );
  const stampMatch = svg.match(stampRe);
  assert.ok(stampMatch, `${label}: missing or invalid trailing source/sha256 stamp comment`);
  assert.equal(
    stampMatch[1],
    expectedSourceSha256,
    `${label}: source stamp sha256 (${stampMatch[1]}) does not match svg-diagrams.mjs (${expectedSourceSha256}). Run 'cd apps/core-web && npm run readme:svgs'.`
  );
  return { width, height, sizeBytes };
}

export function assertDiagramSvg(options: {
  svgPath: string;
  name: string;
  variant: "light" | "dark";
  expectedMmdSha256: string;
  allowedHexSet: Set<string>;
}): { width: number; height: number; sizeBytes: number } {
  const { svgPath, name, variant, expectedMmdSha256, allowedHexSet } = options;
  const label = `docs/readme/diagrams/${name}-${variant}.svg`;
  const { svg, width, height, sizeBytes } = assertSvgPresentationHygiene({
    svgPath,
    label,
    allowedHexSet,
  });
  const stampRe = new RegExp(
    `<!-- source: ${escapeRegExp(name)}\\.mmd sha256:([0-9a-f]{64}) renderer: beautiful-mermaid@1\\.1\\.3 variant: ${variant} -->\\s*$`
  );
  const stampMatch = svg.match(stampRe);
  assert.ok(stampMatch, `${label}: missing or invalid trailing source/sha256 stamp comment`);
  assert.equal(
    stampMatch[1],
    expectedMmdSha256,
    `${label}: source stamp sha256 (${stampMatch[1]}) does not match ${name}.mmd (${expectedMmdSha256}). Run 'cd apps/core-web && npm run readme:diagrams'.`
  );
  return { width, height, sizeBytes };
}

export function computeNormalizedFileSha256(filePath: string): string {
  const normalized = fs.readFileSync(filePath, "utf8").replace(/\r\n/g, "\n");
  return crypto.createHash("sha256").update(normalized, "utf8").digest("hex");
}
