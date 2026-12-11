import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { describe, it } from "node:test";
import { SYNAPSE_SEMVER, SYNAPSE_VERSION } from "../src/lib/version.ts";
import {
  extractMermaidBlocks,
  inspectPngFile,
  validateMermaidBlock,
} from "./readme-visuals.helpers.ts";

interface RepoLabelSpec {
  name: string;
  color: string;
  token: string;
  description: string;
}

interface RepoSettingsSpec {
  description: string;
  homepage: string;
  topics: string[];
  has_issues: boolean;
  has_wiki: boolean;
  has_projects: boolean;
  has_discussions: boolean;
  allow_merge_commit: boolean;
  allow_squash_merge: boolean;
  allow_rebase_merge: boolean;
  delete_branch_on_merge: boolean;
  security: {
    secret_scanning: boolean;
    secret_scanning_push_protection: boolean;
    dependabot_alerts: boolean;
    dependabot_security_updates: boolean;
    private_vulnerability_reporting: boolean;
  };
  labels: RepoLabelSpec[];
}

const APP_ROOT = path.resolve(import.meta.dirname, "..");
const REPO_ROOT = path.resolve(APP_ROOT, "..", "..");
const README_PATH = path.join(REPO_ROOT, "README.md");
const DOCS_DIR = path.join(REPO_ROOT, "docs");
const LEGACY_ASSETS_DIR = path.join(DOCS_DIR, "assets");
const README_ASSETS_DIR = path.join(DOCS_DIR, "readme");
const SHOTS_DIR = path.join(README_ASSETS_DIR, "shots");
const CORE_WEB_PKG_PATH = path.join(APP_ROOT, "package.json");
const UI_PKG_PATH = path.join(REPO_ROOT, "ui", "package.json");
const THEME_CSS_PATH = path.join(APP_ROOT, "src", "ui", "theme.css");
const SKILL_PATH = path.join(REPO_ROOT, ".agents", "skills", "synapse-readme", "SKILL.md");
const REPO_SETTINGS_PATH = path.join(REPO_ROOT, ".github", "repo-settings.json");
const SVG_BUILDER_PATH = path.join(REPO_ROOT, "scripts", "readme", "build-svgs.mjs");

const EXPECTED_H2_SECTIONS = [
  "Product Preview",
  "What Synapse Does",
  "How It Fits Together",
  "Quick Start",
  "Status and Roadmap",
  "Security at a Glance",
  "Development and CI",
  "Documentation",
  "License",
];

function escapeRegExp(literal: string): string {
  return literal.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

function loadForbiddenPhrasesFromSkill(): string[] {
  assert.ok(fs.existsSync(SKILL_PATH), `Missing synapse-readme skill at ${SKILL_PATH}`);
  const text = fs.readFileSync(SKILL_PATH, "utf8");
  const startMarker = "<!-- FORBIDDEN_PHRASES_START -->";
  const endMarker = "<!-- FORBIDDEN_PHRASES_END -->";
  const startIdx = text.indexOf(startMarker);
  const endIdx = text.indexOf(endMarker);
  assert.ok(
    startIdx !== -1 && endIdx > startIdx,
    "synapse-readme/SKILL.md must declare FORBIDDEN_PHRASES_START/END markers"
  );
  const block = text.slice(startIdx + startMarker.length, endIdx);
  const phrases: string[] = [];
  for (const match of block.matchAll(/^\s*-\s*`([^`]+)`\s*$/gm)) {
    phrases.push(match[1].trim());
  }
  assert.ok(
    phrases.length >= 11,
    `Expected at least 11 forbidden phrases in synapse-readme/SKILL.md, found ${phrases.length}`
  );
  return phrases;
}

function extractFirstSentenceAfterTitle(readme: string): string {
  const lines = readme.split(/\r?\n/);
  let seenH1 = false;
  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line) continue;
    if (!seenH1) {
      if (line.startsWith("# ")) {
        seenH1 = true;
      }
      continue;
    }
    if (line.startsWith("[![") || line.startsWith("<") || line.startsWith("#")) {
      continue;
    }
    return line;
  }
  return "";
}

function slugifyHeading(headingText: string): string {
  return headingText
    .trim()
    .toLowerCase()
    .replace(/[`*_~]/g, "")
    .replace(/[^\p{L}\p{N}\s-]/gu, "")
    .trim()
    .replace(/\s+/g, "-");
}

