// Pure client-side validators, state transformers, and badge helpers for /api/v2/logs/* (ADR-029; 0 any).
import type { TranslationKey } from "./i18n/en.ts";
import type {
  LogBookmark,
  LogBookmarkCreateRequest,
  LogDetectBurstRequest,
  LogLevelFilter,
  LogLiveQueryRequest,
  LogQueryEntry,
  LogSavedQuery,
  LogSavedQueryCreateRequest,
  LogSavedQueryPatchRequest,
  LogSource,
} from "./logsApi.ts";

export const LOG_SOURCES: readonly LogSource[] = ["journald", "docker", "workspace"] as const;
export const LOG_LEVELS: readonly LogLevelFilter[] = ["", "info", "warn", "error"] as const;

export const DEFAULT_LOG_QUERY_LIMIT = 100;
export const MIN_LOG_QUERY_LIMIT = 1;
export const MAX_LOG_QUERY_LIMIT = 500;

export const DEFAULT_BURST_WINDOW_SECONDS = 300;
export const MIN_BURST_WINDOW_SECONDS = 10;
export const MAX_BURST_WINDOW_SECONDS = 86400;

export const DEFAULT_BURST_THRESHOLD = 5;
export const MIN_BURST_THRESHOLD = 1;
export const MAX_BURST_THRESHOLD = 500;

export const MAX_LOG_NAME_LENGTH = 128;
export const MAX_LOG_CONTAINS_LENGTH = 256;
export const MAX_LOG_NOTE_LENGTH = 280;

export interface LogExplorerFilterState {
  source: LogSource;
  target: string;
  level: LogLevelFilter;
  contains: string;
  since: string;
  until: string;
  limit: string;
  cursor: string;
}

export const DEFAULT_LOG_EXPLORER_FILTER: LogExplorerFilterState = {
  source: "workspace",
  target: "",
  level: "",
  contains: "",
  since: "",
  until: "",
  limit: String(DEFAULT_LOG_QUERY_LIMIT),
  cursor: "",
};

export interface LogBurstFormState {
  windowSeconds: string;
  threshold: string;
}

export const DEFAULT_LOG_BURST_FORM: LogBurstFormState = {
  windowSeconds: String(DEFAULT_BURST_WINDOW_SECONDS),
  threshold: String(DEFAULT_BURST_THRESHOLD),
};

export interface LogSavedQueryFormState {
  id: string;
  name: string;
  source: LogSource;
  target: string;
  level: LogLevelFilter;
  contains: string;
  limitLines: string;
}

export const EMPTY_SAVED_QUERY_FORM: LogSavedQueryFormState = {
  id: "",
  name: "",
  source: "workspace",
  target: "",
  level: "",
  contains: "",
  limitLines: String(DEFAULT_LOG_QUERY_LIMIT),
};

export interface LogBookmarkFormState {
  id: string;
  name: string;
  source: LogSource;
  target: string;
  anchorTs: string;
  note: string;
}

export const EMPTY_BOOKMARK_FORM: LogBookmarkFormState = {
  id: "",
  name: "",
  source: "workspace",
  target: "",
  anchorTs: "",
  note: "",
};

const SLUG_ID_RE = /^[a-z0-9][a-z0-9-]{1,47}$/;
const JOURNALD_UNIT_RE = /^[a-zA-Z0-9@_.:-]{1,128}$/;
const DOCKER_CONTAINER_RE = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/;
const WORKSPACE_PATH_RE = /^[a-zA-Z0-9_./-]{1,256}$/;
const RFC3339_RE = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.\d{1,9})?(Z|([+-])(\d{2}):(\d{2}))$/;

const SECRET_MARKERS: readonly string[] = [
  "-----begin",
  "bearer ",
  "syn_setup_",
  "syn_join_",
  "syn_sess_",
  "syn_mcp_",
  "ghp_",
  "github_pat_",
  "sk-",
  "password=",
  "passwd=",
  "secret=",
  "token=",
  "api_key=",
  "apikey=",
];

function runeLength(text: string): number {
  return Array.from(text).length;
}

