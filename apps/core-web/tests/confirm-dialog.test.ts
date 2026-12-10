import assert from "node:assert/strict";
import { describe, it } from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { Button, ConfirmDialog, trapDialogKeyboardEvent } from "../src/ui/index.ts";

interface FakeFocusable {
  id: string;
  focused: boolean;
  focus: () => void;
}

function makeFakeFocusable(id: string): FakeFocusable {
  const item: FakeFocusable = {
    id,
    focused: false,
    focus() {
      item.focused = true;
    },
  };
  return item;
}

describe("Synapse G1 Base UI Kit (Button & Accessible ConfirmDialog)", () => {
  it("1. Button renders explicit variant/size classes and defaults type='button'", () => {
    const html = renderToStaticMarkup(
      React.createElement(Button, { variant: "danger", size: "sm" }, "Delete Node")
    );
    assert.ok(html.includes('type="button"'));
    assert.ok(html.includes("syn-ui-btn"));
    assert.ok(html.includes("syn-ui-btn--danger"));
    assert.ok(html.includes("syn-ui-btn--sm"));
    assert.ok(html.includes(">Delete Node</button>"));
  });

  it("2. ConfirmDialog renders nothing when closed and renders aria-modal dialog when open", () => {
    const closedHtml = renderToStaticMarkup(
      React.createElement(ConfirmDialog, {
        open: false,
        title: "Revoke Certificate",
        description: "Active mTLS streams will terminate immediately.",
        onConfirm: () => {},
        onCancel: () => {},
      })
    );
    assert.equal(closedHtml, "");

    const openHtml = renderToStaticMarkup(
      React.createElement(ConfirmDialog, {
        open: true,
        title: "Revoke Certificate",
        description: "Active mTLS streams will terminate immediately.",
        confirmLabel: "Revoke Now",
        cancelLabel: "Keep Active",
        tone: "danger",
        onConfirm: () => {},
        onCancel: () => {},
      })
    );
    assert.ok(openHtml.includes('role="dialog"'));
    assert.ok(openHtml.includes('aria-modal="true"'));
    const labelledByMatch = openHtml.match(/aria-labelledby="([^"]+)"/);
    const describedByMatch = openHtml.match(/aria-describedby="([^"]+)"/);
    assert.ok(labelledByMatch, "Dialog must expose aria-labelledby");
    assert.ok(describedByMatch, "Dialog must expose aria-describedby");
    assert.ok(openHtml.includes(`id="${labelledByMatch[1]}"`));
    assert.ok(openHtml.includes(`id="${describedByMatch[1]}"`));
    assert.ok(openHtml.includes("Revoke Certificate"));
    assert.ok(openHtml.includes("Active mTLS streams will terminate immediately."));
    assert.ok(openHtml.includes("Revoke Now"));
    assert.ok(openHtml.includes("Keep Active"));
  });

  it("3. Escape key dismisses ConfirmDialog unless busy", () => {
    let cancelled = 0;
    let prevented = 0;
    const cancelBtn = makeFakeFocusable("cancel");
    const confirmBtn = makeFakeFocusable("confirm");

    trapDialogKeyboardEvent({
      key: "Escape",
      shiftKey: false,
      busy: false,
      focusables: [cancelBtn, confirmBtn],
      activeElement: confirmBtn,
      onCancel: () => {
        cancelled += 1;
      },
      preventDefault: () => {
        prevented += 1;
      },
    });
    assert.equal(cancelled, 1);
    assert.equal(prevented, 1);

    trapDialogKeyboardEvent({
      key: "Escape",
      shiftKey: false,
      busy: true,
      focusables: [cancelBtn, confirmBtn],
      activeElement: confirmBtn,
      onCancel: () => {
        cancelled += 1;
      },
      preventDefault: () => {
        prevented += 1;
      },
    });
    assert.equal(cancelled, 1, "Escape while busy must not invoke onCancel");
  });

  it("4. Focus trap wraps Tab and Shift+Tab within dialog focusable controls", () => {
    const first = makeFakeFocusable("first");
    const middle = makeFakeFocusable("middle");
    const last = makeFakeFocusable("last");
    const outside = makeFakeFocusable("outside");
    let prevented = 0;

    // Forward Tab from last wraps to first
    trapDialogKeyboardEvent({
      key: "Tab",
      shiftKey: false,
      busy: false,
      focusables: [first, middle, last],
      activeElement: last,
      onCancel: () => {},
      preventDefault: () => {
        prevented += 1;
      },
    });
    assert.equal(first.focused, true);
    assert.equal(prevented, 1);

    // Backward Shift+Tab from first wraps to last
    first.focused = false;
    trapDialogKeyboardEvent({
      key: "Tab",
      shiftKey: true,
      busy: false,
      focusables: [first, middle, last],
      activeElement: first,
      onCancel: () => {},
      preventDefault: () => {
        prevented += 1;
      },
    });
    assert.equal(last.focused, true);
    assert.equal(prevented, 2);

    // Stray outside focus pulls back into first element
    last.focused = false;
    trapDialogKeyboardEvent({
      key: "Tab",
      shiftKey: false,
      busy: false,
      focusables: [first, middle, last],
      activeElement: outside,
      onCancel: () => {},
      preventDefault: () => {
        prevented += 1;
      },
    });
    assert.equal(first.focused, true);
    assert.equal(prevented, 3);

    // Interior focus lets native Tab proceed without preventDefault
    first.focused = false;
    trapDialogKeyboardEvent({
      key: "Tab",
      shiftKey: false,
      busy: false,
      focusables: [first, middle, last],
      activeElement: middle,
      onCancel: () => {},
      preventDefault: () => {
        prevented += 1;
      },
    });
    assert.equal(prevented, 3);
  });
});