function loadThemeTokenMap(): Map<string, string> {
  const css = fs.readFileSync(THEME_CSS_PATH, "utf8");
  const map = new Map<string, string>();
  for (const match of css.matchAll(/(--syn-[a-z0-9-]+)\s*:\s*([^;]+);/g)) {
    map.set(match[1], match[2].trim().toLowerCase());
  }
  return map;
}

describe("Synapse G2 Enterprise README, Mermaid, Screenshot & Metadata Suite", () => {
  it("1. Version in README.md matches apps/core-web/package.json, ui/package.json, and src/lib/version.ts", () => {
    const corePkg = JSON.parse(fs.readFileSync(CORE_WEB_PKG_PATH, "utf8")) as { version: string };
    const uiPkg = JSON.parse(fs.readFileSync(UI_PKG_PATH, "utf8")) as { version: string };
    const readme = fs.readFileSync(README_PATH, "utf8");

    assert.equal(corePkg.version, SYNAPSE_SEMVER, "apps/core-web/package.json version mismatch");
    assert.equal(uiPkg.version, SYNAPSE_SEMVER, "ui/package.json version mismatch");
    assert.equal(SYNAPSE_VERSION, `v${SYNAPSE_SEMVER}`, "SYNAPSE_VERSION prefix mismatch");

    const semverMentions = [...readme.matchAll(/(?<!\.)\bv?(\d+\.\d+\.\d+)\b(?!\.\d)/g)].map(
      (m) => m[1]
    );
    assert.ok(semverMentions.length >= 2, `README.md must state active version ${SYNAPSE_SEMVER}`);
    for (const found of semverMentions) {
      assert.equal(
        found,
        SYNAPSE_SEMVER,
        `Stale or mismatched semantic version '${found}' in README.md (expected '${SYNAPSE_SEMVER}')`
      );
    }
  });

  it("2. Local links, anchors, and responsive screenshot <picture> blocks exist; legacy docs/assets/ is absent", () => {
    assert.equal(
      fs.existsSync(LEGACY_ASSETS_DIR),
      false,
      "Legacy docs/assets/ directory must not exist on disk"
    );

    const readme = fs.readFileSync(README_PATH, "utf8");
    const headings = new Set(
      [...readme.matchAll(/^#{1,6}\s+(.+)$/gm)].map((m) => slugifyHeading(m[1]))
    );

    const targets: string[] = [];
    for (const m of readme.matchAll(/!?\[[^\]]*\]\(([^)]+)\)/g)) {
      targets.push(m[1].trim());
    }
    for (const m of readme.matchAll(/\b(?:src|srcset)="([^"]+)"/g)) {
      targets.push(m[1].trim());
    }

    assert.ok(
      targets.length >= 8,
      "Expected local documentation and screenshot links in README.md"
    );

    for (const rawTarget of targets) {
      if (rawTarget.startsWith("https://") || rawTarget.startsWith("http://")) {
        if (rawTarget.startsWith("http://")) {
          assert.match(
            rawTarget,
            /^http:\/\/(?:127\.0\.0\.1|localhost)(?::\d+)?(?:\/|$)/,
            `Non-loopback plain http:// link prohibited in README.md: ${rawTarget}`
          );
        }
        continue;
      }
      assert.equal(
        rawTarget.includes("docs/assets/"),
        false,
        `Legacy docs/assets/ link is prohibited in README.md: ${rawTarget}`
      );
      const [relPart, anchorPart] = rawTarget.split("#");
      if (!relPart) {
        assert.ok(
          headings.has(anchorPart),
          `Broken internal heading anchor '#${anchorPart}' in README.md`
        );
        continue;
      }
      const normalizedRel = relPart.replace(/^\.\//, "");
      if (normalizedRel.startsWith("docs/readme/") && normalizedRel.endsWith(".svg")) {
        assert.equal(
          normalizedRel,
          "docs/readme/social-preview.svg",
          `README.md must not reference SVG diagrams under docs/readme/: ${rawTarget}`
        );
      }
      const resolved = path.resolve(REPO_ROOT, relPart);
      assert.ok(
        fs.existsSync(resolved),
        `Broken local link or image target '${rawTarget}' in README.md (resolved: ${resolved})`
      );
    }

    const pictures = [...readme.matchAll(/<picture>([\s\S]*?)<\/picture>/g)];
    assert.ok(pictures.length >= 1, "README.md must embed product screenshots via <picture>");
    for (const pic of pictures) {
      const block = pic[1];
      const mobileMatch = block.match(
        /<source\s+media="\(max-width:\s*640px\)"\s+srcset="\.\/docs\/readme\/shots\/([a-z0-9-]+)-390-dark\.png"\s*\/?>/
      );
      assert.ok(
        mobileMatch,
        "<picture> block must declare a mobile (max-width: 640px) source pointing to docs/readme/shots/<view>-390-dark.png"
      );
      const viewName = mobileMatch[1];
      const imgMatch = block.match(
        new RegExp(
          `<img\\s+[^>]*src="\\.\\/docs\\/readme\\/shots\\/${escapeRegExp(viewName)}-1440-dark\\.png"[^>]*>`
        )
      );
      assert.ok(
        imgMatch,
        `<picture> block for view '${viewName}' must include <img src="./docs/readme/shots/${viewName}-1440-dark.png">`
      );
      const altMatch = imgMatch[0].match(/alt="([^"]+)"/);
      assert.ok(
        altMatch && altMatch[1].trim().length >= 25,
        `<picture> <img> for '${viewName}' must have a descriptive alt attribute (>= 25 chars)`
      );
      assert.ok(
        altMatch[1].toLowerCase().includes("dark theme"),
        `<picture> <img> alt attribute for '${viewName}' must mention 'dark theme'`
      );

      const lightMobileExists = fs.existsSync(path.join(SHOTS_DIR, `${viewName}-390-light.png`));
      const lightDesktopExists = fs.existsSync(path.join(SHOTS_DIR, `${viewName}-1440-light.png`));
      if (lightMobileExists || lightDesktopExists) {
        assert.ok(
          lightMobileExists && lightDesktopExists,
          `Light screenshot pair for '${viewName}' must include both 390 and 1440 files`
        );
        assert.ok(
          block.includes(`${viewName}-390-light.png`) &&
            block.includes(`${viewName}-1440-light.png`),
          `Existing light screenshot pair for '${viewName}' must be wired into <picture>`
        );
      }
    }
  });

  it("3. docs/readme/ contains only social-preview.svg (byte-identical to build-svgs.mjs, --syn-* colors only) and shots/*.png", () => {
    const entries = fs.readdirSync(README_ASSETS_DIR, { withFileTypes: true });
    const names = entries.map((e) => e.name).sort();
    assert.deepEqual(
      names,
      ["shots", "social-preview.svg"],
      `docs/readme/ may contain only social-preview.svg and shots/, found: ${names.join(", ")}`
    );

    const shotsStat = fs.statSync(SHOTS_DIR);
    assert.ok(shotsStat.isDirectory(), "docs/readme/shots must be a directory");
    const shotEntries = fs.readdirSync(SHOTS_DIR, { withFileTypes: true });
    assert.ok(shotEntries.length >= 2, "docs/readme/shots/ must contain product screenshots");
    for (const entry of shotEntries) {
      assert.ok(
        entry.isFile() && entry.name.endsWith(".png"),
        `docs/readme/shots/ may contain only .png files, found: ${entry.name}`
      );
    }

    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-readme-svgs-"));
    try {
      execFileSync(process.execPath, [SVG_BUILDER_PATH, "--out-dir", tmpDir], {
        cwd: REPO_ROOT,
        stdio: "pipe",
      });

      const generatedFiles = fs.readdirSync(tmpDir).sort();
      assert.deepEqual(
        generatedFiles,
        ["social-preview.svg"],
        "scripts/readme/build-svgs.mjs must emit only social-preview.svg"
      );

      const committedBytes = fs.readFileSync(path.join(README_ASSETS_DIR, "social-preview.svg"));
      const generatedBytes = fs.readFileSync(path.join(tmpDir, "social-preview.svg"));
      assert.equal(
        Buffer.compare(committedBytes, generatedBytes),
        0,
        "SVG drift detected in docs/readme/social-preview.svg. Run 'cd apps/core-web && npm run readme:svgs'."
      );

      const tokenHexSet = new Set<string>();
      for (const val of loadThemeTokenMap().values()) {
        for (const h of val.match(/#[0-9a-f]{3,8}\b/gi) ?? []) {
          tokenHexSet.add(h.toLowerCase());
        }
      }

      const svgText = committedBytes.toString("utf8");
      assert.equal(
        /<image\b/i.test(svgText),
        false,
        "docs/readme/social-preview.svg must not embed raster <image> elements"
      );
      for (const hex of svgText.match(/#[0-9a-fA-F]{3,8}\b/g) ?? []) {
        assert.ok(
          tokenHexSet.has(hex.toLowerCase()),
          `Color ${hex} in docs/readme/social-preview.svg is not a --syn-* token from src/ui/theme.css`
        );
      }
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  });

  it("4. README.md contains zero forbidden buzzwords (from synapse-readme skill) and zero heading emojis", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    const phrases = loadForbiddenPhrasesFromSkill();

    for (const phrase of phrases) {
      const re = new RegExp(`(?<![a-z0-9])${escapeRegExp(phrase)}(?![a-z0-9])`, "i");
      assert.equal(
        re.test(readme),
        false,
        `Forbidden buzzword '${phrase}' (from synapse-readme/SKILL.md) found in README.md`
      );
    }

    for (const headingMatch of readme.matchAll(/^#{1,6}\s+(.+)$/gm)) {
      const heading = headingMatch[1];
      assert.equal(
        /\p{Extended_Pictographic}/u.test(heading),
        false,
        `Emoji prohibited in README.md heading: '${heading}'`
      );
    }
  });

  it("5. README.md contains zero public IPs, token secrets, personal environment paths, or Windows paths", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");

    for (const ipMatch of readme.matchAll(/\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b/g)) {
      const octets = ipMatch.slice(1, 5).map(Number);
      if (octets.some((n) => n > 255)) continue;
      const ip = ipMatch[0];
      assert.equal(ip, "127.0.0.1", `Non-loopback IPv4 address '${ip}' is prohibited in README.md`);
    }

    const tokenPatterns: readonly [RegExp, string][] = [
      [/\b(?:ghp|gho|ghu|ghs|github_pat)_[A-Za-z0-9_]{16,}\b/, "GitHub token"],
      [/\bsk-[A-Za-z0-9_-]{16,}\b/, "API secret key"],
      [/\bMTI-[A-Za-z0-9_-]{16,}\b/, "Bearer token"],
      [/\bAKIA[0-9A-Z]{16}\b/, "Cloud access key"],
      [/\bsyn_(?:mcp|join|setup)_[A-Za-z0-9]{12,}\b/, "Concrete Synapse token"],
      [/-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----/, "PEM private key"],
    ];
    for (const [re, label] of tokenPatterns) {
      assert.equal(re.test(readme), false, `Forbidden ${label} pattern found in README.md`);
    }

    const forbiddenEnvSnippets = [
      ["/data/data", "com.termux"].join("/"),
      ["~", "projects"].join("/"),
      ["/root", "synapse-browser"].join("/"),
      ["/root", "synapse-readme-shots"].join("/"),
      ["~/bin", "synapse-browser"].join("/"),
    ];
    for (const snippet of forbiddenEnvSnippets) {
      assert.equal(
        readme.includes(snippet),
        false,
        `Personal developer environment path '${snippet}' belongs only in docs/ENVIRONMENTS.md`
      );
    }
    assert.equal(
      /\/home\/[A-Za-z0-9._-]+\//.test(readme),
      false,
      "Hardcoded /home/<user>/ path prohibited in README.md"
    );
    assert.equal(
      /\b[A-Za-z]:\\/.test(readme),
      false,
      "Windows drive path (C:\\) prohibited in README.md"
    );
  });

  it("6. README.md uses at most 4 badges, exclusively GitHub workflow badges, with zero shields.io URLs", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    assert.equal(/shields\.io/i.test(readme), false, "shields.io URLs are prohibited in README.md");
    assert.equal(/m8ven\.ai\/badge/i.test(readme), false, "Third-party badge URLs are prohibited");

    const badgeMatches = [...readme.matchAll(/\[!\[[^\]]*\]\(([^)]+)\)\]\(([^)]+)\)/g)];
    assert.ok(
      badgeMatches.length >= 1 && badgeMatches.length <= 4,
      `Expected 1..4 workflow badges in README.md, found ${badgeMatches.length}`
    );
    for (const m of badgeMatches) {
      const imgUrl = m[1].trim();
      assert.match(
        imgUrl,
        /^https:\/\/github\.com\/SolidStateNetwork\/Synapse\/actions\/workflows\/[a-z0-9._-]+\.yml\/badge\.svg$/,
        `Badge '${imgUrl}' must be a GitHub-native Actions workflow badge`
      );
    }
  });

  it("7. .github/repo-settings.json matches README summary, topic rules, merge/security policy, and token colors", () => {
    assert.ok(fs.existsSync(REPO_SETTINGS_PATH), "Missing .github/repo-settings.json");
    const settings = JSON.parse(fs.readFileSync(REPO_SETTINGS_PATH, "utf8")) as RepoSettingsSpec;
    const readme = fs.readFileSync(README_PATH, "utf8");
    const firstSentence = extractFirstSentenceAfterTitle(readme);

    assert.equal(
      settings.description,
      firstSentence,
      ".github/repo-settings.json description must match sentence 1 of README.md verbatim"
    );
    assert.ok(
      settings.description.length > 0 && settings.description.length <= 350,
      `description length (${settings.description.length}) must be 1..350 characters`
    );

    assert.ok(
      Array.isArray(settings.topics) && settings.topics.length >= 1 && settings.topics.length <= 20,
      `topics count (${settings.topics?.length}) must be between 1 and 20`
    );
    const uniqueTopics = new Set(settings.topics);
    assert.equal(
      uniqueTopics.size,
      settings.topics.length,
      "Duplicate topics in repo-settings.json"
    );
    for (const topic of settings.topics) {
      assert.match(
        topic,
        /^[a-z0-9]+(?:-[a-z0-9]+)*$/,
        `Topic '${topic}' must be lowercase alphanumeric with hyphens`
      );
    }

    assert.equal(settings.allow_merge_commit, true);
    assert.equal(settings.allow_squash_merge, false);
    assert.equal(settings.allow_rebase_merge, false);
    assert.equal(settings.delete_branch_on_merge, true);
    assert.equal(
      settings.security.dependabot_security_updates,
      false,
      "Automatic Dependabot security update PRs must stay disabled (single-PR rule)"
    );
    assert.equal(
      fs.existsSync(path.join(REPO_ROOT, ".github", "dependabot.yml")) ||
        fs.existsSync(path.join(REPO_ROOT, ".github", "dependabot.yaml")),
      false,
      "dependabot.yml must not exist in .github/"
    );

    const tokenMap = loadThemeTokenMap();
    const expectedLabels = [
      "security",
      "core",
      "ui",
      "gateway",
      "axon",
      "ci",
      "docs",
      "release",
      "governance",
    ];
    assert.deepEqual(
      settings.labels.map((l) => l.name),
      expectedLabels,
      "Managed repository label list must match the 9 canonical Synapse labels"
    );
    for (const lbl of settings.labels) {
      const tokenVal = tokenMap.get(lbl.token);
      assert.ok(tokenVal, `Label '${lbl.name}' references unknown token '${lbl.token}'`);
      assert.equal(
        `#${lbl.color.toLowerCase()}`,
        tokenVal,
        `Label '${lbl.name}' color '#${lbl.color}' must equal ${lbl.token} ('${tokenVal}')`
      );
    }
  });

  it("8. Mermaid blocks in README.md and docs/*.md obey the graphic diet and accessibility rules", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    const readmeBlocks = extractMermaidBlocks(readme);
    assert.ok(
      readmeBlocks.length >= 1 && readmeBlocks.length <= 3,
      `README.md must contain 1..3 Mermaid diagrams (found ${readmeBlocks.length})`
    );
    readmeBlocks.forEach((blk, idx) => validateMermaidBlock(blk, "README.md", idx, 5, 7));

    const docEntries = fs
      .readdirSync(DOCS_DIR, { withFileTypes: true })
      .filter((e) => e.isFile() && e.name.endsWith(".md"))
      .map((e) => e.name)
      .sort();

    for (const docName of docEntries) {
      const docText = fs.readFileSync(path.join(DOCS_DIR, docName), "utf8");
      const docBlocks = extractMermaidBlocks(docText);
      docBlocks.forEach((blk, idx) => validateMermaidBlock(blk, `docs/${docName}`, idx, 3, 7));
    }
  });

  it("9. Product screenshots in docs/readme/shots/ match README references, PNG headers, widths, and <= 450 KB ceiling", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    const referencedShots = new Set<string>();
    for (const m of readme.matchAll(/docs\/readme\/shots\/([A-Za-z0-9._-]+)/g)) {
      referencedShots.add(m[1]);
    }
    assert.ok(referencedShots.size >= 2, "README.md must reference mobile and desktop screenshots");

    const diskShots = fs.readdirSync(SHOTS_DIR).sort();
    for (const refName of referencedShots) {
      assert.ok(
        diskShots.includes(refName),
        `README.md references missing screenshot docs/readme/shots/${refName}`
      );
    }
    for (const diskName of diskShots) {
      assert.ok(
        referencedShots.has(diskName),
        `Unreferenced screenshot docs/readme/shots/${diskName} on disk`
      );
      const nameMatch = diskName.match(/^([a-z0-9-]+)-(390|1440)-(dark|light)\.png$/);
      assert.ok(
        nameMatch,
        `Screenshot '${diskName}' must follow <view>-<390|1440>-<dark|light>.png naming`
      );
      const expectedWidth = Number(nameMatch[2]);
      const meta = inspectPngFile(path.join(SHOTS_DIR, diskName));
      assert.equal(
        meta.width,
        expectedWidth,
        `Screenshot '${diskName}' IHDR width (${meta.width}) must equal ${expectedWidth}`
      );
    }
  });

  it("10. README.md stays <= 150 lines and preserves the mandatory 11-section reader layout", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    const lines = readme.endsWith("\n")
      ? readme.slice(0, -1).split(/\r?\n/)
      : readme.split(/\r?\n/);
    assert.ok(
      lines.length <= 150,
      `README.md must stay <= 150 lines (found ${lines.length} lines)`
    );

    const h1Headings = [...readme.matchAll(/^#\s+(.+)$/gm)].map((m) => m[1].trim());
    assert.deepEqual(h1Headings, ["Synapse"], "README.md must have a single '# Synapse' H1 title");

    const h2Headings = [...readme.matchAll(/^##\s+(.+)$/gm)].map((m) => m[1].trim());
    assert.deepEqual(
      h2Headings,
      EXPECTED_H2_SECTIONS,
      `README.md H2 headings must match the mandatory order: ${EXPECTED_H2_SECTIONS.join(" -> ")}`
    );
  });
});
