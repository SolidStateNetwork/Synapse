import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { describe, it } from "node:test";
import { SYNAPSE_SEMVER, SYNAPSE_VERSION } from "../src/lib/version.ts";
import {
  assertDiagramSvg,
  assertHeroBannerSvg,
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
  security: Record<string, boolean>;
  labels: RepoLabelSpec[];
}

const APP_ROOT = path.resolve(import.meta.dirname, "..");
const REPO_ROOT = path.resolve(APP_ROOT, "..", "..");
const README_PATH = path.join(REPO_ROOT, "README.md");
const DOCS_DIR = path.join(REPO_ROOT, "docs");
const DEVELOPMENT_DOC_PATH = path.join(DOCS_DIR, "DEVELOPMENT.md");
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
const SVG_DIAGRAMS_SRC_PATH = path.join(REPO_ROOT, "scripts", "readme", "svg-diagrams.mjs");

const EXPECTED_H2_SECTIONS = [
  "Why Synapse",
  "From Core Deployment to Managed Fleet",
  "Under the Hood",
  "Quick Start",
  "For Developers",
  "Documentation",
  "License",
];

const EXPECTED_H3_MODULES = [
  "Zero-Port Outbound Node Agents (`axon`)",
  "Control Center and 42-Tool MCP Server",
  "Deterministic Guardrails, Checkpoints, and Audit",
  "Supervised Go Core and Isolated Modules (`v2.5.1`)",
];

