import React, { useEffect, useMemo, useRef, useState } from "react";
import { useI18n } from "../i18n";
import {
  type LogBookmark, type LogBookmarkCreateRequest, type LogDetectBurstRequest,
  type LogDetectBurstResponse, type LogLiveQueryRequest, type LogQueryEntry,
  type LogQueryResponse, type LogSavedQuery, type LogSavedQueryCreateRequest,
  type LogSavedQueryPatchRequest, createLogBookmark, createLogSavedQuery,
  deleteLogBookmark, deleteLogSavedQuery, detectLogsBurst, runLogsQuery, updateLogSavedQuery,
} from "../logsApi";
import {
  DEFAULT_LOG_BURST_FORM, DEFAULT_LOG_EXPLORER_FILTER, EMPTY_SAVED_QUERY_FORM,
  type LogBurstFormState, type LogExplorerFilterState, applyBookmarkToFilter,
  applySavedQueryToFilter, buildLiveQueryPayload, isValidLogLevel, logErrorClassKey,
  logLevelBadgeClass, logLevelLabelKey, logSourceLabelKey, mergePaginatedEntries,
  prefillBookmarkFromEntry, savedQueryToForm,
} from "../logsHelpers";
import { restoreFormFocus } from "../viewHelpers";
import { ConfirmModal } from "./ConfirmModal";
import {
  LogBookmarkForm, type LogBookmarkPrefillSignal, LogBurstCheckSubpanel,
  LogExplorerFilterForm, LogSavedQueryForm,
} from "./LogsForms";

type PendingLogDelete =
  | { kind: "query"; query: LogSavedQuery }
  | { kind: "bookmark"; bookmark: LogBookmark }
  | null;