export function hasControlChars(text: string): boolean {
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i);
    if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) return true;
  }
  return false;
}

export function containsSecretMarker(text: string): boolean {
  const lower = text.toLowerCase();
  for (const marker of SECRET_MARKERS) {
    if (lower.includes(marker)) return true;
  }
  return false;
}

export function isValidLogSlugId(id: string): boolean {
  return SLUG_ID_RE.test(id);
}

export function isValidLogName(raw: string): boolean {
  const clean = raw.trim();
  const len = runeLength(clean);
  return len >= 1 && len <= MAX_LOG_NAME_LENGTH && !hasControlChars(clean);
}

export function isValidLogSource(source: string): source is LogSource {
  return source === "journald" || source === "docker" || source === "workspace";
}

export function isValidLogLevel(level: string): level is LogLevelFilter {
  return level === "" || level === "info" || level === "warn" || level === "error";
}

export function isValidLogTarget(source: LogSource, target: string): boolean {
  if (!isValidLogSource(source)) return false;
  if (target === "" || hasControlChars(target) || target.includes("..")) return false;
  if (source === "journald") {
    return !target.startsWith("-") && JOURNALD_UNIT_RE.test(target);
  }
  if (source === "docker") {
    return DOCKER_CONTAINER_RE.test(target);
  }
  if (
    target.startsWith("-") ||
    target.startsWith("/") ||
    target.includes("\\") ||
    target.includes(":") ||
    !WORKSPACE_PATH_RE.test(target)
  ) {
    return false;
  }
  for (const seg of target.split("/")) {
    if (seg === "" || seg === ".") return false;
  }
  return true;
}

export function isValidSavedQueryContains(raw: string): boolean {
  const clean = raw.trim();
  return runeLength(clean) <= MAX_LOG_CONTAINS_LENGTH && !hasControlChars(clean) && !containsSecretMarker(clean);
}

export function isValidBookmarkNote(raw: string): boolean {
  const clean = raw.trim();
  return runeLength(clean) <= MAX_LOG_NOTE_LENGTH && !hasControlChars(clean) && !containsSecretMarker(clean);
}

export function parseLogLimitLines(raw: string | number): number | null {
  if (typeof raw === "number") {
    if (!Number.isInteger(raw)) return null;
    if (raw === 0) return DEFAULT_LOG_QUERY_LIMIT;
    return raw >= MIN_LOG_QUERY_LIMIT && raw <= MAX_LOG_QUERY_LIMIT ? raw : null;
  }
  const trimmed = raw.trim();
  if (trimmed === "") return DEFAULT_LOG_QUERY_LIMIT;
  if (!/^\d+$/.test(trimmed)) return null;
  const parsed = Number.parseInt(trimmed, 10);
  return parsed >= MIN_LOG_QUERY_LIMIT && parsed <= MAX_LOG_QUERY_LIMIT ? parsed : null;
}

function daysInMonth(year: number, month: number): number {
  if (month === 2) {
    const leap = (year % 4 === 0 && year % 100 !== 0) || year % 400 === 0;
    return leap ? 29 : 28;
  }
  return month === 4 || month === 6 || month === 9 || month === 11 ? 30 : 31;
}

export function parseUtcRfc3339(raw: string): { utc: string; ms: number } | null {
  const trimmed = raw.trim();
  const match = RFC3339_RE.exec(trimmed);
  if (!match) return null;
  const year = Number.parseInt(match[1], 10);
  const month = Number.parseInt(match[2], 10);
  const day = Number.parseInt(match[3], 10);
  const hour = Number.parseInt(match[4], 10);
  const minute = Number.parseInt(match[5], 10);
  const second = Number.parseInt(match[6], 10);
  if (
    month < 1 ||
    month > 12 ||
    day < 1 ||
    day > daysInMonth(year, month) ||
    hour > 23 ||
    minute > 59 ||
    second > 59
  ) {
    return null;
  }
  if (match[7] !== "Z") {
    const offHour = Number.parseInt(match[9], 10);
    const offMin = Number.parseInt(match[10], 10);
    if (offHour > 23 || offMin > 59) return null;
    const ms = Date.parse(trimmed);
    return { utc: new Date(ms).toISOString(), ms };
  }
  return { utc: trimmed, ms: Date.parse(trimmed) };
}