function collectTokenHexSet(): Set<string> {
  const tokenHexSet = new Set<string>();
  for (const val of loadThemeTokenMap(THEME_CSS_PATH).values()) {
    for (const h of val.match(/#[0-9a-f]{3,8}\b/gi) ?? []) {
      tokenHexSet.add(h.toLowerCase());
    }
  }
  return tokenHexSet;
}

describe("Synapse Product-Showcase README, --syn-* Light/Dark SVG & Metadata Suite", () => {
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

  it("2. README.md embeds zero raster images, valid local links, 3 Light/Dark SVG <picture> pairs, and <details> blocks", () => {
    assert.equal(
      fs.existsSync(LEGACY_ASSETS_DIR),
      false,
      "Legacy docs/assets/ directory must not exist on disk"
    );

    const readme = fs.readFileSync(README_PATH, "utf8");
    assert.equal(
      /\.(?:png|jpe?g|webp|gif)\b/i.test(readme),
      false,
      "README.md follows a strict zero-raster policy (no .png, .jpg, .webp, or .gif references)"
    );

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
    assert.ok(targets.length >= 10, "Expected local documentation and SVG links in README.md");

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
      if (normalizedRel.startsWith("docs/readme/")) {
        assert.match(
          normalizedRel,
          /^docs\/readme\/(?:hero-banner-(?:light|dark)\.svg|social-preview\.svg|diagrams\/[a-z0-9-]+-(?:light|dark)\.svg)$/,
          `Disallowed asset path under docs/readme/ in README.md: ${rawTarget}`
        );
      }
      const resolved = path.resolve(REPO_ROOT, relPart);
      assert.ok(
        fs.existsSync(resolved),
        `Broken local link or SVG target '${rawTarget}' in README.md (resolved: ${resolved})`
      );
    }

    const pictures = [...readme.matchAll(/<picture>([\s\S]*?)<\/picture>/g)];
    assert.equal(
      pictures.length,
      3,
      `README.md must embed exactly 3 Light/Dark SVG <picture> pairs (found ${pictures.length})`
    );
    const [heroName, workflowName, archName] = [
      validateDiagramPictureBlock(pictures[0][1], "./docs/readme/", "README.md [picture #1]"),
      validateDiagramPictureBlock(pictures[1][1], "./docs/readme/diagrams/", "README.md [pic #2]"),
      validateDiagramPictureBlock(pictures[2][1], "./docs/readme/diagrams/", "README.md [pic #3]"),
    ];
    assert.deepEqual(
      [heroName, workflowName, archName],
      ["hero-banner", "operator-workflow", "architecture"]
    );

    const openDetails = (readme.match(/<details>/g) ?? []).length;
    const closeDetails = (readme.match(/<\/details>/g) ?? []).length;
    const summaries = [...readme.matchAll(/<summary>([^<]+)<\/summary>/g)].map((m) => m[1].trim());
    assert.equal(openDetails, closeDetails, "Unbalanced <details> tags in README.md");
    assert.equal(
      openDetails,
      6,
      `Expected 6 expandable <details> blocks (4 modules + 2 developer sections), found ${openDetails}`
    );
    assert.equal(summaries.length, openDetails, "Every <details> block must include a <summary>");
  });

  it("3. docs/readme/ contains 2 hero-banner SVGs, social-preview.svg, 10 diagram SVGs, and shots/*.png with zero SVG drift", () => {
    const names = fs
      .readdirSync(README_ASSETS_DIR, { withFileTypes: true })
      .map((e) => e.name)
      .sort();
    assert.deepEqual(
      names,
      ["diagrams", "hero-banner-dark.svg", "hero-banner-light.svg", "shots", "social-preview.svg"],
      `Unexpected docs/readme/ entries: ${names.join(", ")}`
    );

    const mmdNames = fs
      .readdirSync(DIAGRAMS_SRC_DIR)
      .filter((f) => f.endsWith(".mmd"))
      .map((f) => f.slice(0, -".mmd".length))
      .sort();
    assert.deepEqual(
      mmdNames,
      ["architecture", "ci-release", "operator-workflow", "security", "strangler-roadmap"],
      "scripts/readme/diagrams/ must contain all 5 canonical .mmd diagram sources"
    );
    const expectedDiagramSvgs = mmdNames.flatMap((n) => [`${n}-dark.svg`, `${n}-light.svg`]).sort();
    assert.deepEqual(
      fs.readdirSync(DIAGRAMS_OUT_DIR).sort(),
      expectedDiagramSvgs,
      "docs/readme/diagrams/ must contain exact <name>-{light,dark}.svg pairs for all 5 .mmd files"
    );

    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-readme-svgs-"));
    try {
      execFileSync(process.execPath, [SVG_BUILDER_PATH, "--out-dir", tmpDir], {
        cwd: REPO_ROOT,
        stdio: "pipe",
      });

      const expectedGenerated = [
        "hero-banner-dark.svg",
        "hero-banner-light.svg",
        "social-preview.svg",
      ];
      assert.deepEqual(
        fs.readdirSync(tmpDir).sort(),
        expectedGenerated,
        "scripts/readme/build-svgs.mjs must emit hero-banner-{light,dark}.svg and social-preview.svg"
      );

      for (const fileName of expectedGenerated) {
        const committedBytes = fs.readFileSync(path.join(README_ASSETS_DIR, fileName));
        const generatedBytes = fs.readFileSync(path.join(tmpDir, fileName));
        assert.equal(
          Buffer.compare(committedBytes, generatedBytes),
          0,
          `SVG drift detected in docs/readme/${fileName}. Run 'cd apps/core-web && npm run readme:svgs'.`
        );
      }

      const tokenHexSet = collectTokenHexSet();
      const sourceSha256 = computeNormalizedFileSha256(SVG_DIAGRAMS_SRC_PATH);
      for (const variant of ["light", "dark"] as const) {
        assertHeroBannerSvg({
          svgPath: path.join(README_ASSETS_DIR, `hero-banner-${variant}.svg`),
          variant,
          expectedSourceSha256: sourceSha256,
          allowedHexSet: tokenHexSet,
        });
      }

      const socialSvg = fs.readFileSync(path.join(README_ASSETS_DIR, "social-preview.svg"), "utf8");
      assert.equal(
        /<image\b/i.test(socialSvg),
        false,
        "docs/readme/social-preview.svg must not embed raster <image> elements"
      );
      for (const hex of socialSvg.match(/#[0-9a-fA-F]{3,8}\b/g) ?? []) {
        assert.ok(
          tokenHexSet.has(hex.toLowerCase()),
          `Color ${hex} in docs/readme/social-preview.svg is not a --syn-* token`
        );
      }
    } finally {
      fs.rmSync(tmpDir, { recursive: true, force: true });
    }
  });

  it("4. README.md contains zero forbidden buzzwords, zero emojis, zero em-dashes, and zero prose exclamation marks", () => {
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

    assert.equal(
      /\p{Extended_Pictographic}/u.test(readme),
      false,
      "Decorative emojis are prohibited in README.md"
    );
    assert.equal(readme.includes("\u2014"), false, "Em-dashes (—) are prohibited in README.md");
    const withoutBadges = readme.replace(/\[!\[[^\]]*\]\([^)]*\)\]\([^)]*\)/g, "");
    assert.equal(
      withoutBadges.includes("!"),
      false,
      "Exclamation points are prohibited in README.md prose and headings"
    );
  });

  it("5. README.md contains zero public IPs, token secrets, personal environment paths, or Windows paths", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");

    for (const ipMatch of readme.matchAll(/\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b/g)) {
      const octets = ipMatch.slice(1, 5).map(Number);
      if (octets.some((n) => n > 255)) continue;
      assert.equal(
        ipMatch[0],
        "127.0.0.1",
        `Non-loopback IPv4 '${ipMatch[0]}' prohibited in README.md`
      );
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
      assert.match(
        m[1].trim(),
        /^https:\/\/github\.com\/SolidStateNetwork\/Synapse\/actions\/workflows\/[a-z0-9._-]+\.yml\/badge\.svg$/,
        `Badge '${m[1]}' must be a GitHub-native Actions workflow badge`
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
    assert.equal(
      new Set(settings.topics).size,
      settings.topics.length,
      "Duplicate topics in repo-settings.json"
    );
    for (const topic of settings.topics) {
      assert.match(
        topic,
        /^[a-z0-9]+(?:-[a-z0-9]+)*$/,
        `Topic '${topic}' must be lowercase kebab-case`
      );
    }

    assert.equal(settings.allow_merge_commit, true);
    assert.equal(settings.allow_squash_merge, false);
    assert.equal(settings.allow_rebase_merge, false);
    assert.equal(settings.delete_branch_on_merge, true);
    assert.equal(settings.security.dependabot_security_updates, false);
    assert.equal(
      fs.existsSync(path.join(REPO_ROOT, ".github", "dependabot.yml")) ||
        fs.existsSync(path.join(REPO_ROOT, ".github", "dependabot.yaml")),
      false,
      "dependabot.yml must not exist in .github/"
    );

    const tokenMap = loadThemeTokenMap(THEME_CSS_PATH);
    assert.deepEqual(
      settings.labels.map((l) => l.name),
      ["security", "core", "ui", "gateway", "axon", "ci", "docs", "release", "governance"],
      "Managed repository label list must match the 9 canonical Synapse labels"
    );
    for (const lbl of settings.labels) {
      const tokenVal = tokenMap.get(lbl.token);
      assert.ok(tokenVal, `Label '${lbl.name}' references unknown token '${lbl.token}'`);
      assert.equal(`#${lbl.color.toLowerCase()}`, tokenVal);
    }
  });

  it("8. Zero raw Mermaid fences exist; all 5 .mmd sources and 10 Light/Dark diagram SVGs pass diet, hygiene, SHA-256, and WCAG checks", () => {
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
    assert.deepEqual(
      readmeDiagrams,
      ["operator-workflow", "architecture"],
      "README.md must embed operator-workflow and architecture diagram SVGs"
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

    const tokenHexSet = collectTokenHexSet();
    const mmdFiles = fs
      .readdirSync(DIAGRAMS_SRC_DIR)
      .filter((f) => f.endsWith(".mmd"))
      .sort();
    assert.equal(mmdFiles.length, 5, "Expected 5 .mmd sources in scripts/readme/diagrams/");

    for (const [idx, mmdFile] of mmdFiles.entries()) {
      const name = mmdFile.slice(0, -".mmd".length);
      const mmdPath = path.join(DIAGRAMS_SRC_DIR, mmdFile);
      const rawMmd = fs.readFileSync(mmdPath, "utf8");
      validateMermaidBlock(rawMmd, `scripts/readme/diagrams/${mmdFile}`, idx, 5, 7);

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

  it("9. Internal UI screenshots in docs/readme/shots/ are referenced in docs/DEVELOPMENT.md (zero in README.md) and pass PNG checks", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    assert.equal(
      readme.includes("docs/readme/shots/"),
      false,
      "README.md must not reference docs/readme/shots/ PNG screenshots"
    );

    const devDoc = fs.readFileSync(DEVELOPMENT_DOC_PATH, "utf8");
    const shotPictures = [...devDoc.matchAll(/<picture>([\s\S]*?)<\/picture>/g)].filter((m) =>
      m[1].includes("./readme/shots/")
    );
    assert.equal(
      shotPictures.length,
      1,
      "docs/DEVELOPMENT.md must embed the responsive Control Center UI baseline <picture>"
    );
    validateScreenshotPictureBlock(
      shotPictures[0][1],
      SHOTS_DIR,
      "docs/DEVELOPMENT.md [shots picture]",
      "./readme/shots/"
    );

    const referencedShots = new Set<string>();
    for (const m of devDoc.matchAll(/\.\/readme\/shots\/([A-Za-z0-9._-]+)/g)) {
      referencedShots.add(m[1]);
    }
    const diskShots = fs.readdirSync(SHOTS_DIR).sort();
    assert.ok(diskShots.length >= 2, "docs/readme/shots/ must retain 390 and 1440 UI captures");
    for (const diskName of diskShots) {
      assert.ok(
        referencedShots.has(diskName),
        `Unreferenced screenshot docs/readme/shots/${diskName} on disk`
      );
      const nameMatch = diskName.match(/^([a-z0-9-]+)-(390|1440)-(dark|light)\.png$/);
      assert.ok(nameMatch, `Invalid screenshot filename '${diskName}'`);
      const meta = inspectPngFile(path.join(SHOTS_DIR, diskName));
      assert.equal(meta.width, Number(nameMatch[2]));
    }
  });

  it("10. README.md stays <= 220 lines and preserves the mandatory product-showcase section and module layout", () => {
    const readme = fs.readFileSync(README_PATH, "utf8");
    const lines = readme.endsWith("\n")
      ? readme.slice(0, -1).split(/\r?\n/)
      : readme.split(/\r?\n/);
    assert.ok(
      lines.length <= 220,
      `README.md must stay <= 220 lines (found ${lines.length} lines)`
    );

    const h1Headings = [...readme.matchAll(/^#\s+(.+)$/gm)].map((m) => m[1].trim());
    assert.deepEqual(h1Headings, ["Synapse"], "README.md must have a single '# Synapse' H1 title");

    const h2Headings = [...readme.matchAll(/^##\s+(.+)$/gm)].map((m) => m[1].trim());
    assert.deepEqual(
      h2Headings,
      EXPECTED_H2_SECTIONS,
      `README.md H2 headings must match the mandatory order: ${EXPECTED_H2_SECTIONS.join(" -> ")}`
    );

    const h3Headings = [...readme.matchAll(/^###\s+(.+)$/gm)].map((m) => m[1].trim());
    assert.deepEqual(
      h3Headings,
      EXPECTED_H3_MODULES,
      `README.md H3 product modules must match: ${EXPECTED_H3_MODULES.join(" -> ")}`
    );
  });
});
