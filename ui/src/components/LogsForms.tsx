import React, { useEffect, useId, useRef, useState } from "react";
import { type TranslationKey, useI18n } from "../i18n";
import type {
  LogBookmarkCreateRequest, LogDetectBurstRequest, LogDetectBurstResponse, LogLevelFilter,
  LogLiveQueryRequest, LogSavedQueryCreateRequest, LogSavedQueryPatchRequest, LogSource,
} from "../logsApi";
import {
  EMPTY_BOOKMARK_FORM, LOG_LEVELS, LOG_SOURCES, type LogBookmarkFormState, type LogBurstFormState,
  type LogExplorerFilterState, type LogSavedQueryFormState, buildBookmarkCreatePayload,
  buildDetectBurstPayload, buildLiveQueryPayload, buildSavedQueryCreatePayload,
  buildSavedQueryPatchPayload, burstBadgeClass, logErrorClassKey, logLevelLabelKey,
  logSourceLabelKey, logTargetHintKey, logTargetPlaceholderKey,
} from "../logsHelpers";
import { cancelFormOnEscape, focusFormOnOpen } from "../viewHelpers";

interface FormInputProps extends React.InputHTMLAttributes<HTMLInputElement> {
  id: string;
  label: string;
  mono?: boolean;
  hint?: string;
}

function FormInput({ id, label, mono = false, hint, ...rest }: FormInputProps): React.ReactElement {
  const hintId = hint ? `${id}-hint` : undefined;
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>{label}</label>
      <input id={id} className={mono ? "syn-input syn-mono" : "syn-input"} aria-describedby={hintId} {...rest} />
      {hint ? <p id={hintId} className="syn-subtitle">{hint}</p> : null}
    </div>
  );
}

function SourceSelect({
  id, label, value, onChange,
}: { id: string; label: string; value: LogSource; onChange: (v: LogSource) => void }): React.ReactElement {
  const { t } = useI18n();
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>{label}</label>
      <select id={id} name="log_source" className="syn-input" value={value} onChange={(ev) => onChange(ev.target.value as LogSource)}>
        {LOG_SOURCES.map((src) => (
          <option key={src} value={src}>{t(logSourceLabelKey(src))} ({src})</option>
        ))}
      </select>
    </div>
  );
}

function LevelSelect({
  id, label, value, onChange,
}: { id: string; label: string; value: LogLevelFilter; onChange: (v: LogLevelFilter) => void }): React.ReactElement {
  const { t } = useI18n();
  return (
    <div className="syn-field">
      <label className="syn-label" htmlFor={id}>{label}</label>
      <select id={id} name="log_level" className="syn-input" value={value} onChange={(ev) => onChange(ev.target.value as LogLevelFilter)}>
        {LOG_LEVELS.map((lvl) => (
          <option key={lvl || "all"} value={lvl}>{t(logLevelLabelKey(lvl))}</option>
        ))}
      </select>
    </div>
  );
}

export interface LogExplorerFilterFormProps {
  filter: LogExplorerFilterState;
  onChange: (next: LogExplorerFilterState) => void;
  onReset: () => void;
  onRunQuery: (payload: LogLiveQueryRequest) => void;
  busy: boolean;
  moduleUnavailable: boolean;
}

