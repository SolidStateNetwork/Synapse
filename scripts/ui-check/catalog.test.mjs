// Unit tests for the ui/src/i18n catalog reader used to build language-aware selectors.
import assert from "node:assert/strict";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { createTranslator, escapeRegex, labelPattern, loadCatalogs, parseCatalog } from "./catalog.mjs";

const REPO_ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..");

test("parseCatalog reads single-line, wrapped and escaped entries", () => {
  const src = [
    "export const en = {",
    '  "a.one": "One",',
    '  "a.two":',
    '    "Two {count} items",',
    '  "a.quote": "Say \\"hi\\"",',
    "} as const;",
  ].join("\n");
  assert.deepEqual(parseCatalog(src), { "a.one": "One", "a.two": "Two {count} items", "a.quote": 'Say "hi"' });
});

test("escapeRegex escapes every metacharacter", () => {
  const re = new RegExp(`^${escapeRegex("2FA / TOTP (x)+[y]*?.$^|{z}")}$`);
  assert.ok(re.test("2FA / TOTP (x)+[y]*?.$^|{z}"));
});

test("labelPattern anchors and turns placeholders into wildcards", () => {
  const re = labelPattern("Widgets ({count})");
  assert.ok(re.test("Widgets (5)"));
  assert.ok(!re.test("Widgets (5) extra"));
  assert.ok(labelPattern("Content hash: {hash}", { exact: false }).test("Content hash: abc123 and more"));
  assert.ok(!labelPattern("Content hash: {hash}").test("prefix Content hash: abc"));
});

test("real catalogs load with identical key sets in de and en", () => {
  const { en, de } = loadCatalogs(REPO_ROOT);
  const enKeys = Object.keys(en).sort();
  const deKeys = Object.keys(de).sort();
  assert.ok(enKeys.length > 100, `expected a full catalog, got ${enKeys.length}`);
  assert.deepEqual(deKeys, enKeys);
  assert.equal(en["tabs.widgets"], "Widgets ({count})");
  assert.equal(en["tabs.secops"], "SecOps");
  assert.equal(de["tabs.secops"], "SecOps");
});

test("createTranslator substitutes params and builds patterns per language", () => {
  const catalogs = { en: { "x.k": "Edit {name}" }, de: { "x.k": "{name} bearbeiten" } };
  const de = createTranslator(catalogs, "de");
  assert.equal(de.t("x.k", { name: "A" }), "A bearbeiten");
  assert.ok(de.re("x.k").test("Widget bearbeiten"));
  assert.throws(() => de.t("missing.key"), /missing\.key/);
});
