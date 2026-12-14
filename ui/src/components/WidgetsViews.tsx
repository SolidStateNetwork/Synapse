import React, { useEffect, useMemo, useRef, useState } from "react";
import {
  type WidgetItem,
  type WidgetState,
  badgeClassForState,
  isModuleNotRunningError,
  requestApiV2,
} from "../api";
import { type TranslationKey, useI18n } from "../i18n";
import {
  EMPTY_WIDGET_FORM,
  type WidgetFormState,
  buildWidgetPayload,
  groupWidgetsByCategory,
  restoreFormFocus,
  widgetLinkProps,
  widgetToForm,
} from "../viewHelpers";
import { ConfirmModal } from "./ConfirmModal";
import { WidgetForm } from "./WidgetForm";

export interface WidgetsPanelProps {
  items: WidgetItem[];
  moduleAvailable: boolean;
  isAdmin: boolean;
  csrfToken: string;
  onItemsChanged: (items: WidgetItem[]) => void;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

function widgetStateKey(state: WidgetState | undefined): TranslationKey {
  switch (state) {
    case "online":
      return "widgets.state_online";
    case "offline":
      return "widgets.state_offline";
    case "degraded":
      return "widgets.state_degraded";
    default:
      return "widgets.state_unknown";
  }
}

function authHintKey(hint: WidgetItem["auth_hint"]): TranslationKey | null {
  switch (hint) {
    case "vpn":
      return "widgets.auth_vpn";
    case "sso":
      return "widgets.auth_sso";
    case "login":
      return "widgets.auth_login";
    default:
      return null;
  }
}

export function WidgetsPanel({
  items,
  moduleAvailable,
  isAdmin,
  csrfToken,
  onItemsChanged,
  onReload,
  onError,
}: WidgetsPanelProps): React.ReactElement {
  const { t, formatNumber, formatDateTime } = useI18n();
  const [refreshing, setRefreshing] = useState(false);
  const [moduleDown, setModuleDown] = useState(false);
  const [saving, setSaving] = useState(false);
  const [createKey, setCreateKey] = useState(0);
  const [editing, setEditing] = useState<WidgetItem | null>(null);
  const [pendingDelete, setPendingDelete] = useState<WidgetItem | null>(null);
  const editOpener = useRef<HTMLButtonElement | null>(null);
  const editingId = editing?.id ?? null;

  useEffect(() => {
    if (editingId === null && editOpener.current) {
      restoreFormFocus(editOpener.current);
      editOpener.current = null;
    }
  }, [editingId]);

  const groups = useMemo(() => groupWidgetsByCategory(items), [items]);
  const editInitial = useMemo(() => (editing ? widgetToForm(editing) : EMPTY_WIDGET_FORM), [editing]);
  const showModuleHint = moduleDown || !moduleAvailable;

  async function handleRefresh(): Promise<void> {
    setRefreshing(true);
    onError(null);
    try {
      const res = await requestApiV2<{ ok: boolean; items: WidgetItem[] }>("/widgets/refresh", {
        method: "POST",
        csrfToken,
      });
      setModuleDown(false);
      onItemsChanged(res.items || []);
    } catch (err) {
      if (isModuleNotRunningError(err)) {
        setModuleDown(true);
      } else {
        onError(err);
      }
    } finally {
      setRefreshing(false);
    }
  }

  async function handleSave(form: WidgetFormState, existing: WidgetItem | null): Promise<void> {
    setSaving(true);
    onError(null);
    try {
      if (existing) {
        await requestApiV2(`/widgets/${encodeURIComponent(existing.id)}`, {
          method: "PATCH",
          csrfToken,
          body: buildWidgetPayload(form, false),
        });
        setEditing(null);
      } else {
        await requestApiV2("/widgets", { method: "POST", csrfToken, body: buildWidgetPayload(form, true) });
        setCreateKey((k) => k + 1);
      }
      await onReload();
    } catch (err) {
      onError(err);
    } finally {
      setSaving(false);
    }
  }

  async function handleConfirmDelete(): Promise<void> {
    if (!pendingDelete) return;
    setSaving(true);
    onError(null);
    try {
      await requestApiV2(`/widgets/${encodeURIComponent(pendingDelete.id)}`, { method: "DELETE", csrfToken });
      setPendingDelete(null);
      await onReload();
    } catch (err) {
      setPendingDelete(null);
      onError(err);
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="widgets-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="widgets-heading" className="syn-title">
              {t("widgets.title")}
            </h2>
            <p className="syn-subtitle">{t("widgets.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge">{t("widgets.count_badge", { count: formatNumber(items.length) })}</span>
            <button
              className="syn-btn syn-btn-sm"
              type="button"
              disabled={refreshing}
              onClick={() => void handleRefresh()}
            >
              {refreshing ? t("widgets.refreshing") : t("widgets.refresh_button")}
            </button>
          </div>
        </div>
        {showModuleHint ? (
          <div className="syn-alert syn-alert-warn" role="status">
            {t("widgets.module_unavailable")}
          </div>
        ) : null}
        {!isAdmin ? <p className="syn-subtitle">{t("widgets.read_only_hint")}</p> : null}
        {items.length === 0 ? <p className="syn-subtitle">{t("widgets.empty")}</p> : null}
      </section>

      {groups.map((group) => (
        <section key={group.category || "-"} className="syn-card" aria-label={group.category || t("widgets.uncategorized")}>
          <h3 className="syn-title">{group.category || t("widgets.uncategorized")}</h3>
          <ul className="syn-widget-grid">
            {group.items.map((item) => {
              const link = widgetLinkProps(item.open_mode);
              const authKey = authHintKey(item.auth_hint);
              const st = item.status;
              return (
                <li key={item.id} className="syn-widget-tile">
                  <div className="syn-widget-head">
                    <h4 className="syn-widget-title">{item.title}</h4>
                    <span className={badgeClassForState(st.state)}>{t(widgetStateKey(st.state))}</span>
                  </div>
                  <a className="syn-btn syn-btn-sm syn-widget-link" href={item.url} target={link.target} rel={link.rel}>
                    {t("widgets.open_link", { title: item.title })}
                    {link.target ? <span className="syn-visually-hidden"> {t("widgets.opens_new_tab")}</span> : null}
                  </a>
                  <div className="syn-widget-meta">
                    {item.status_check.kind === "none" ? (
                      <span>{t("widgets.no_check")}</span>
                    ) : (
                      <>
                        <span>
                          {st.checked_at
                            ? t("widgets.last_checked", { time: formatDateTime(st.checked_at) })
                            : t("widgets.never_checked")}
                        </span>
                        {st.checked_at ? <span>{t("widgets.latency", { ms: formatNumber(st.latency_ms) })}</span> : null}
                        {st.error_class ? <span>{t("widgets.reason", { reason: st.error_class })}</span> : null}
                        {st.last_known_state ? (
                          <span>{t("widgets.last_known", { state: t(widgetStateKey(st.last_known_state)) })}</span>
                        ) : null}
                      </>
                    )}
                    {authKey ? <span className="syn-badge">{t(authKey)}</span> : null}
                  </div>
                  {isAdmin ? (
                    <div className="syn-actions">
                      <button
                        className="syn-btn syn-btn-sm"
                        type="button"
                        onClick={(event) => {
                          editOpener.current = event.currentTarget;
                          setEditing(item);
                        }}
                      >
                        {t("widgets.action_edit")}
                      </button>
                      <button className="syn-btn syn-btn-sm" type="button" onClick={() => setPendingDelete(item)}>
                        {t("widgets.action_delete")}
                      </button>
                    </div>
                  ) : null}
                </li>
              );
            })}
          </ul>
        </section>
      ))}

      {isAdmin && editing ? (
        <WidgetForm
          mode="edit"
          initial={editInitial}
          busy={saving}
          onSubmit={(form) => void handleSave(form, editing)}
          onCancel={() => setEditing(null)}
        />
      ) : null}
      {isAdmin && !editing ? (
        <WidgetForm
          key={createKey}
          mode="create"
          initial={EMPTY_WIDGET_FORM}
          busy={saving}
          onSubmit={(form) => void handleSave(form, null)}
        />
      ) : null}

      <ConfirmModal
        open={pendingDelete !== null}
        title={t("widgets.confirm_delete_title")}
        description={t("widgets.confirm_delete_body", { title: pendingDelete?.title ?? "" })}
        confirmLabel={t("widgets.confirm_delete_accept")}
        cancelLabel={t("widgets.confirm_cancel")}
        busy={saving}
        onConfirm={() => void handleConfirmDelete()}
        onCancel={() => setPendingDelete(null)}
      />
    </div>
  );
}