function parseOptionalPositiveInt(raw: string | number, fallback: number): number | null {
  if (typeof raw === "number") {
    if (!Number.isInteger(raw) || raw < 0) return null;
    return raw === 0 ? fallback : raw;
  }
  const trimmed = raw.trim();
  if (trimmed === "") return fallback;
  if (!/^\d+$/.test(trimmed)) return null;
  return Number.parseInt(trimmed, 10);
}

export function parseBurstParams(
  windowRaw: string | number,
  thresholdRaw: string | number
): { ok: true; windowSeconds: number; threshold: number } | { ok: false; errorKey: TranslationKey } {
  const win = parseOptionalPositiveInt(windowRaw, DEFAULT_BURST_WINDOW_SECONDS);
  if (win === null || win < MIN_BURST_WINDOW_SECONDS || win > MAX_BURST_WINDOW_SECONDS) {
    return { ok: false, errorKey: "logs.err_invalid_burst_window" };
  }
  const thresh = parseOptionalPositiveInt(thresholdRaw, DEFAULT_BURST_THRESHOLD);
  if (thresh === null || thresh < MIN_BURST_THRESHOLD || thresh > MAX_BURST_THRESHOLD) {
    return { ok: false, errorKey: "logs.err_invalid_burst_threshold" };
  }
  return { ok: true, windowSeconds: win, threshold: thresh };
}

export function buildLiveQueryPayload(
  filter: LogExplorerFilterState,
  cursorOverride = ""
): { ok: true; payload: LogLiveQueryRequest } | { ok: false; errorKey: TranslationKey } {
  if (!isValidLogSource(filter.source)) {
    return { ok: false, errorKey: "logs.err_invalid_source" };
  }
  const target = filter.target.trim();
  if (!isValidLogTarget(filter.source, target)) {
    return { ok: false, errorKey: "logs.err_invalid_target" };
  }
  const levelNorm = filter.level.trim().toLowerCase();
  if (!isValidLogLevel(levelNorm)) {
    return { ok: false, errorKey: "logs.err_invalid_level" };
  }
  const contains = filter.contains.trim();
  if (runeLength(contains) > MAX_LOG_CONTAINS_LENGTH || hasControlChars(contains)) {
    return { ok: false, errorKey: "logs.err_invalid_contains" };
  }
  const limit = parseLogLimitLines(filter.limit);
  if (limit === null) {
    return { ok: false, errorKey: "logs.err_invalid_limit" };
  }

  let sinceParsed: { utc: string; ms: number } | null = null;
  if (filter.since.trim() !== "") {
    sinceParsed = parseUtcRfc3339(filter.since);
    if (!sinceParsed) return { ok: false, errorKey: "logs.err_invalid_timestamp" };
  }
  let untilParsed: { utc: string; ms: number } | null = null;
  if (filter.until.trim() !== "") {
    untilParsed = parseUtcRfc3339(filter.until);
    if (!untilParsed) return { ok: false, errorKey: "logs.err_invalid_timestamp" };
  }
  if (sinceParsed && untilParsed && sinceParsed.ms > untilParsed.ms) {
    return { ok: false, errorKey: "logs.err_since_after_until" };
  }

  const payload: LogLiveQueryRequest = { source: filter.source, target, limit };
  if (levelNorm !== "") payload.level = levelNorm;
  if (contains !== "") payload.contains = contains;
  if (sinceParsed) payload.since = sinceParsed.utc;
  if (untilParsed) payload.until = untilParsed.utc;
  const cursor = cursorOverride.trim() || filter.cursor.trim();
  if (cursor !== "") payload.cursor = cursor;
  return { ok: true, payload };
}

