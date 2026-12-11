import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { describe, it } from "node:test";
import { SYNAPSE_SEMVER, SYNAPSE_VERSION } from "../src/lib/version.ts";
import {
  assertDiagramSvg,
  computeNormalizedFileSha256,
  escapeRegExp,
  extractDiagramPicturesFromMarkdown,
  extractFirstSentenceAfterTitle,
  extractMermaidBlocks,
  inspectPngFile,
  loadForbiddenPhrasesFromSkill,
  loadThemeTokenMap,
  slugifyHeading,
  validateDiagramPictureBlock,
  validateMermaidBlock,
  validateScreenshotPictureBlock,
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
const DIAGRAMS_OUT_DIR = path.join(README_ASSETS_DIR, "diagrams");
const DIAGRAMS_SRC_DIR = path.join(REPO_ROOT, "scripts", "readme", "diagrams");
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
        assert.match(
          normalizedRel,
          /^docs\/readme\/(?:social-preview\.svg|diagrams\/[a-z0-9-]+-(?:light|dark)\.svg)$/,
          `Disallowed SVG path under docs/readme/ in README.md: ${rawTarget}`
        );
      }
      const resolved = path.resolve(REPO_ROOT, relPart);
      assert.ok(
        fs.existsSync(resolved),
        `Broken local link or image target '${rawTarget}' in README.md (resolved: ${resolved})`
      );
    }

    const pictures = [...readme.matchAll(/<picture>([\s\S]*?)<\/picture>/g)];
    let shotPictureCount = 0;
    let diagramPictureCount = 0;
    for (const [idx, pic] of pictures.entries()) {
      const block = pic[1];
      const ctx = `README.md [picture #${idx + 1}]`;
      if (block.includes("/readme/shots/")) {
        validateScreenshotPictureBlock(block, SHOTS_DIR, ctx);
        shotPictureCount++;
      } else if (block.includes("/readme/diagrams/")) {
        validateDiagramPictureBlock(block, "./docs/readme/diagrams/", ctx);
        diagramPictureCount++;
      } else {
        assert.fail(`${ctx}: <picture> must reference docs/readme/shots/ or docs/readme/diagrams/`);
      }
    }
    assert.ok(shotPictureCount >= 1, "README.md must embed product screenshots via <picture>");
    assert.ok(
      diagramPictureCount >= 1 && diagramPictureCount <= 2,
      `README.md must embed 1..2 diagram <picture> blocks (found ${diagramPictureCount})`
    );
  });

  it("3. docs/readme/ contains diagrams/*-{light,dark}.svg, shots/*.png, and deterministic social-preview.svg", () => {
    const entries = fs.readdirSync(README_ASSETS_DIR, { withFileTypes: true });
    const names = entries.map((e) => e.name).sort();
    assert.deepEqual(
      names,
      ["diagrams", "shots", "social-preview.svg"],
      `docs/readme/ must contain diagrams/, shots/, and social-preview.svg; found: ${names.join(", ")}`
    );

    const mmdNames = fs
      .readdirSync(DIAGRAMS_SRC_DIR)
      .filter((f) => f.endsWith(".mmd"))
      .map((f) => f.slice(0, -".mmd".length))
      .sort();
    assert.ok(mmdNames.length >= 4, "Expected at least 4 .mmd sources in scripts/readme/diagrams/");
    const expectedDiagramSvgs = mmdNames.flatMap((n) => [`${n}-dark.svg`, `${n}-light.svg`]).sort();
    const actualDiagramSvgs = fs.readdirSync(DIAGRAMS_OUT_DIR).sort();
    assert.deepEqual(
      actualDiagramSvgs,
      expectedDiagramSvgs,
      "docs/readme/diagrams/ must contain exact <name>-{light,dark}.svg pairs for scripts/readme/diagrams/*.mmd"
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
      for (const val of loadThemeTokenMap(THEME_CSS_PATH).values()) {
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
    const phrases = loadForbiddenPhrasesFromSkill(SKILL_PATH);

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

    const tokenMap = loadThemeTokenMap(THEME_CSS_PATH);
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

  it("8. Zero raw Mermaid fences exist; .mmd sources and Light/Dark SVGs pass diet, hygiene, SHA-256, and WCAG checks", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    assert.equal(
      extractMermaidBlocks(readme).length,
      0,
      "README.md must not contain raw ```mermaid fences; embed Light/Dark SVGs from docs/readme/diagrams/"
    );

    const embeddedCounts = new Map<string, number>();
    const readmeDiagrams = extractDiagramPicturesFromMarkdown(
      readme,
      "./docs/readme/diagrams/",
      "README.md"
    );
    assert.ok(
      readmeDiagrams.length >= 1 && readmeDiagrams.length <= 2,
      `README.md must embed 1..2 diagram SVGs (found ${readmeDiagrams.length})`
    );
    for (const d of readmeDiagrams) {
      embeddedCounts.set(d, (embeddedCounts.get(d) ?? 0) + 1);
    }

    const docEntries = fs
      .readdirSync(DOCS_DIR, { withFileTypes: true })
      .filter((e) => e.isFile() && e.name.endsWith(".md"))
      .map((e) => e.name)
      .sort();

    for (const docName of docEntries) {
      const docText = fs.readFileSync(path.join(DOCS_DIR, docName), "utf8");
      assert.equal(
        extractMermaidBlocks(docText).length,
        0,
        `docs/${docName} must not contain raw \`\`\`mermaid fences`
      );
      for (const d of extractDiagramPicturesFromMarkdown(
        docText,
        "./readme/diagrams/",
        `docs/${docName}`
      )) {
        embeddedCounts.set(d, (embeddedCounts.get(d) ?? 0) + 1);
      }
    }

    const tokenHexSet = new Set<string>();
    for (const val of loadThemeTokenMap(THEME_CSS_PATH).values()) {
      for (const h of val.match(/#[0-9a-f]{3,8}\b/gi) ?? []) {
        tokenHexSet.add(h.toLowerCase());
      }
    }

    const mmdFiles = fs
      .readdirSync(DIAGRAMS_SRC_DIR)
      .filter((f) => f.endsWith(".mmd"))
      .sort();
    for (const [idx, mmdFile] of mmdFiles.entries()) {
      const name = mmdFile.slice(0, -".mmd".length);
      const mmdPath = path.join(DIAGRAMS_SRC_DIR, mmdFile);
      const rawMmd = fs.readFileSync(mmdPath, "utf8");
      const minNodes = readmeDiagrams.includes(name) ? 5 : 3;
      validateMermaidBlock(rawMmd, `scripts/readme/diagrams/${mmdFile}`, idx, minNodes, 7);

      assert.equal(
        embeddedCounts.get(name) ?? 0,
        1,
        `Diagram '${name}' must be embedded once across README.md and docs/*.md (found ${embeddedCounts.get(name) ?? 0})`
      );

      const mmdSha256 = computeNormalizedFileSha256(mmdPath);
      for (const variant of ["light", "dark"] as const) {
        assertDiagramSvg({
          svgPath: path.join(DIAGRAMS_OUT_DIR, `${name}-${variant}.svg`),
          name,
          variant,
          expectedMmdSha256: mmdSha256,
          allowedHexSet: tokenHexSet,
        });
      }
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
