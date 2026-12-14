import type { StatusState, WidgetItem, WidgetOpenMode } from "./api.ts";

export interface WidgetGroup {
  category: string;
  items: WidgetItem[];
}

/** Groups tiles by category (empty category last), keeping sort_order, then title, then id inside a group. */
export function groupWidgetsByCategory(items: readonly WidgetItem[]): WidgetGroup[] {
  const byCategory = new Map<string, WidgetItem[]>();
  for (const item of items) {
    const key = item.category.trim();
    const bucket = byCategory.get(key);
    if (bucket) {
      bucket.push(item);
    } else {
      byCategory.set(key, [item]);
    }
  }
  const groups: WidgetGroup[] = [];
  for (const [category, bucket] of byCategory) {
    bucket.sort(
      (a, b) =>
        a.sort_order - b.sort_order || a.title.localeCompare(b.title) || a.id.localeCompare(b.id)
    );
    groups.push({ category, items: bucket });
  }
  groups.sort((a, b) => {
    if (a.category === "" && b.category !== "") return 1;
    if (b.category === "" && a.category !== "") return -1;
    return a.category.localeCompare(b.category);
  });
  return groups;
}

/** Link attributes for a tile: external tools open in a new tab without opener access, never in an iframe. */
export function widgetLinkProps(openMode: WidgetOpenMode): { target?: string; rel?: string } {
  if (openMode === "same_tab") {
    return { rel: "noreferrer" };
  }
  return { target: "_blank", rel: "noopener noreferrer" };
}

export interface WidgetFormState {
  id: string;
  title: string;
  url: string;
  icon: string;
  category: string;
  sortOrder: string;
  openMode: WidgetOpenMode;
  authHint: "none" | "vpn" | "sso" | "login";
  operatorVisible: boolean;
  checkKind: "none" | "http" | "api";
  checkUrl: string;
  expectedStatus: string;
  timeoutMs: string;
  intervalS: string;
}

export const EMPTY_WIDGET_FORM: WidgetFormState = {
  id: "",
  title: "",
  url: "",
  icon: "",
  category: "",
  sortOrder: "0",
  openMode: "new_tab",
  authHint: "none",
  operatorVisible: true,
  checkKind: "none",
  checkUrl: "",
  expectedStatus: "200",
  timeoutMs: "3000",
  intervalS: "60",
};

function toInt(raw: string, fallback: number): number {
  const parsed = Number.parseInt(raw.trim(), 10);
  return Number.isFinite(parsed) ? parsed : fallback;
}

/** Converts form state into the /api/v2/widgets JSON body (server re-validates everything). */
export function buildWidgetPayload(form: WidgetFormState, includeId: boolean): Record<string, unknown> {
  const payload: Record<string, unknown> = {
    title: form.title.trim(),
    url: form.url.trim(),
    icon: form.icon.trim(),
    category: form.category.trim(),
    sort_order: toInt(form.sortOrder, 0),
    open_mode: form.openMode,
    auth_hint: form.authHint,
    roles: form.operatorVisible ? [] : ["admin"],
    status_check:
      form.checkKind === "none"
        ? { kind: "none" }
        : {
            kind: form.checkKind,
            url: form.checkUrl.trim(),
            expected_status: toInt(form.expectedStatus, 200),
            timeout_ms: toInt(form.timeoutMs, 3000),
            interval_s: toInt(form.intervalS, 60),
          },
  };
  if (includeId) {
    payload.id = form.id.trim();
  }
  return payload;
}

/** Restores form state from an existing tile for editing. */
export function widgetToForm(item: WidgetItem): WidgetFormState {
  return {
    id: item.id,
    title: item.title,
    url: item.url,
    icon: item.icon,
    category: item.category,
    sortOrder: String(item.sort_order),
    openMode: item.open_mode,
    authHint: item.auth_hint,
    operatorVisible: item.roles.length === 0 || item.roles.includes("operator"),
    checkKind: item.status_check.kind,
    checkUrl: item.status_check.url ?? "",
    expectedStatus: String(item.status_check.expected_status || 200),
    timeoutMs: String(item.status_check.timeout_ms || 3000),
    intervalS: String(item.status_check.interval_s || 60),
  };
}

interface FocusableField {
  focus: (options?: FocusOptions) => void;
}

interface FormRegion {
  querySelector: (selector: string) => FocusableField | null;
  scrollIntoView: (options: ScrollIntoViewOptions) => void;
}

/** Focus once per edit target; prevent native focus scrolling from competing with the requested motion. */
export function focusFormOnOpen(
  previous: string | null,
  current: string | null,
  region: FormRegion | null,
  reducedMotion: boolean
): string | null {
  if (!current) return null;
  if (!region) return previous;
  if (previous === current) return previous;
  region.querySelector(
    'input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled])'
  )?.focus({ preventScroll: true });
  region.scrollIntoView({ block: "start", behavior: reducedMotion ? "auto" : "smooth" });
  return current;
}

/** A deleted or disabled opener must not receive focus after closing an editor. */
export function restoreFormFocus(opener: (FocusableField & { isConnected: boolean; disabled: boolean }) | null): void {
  if (opener?.isConnected && !opener.disabled) opener.focus();
}

interface EscapeEvent {
  key: string;
  defaultPrevented: boolean;
  isComposing: boolean;
  preventDefault: () => void;
  stopPropagation: () => void;
}

export function cancelFormOnEscape(event: EscapeEvent, busy: boolean, onCancel?: () => void): void {
  if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || busy || !onCancel) return;
  event.preventDefault();
  event.stopPropagation();
  onCancel();
}

export const STATUS_STATES: readonly StatusState[] = [
  "operational",
  "degraded",
  "partial_outage",
  "major_outage",
  "maintenance",
  "unknown",
];