export function buildDetectBurstPayload(
  source: LogSource,
  rawTarget: string,
  form: LogBurstFormState
): { ok: true; payload: LogDetectBurstRequest } | { ok: false; errorKey: TranslationKey } {
  if (!isValidLogSource(source)) {
    return { ok: false, errorKey: "logs.err_invalid_source" };
  }
  const target = rawTarget.trim();
  if (!isValidLogTarget(source, target)) {
    return { ok: false, errorKey: "logs.err_invalid_target" };
  }
  const parsed = parseBurstParams(form.windowSeconds, form.threshold);
  if (!parsed.ok) return parsed;
  return {
    ok: true,
    payload: {
      source,
      target,
      window_seconds: parsed.windowSeconds,
      threshold: parsed.threshold,
    },
  };
}

export function buildSavedQueryPatchPayload(
  form: LogSavedQueryFormState
): { ok: true; payload: LogSavedQueryPatchRequest } | { ok: false; errorKey: TranslationKey } {
  if (!isValidLogName(form.name)) {
    return { ok: false, errorKey: "logs.err_invalid_name" };
  }
  if (!isValidLogSource(form.source)) {
    return { ok: false, errorKey: "logs.err_invalid_source" };
  }
  const target = form.target.trim();
  if (!isValidLogTarget(form.source, target)) {
    return { ok: false, errorKey: "logs.err_invalid_target" };
  }
  const levelNorm = form.level.trim().toLowerCase();
  if (!isValidLogLevel(levelNorm)) {
    return { ok: false, errorKey: "logs.err_invalid_level" };
  }
  const contains = form.contains.trim();
  if (containsSecretMarker(contains)) {
    return { ok: false, errorKey: "logs.err_secret_in_text" };
  }
  if (runeLength(contains) > MAX_LOG_CONTAINS_LENGTH || hasControlChars(contains)) {
    return { ok: false, errorKey: "logs.err_invalid_contains" };
  }
  const limitLines = parseLogLimitLines(form.limitLines);
  if (limitLines === null) {
    return { ok: false, errorKey: "logs.err_invalid_limit" };
  }
  return {
    ok: true,
    payload: {
      name: form.name.trim(),
      source: form.source,
      target,
      level: levelNorm,
      contains,
      limit_lines: limitLines,
    },
  };
}

export function buildSavedQueryCreatePayload(
  form: LogSavedQueryFormState
): { ok: true; payload: LogSavedQueryCreateRequest } | { ok: false; errorKey: TranslationKey } {
  const id = form.id.trim();
  if (!isValidLogSlugId(id)) {
    return { ok: false, errorKey: "logs.err_invalid_id" };
  }
  const base = buildSavedQueryPatchPayload(form);
  if (!base.ok) return base;
  return {
    ok: true,
    payload: {
      id,
      name: base.payload.name!,
      source: base.payload.source!,
      target: base.payload.target!,
      level: base.payload.level,
      contains: base.payload.contains,
      limit_lines: base.payload.limit_lines,
    },
  };
}

export function savedQueryToForm(query: LogSavedQuery): LogSavedQueryFormState {
  return {
    id: query.id,
    name: query.name,
    source: query.source,
    target: query.target,
    level: query.level,
    contains: query.contains,
    limitLines: String(query.limit_lines),
  };
}

export function buildBookmarkCreatePayload(
  form: LogBookmarkFormState
): { ok: true; payload: LogBookmarkCreateRequest } | { ok: false; errorKey: TranslationKey } {
  const id = form.id.trim();
  if (!isValidLogSlugId(id)) {
    return { ok: false, errorKey: "logs.err_invalid_id" };
  }
  if (!isValidLogName(form.name)) {
    return { ok: false, errorKey: "logs.err_invalid_name" };
  }
  if (!isValidLogSource(form.source)) {
    return { ok: false, errorKey: "logs.err_invalid_source" };
  }
  const target = form.target.trim();
  if (!isValidLogTarget(form.source, target)) {
    return { ok: false, errorKey: "logs.err_invalid_target" };
  }
  const anchor = parseUtcRfc3339(form.anchorTs);
  if (!anchor) {
    return { ok: false, errorKey: "logs.err_invalid_timestamp" };
  }
  const note = form.note.trim();
  if (containsSecretMarker(note)) {
    return { ok: false, errorKey: "logs.err_secret_in_text" };
  }
  if (runeLength(note) > MAX_LOG_NOTE_LENGTH || hasControlChars(note)) {
    return { ok: false, errorKey: "logs.err_invalid_note" };
  }
  return {
    ok: true,
    payload: {
      id,
      name: form.name.trim(),
      source: form.source,
      target,
      anchor_ts: anchor.utc,
      note,
    },
  };
}

