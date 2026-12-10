export interface FocusableTarget {
  focus: () => void;
}

export interface DialogKeyboardTrapInput {
  key: string;
  shiftKey: boolean;
  busy?: boolean;
  focusables: readonly FocusableTarget[];
  activeElement: unknown;
  onCancel: () => void;
  preventDefault: () => void;
}

const FOCUSABLE_SELECTOR = [
  "button:not([disabled])",
  "[href]",
  "input:not([disabled])",
  "select:not([disabled])",
  "textarea:not([disabled])",
  '[tabindex]:not([tabindex="-1"])',
].join(", ");

export function queryFocusableElements(container: HTMLElement | null): HTMLElement[] {
  if (!container) {
    return [];
  }
  return Array.from(container.querySelectorAll<HTMLElement>(FOCUSABLE_SELECTOR));
}

export function trapDialogKeyboardEvent(input: DialogKeyboardTrapInput): void {
  if (input.key === "Escape") {
    input.preventDefault();
    if (!input.busy) {
      input.onCancel();
    }
    return;
  }

  if (input.key !== "Tab" || input.focusables.length === 0) {
    return;
  }

  const first = input.focusables[0];
  const last = input.focusables[input.focusables.length - 1];
  const currentIndex = input.focusables.findIndex((el) => el === input.activeElement);

  if (currentIndex === -1) {
    input.preventDefault();
    (input.shiftKey ? last : first).focus();
    return;
  }

  if (!input.shiftKey && currentIndex === input.focusables.length - 1) {
    input.preventDefault();
    first.focus();
  } else if (input.shiftKey && currentIndex === 0) {
    input.preventDefault();
    last.focus();
  }
}
