// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/logs/* (ADR-029, BB-078; 0 any).
import { ApiV2Error, type FetchLike, isModuleNotRunningError, requestApiV2 } from "./api.ts";

export type LogSource = "journald" | "docker" | "workspace";
export type LogLevel = "info" | "warn" | "error";
export type LogLevelFilter = "" | LogLevel;

export interface LogSavedQuery {
  id: string;
  name: string;
  source: LogSource;
  target: string;
  level: LogLevelFilter;
  contains: string;
  limit_lines: number;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface LogSavedQueryCreateRequest {
  id: string;
  name: string;
  source: LogSource;
  target: string;
  level?: LogLevelFilter;
  contains?: string;
  limit_lines?: number;
}

export interface LogSavedQueryPatchRequest {
  name?: string;
  source?: LogSource;
  target?: string;
  level?: LogLevelFilter;
  contains?: string;
  limit_lines?: number;
}

export interface LogBookmark {
  id: string;
  name: string;
  source: LogSource;
  target: string;
  anchor_ts: string;
  note: string;
  created_by: string;
  created_at: string;
}

export interface LogBookmarkCreateRequest {
  id: string;
  name: string;
  source: LogSource;
  target: string;
  anchor_ts: string;
  note?: string;
}

/** Public HTTP query request; never includes redact_secrets (rejected with HTTP 400 by Core). */
export interface LogLiveQueryRequest {
  source: LogSource;
  target: string;
  limit?: number;
  since?: string;
  until?: string;
  level?: LogLevelFilter;
  contains?: string;
  cursor?: string;
}

export interface LogQueryEntry {
  ts: string;
  level: string;
  message: string;
  redacted_count: number;
}

export interface LogQueryResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
  source: LogSource;
  target: string;
  entries: LogQueryEntry[];
  truncated: boolean;
  redacted_total: number;
  next_cursor: string;
  error_class?: string;
  error?: string;
}

/** Public HTTP detect-burst request; never includes redact_secrets (rejected with HTTP 400 by Core). */
export interface LogDetectBurstRequest {
  source: LogSource;
  target: string;
  now?: string;
  window_seconds?: number;
  threshold?: number;
}

export interface LogBurstEvent {
  topic: string;
  source: LogSource;
  target: string;
  error_count: number;
  window_seconds: number;
  sample_message: string;
  detected_at: string;
  idempotency_key: string;
}

export interface LogDetectBurstResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
  burst_detected: boolean;
  error_count: number;
  threshold: number;
  window_seconds: number;
  event?: LogBurstEvent;
  outbox_event_id?: number;
  outbox_deduplicated?: boolean;
  error_class?: string;
  error?: string;
}

export interface LogSavedQueriesResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
  queries: LogSavedQuery[];
}

export interface LogSavedQueryMutationResponse {
  ok: boolean;
  mode: "shadow";
  query: LogSavedQuery;
}

export interface LogBookmarksResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
  bookmarks: LogBookmark[];
}

export interface LogBookmarkCreateResponse {
  ok: boolean;
  mode: "shadow";
  bookmark: LogBookmark;
}

export interface LogDeleteResponse {
  ok: boolean;
  mode: "shadow";
  deleted: string;
}

export interface LogsApiOptions {
  csrfToken?: string;
  fetchImpl?: FetchLike;
}

export async function listLogSavedQueries(opts: LogsApiOptions = {}): Promise<LogSavedQueriesResponse> {
  return requestApiV2<LogSavedQueriesResponse>("/logs/queries", { fetchImpl: opts.fetchImpl });
}

export async function createLogSavedQuery(
  input: LogSavedQueryCreateRequest,
  opts: LogsApiOptions = {}
): Promise<LogSavedQueryMutationResponse> {
  return requestApiV2<LogSavedQueryMutationResponse>("/logs/queries", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: {
      id: input.id,
      name: input.name,
      source: input.source,
      target: input.target,
      ...(input.level !== undefined ? { level: input.level } : {}),
      ...(input.contains !== undefined ? { contains: input.contains } : {}),
      ...(input.limit_lines !== undefined ? { limit_lines: input.limit_lines } : {}),
    },
    fetchImpl: opts.fetchImpl,
  });
}