export interface LogsPanelProps {
  queries: LogSavedQuery[];
  bookmarks: LogBookmark[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function LogsPanel({
  queries, bookmarks, moduleAvailable, isAdmin, csrfToken, onReload, onError,
}: LogsPanelProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const [filter, setFilter] = useState<LogExplorerFilterState>(DEFAULT_LOG_EXPLORER_FILTER);
  const [entries, setEntries] = useState<LogQueryEntry[]>([]);
  const [redactedTotal, setRedactedTotal] = useState(0);
  const [queryResult, setQueryResult] = useState<LogQueryResponse | null>(null);
  const [queryBusy, setQueryBusy] = useState(false);
  const [loadingMore, setLoadingMore] = useState(false);
  const [burstForm, setBurstForm] = useState<LogBurstFormState>(DEFAULT_LOG_BURST_FORM);
  const [burstResult, setBurstResult] = useState<LogDetectBurstResponse | null>(null);
  const [burstBusy, setBurstBusy] = useState(false);
  const [reloading, setReloading] = useState(false);
  const [moduleDown, setModuleDown] = useState(false);
  const [savingQuery, setSavingQuery] = useState(false);
  const [savingBookmark, setSavingBookmark] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [createQueryKey, setCreateQueryKey] = useState(0);
  const [editingQuery, setEditingQuery] = useState<LogSavedQuery | null>(null);
  const [bookmarkPrefill, setBookmarkPrefill] = useState<LogBookmarkPrefillSignal | null>(null);
  const [pendingDelete, setPendingDelete] = useState<PendingLogDelete>(null);
  const editOpener = useRef<HTMLButtonElement | null>(null);
  const explorerSectionRef = useRef<HTMLElement | null>(null);
  const editingId = editingQuery?.id ?? null;

  useEffect(() => {
    if (moduleAvailable) setModuleDown(false);
  }, [moduleAvailable]);

  useEffect(() => {
    if (editingId === null && editOpener.current) {
      restoreFormFocus(editOpener.current);
      editOpener.current = null;
    }
  }, [editingId]);

  const editInitial = useMemo(
    () => (editingQuery ? savedQueryToForm(editingQuery) : EMPTY_SAVED_QUERY_FORM),
    [editingQuery]
  );
  const showModuleHint = moduleDown || !moduleAvailable;

  async function handleReloadAll(): Promise<void> {
    setReloading(true);
    onError(null);
    try {
      await onReload();
    } finally {
      setReloading(false);
    }
  }

  async function executeLiveQuery(payload: LogLiveQueryRequest, advancingCursor: boolean): Promise<void> {
    if (advancingCursor) setLoadingMore(true);
    else setQueryBusy(true);
    onError(null);
    try {
      const res = await runLogsQuery(payload, { csrfToken });
      setModuleDown(!res.module_available);
      setQueryResult(res);
      setEntries((prev) => mergePaginatedEntries(prev, res.entries || [], advancingCursor));
      setRedactedTotal((prev) => (advancingCursor ? prev + (res.redacted_total || 0) : res.redacted_total || 0));
    } catch (err) {
      onError(err);
    } finally {
      setQueryBusy(false);
      setLoadingMore(false);
    }
  }

  async function handleLoadMore(): Promise<void> {
    if (!queryResult?.next_cursor) return;
    const built = buildLiveQueryPayload(filter, queryResult.next_cursor);
    if (!built.ok) return;
    await executeLiveQuery(built.payload, true);
  }

  async function handleEvaluateBurst(payload: LogDetectBurstRequest): Promise<void> {
    setBurstBusy(true);
    onError(null);
    try {
      const res = await detectLogsBurst(payload, { csrfToken });
      setModuleDown(!res.module_available);
      setBurstResult(res);
    } catch (err) {
      onError(err);
    } finally {
      setBurstBusy(false);
    }
  }

  async function handleCreateQuery(payload: LogSavedQueryCreateRequest): Promise<void> {
    setSavingQuery(true);
    onError(null);
    try {
      await createLogSavedQuery(payload, { csrfToken });
      setCreateQueryKey((k) => k + 1);
      await onReload();
    } catch (err) {
      onError(err);
    } finally {
      setSavingQuery(false);
    }
  }

  async function handlePatchQuery(payload: LogSavedQueryPatchRequest): Promise<void> {
    if (!editingQuery) return;
    setSavingQuery(true);
    onError(null);
    try {
      await updateLogSavedQuery(editingQuery.id, payload, { csrfToken });
      setEditingQuery(null);
      await onReload();
    } catch (err) {
      onError(err);
    } finally {
      setSavingQuery(false);
    }
  }

  async function handleCreateBookmark(payload: LogBookmarkCreateRequest): Promise<boolean> {
    setSavingBookmark(true);
    onError(null);
    try {
      await createLogBookmark(payload, { csrfToken });
      await onReload();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setSavingBookmark(false);
    }
  }

  async function handleConfirmDelete(): Promise<void> {
    if (!pendingDelete) return;
    setDeleting(true);
    onError(null);
    const target = pendingDelete;
    try {
      if (target.kind === "query") {
        await deleteLogSavedQuery(target.query.id, { csrfToken });
        if (editingQuery?.id === target.query.id) {
          editOpener.current = null;
          setEditingQuery(null);
        }
      } else {
        await deleteLogBookmark(target.bookmark.id, { csrfToken });
      }
      setPendingDelete(null);
      await onReload();
    } catch (err) {
      setPendingDelete(null);
      onError(err);
    } finally {
      setDeleting(false);
    }
  }

  function focusExplorerOnLoad(): void {
    const el = explorerSectionRef.current;
    if (!el) return;
    const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    el.scrollIntoView({ block: "start", behavior: reduced ? "auto" : "smooth" });
  }

  const confirmDialogProps = useMemo(() => {
    if (!pendingDelete) return { title: "", description: "", confirmLabel: "" };
    if (pendingDelete.kind === "query") {
      return {
        title: t("logs.confirm_delete_query_title"),
        description: t("logs.confirm_delete_query_body", { name: pendingDelete.query.name, id: pendingDelete.query.id }),
        confirmLabel: t("logs.confirm_delete_query_accept"),
      };
    }
    return {
      title: t("logs.confirm_delete_bookmark_title"),
      description: t("logs.confirm_delete_bookmark_body", {
        name: pendingDelete.bookmark.name,
        id: pendingDelete.bookmark.id,
        anchor: pendingDelete.bookmark.anchor_ts,
      }),
      confirmLabel: t("logs.confirm_delete_bookmark_accept"),
    };
  }, [pendingDelete, t]);

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="logs-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="logs-heading" className="syn-title">{t("logs.title")}</h2>
            <p className="syn-subtitle">{t("logs.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">
              {t("logs.count_badge", { queries: formatNumber(queries.length), bookmarks: formatNumber(bookmarks.length) })}
            </span>
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void handleReloadAll()}>
              {reloading ? t("logs.refreshing") : t("logs.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("logs.shadow_banner")}</div>
        {showModuleHint ? <div className="syn-alert" role="status">{t("logs.module_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("logs.operator_hint")}</p> : null}
      </section>

      <section ref={explorerSectionRef} className="syn-card" aria-labelledby="logs-explorer-heading">
        <div className="syn-stack">
          <div>
            <h3 id="logs-explorer-heading" className="syn-title">{t("logs.explorer_title")}</h3>
            <p className="syn-subtitle">{t("logs.explorer_subtitle")}</p>
          </div>

          <LogExplorerFilterForm
            filter={filter}
            onChange={setFilter}
            onReset={() => {
              setFilter(DEFAULT_LOG_EXPLORER_FILTER);
              setEntries([]);
              setRedactedTotal(0);
              setQueryResult(null);
            }}
            onRunQuery={(payload) => void executeLiveQuery(payload, false)}
            busy={queryBusy}
            moduleUnavailable={showModuleHint}
          />

          {queryResult ? (
            <div className="syn-actions" role="status" aria-live="polite">
              <span className="syn-badge syn-nowrap">{t("logs.summary_entries", { count: formatNumber(entries.length) })}</span>
              <span className={`syn-badge ${redactedTotal > 0 ? "syn-badge-warn" : "syn-badge-muted"} syn-nowrap`}>
                {t("logs.summary_redacted", { count: formatNumber(redactedTotal) })}
              </span>
              {queryResult.truncated ? <span className="syn-badge syn-badge-warn syn-nowrap">{t("logs.summary_truncated")}</span> : null}
            </div>
          ) : null}

          {queryResult && !queryResult.ok && queryResult.error_class !== "module_unavailable" ? (
            <div className="syn-alert syn-alert-err" role="status">{t(logErrorClassKey(queryResult.error_class))}</div>
          ) : null}

          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("logs.entries_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("logs.col_ts")}</th><th scope="col">{t("logs.col_level")}</th>
                  <th scope="col">{t("logs.col_message")}</th><th scope="col">{t("logs.col_redactions")}</th>
                  {isAdmin ? <th scope="col">{t("logs.col_actions")}</th> : null}
                </tr>
              </thead>
              <tbody>
                {entries.length === 0 ? (
                  <tr>
                    <td colSpan={isAdmin ? 5 : 4}>{queryResult ? t("logs.entries_empty") : t("logs.entries_idle")}</td>
                  </tr>
                ) : (
                  entries.map((entry, idx) => (
                    <tr key={`${entry.ts}-${idx}`}>
                      <td className="syn-mono syn-nowrap" data-label={t("logs.col_ts")}>{entry.ts}</td>
                      <td data-label={t("logs.col_level")}>
                        <span className={`${logLevelBadgeClass(entry.level)} syn-nowrap`}>
                          {t(logLevelLabelKey(isValidLogLevel(entry.level) ? entry.level : "info"))}
                        </span>
                      </td>
                      <td data-label={t("logs.col_message")}><div className="syn-mono syn-pre-wrap">{entry.message}</div></td>
                      <td data-label={t("logs.col_redactions")}>
                        <span className={`syn-badge ${entry.redacted_count > 0 ? "syn-badge-warn" : "syn-badge-muted"} syn-nowrap`}>
                          {entry.redacted_count > 0
                            ? t("logs.redacted_badge", { count: formatNumber(entry.redacted_count) })
                            : t("logs.redacted_none")}
                        </span>
                      </td>
                      {isAdmin ? (
                        <td data-label={t("logs.col_actions")}>
                          <button
                            className="syn-btn syn-btn-sm" type="button"
                            onClick={() => {
                              const activeSource = queryResult?.source ?? filter.source;
                              const activeTarget = queryResult?.target || filter.target.trim();
                              setBookmarkPrefill((prev) => ({
                                seq: (prev?.seq ?? 0) + 1,
                                state: prefillBookmarkFromEntry(entry, activeSource, activeTarget),
                              }));
                            }}
                          >
                            {t("logs.action_bookmark_ts")}
                          </button>
                        </td>
                      ) : null}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>

          {queryResult?.next_cursor ? (
            <div className="syn-actions">
              <button className="syn-btn" type="button" disabled={loadingMore || showModuleHint} onClick={() => void handleLoadMore()}>
                {loadingMore ? t("logs.query_loading_more") : t("logs.query_load_more")}
              </button>
            </div>
          ) : null}

          <LogBurstCheckSubpanel
            source={filter.source} target={filter.target} form={burstForm} onChange={setBurstForm}
            onEvaluate={(payload) => void handleEvaluateBurst(payload)} result={burstResult}
            busy={burstBusy} moduleUnavailable={showModuleHint}
          />
        </div>
      </section>

      <section className="syn-card" aria-labelledby="logs-queries-heading">
        <h3 id="logs-queries-heading" className="syn-title">{t("logs.queries_title")}</h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("logs.queries_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("logs.col_query")}</th><th scope="col">{t("logs.col_source_target")}</th>
                <th scope="col">{t("logs.col_filter")}</th><th scope="col">{t("logs.col_actions")}</th>
              </tr>
            </thead>
            <tbody>
              {queries.length === 0 ? (
                <tr><td colSpan={4}>{t("logs.queries_empty")}</td></tr>
              ) : (
                queries.map((q) => (
                  <tr key={q.id}>
                    <td data-label={t("logs.col_query")}>
                      <strong>{q.name}</strong>
                      <p className="syn-subtitle"><span className="syn-mono syn-ref syn-project-id">{q.id}</span></p>
                    </td>
                    <td data-label={t("logs.col_source_target")}>
                      <div>{t(logSourceLabelKey(q.source))}</div>
                      <p className="syn-subtitle"><span className="syn-mono syn-ref syn-project-id">{q.target}</span></p>
                    </td>
                    <td data-label={t("logs.col_filter")}>
                      <div className="syn-actions">
                        <span className={`${q.level ? logLevelBadgeClass(q.level) : "syn-badge syn-badge-muted"} syn-nowrap`}>
                          {t(logLevelLabelKey(q.level))}
                        </span>
                        <span className="syn-badge syn-nowrap">
                          {t("logs.filter_summary_lines", { limit: formatNumber(q.limit_lines) })}
                        </span>
                      </div>
                      {q.contains ? <p className="syn-subtitle"><span className="syn-mono syn-ref syn-project-id">{q.contains}</span></p> : null}
                    </td>
                    <td data-label={t("logs.col_actions")}>
                      <div className="syn-actions">
                        <button
                          className="syn-btn syn-btn-sm" type="button"
                          onClick={() => { setFilter(applySavedQueryToFilter(q)); focusExplorerOnLoad(); }}
                        >
                          {t("logs.action_load_query")}
                        </button>
                        {isAdmin ? (
                          <>
                            <button
                              className="syn-btn syn-btn-sm" type="button"
                              onClick={(event) => { editOpener.current = event.currentTarget; setEditingQuery(q); }}
                            >
                              {t("logs.action_edit")}
                            </button>
                            <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "query", query: q })}>
                              {t("logs.action_delete")}
                            </button>
                          </>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="logs-bookmarks-heading">
        <h3 id="logs-bookmarks-heading" className="syn-title">{t("logs.bookmarks_title")}</h3>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("logs.bookmarks_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("logs.col_bookmark")}</th><th scope="col">{t("logs.col_source_target")}</th>
                <th scope="col">{t("logs.col_anchor")}</th><th scope="col">{t("logs.col_note")}</th>
                <th scope="col">{t("logs.col_actions")}</th>
              </tr>
            </thead>
            <tbody>
              {bookmarks.length === 0 ? (
                <tr><td colSpan={5}>{t("logs.bookmarks_empty")}</td></tr>
              ) : (
                bookmarks.map((bm) => (
                  <tr key={bm.id}>
                    <td data-label={t("logs.col_bookmark")}>
                      <strong>{bm.name}</strong>
                      <p className="syn-subtitle">
                        <span className="syn-mono syn-ref syn-project-id">{bm.id}</span>{" · "}
                        {t("logs.bookmark_by", { actor: bm.created_by })}
                      </p>
                    </td>
                    <td data-label={t("logs.col_source_target")}>
                      <div>{t(logSourceLabelKey(bm.source))}</div>
                      <p className="syn-subtitle"><span className="syn-mono syn-ref syn-project-id">{bm.target}</span></p>
                    </td>
                    <td className="syn-mono syn-nowrap" data-label={t("logs.col_anchor")}>{bm.anchor_ts}</td>
                    <td data-label={t("logs.col_note")}>{bm.note || "—"}</td>
                    <td data-label={t("logs.col_actions")}>
                      <div className="syn-actions">
                        <button
                          className="syn-btn syn-btn-sm" type="button"
                          onClick={() => { setFilter((prev) => applyBookmarkToFilter(bm, prev)); focusExplorerOnLoad(); }}
                        >
                          {t("logs.action_jump_bookmark")}
                        </button>
                        {isAdmin ? (
                          <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete({ kind: "bookmark", bookmark: bm })}>
                            {t("logs.action_delete")}
                          </button>
                        ) : null}
                      </div>
                    </td>
                  </tr>
                ))
              )}
            </tbody>
          </table>
        </div>
      </section>

      {isAdmin && editingQuery ? (
        <LogSavedQueryForm
          mode="edit" initial={editInitial} busy={savingQuery}
          onPatch={(payload) => void handlePatchQuery(payload)} onCancel={() => setEditingQuery(null)}
        />
      ) : null}
      {isAdmin && !editingQuery ? (
        <LogSavedQueryForm
          key={createQueryKey} mode="create" initial={EMPTY_SAVED_QUERY_FORM} busy={savingQuery}
          onCreate={(payload) => void handleCreateQuery(payload)}
        />
      ) : null}
      {isAdmin ? <LogBookmarkForm busy={savingBookmark} prefill={bookmarkPrefill} onSubmit={handleCreateBookmark} /> : null}

      <ConfirmModal
        open={pendingDelete !== null} title={confirmDialogProps.title} description={confirmDialogProps.description}
        confirmLabel={confirmDialogProps.confirmLabel} cancelLabel={t("logs.confirm_cancel")} busy={deleting}
        onConfirm={() => void handleConfirmDelete()} onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
