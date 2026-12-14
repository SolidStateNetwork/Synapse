import assert from "node:assert/strict";
import test from "node:test";
import * as views from "./views.mjs";

test("form opening accepts a visible heading and focused first field", () => {
  assert.equal(typeof views.assertFormOpening, "function");
  views.assertFormOpening({ top: 0, fieldBottom: 180, viewportHeight: 844, focused: true });
});

test("form opening rejects a form still below or above the viewport", () => {
  assert.equal(typeof views.assertFormOpening, "function");
  for (const top of [-10, 900]) {
    assert.throws(() => views.assertFormOpening({ top, fieldBottom: 950, viewportHeight: 844, focused: true }), /viewport/);
  }
});

test("form opening rejects focus remaining on the edit button", () => {
  assert.equal(typeof views.assertFormOpening, "function");
  assert.throws(() => views.assertFormOpening({ top: 0, fieldBottom: 180, viewportHeight: 844, focused: false }), /focus/);
});

test("form opening rejects a first input clipped below the viewport", () => {
  assert.equal(typeof views.assertFormOpening, "function");
  assert.throws(() => views.assertFormOpening({ top: 0, fieldBottom: 850, viewportHeight: 844, focused: true }), /viewport/);
});
