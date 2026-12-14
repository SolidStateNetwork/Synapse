import React, { useId, useState } from "react";
import type { StatusSourceKind, StatusState } from "../api";
import { type TranslationKey, useI18n } from "../i18n";
import { STATUS_STATES } from "../viewHelpers";

export function statusStateKey(state: string): TranslationKey {
  switch (state) {
    case "operational":
      return "status.state_operational";
    case "degraded":
      return "status.state_degraded";
    case "partial_outage":
      return "status.state_partial_outage";
    case "major_outage":
      return "status.state_major_outage";
    case "maintenance":
      return "status.state_maintenance";
    default:
      return "status.state_unknown";
  }
}

/** Submit handlers resolve to true on success so the form can reset itself. */
type SubmitFn = (body: Record<string, unknown>) => Promise<boolean>;

export function CreatePageForm({ busy, onSubmit }: { busy: boolean; onSubmit: SubmitFn }): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [slug, setSlug] = useState("");
  const [title, setTitle] = useState("");

  return (
    <div className="syn-card">
      <h3 id={`${uid}-heading`} className="syn-title">{t("status.create_page_title")}</h3>
      <form
        aria-labelledby={`${uid}-heading`}
        onSubmit={(e) => {
          e.preventDefault();
          void onSubmit({ slug: slug.trim(), title: title.trim() }).then((ok) => {
            if (ok) {
              setSlug("");
              setTitle("");
            }
          });
        }}
      >
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor={`${uid}-slug`}>
              {t("status.form_slug")}
            </label>
            <input
              id={`${uid}-slug`}
              className="syn-input syn-mono"
              required
              pattern="[a-z0-9][a-z0-9-]{1,47}"
              value={slug}
              onChange={(ev) => setSlug(ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={`${uid}-title`}>
              {t("status.form_page_title")}
            </label>
            <input
              id={`${uid}-title`}
              className="syn-input"
              required
              maxLength={80}
              value={title}
              onChange={(ev) => setTitle(ev.target.value)}
            />
          </div>
        </div>
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
          {busy ? t("status.submitting") : t("status.form_create_page")}
        </button>
      </form>
    </div>
  );
}

export function AddComponentForm({ busy, onSubmit }: { busy: boolean; onSubmit: SubmitFn }): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [name, setName] = useState("");
  const [sortOrder, setSortOrder] = useState("0");
  const [sourceKind, setSourceKind] = useState<StatusSourceKind>("manual");
  const [sourceRef, setSourceRef] = useState("");
  const [manualState, setManualState] = useState<StatusState>("unknown");

  return (
    <div className="syn-card">
      <h3 id={`${uid}-heading`} className="syn-title">{t("status.add_component_title")}</h3>
      <p className="syn-subtitle">{t("status.form_no_hosts")}</p>
      <form
        aria-labelledby={`${uid}-heading`}
        onSubmit={(e) => {
          e.preventDefault();
          const body: Record<string, unknown> = {
            name: name.trim(),
            sort_order: Number.parseInt(sortOrder, 10) || 0,
            source_kind: sourceKind,
          };
          if (sourceKind === "manual") {
            body.manual_state = manualState;
          } else {
            body.source_ref = sourceRef.trim();
          }
          void onSubmit(body).then((ok) => {
            if (ok) {
              setName("");
              setSourceRef("");
            }
          });
        }}
      >
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor={`${uid}-name`}>
              {t("status.form_component_name")}
            </label>
            <input
              id={`${uid}-name`}
              className="syn-input"
              required
              maxLength={80}
              value={name}
              onChange={(ev) => setName(ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={`${uid}-sort`}>
              {t("status.form_sort")}
            </label>
            <input
              id={`${uid}-sort`}
              className="syn-input"
              type="number"
              value={sortOrder}
              onChange={(ev) => setSortOrder(ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={`${uid}-kind`}>
              {t("status.form_source_kind")}
            </label>
            <select
              id={`${uid}-kind`}
              className="syn-input"
              value={sourceKind}
              onChange={(ev) => setSourceKind(ev.target.value as StatusSourceKind)}
            >
              <option value="manual">{t("status.source_manual")}</option>
              <option value="widget">{t("status.source_widget")}</option>
              <option value="health">{t("status.source_health")}</option>
            </select>
          </div>
          {sourceKind === "manual" ? (
            <div className="syn-field">
              <label className="syn-label" htmlFor={`${uid}-state`}>
                {t("status.form_manual_state")}
              </label>
              <select
                id={`${uid}-state`}
                className="syn-input"
                value={manualState}
                onChange={(ev) => setManualState(ev.target.value as StatusState)}
              >
                {STATUS_STATES.map((s) => (
                  <option key={s} value={s}>
                    {t(statusStateKey(s))}
                  </option>
                ))}
              </select>
            </div>
          ) : (
            <div className="syn-field">
              <label className="syn-label" htmlFor={`${uid}-ref`}>
                {t("status.form_source_ref")}
              </label>
              <input
                id={`${uid}-ref`}
                className="syn-input syn-mono"
                required={sourceKind === "widget"}
                maxLength={64}
                value={sourceRef}
                onChange={(ev) => setSourceRef(ev.target.value)}
              />
            </div>
          )}
        </div>
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
          {busy ? t("status.submitting") : t("status.form_add_component")}
        </button>
      </form>
    </div>
  );
}

export function OpenIncidentForm({ busy, onSubmit }: { busy: boolean; onSubmit: SubmitFn }): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [severity, setSeverity] = useState<"minor" | "major" | "maintenance">("minor");

  return (
    <div className="syn-card">
      <h3 id={`${uid}-heading`} className="syn-title">{t("status.open_incident_title")}</h3>
      <p className="syn-subtitle">{t("status.form_no_hosts")}</p>
      <form
        aria-labelledby={`${uid}-heading`}
        onSubmit={(e) => {
          e.preventDefault();
          void onSubmit({ title: title.trim(), body: body.trim(), severity }).then((ok) => {
            if (ok) {
              setTitle("");
              setBody("");
            }
          });
        }}
      >
        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor={`${uid}-title`}>
              {t("status.form_incident_title")}
            </label>
            <input
              id={`${uid}-title`}
              className="syn-input"
              required
              maxLength={80}
              value={title}
              onChange={(ev) => setTitle(ev.target.value)}
            />
          </div>
          <div className="syn-field">
            <label className="syn-label" htmlFor={`${uid}-severity`}>
              {t("status.form_severity")}
            </label>
            <select
              id={`${uid}-severity`}
              className="syn-input"
              value={severity}
              onChange={(ev) => setSeverity(ev.target.value as "minor" | "major" | "maintenance")}
            >
              <option value="minor">{t("status.severity_minor")}</option>
              <option value="major">{t("status.severity_major")}</option>
              <option value="maintenance">{t("status.severity_maintenance")}</option>
            </select>
          </div>
        </div>
        <div className="syn-field">
          <label className="syn-label" htmlFor={`${uid}-body`}>
            {t("status.form_incident_body")}
          </label>
          <textarea
            id={`${uid}-body`}
            className="syn-input syn-textarea"
            maxLength={2000}
            rows={3}
            value={body}
            onChange={(ev) => setBody(ev.target.value)}
          />
        </div>
        <button className="syn-btn syn-btn-primary" type="submit" disabled={busy}>
          {busy ? t("status.submitting") : t("status.form_open_incident")}
        </button>
      </form>
    </div>
  );
}
