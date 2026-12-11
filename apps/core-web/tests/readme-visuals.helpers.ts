import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";

export const PNG_MAGIC = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
export const MAX_SCREENSHOT_BYTES = 450 * 1024;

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
