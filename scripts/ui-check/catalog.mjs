// Reads the embedded UI translation catalogs (ui/src/i18n/{en,de}.ts) so selectors follow the real copy.
import fs from "node:fs";
import path from "node:path";

const ENTRY_RE = /"([A-Za-z0-9_.-]+)"\s*:\s*"((?:[^"\\]|\\.)*)"/g;

/** Extracts `"key": "value"` pairs from a catalog source file (values may wrap onto the next line). */
export function parseCatalog(source) {
  const out = {};
  for (const m of source.matchAll(ENTRY_RE)) {
    out[m[1]] = JSON.parse(`"${m[2]}"`);
  }
  return out;
}

export function loadCatalogs(repoRoot) {
  const dir = path.join(repoRoot, "ui", "src", "i18n");
  const mergeFiles = (files) =>
    Object.assign(
      {},
      ...files
        .map((file) => path.join(dir, file))
        .filter((full) => fs.existsSync(full))
        .map((full) => parseCatalog(fs.readFileSync(full, "utf8")))
    );
  return {
    en: mergeFiles(["aiEn.ts", "alertsEn.ts", "archiveEn.ts", "backupsEn.ts", "cockpitEn.ts", "deployEn.ts", "edgeEn.ts", "logsEn.ts", "panicEn.ts", "readinessEn.ts", "securityEn.ts", "stacksEn.ts", "stage6En.ts", "en.ts"]),
    de: mergeFiles(["aiDe.ts", "alertsDe.ts", "archiveDe.ts", "backupsDe.ts", "cockpitDe.ts", "deployDe.ts", "edgeDe.ts", "logsDe.ts", "panicDe.ts", "readinessDe.ts", "securityDe.ts", "stacksDe.ts", "stage6De.ts", "de.ts"]),
  };
}

export function escapeRegex(text) {
  return text.replace(/[.*+?^${}()|[\]\\/]/g, "\\$&");
}

/** Builds a RegExp from catalog text; `{param}` placeholders match any text. */
export function labelPattern(text, { exact = true } = {}) {
  const body = text
    .split(/(\{[A-Za-z0-9_]+\})/)
    .map((part) => (/^\{[A-Za-z0-9_]+\}$/.test(part) ? ".+?" : escapeRegex(part)))
    .join("");
  return new RegExp(exact ? `^${body}$` : `^${body}`);
}

export function createTranslator(catalogs, lang) {
  const catalog = catalogs[lang];
  if (!catalog) throw new Error(`no catalog for language "${lang}"`);
  const raw = (key) => {
    if (!(key in catalog)) throw new Error(`catalog "${lang}" has no key ${key}`);
    return catalog[key];
  };
  return {
    lang,
    t(key, params = {}) {
      return raw(key).replace(/\{([A-Za-z0-9_]+)\}/g, (whole, name) => (name in params ? String(params[name]) : whole));
    },
    re(key, opts) {
      return labelPattern(raw(key), opts);
    },
  };
}