export function LogExplorerFilterForm({
  filter, onChange, onReset, onRunQuery, busy, moduleUnavailable,
}: LogExplorerFilterFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const fid = (name: string): string => `${uid}-${name}`;

  function update<K extends keyof LogExplorerFilterState>(key: K, value: LogExplorerFilterState[K]): void {
    setValidationError(null);
    onChange({ ...filter, [key]: value, cursor: "" });
  }

  return (
    <form
      aria-labelledby="logs-explorer-heading"
      onSubmit={(ev) => {
        ev.preventDefault();
        const built = buildLiveQueryPayload(filter);
        if (!built.ok) {
          setValidationError(built.errorKey);
          return;
        }
        setValidationError(null);
        onRunQuery(built.payload);
      }}
    >
      <div className="syn-grid">
        <SourceSelect id={fid("source")} label={t("logs.filter_source")} value={filter.source} onChange={(v) => update("source", v)} />
        <FormInput
          id={fid("target")} name="log_target" label={t("logs.filter_target")} mono required spellCheck={false} autoComplete="off"
          placeholder={t(logTargetPlaceholderKey(filter.source))} hint={t(logTargetHintKey(filter.source))}
          value={filter.target} onChange={(ev) => update("target", ev.target.value)}
        />
        <LevelSelect id={fid("level")} label={t("logs.filter_level")} value={filter.level} onChange={(v) => update("level", v)} />
        <FormInput
          id={fid("contains")} name="log_contains" label={t("logs.filter_contains")} maxLength={256} autoComplete="off"
          placeholder={t("logs.filter_contains_placeholder")} value={filter.contains} onChange={(ev) => update("contains", ev.target.value)}
        />
        <FormInput
          id={fid("since")} name="log_since" label={t("logs.filter_since")} mono spellCheck={false} autoComplete="off"
          placeholder={t("logs.filter_since_placeholder")} value={filter.since} onChange={(ev) => update("since", ev.target.value)}
        />
        <FormInput
          id={fid("until")} name="log_until" label={t("logs.filter_until")} mono spellCheck={false} autoComplete="off"
          placeholder={t("logs.filter_until_placeholder")} value={filter.until} onChange={(ev) => update("until", ev.target.value)}
        />
        <FormInput
          id={fid("limit")} name="log_limit" label={t("logs.filter_limit")} type="number" min={1} max={500}
          value={filter.limit} onChange={(ev) => update("limit", ev.target.value)}
        />
      </div>

      {validationError ? <div className="syn-alert syn-alert-err" role="alert">{t(validationError)}</div> : null}

      <div className="syn-actions">
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy || moduleUnavailable}>
          {busy ? t("logs.query_running") : t("logs.query_submit")}
        </button>
        <button className="syn-btn" type="button" disabled={busy} onClick={() => { setValidationError(null); onReset(); }}>
          {t("logs.query_reset")}
        </button>
      </div>
    </form>
  );
}

export interface LogBurstCheckSubpanelProps {
  source: LogSource;
  target: string;
  form: LogBurstFormState;
  onChange: (next: LogBurstFormState) => void;
  onEvaluate: (payload: LogDetectBurstRequest) => void;
  result: LogDetectBurstResponse | null;
  busy: boolean;
  moduleUnavailable: boolean;
}

export function LogBurstCheckSubpanel({
  source, target, form, onChange, onEvaluate, result, busy, moduleUnavailable,
}: LogBurstCheckSubpanelProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const uid = useId();
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <div className="syn-widget-tile">
      <div>
        <h4 id={fid("burst-heading")} className="syn-widget-title">{t("logs.burst_title")}</h4>
        <p className="syn-subtitle">{t("logs.burst_subtitle")}</p>
      </div>
      <form
        aria-labelledby={fid("burst-heading")}
        onSubmit={(ev) => {
          ev.preventDefault();
          const built = buildDetectBurstPayload(source, target, form);
          if (!built.ok) {
            setValidationError(built.errorKey);
            return;
          }
          setValidationError(null);
          onEvaluate(built.payload);
        }}
      >
        <div className="syn-grid syn-align-end">
          <FormInput
            id={fid("window")} name="log_burst_window" label={t("logs.burst_window_label")} type="number" min={10} max={86400}
            value={form.windowSeconds} onChange={(ev) => { setValidationError(null); onChange({ ...form, windowSeconds: ev.target.value }); }}
          />
          <FormInput
            id={fid("threshold")} name="log_burst_threshold" label={t("logs.burst_threshold_label")} type="number" min={1} max={500}
            value={form.threshold} onChange={(ev) => { setValidationError(null); onChange({ ...form, threshold: ev.target.value }); }}
          />
          <div className="syn-actions">
            <button className="syn-btn" type="submit" disabled={busy || moduleUnavailable}>
              {busy ? t("logs.burst_evaluating") : t("logs.burst_submit")}
            </button>
          </div>
        </div>
        {validationError ? <div className="syn-alert syn-alert-err" role="alert">{t(validationError)}</div> : null}
      </form>

      {result ? (
        result.ok ? (
          <div className="syn-stack">
            <div className="syn-actions" role="status" aria-live="polite">
              <span className={`${burstBadgeClass(result.burst_detected)} syn-nowrap`}>
                {t(result.burst_detected ? "logs.burst_detected_badge" : "logs.burst_clear_badge", {
                  count: formatNumber(result.error_count),
                  threshold: formatNumber(result.threshold),
                })}
              </span>
              <span className="syn-badge syn-nowrap">
                {t("logs.burst_window_meta", { window: formatNumber(result.window_seconds) })}
              </span>
              {result.outbox_event_id ? (
                <span className="syn-badge syn-badge-warn syn-nowrap">
                  {t(result.outbox_deduplicated ? "logs.burst_outbox_dedup" : "logs.burst_outbox_published", {
                    id: String(result.outbox_event_id),
                  })}
                </span>
              ) : null}
            </div>
            {result.event?.sample_message ? (
              <div>
                <span className="syn-label">{t("logs.burst_sample_label")}</span>
                <div className="syn-mono syn-pre-wrap">{result.event.sample_message}</div>
              </div>
            ) : null}
          </div>
        ) : result.error_class !== "module_unavailable" ? (
          <div className="syn-alert syn-alert-err" role="status">{t(logErrorClassKey(result.error_class))}</div>
        ) : null
      ) : null}
    </div>
  );
}

