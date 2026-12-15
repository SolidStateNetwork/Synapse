import React, { useCallback, useEffect, useState } from "react";
import {
  type StatusComponent,
  type StatusIncident,
  type StatusPage,
  type StatusPageDetailResponse,
  type StatusSnapshot,
  type StatusState,
  badgeClassForState,
  isModuleNotRunningError,
  requestApiV2,
} from "../api";
import { type TranslationKey, useI18n } from "../i18n";
import { STATUS_STATES } from "../viewHelpers";
import { StatusUptime } from "./StatusUptime";
import { ConfirmModal } from "./ConfirmModal";
import { AddComponentForm, CreatePageForm, OpenIncidentForm, statusStateKey } from "./StatusForms";

export interface StatusPanelProps {
  pages: StatusPage[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

type PendingDelete = { kind: "page"; slug: string; label: string } | { kind: "component"; id: string; label: string };

function sourceKey(kind: StatusComponent["source_kind"]): TranslationKey {
  if (kind === "widget") return "status.source_widget";
  if (kind === "health") return "status.source_health";
  return "status.source_manual";
}

function severityKey(sev: StatusIncident["severity"]): TranslationKey {
  if (sev === "major") return "status.severity_major";
  if (sev === "maintenance") return "status.severity_maintenance";
  return "status.severity_minor";
}

export function StatusPanel({
  pages,
  moduleAvailable,
  isAdmin,
  csrfToken,
  onReload,
  onError,
}: StatusPanelProps): React.ReactElement {
  const { t, formatNumber, formatDateTime } = useI18n();
  const [selected, setSelected] = useState<string>(pages[0]?.slug ?? "");
  const [detail, setDetail] = useState<StatusPageDetailResponse | null>(null);
  const [snapshot, setSnapshot] = useState<StatusSnapshot | null>(null);
  const [snapLoading, setSnapLoading] = useState(false);
  const [moduleDown, setModuleDown] = useState(false);
  const [busy, setBusy] = useState(false);
  const [pending, setPending] = useState<PendingDelete | null>(null);

  useEffect(() => {
    if (!pages.some((p) => p.slug === selected)) {
      setSelected(pages[0]?.slug ?? "");
    }
  }, [pages, selected]);

  const loadDetail = useCallback(
    async (slug: string) => {
      setSnapshot(null);
      if (!slug) {
        setDetail(null);
        return;
      }
      try {
        setDetail(await requestApiV2<StatusPageDetailResponse>(`/status/pages/${encodeURIComponent(slug)}`));
      } catch (err) {
        setDetail(null);
        onError(err);
      }
    },
    [onError]
  );

  useEffect(() => {
    void loadDetail(selected);
  }, [selected, loadDetail]);

  async function mutate(method: "POST" | "PATCH" | "DELETE", path: string, body?: Record<string, unknown>): Promise<boolean> {
    setBusy(true);
    onError(null);
    try {
      await requestApiV2(path, { method, csrfToken, body });
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setBusy(false);
    }
  }

  const pagePath = `/status/pages/${encodeURIComponent(selected)}`;

  async function afterPageChange(): Promise<void> {
    await onReload();
    await loadDetail(selected);
  }

  async function handleSnapshot(): Promise<void> {
    setSnapLoading(true);
    onError(null);
    try {
      const res = await requestApiV2<{ ok: boolean; snapshot: StatusSnapshot }>(`${pagePath}/snapshot`);
      setModuleDown(false);
      setSnapshot(res.snapshot);
    } catch (err) {
      if (isModuleNotRunningError(err)) {
        setModuleDown(true);
      } else {
        onError(err);
      }
    } finally {
      setSnapLoading(false);
    }
  }

  async function handleConfirmDelete(): Promise<void> {
    if (!pending) return;
    const target = pending;
    const ok =
      target.kind === "page"
        ? await mutate("DELETE", `/status/pages/${encodeURIComponent(target.slug)}`)
        : await mutate("DELETE", `${pagePath}/components/${encodeURIComponent(target.id)}`);
    setPending(null);
    if (ok && target.kind === "page") {
      await onReload();
    } else if (ok) {
      await afterPageChange();
    }
  }

  const components = detail?.components ?? [];
  const incidents = detail?.incidents ?? [];

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="status-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="status-heading" className="syn-title">
              {t("status.title")}
            </h2>
            <p className="syn-subtitle">{t("status.subtitle")}</p>
          </div>
          <span className="syn-badge">{t("status.count_badge", { count: formatNumber(pages.length) })}</span>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">
          {t("status.shadow_banner")}
        </div>
        {moduleDown || !moduleAvailable ? (
          <div className="syn-alert" role="status">
            {t("status.module_unavailable")}
          </div>
        ) : null}
        {!isAdmin ? <p className="syn-subtitle">{t("status.read_only_hint")}</p> : null}
        {pages.length === 0 ? (
          <p className="syn-subtitle">{t("status.empty")}</p>
        ) : (
          <div className="syn-actions syn-align-end">
            <div className="syn-field">
              <label className="syn-label" htmlFor="status-page-select">
                {t("status.select_label")}
              </label>
              <select
                id="status-page-select"
                className="syn-input"
                value={selected}
                onChange={(ev) => setSelected(ev.target.value)}
              >
                {pages.map((p) => (
                  <option key={p.id} value={p.slug}>
                    {p.title} ({p.slug})
                  </option>
                ))}
              </select>
            </div>
            {isAdmin && detail ? (
              <button
                className="syn-btn syn-btn-sm"
                type="button"
                onClick={() => setPending({ kind: "page", slug: selected, label: detail.page.title })}
              >
                {t("status.delete_page")}
              </button>
            ) : null}
          </div>
        )}
      </section>

      {detail ? (
        <section className="syn-card" aria-labelledby="status-components-heading">
          <h3 id="status-components-heading" className="syn-title">
            {t("status.components_title")}
          </h3>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="status-components-heading">
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("status.col_name")}</th>
                  <th scope="col">{t("status.col_source")}</th>
                  <th scope="col">{t("status.col_state")}</th>
                  {isAdmin ? <th scope="col">{t("status.col_actions")}</th> : null}
                </tr>
              </thead>
              <tbody>
                {components.length === 0 ? (
                  <tr>
                    <td colSpan={isAdmin ? 4 : 3}>{t("status.components_empty")}</td>
                  </tr>
                ) : (
                  components.map((c) => (
                    <tr key={c.id}>
                      <td data-label={t("status.col_name")}>
                        <strong>{c.name}</strong>
                      </td>
                      <td data-label={t("status.col_source")}>
                        {t(sourceKey(c.source_kind))}
                        {isAdmin && c.source_ref ? <span className="syn-mono syn-ref"> · {c.source_ref}</span> : null}
                      </td>
                      <td data-label={t("status.col_state")}>
                        <span className={badgeClassForState(c.state)}>{t(statusStateKey(c.state))}</span>
                      </td>
                      {isAdmin ? (
                        <td data-label={t("status.col_actions")}>
                          <div className="syn-actions">
                            {c.source_kind === "manual" ? (
                              <select
                                className="syn-input syn-input-sm"
                                aria-label={t("status.manual_state_label", { name: c.name })}
                                value={c.manual_state}
                                disabled={busy}
                                onChange={(ev) =>
                                  void mutate("PATCH", `${pagePath}/components/${encodeURIComponent(c.id)}`, {
                                    manual_state: ev.target.value as StatusState,
                                  }).then((ok) => (ok ? loadDetail(selected) : undefined))
                                }
                              >
                                {STATUS_STATES.map((s) => (
                                  <option key={s} value={s}>
                                    {t(statusStateKey(s))}
                                  </option>
                                ))}
                              </select>
                            ) : null}
                            <button
                              className="syn-btn syn-btn-sm"
                              type="button"
                              onClick={() => setPending({ kind: "component", id: c.id, label: c.name })}
                            >
                              {t("status.action_delete")}
                            </button>
                          </div>
                        </td>
                      ) : null}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}

      {detail ? (
        <section className="syn-card" aria-labelledby="status-incidents-heading">
          <h3 id="status-incidents-heading" className="syn-title">
            {t("status.incidents_title")}
          </h3>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="status-incidents-heading">
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("status.col_title")}</th>
                  <th scope="col">{t("status.col_severity")}</th>
                  <th scope="col">{t("status.col_state")}</th>
                  <th scope="col">{t("status.col_started")}</th>
                  {isAdmin ? <th scope="col">{t("status.col_actions")}</th> : null}
                </tr>
              </thead>
              <tbody>
                {incidents.length === 0 ? (
                  <tr>
                    <td colSpan={isAdmin ? 5 : 4}>{t("status.incidents_empty")}</td>
                  </tr>
                ) : (
                  incidents.map((inc) => (
                    <tr key={inc.id}>
                      <td data-label={t("status.col_title")}>
                        <strong>{inc.title}</strong>
                        {inc.body ? <p className="syn-subtitle">{inc.body}</p> : null}
                      </td>
                      <td data-label={t("status.col_severity")}>{t(severityKey(inc.severity))}</td>
                      <td data-label={t("status.col_state")}>
                        <span className={inc.state === "open" ? "syn-badge syn-badge-warn" : "syn-badge syn-badge-ok"}>
                          {inc.state === "open" ? t("status.incident_open") : t("status.incident_resolved")}
                        </span>
                      </td>
                      <td className="syn-mono syn-nowrap" data-label={t("status.col_started")}>
                        {formatDateTime(inc.started_at)}
                      </td>
                      {isAdmin ? (
                        <td data-label={t("status.col_actions")}>
                          <button
                            className="syn-btn syn-btn-sm"
                            type="button"
                            disabled={busy}
                            onClick={() =>
                              void mutate("PATCH", `${pagePath}/incidents/${encodeURIComponent(inc.id)}`, {
                                state: inc.state === "open" ? "resolved" : "open",
                              }).then((ok) => (ok ? loadDetail(selected) : undefined))
                            }
                          >
                            {inc.state === "open" ? t("status.action_resolve") : t("status.action_reopen")}
                          </button>
                        </td>
                      ) : null}
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}

      {detail ? (
        <section className="syn-card" aria-labelledby="status-snapshot-heading">
          <div className="syn-section-head">
            <div>
              <h3 id="status-snapshot-heading" className="syn-title">
                {t("status.snapshot_title")}
              </h3>
              <p className="syn-subtitle">{t("status.snapshot_hint")}</p>
            </div>
            <button className="syn-btn syn-btn-sm" type="button" disabled={snapLoading} onClick={() => void handleSnapshot()}>
              {snapLoading ? t("status.snapshot_loading") : t("status.snapshot_button")}
            </button>
          </div>
          {snapshot ? (
            <div className="syn-stack syn-snapshot" aria-live="polite">
              <p>
                <span className={badgeClassForState(snapshot.overall)}>
                  {t("status.snapshot_overall", { state: t(statusStateKey(snapshot.overall)) })}
                </span>
              </p>
              {snapshot.components.length === 0 ? (
                <p className="syn-subtitle">{t("status.components_empty")}</p>
              ) : (
                <ul className="syn-plain-list">
                  {snapshot.components.map((c) => (
                    <li key={c.id}>
                      {c.name}: <span className={badgeClassForState(c.state)}>{t(statusStateKey(c.state))}</span>
                      <StatusUptime component={c} />
                    </li>
                  ))}
                </ul>
              )}
              <p className="syn-subtitle syn-mono">{t("status.snapshot_hash", { hash: snapshot.content_hash })}</p>
              <p className="syn-subtitle">{t("status.snapshot_generated", { time: formatDateTime(snapshot.generated_at) })}</p>
            </div>
          ) : null}
        </section>
      ) : null}

      {isAdmin ? (
        <CreatePageForm
          busy={busy}
          onSubmit={async (body) => {
            const ok = await mutate("POST", "/status/pages", body);
            if (ok) {
              await onReload();
              setSelected(String(body.slug));
            }
            return ok;
          }}
        />
      ) : null}
      {isAdmin && detail ? (
        <AddComponentForm
          busy={busy}
          onSubmit={async (body) => {
            const ok = await mutate("POST", `${pagePath}/components`, body);
            if (ok) await afterPageChange();
            return ok;
          }}
        />
      ) : null}
      {isAdmin && detail ? (
        <OpenIncidentForm
          busy={busy}
          onSubmit={async (body) => {
            const ok = await mutate("POST", `${pagePath}/incidents`, body);
            if (ok) await loadDetail(selected);
            return ok;
          }}
        />
      ) : null}

      <ConfirmModal
        open={pending !== null}
        title={pending?.kind === "page" ? t("status.confirm_delete_page_title") : t("status.confirm_delete_component_title")}
        description={
          pending?.kind === "page"
            ? t("status.confirm_delete_page_body", { title: pending.label })
            : t("status.confirm_delete_component_body", { name: pending?.label ?? "" })
        }
        confirmLabel={t("status.confirm_accept")}
        cancelLabel={t("status.confirm_cancel")}
        busy={busy}
        onConfirm={() => void handleConfirmDelete()}
        onCancel={() => setPending(null)}
      />
    </div>
  );
}