export async function updateLogSavedQuery(
  id: string,
  patch: LogSavedQueryPatchRequest,
  opts: LogsApiOptions = {}
): Promise<LogSavedQueryMutationResponse> {
  const body: Record<string, unknown> = {};
  if (patch.name !== undefined) body.name = patch.name;
  if (patch.source !== undefined) body.source = patch.source;
  if (patch.target !== undefined) body.target = patch.target;
  if (patch.level !== undefined) body.level = patch.level;
  if (patch.contains !== undefined) body.contains = patch.contains;
  if (patch.limit_lines !== undefined) body.limit_lines = patch.limit_lines;
  return requestApiV2<LogSavedQueryMutationResponse>(`/logs/queries/${encodeURIComponent(id)}`, {
    method: "PATCH",
    csrfToken: opts.csrfToken,
    body,
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteLogSavedQuery(id: string, opts: LogsApiOptions = {}): Promise<LogDeleteResponse> {
  return requestApiV2<LogDeleteResponse>(`/logs/queries/${encodeURIComponent(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

export async function listLogBookmarks(opts: LogsApiOptions = {}): Promise<LogBookmarksResponse> {
  return requestApiV2<LogBookmarksResponse>("/logs/bookmarks", { fetchImpl: opts.fetchImpl });
}

export async function createLogBookmark(
  input: LogBookmarkCreateRequest,
  opts: LogsApiOptions = {}
): Promise<LogBookmarkCreateResponse> {
  return requestApiV2<LogBookmarkCreateResponse>("/logs/bookmarks", {
    method: "POST",
    csrfToken: opts.csrfToken,
    body: {
      id: input.id,
      name: input.name,
      source: input.source,
      target: input.target,
      anchor_ts: input.anchor_ts,
      ...(input.note !== undefined ? { note: input.note } : {}),
    },
    fetchImpl: opts.fetchImpl,
  });
}

export async function deleteLogBookmark(id: string, opts: LogsApiOptions = {}): Promise<LogDeleteResponse> {
  return requestApiV2<LogDeleteResponse>(`/logs/bookmarks/${encodeURIComponent(id)}`, {
    method: "DELETE",
    csrfToken: opts.csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

/**
 * Executes a POST /logs/* RPC through requestApiV2 while preserving HTTP 200 domain outcomes
 * where `ok === false` carries a structured `error_class` (e.g. `not_found`, `unavailable`).
 */
async function postLogsModuleRpc<T extends { ok: boolean }>(
  subPath: string,
  body: Record<string, unknown>,
  opts: LogsApiOptions
): Promise<T> {
  let softDomainPayload: T | null = null;
  const baseFetch: FetchLike = opts.fetchImpl ?? ((u, i) => fetch(u, i));
  const wrappedFetch: FetchLike = async (url, init) => {
    const res = await baseFetch(url, init);
    if (res.status !== 200) return res;
    const raw = await res.text();
    try {
      const parsed = JSON.parse(raw) as T;
      if (parsed && typeof parsed === "object" && parsed.ok === false) {
        softDomainPayload = parsed;
        return new Response(JSON.stringify({ ...parsed, ok: true }), {
          status: 200,
          headers: res.headers,
        });
      }
    } catch {
      // Fall through with original response body so requestApiV2 handles invalid JSON uniformly.
    }
    return new Response(raw, { status: 200, headers: res.headers });
  };

  const out = await requestApiV2<T>(subPath, {
    method: "POST",
    csrfToken: opts.csrfToken,
    body,
    fetchImpl: wrappedFetch,
  });
  return softDomainPayload ?? out;
}

export async function runLogsQuery(
  input: LogLiveQueryRequest,
  opts: LogsApiOptions = {}
): Promise<LogQueryResponse> {
  const cleanBody: Record<string, unknown> = {
    source: input.source,
    target: input.target,
  };
  if (input.limit !== undefined) cleanBody.limit = input.limit;
  if (input.since) cleanBody.since = input.since;
  if (input.until) cleanBody.until = input.until;
  if (input.level) cleanBody.level = input.level;
  if (input.contains) cleanBody.contains = input.contains;
  if (input.cursor) cleanBody.cursor = input.cursor;

  try {
    return await postLogsModuleRpc<LogQueryResponse>("/logs/query", cleanBody, opts);
  } catch (err) {
    if (isModuleNotRunningError(err)) {
      return {
        ok: false,
        mode: "shadow",
        module_available: false,
        source: input.source,
        target: input.target,
        entries: [],
        truncated: false,
        redacted_total: 0,
        next_cursor: "",
        error_class: "module_unavailable",
        error: err instanceof ApiV2Error ? err.serverError : undefined,
      };
    }
    throw err;
  }
}

export async function detectLogsBurst(
  input: LogDetectBurstRequest,
  opts: LogsApiOptions = {}
): Promise<LogDetectBurstResponse> {
  const cleanBody: Record<string, unknown> = {
    source: input.source,
    target: input.target,
  };
  if (input.now) cleanBody.now = input.now;
  if (input.window_seconds !== undefined) cleanBody.window_seconds = input.window_seconds;
  if (input.threshold !== undefined) cleanBody.threshold = input.threshold;

  try {
    return await postLogsModuleRpc<LogDetectBurstResponse>("/logs/detect-burst", cleanBody, opts);
  } catch (err) {
    if (isModuleNotRunningError(err)) {
      return {
        ok: false,
        mode: "shadow",
        module_available: false,
        burst_detected: false,
        error_count: 0,
        threshold: input.threshold ?? 5,
        window_seconds: input.window_seconds ?? 300,
        error_class: "module_unavailable",
        error: err instanceof ApiV2Error ? err.serverError : undefined,
      };
    }
    throw err;
  }
}