export interface LogSavedQueryFormProps {
  mode: "create" | "edit";
  initial: LogSavedQueryFormState;
  busy: boolean;
  onCreate?: (payload: LogSavedQueryCreateRequest) => void;
  onPatch?: (payload: LogSavedQueryPatchRequest) => void;
  onCancel?: () => void;
}

export function LogSavedQueryForm({
  mode, initial, busy, onCreate, onPatch, onCancel,
}: LogSavedQueryFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<LogSavedQueryFormState>(initial);
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const regionRef = useRef<HTMLDivElement | null>(null);
  const focusedTarget = useRef<string | null>(null);
  const editTarget = mode === "edit" ? initial.id : null;

  useEffect(() => {
    const region = regionRef.current;
    focusedTarget.current = focusFormOnOpen(
      focusedTarget.current,
      editTarget,
      region
        ? {
            querySelector: (selector) => region.querySelector<HTMLElement>(selector),
            scrollIntoView: (options) => region.scrollIntoView(options),
          }
        : null,
      window.matchMedia("(prefers-reduced-motion: reduce)").matches
    );
  }, [editTarget]);

  useEffect(() => {
    setForm(initial);
    setValidationError(null);
  }, [initial]);

  function update<K extends keyof LogSavedQueryFormState>(key: K, value: LogSavedQueryFormState[K]): void {
    setValidationError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <div ref={regionRef} className="syn-card" role="region" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">
        {mode === "create" ? t("logs.query_form_create_title") : t("logs.query_form_edit_title", { id: form.id })}
      </h3>
      <form
        aria-labelledby={fid("heading")}
        onKeyDown={(event) =>
          cancelFormOnEscape(
            {
              key: event.key,
              defaultPrevented: event.defaultPrevented,
              isComposing: event.nativeEvent.isComposing,
              preventDefault: () => event.preventDefault(),
              stopPropagation: () => event.stopPropagation(),
            },
            busy,
            onCancel
          )
        }
        onSubmit={(ev) => {
          ev.preventDefault();
          if (mode === "create") {
            const built = buildSavedQueryCreatePayload(form);
            if (!built.ok) {
              setValidationError(built.errorKey);
              return;
            }
            onCreate?.(built.payload);
          } else {
            const built = buildSavedQueryPatchPayload(form);
            if (!built.ok) {
              setValidationError(built.errorKey);
              return;
            }
            onPatch?.(built.payload);
          }
        }}
      >
        <div className="syn-grid">
          {mode === "create" ? (
            <FormInput
              id={fid("id")} name="log_query_id" label={t("logs.query_form_id")} mono required
              pattern="[a-z0-9][a-z0-9\-]{1,47}" spellCheck={false} autoComplete="off"
              value={form.id} onChange={(ev) => update("id", ev.target.value)}
            />
          ) : null}
          <FormInput
            id={fid("name")} name="log_query_name" label={t("logs.query_form_name")} required maxLength={128}
            autoComplete="off" value={form.name} onChange={(ev) => update("name", ev.target.value)}
          />
          <SourceSelect id={fid("source")} label={t("logs.query_form_source")} value={form.source} onChange={(v) => update("source", v)} />
          <FormInput
            id={fid("target")} name="log_query_target" label={t("logs.query_form_target")} mono required spellCheck={false} autoComplete="off"
            placeholder={t(logTargetPlaceholderKey(form.source))} value={form.target} onChange={(ev) => update("target", ev.target.value)}
          />
          <LevelSelect id={fid("level")} label={t("logs.query_form_level")} value={form.level} onChange={(v) => update("level", v)} />
          <FormInput
            id={fid("contains")} name="log_query_contains" label={t("logs.query_form_contains")} maxLength={256} autoComplete="off"
            value={form.contains} onChange={(ev) => update("contains", ev.target.value)}
          />
          <FormInput
            id={fid("limit")} name="log_query_limit" label={t("logs.query_form_limit")} type="number" min={1} max={500}
            value={form.limitLines} onChange={(ev) => update("limitLines", ev.target.value)}
          />
        </div>

        {validationError ? <div className="syn-alert syn-alert-err" role="alert">{t(validationError)}</div> : null}

        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy ? t("logs.form_saving") : mode === "create" ? t("logs.query_form_submit_create") : t("logs.query_form_submit_save")}
          </button>
          {onCancel ? (
            <button className="syn-btn" type="button" disabled={busy} onClick={onCancel}>{t("logs.form_cancel")}</button>
          ) : null}
        </div>
      </form>
    </div>
  );
}