export function prefillBookmarkFromEntry(
  entry: LogQueryEntry,
  source: LogSource,
  target: string,
  existing: LogBookmarkFormState = EMPTY_BOOKMARK_FORM
): LogBookmarkFormState {
  return {
    ...existing,
    source,
    target,
    anchorTs: entry.ts,
  };
}

export function applySavedQueryToFilter(query: LogSavedQuery): LogExplorerFilterState {
  return {
    source: query.source,
    target: query.target,
    level: query.level,
    contains: query.contains,
    since: "",
    until: "",
    limit: String(query.limit_lines),
    cursor: "",
  };
}

export function applyBookmarkToFilter(
  bookmark: LogBookmark,
  current: LogExplorerFilterState = DEFAULT_LOG_EXPLORER_FILTER
): LogExplorerFilterState {
  const limit = current.limit.trim() !== "" ? current.limit : String(DEFAULT_LOG_QUERY_LIMIT);
  return {
    source: bookmark.source,
    target: bookmark.target,
    level: "",
    contains: "",
    since: bookmark.anchor_ts,
    until: "",
    limit,
    cursor: "",
  };
}

export function mergePaginatedEntries(
  existing: readonly LogQueryEntry[],
  incoming: readonly LogQueryEntry[],
  advancingCursor: boolean
): LogQueryEntry[] {
  if (!advancingCursor) {
    return [...incoming];
  }
  const keyOf = (e: LogQueryEntry): string => `${e.ts}\0${e.level}\0${e.message}\0${e.redacted_count}`;
  const seen = new Set<string>(existing.map(keyOf));
  const merged = [...existing];
  for (const entry of incoming) {
    const k = keyOf(entry);
    if (!seen.has(k)) {
      seen.add(k);
      merged.push(entry);
    }
  }
  return merged;
}

export function logLevelBadgeClass(level: string): string {
  if (level === "error") return "syn-badge syn-badge-danger";
  if (level === "warn") return "syn-badge syn-badge-warn";
  return "syn-badge syn-badge-muted";
}

export function burstBadgeClass(burstDetected: boolean): string {
  return burstDetected ? "syn-badge syn-badge-danger" : "syn-badge syn-badge-ok";
}

export function logSourceLabelKey(source: LogSource): TranslationKey {
  if (source === "journald") return "logs.source_journald";
  if (source === "docker") return "logs.source_docker";
  return "logs.source_workspace";
}

export function logTargetPlaceholderKey(source: LogSource): TranslationKey {
  if (source === "journald") return "logs.target_placeholder_journald";
  if (source === "docker") return "logs.target_placeholder_docker";
  return "logs.target_placeholder_workspace";
}

export function logTargetHintKey(source: LogSource): TranslationKey {
  if (source === "journald") return "logs.target_hint_journald";
  if (source === "docker") return "logs.target_hint_docker";
  return "logs.target_hint_workspace";
}

export function logLevelLabelKey(level: LogLevelFilter): TranslationKey {
  if (level === "info") return "logs.level_info";
  if (level === "warn") return "logs.level_warn";
  if (level === "error") return "logs.level_error";
  return "logs.level_all";
}

export function logErrorClassKey(errorClass: string | undefined): TranslationKey {
  switch (errorClass) {
    case "invalid_request":
      return "logs.err_class_invalid_request";
    case "invalid_source":
      return "logs.err_class_invalid_source";
    case "invalid_target":
      return "logs.err_class_invalid_target";
    case "not_found":
      return "logs.err_class_not_found";
    case "unavailable":
      return "logs.err_class_unavailable";
    case "timeout":
      return "logs.err_class_timeout";
    case "module_unavailable":
      return "logs.err_class_module_unavailable";
    default:
      return "logs.err_class_read_error";
  }
}
