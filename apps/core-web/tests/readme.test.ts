import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { describe, it } from "node:test";
import { SYNAPSE_SEMVER, SYNAPSE_VERSION } from "../src/lib/version.ts";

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
const CORE_WEB_PKG_PATH = path.join(APP_ROOT, "package.json");
const UI_PKG_PATH = path.join(REPO_ROOT, "ui", "package.json");
const THEME_CSS_PATH = path.join(APP_ROOT, "src", "ui", "theme.css");
const SKILL_PATH = path.join(REPO_ROOT, ".agents", "skills", "synapse-readme", "SKILL.md");
const REPO_SETTINGS_PATH = path.join(REPO_ROOT, ".github", "repo-settings.json");
const SVG_DIR = path.join(REPO_ROOT, "docs", "readme");
const SVG_BUILDER_PATH = path.join(REPO_ROOT, "scripts", "readme", "build-svgs.mjs");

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

describe("Synapse G2 Enterprise README, SVG & Repository Metadata Suite", () => {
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
    // Ignore protocol / standard numbers like 1.3 (TLS 1.3 is two-part) or 2.0 (JSON-RPC 2.0 is two-part);
    // every 3-part X.Y.Z version literal in README.md must match SYNAPSE_SEMVER.
    assert.ok(semverMentions.length >= 2, `README.md must state active version ${SYNAPSE_SEMVER}`);
    for (const found of semverMentions) {
      assert.equal(
        found,
        SYNAPSE_SEMVER,
        `Stale or mismatched semantic version '${found}' in README.md (expected '${SYNAPSE_SEMVER}')`
      );
    }
  });

  it("2. Every local link, anchor, and <picture> SVG reference in README.md exists on disk", () => {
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
      assert.ok(
        !rawTarget.includes("docs/assets/"),
        `README.md must use generated docs/readme/*.svg instead of legacy docs/assets/: ${rawTarget}`
      );
      const [relPart, anchorPart] = rawTarget.split("#");
      if (!relPart) {
        assert.ok(
          headings.has(anchorPart),
          `Broken internal heading anchor '#${anchorPart}' in README.md`
        );
        continue;
      }
      const resolved = path.resolve(REPO_ROOT, relPart);
      assert.ok(
        fs.existsSync(resolved),
        `Broken local link or image target '${rawTarget}' in README.md (resolved: ${resolved})`
      );
    }

    const pictures = [...readme.matchAll(/<picture>([\s\S]*?)<\/picture>/g)];
    assert.ok(pictures.length >= 3, "README.md must embed generated diagrams via <picture>");
    for (const pic of pictures) {
      const block = pic[1];
      assert.match(
        block,
        /<source\s+media="\(prefers-color-scheme:\s*dark\)"\s+srcset="\.\/docs\/readme\/[a-z0-9-]+-dark\.svg"/,
        "<picture> block missing dark-mode prefers-color-scheme <source>"
      );
      const altMatch = block.match(/<img\s+[^>]*alt="([^"]+)"/);
      assert.ok(
        altMatch && altMatch[1].trim().length >= 25,
        "<picture> <img> must provide a meaningful descriptive alt attribute"
      );
    }
  });

  it("3. Generated SVGs in docs/readme/ match build-svgs.mjs byte-for-byte and use only --syn-* colors", () => {
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-readme-svgs-"));
    try {
      execFileSync(process.execPath, [SVG_BUILDER_PATH, "--out-dir", tmpDir], {
        cwd: REPO_ROOT,
        stdio: "pipe",
      });

      const committedFiles = fs.readdirSync(SVG_DIR).sort();
      const generatedFiles = fs.readdirSync(tmpDir).sort();
      assert.ok(
        committedFiles.every((name) => name.endsWith(".svg")),
        `docs/readme/ must contain only generated .svg files, found: ${committedFiles.join(", ")}`
      );
      assert.deepEqual(
        committedFiles,
        generatedFiles,
        "SVG file list in docs/readme/ drifted from scripts/readme/build-svgs.mjs"
      );

      const tokenHexSet = new Set<string>();
      for (const val of loadThemeTokenMap().values()) {
        for (const h of val.match(/#[0-9a-f]{3,8}\b/gi) ?? []) {
          tokenHexSet.add(h.toLowerCase());
        }
      }

      for (const fileName of committedFiles) {
        const committedBytes = fs.readFileSync(path.join(SVG_DIR, fileName));
        const generatedBytes = fs.readFileSync(path.join(tmpDir, fileName));
        assert.equal(
          Buffer.compare(committedBytes, generatedBytes),
          0,
          `SVG drift detected in docs/readme/${fileName}. Run 'cd apps/core-web && npm run readme:svgs'.`
        );

        const svgText = committedBytes.toString("utf8");
        assert.equal(
          /<image\b/i.test(svgText),
          false,
          `docs/readme/${fileName} must not embed raster <image> elements`
        );
        for (const hex of svgText.match(/#[0-9a-fA-F]{3,8}\b/g) ?? []) {
          assert.ok(
            tokenHexSet.has(hex.toLowerCase()),
            `Color ${hex} in docs/readme/${fileName} is not a --syn-* token from src/ui/theme.css`
          );
        }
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
});