export interface LogBookmarkPrefillSignal {
  seq: number;
  state: LogBookmarkFormState;
}

export interface LogBookmarkFormProps {
  busy: boolean;
  prefill: LogBookmarkPrefillSignal | null;
  onSubmit: (payload: LogBookmarkCreateRequest) => Promise<boolean>;
}

export function LogBookmarkForm({ busy, prefill, onSubmit }: LogBookmarkFormProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [form, setForm] = useState<LogBookmarkFormState>(EMPTY_BOOKMARK_FORM);
  const [validationError, setValidationError] = useState<TranslationKey | null>(null);
  const [prefilledNote, setPrefilledNote] = useState<string | null>(null);
  const regionRef = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (!prefill || prefill.seq === 0) return;
    setValidationError(null);
    setForm((prev) => ({
      ...prev,
      source: prefill.state.source,
      target: prefill.state.target,
      anchorTs: prefill.state.anchorTs,
    }));
    setPrefilledNote(
      t("logs.bookmark_prefilled_notice", {
        ts: prefill.state.anchorTs,
        source: prefill.state.source,
        target: prefill.state.target,
      })
    );
    if (regionRef.current) {
      const reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
      regionRef.current.querySelector<HTMLElement>("input")?.focus({ preventScroll: true });
      regionRef.current.scrollIntoView({ block: "start", behavior: reduced ? "auto" : "smooth" });
    }
  }, [prefill, t]);

  function update<K extends keyof LogBookmarkFormState>(key: K, value: LogBookmarkFormState[K]): void {
    setValidationError(null);
    setForm((prev) => ({ ...prev, [key]: value }));
  }

  const fid = (name: string): string => `${uid}-${name}`;

  return (
    <section ref={regionRef} className="syn-card" aria-labelledby={fid("heading")}>
      <h3 id={fid("heading")} className="syn-title">{t("logs.bookmark_form_title")}</h3>
      {prefilledNote ? <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">{prefilledNote}</div> : null}
      <form
        aria-labelledby={fid("heading")}
        onSubmit={(ev) => {
          ev.preventDefault();
          const built = buildBookmarkCreatePayload(form);
          if (!built.ok) {
            setValidationError(built.errorKey);
            return;
          }
          void onSubmit(built.payload).then((ok) => {
            if (ok) {
              setForm(EMPTY_BOOKMARK_FORM);
              setPrefilledNote(null);
            }
          });
        }}
      >
        <div className="syn-grid">
          <FormInput
            id={fid("id")} name="log_bookmark_id" label={t("logs.bookmark_form_id")} mono required
            pattern="[a-z0-9][a-z0-9\-]{1,47}" spellCheck={false} autoComplete="off"
            value={form.id} onChange={(ev) => update("id", ev.target.value)}
          />
          <FormInput
            id={fid("name")} name="log_bookmark_name" label={t("logs.bookmark_form_name")} required maxLength={128}
            autoComplete="off" value={form.name} onChange={(ev) => update("name", ev.target.value)}
          />
          <SourceSelect id={fid("source")} label={t("logs.bookmark_form_source")} value={form.source} onChange={(v) => update("source", v)} />
          <FormInput
            id={fid("target")} name="log_bookmark_target" label={t("logs.bookmark_form_target")} mono required spellCheck={false} autoComplete="off"
            placeholder={t(logTargetPlaceholderKey(form.source))} value={form.target} onChange={(ev) => update("target", ev.target.value)}
          />
          <FormInput
            id={fid("anchor")} name="log_bookmark_anchor" label={t("logs.bookmark_form_anchor")} mono required spellCheck={false} autoComplete="off"
            placeholder={t("logs.bookmark_form_anchor_placeholder")} value={form.anchorTs} onChange={(ev) => update("anchorTs", ev.target.value)}
          />
          <FormInput
            id={fid("note")} name="log_bookmark_note" label={t("logs.bookmark_form_note")} maxLength={280} autoComplete="off"
            value={form.note} onChange={(ev) => update("note", ev.target.value)}
          />
        </div>

        {validationError ? <div className="syn-alert syn-alert-err" role="alert">{t(validationError)}</div> : null}

        <div className="syn-actions">
          <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
            {busy ? t("logs.form_saving") : t("logs.bookmark_form_submit")}
          </button>
        </div>
      </form>
    </section>
  );
}
