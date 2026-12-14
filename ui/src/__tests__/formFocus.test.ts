import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import * as helpers from "../viewHelpers.ts";

test("widget icon HTML pattern compiles with Unicode sets and validates slug values", () => {
  const source = readFileSync(new URL("../components/WidgetForm.tsx", import.meta.url), "utf8");
  const iconInput = source.match(/<input\s+id=\{fid\("icon"\)\}[^>]*>/)?.[0];
  assert.ok(iconInput, "widget icon input exists");
  const pattern = iconInput.match(/pattern="([^"]+)"/)?.[1];
  assert.ok(pattern, "widget icon input declares a pattern");
  // HTML pattern attributes use the v flag, not the legacy JavaScript regexp grammar.
  const expression = new RegExp(`^(?:${pattern})$`, "v");
  for (const value of ["server", "server-01", "a", "a".repeat(32)]) {
    assert.equal(expression.test(value), true, value);
  }
  for (const value of ["Server", "server_name", "server name", "a".repeat(33), "<svg>"]) {
    assert.equal(expression.test(value), false, value);
  }
});

function fixture(hasInput = true) {
  const calls: unknown[] = [];
  const input = { focus: (options: unknown) => calls.push(["focus", options]) };
  const region = {
    querySelector: (selector: string) => {
      calls.push(["query", selector]);
      return hasInput ? input : null;
    },
    scrollIntoView: (options: unknown) => calls.push(["scroll", options]),
  };
  return { calls, region };
}

test("opening an edit form focuses the first editable field without a competing scroll", () => {
  assert.equal(typeof helpers.focusFormOnOpen, "function");
  const { calls, region } = fixture();
  assert.equal(helpers.focusFormOnOpen(null, "widget-one", region, false), "widget-one");
  assert.deepEqual(calls, [
    ["query", 'input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled])'],
    ["focus", { preventScroll: true }],
    ["scroll", { block: "start", behavior: "smooth" }],
  ]);
});

test("reduced motion uses automatic rather than smooth scrolling", () => {
  assert.equal(typeof helpers.focusFormOnOpen, "function");
  const { calls, region } = fixture();
  helpers.focusFormOnOpen(null, "widget-one", region, true);
  assert.deepEqual(calls.at(-1), ["scroll", { block: "start", behavior: "auto" }]);
});

test("rerendering the same edit session does not steal focus or scroll", () => {
  assert.equal(typeof helpers.focusFormOnOpen, "function");
  const { calls, region } = fixture();
  assert.equal(helpers.focusFormOnOpen("widget-one", "widget-one", region, false), "widget-one");
  assert.deepEqual(calls, []);
});

test("switching edit targets focuses the new form", () => {
  assert.equal(typeof helpers.focusFormOnOpen, "function");
  const { calls, region } = fixture();
  helpers.focusFormOnOpen("widget-one", "widget-two", region, false);
  assert.equal(calls.length, 3);
});

test("closed or absent forms do not receive focus", () => {
  assert.equal(typeof helpers.focusFormOnOpen, "function");
  const { calls, region } = fixture();
  assert.equal(helpers.focusFormOnOpen("widget-one", null, region, false), null);
  assert.equal(helpers.focusFormOnOpen(null, "widget-one", null, false), null);
  assert.deepEqual(calls, []);
});

test("an empty form still scrolls into view without throwing", () => {
  assert.equal(typeof helpers.focusFormOnOpen, "function");
  const { calls, region } = fixture(false);
  helpers.focusFormOnOpen(null, "widget-one", region, false);
  assert.deepEqual(calls.at(-1), ["scroll", { block: "start", behavior: "smooth" }]);
});

test("focus returns only to a connected enabled opener", () => {
  assert.equal(typeof helpers.restoreFormFocus, "function");
  let focused = 0;
  const opener = { isConnected: true, disabled: false, focus: () => focused++ };
  helpers.restoreFormFocus(opener);
  helpers.restoreFormFocus({ ...opener, isConnected: false });
  helpers.restoreFormFocus({ ...opener, disabled: true });
  helpers.restoreFormFocus(null);
  assert.equal(focused, 1);
});

test("Escape cancels and consumes the event", () => {
  assert.equal(typeof helpers.cancelFormOnEscape, "function");
  const calls: string[] = [];
  const event = {
    key: "Escape", defaultPrevented: false, isComposing: false,
    preventDefault: () => calls.push("prevent"), stopPropagation: () => calls.push("stop"),
  };
  helpers.cancelFormOnEscape(event, false, () => calls.push("cancel"));
  assert.deepEqual(calls, ["prevent", "stop", "cancel"]);
});

test("busy, composing, consumed and non-Escape events do not cancel", () => {
  assert.equal(typeof helpers.cancelFormOnEscape, "function");
  const event = {
    key: "Escape", defaultPrevented: false, isComposing: false,
    preventDefault: () => assert.fail("unexpected preventDefault"),
    stopPropagation: () => assert.fail("unexpected stopPropagation"),
  };
  const cancel = () => assert.fail("unexpected cancel");
  helpers.cancelFormOnEscape(event, true, cancel);
  helpers.cancelFormOnEscape({ ...event, key: "Enter" }, false, cancel);
  helpers.cancelFormOnEscape({ ...event, defaultPrevented: true }, false, cancel);
  helpers.cancelFormOnEscape({ ...event, isComposing: true }, false, cancel);
  helpers.cancelFormOnEscape(event, false, undefined);
});
