import React, { useState } from "react";
import {
  type AutonomyTierID,
  type IssuedTokenResponse,
  type ProjectRecord,
  requestApiV2,
} from "../api";
import { useI18n } from "../i18n";
import { ConfirmModal } from "./ConfirmModal";

export interface ProjectsPanelProps {
  projects: ProjectRecord[];
  isAdmin: boolean;
  csrfToken: string;
  onRefresh: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function ProjectsPanel({
  projects,
  isAdmin,
  csrfToken,
  onRefresh,
  onError,
}: ProjectsPanelProps): React.ReactElement {
  const { t, formatNumber, formatDateTime } = useI18n();
  const [newId, setNewId] = useState("");
  const [newName, setNewName] = useState("");
  const [newDesc, setNewDesc] = useState("");
  const [creating, setCreating] = useState(false);

  const [editingId, setEditingId] = useState<string | null>(null);
  const [editName, setEditName] = useState("");
  const [editDesc, setEditDesc] = useState("");
  const [savingEdit, setSavingEdit] = useState(false);

  async function handleCreate(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    setCreating(true);
    onError(null);
    try {
      await requestApiV2<{ ok: boolean; project: ProjectRecord }>("/projects", {
        method: "POST",
        csrfToken,
        body: {
          id: newId.trim(),
          name: newName.trim(),
          description: newDesc.trim(),
        },
      });
      setNewId("");
      setNewName("");
      setNewDesc("");
      await onRefresh();
    } catch (err) {
      onError(err);
    } finally {
      setCreating(false);
    }
  }

  function startEdit(p: ProjectRecord): void {
    setEditingId(p.id);
    setEditName(p.name);
    setEditDesc(p.description);
  }

  async function handleSaveEdit(id: string): Promise<void> {
    setSavingEdit(true);
    onError(null);
    try {
      await requestApiV2<{ ok: boolean; project: ProjectRecord }>(`/projects/${encodeURIComponent(id)}`, {
        method: "PATCH",
        csrfToken,
        body: {
          name: editName.trim(),
          description: editDesc.trim(),
        },
      });
      setEditingId(null);
      await onRefresh();
    } catch (err) {
      onError(err);
    } finally {
      setSavingEdit(false);
    }
  }

  const createSubtitle = t("projects.create_subtitle");
  const slugPatternToken = "([a-z0-9][a-z0-9-]{2,63}).";
  const subtitleParts = createSubtitle.split(slugPatternToken);

  return (
    <div className="syn-stack">
      <div className="syn-card">
        <div className="syn-section-head">
          <div>
            <h2 id="projects-heading" className="syn-title">{t("projects.title")}</h2>
            <p className="syn-subtitle">{t("projects.subtitle")}</p>
          </div>
          <span className="syn-badge">
            {t("projects.count_badge", { count: formatNumber(projects.length) })}
          </span>
        </div>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-labelledby="projects-heading">
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("projects.col_id")}</th>
                <th scope="col">{t("projects.col_name")}</th>
                <th scope="col">{t("projects.col_description")}</th>
                <th scope="col">{t("projects.col_source")}</th>
                <th scope="col">{t("projects.col_updated")}</th>
                {isAdmin ? <th scope="col">{t("projects.col_actions")}</th> : null}
              </tr>
            </thead>
            <tbody>
              {projects.length === 0 ? (
                <tr>
                  <td colSpan={isAdmin ? 6 : 5}>{t("projects.empty")}</td>
                </tr>
              ) : (
                projects.map((p) => {
                  const isEditing = editingId === p.id;
                  return (
                    <tr key={p.id}>
                      <td className="syn-mono syn-ref syn-project-id" data-label={t("projects.col_id")}>
                        {p.id}
                      </td>
                      <td data-label={t("projects.col_name")}>
                        {isEditing ? (
                          <input
                            className="syn-input syn-table-input"
                            size={12}
                            aria-label={t("projects.edit_name_label", { id: p.id })}
                            value={editName}
                            onChange={(ev) => setEditName(ev.target.value)}
                          />
                        ) : (
                          <strong>{p.name}</strong>
                        )}
                      </td>
                      <td data-label={t("projects.col_description")}>
                        {isEditing ? (
                          <input
                            className="syn-input syn-table-input"
                            size={20}
                            aria-label={t("projects.edit_desc_label", { id: p.id })}
                            value={editDesc}
                            onChange={(ev) => setEditDesc(ev.target.value)}
                          />
                        ) : (
                          p.description || "—"
                        )}
                      </td>
                      <td data-label={t("projects.col_source")}>
                        <span className={p.source === "native" ? "syn-badge syn-badge-ok" : "syn-badge"}>
                          {p.source === "native"
                            ? t("projects.source_native")
                            : t("projects.source_legacy")}
                        </span>
                      </td>
                      <td className="syn-mono syn-nowrap" data-label={t("projects.col_updated")}>
                        {formatDateTime(p.updated_at)}
                      </td>
                      {isAdmin ? (
                        <td data-label={t("projects.col_actions")}>
                          {isEditing ? (
                            <div className="syn-actions">
                              <button
                                className="syn-btn syn-btn-primary syn-btn-sm"
                                type="button"
                                disabled={savingEdit}
                                onClick={() => void handleSaveEdit(p.id)}
                              >
                                {t("projects.action_save")}
                              </button>
                              <button
                                className="syn-btn syn-btn-sm"
                                type="button"
                                disabled={savingEdit}
                                onClick={() => setEditingId(null)}
                              >
                                {t("projects.action_cancel")}
                              </button>
                            </div>
                          ) : (
                            <button
                              className="syn-btn syn-btn-sm"
                              type="button"
                              onClick={() => startEdit(p)}
                            >
                              {t("projects.action_rename")}
                            </button>
                          )}
                        </td>
                      ) : null}
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      {isAdmin ? (
        <div className="syn-card">
          <h3 className="syn-title">{t("projects.create_title")}</h3>
          <p className="syn-subtitle">
            {subtitleParts.length === 2 ? (
              <>
                {subtitleParts[0]}
                <span className="syn-nowrap">{slugPatternToken}</span>
                {subtitleParts[1]}
              </>
            ) : (
              createSubtitle
            )}
          </p>
          <form onSubmit={(e) => void handleCreate(e)}>
            <div className="syn-grid">
              <div className="syn-field">
                <label className="syn-label" htmlFor="proj-new-id">
                  {t("projects.id_label")}
                </label>
                <input
                  id="proj-new-id"
                  className="syn-input syn-mono"
                  required
                  pattern="[a-z0-9][a-z0-9-]{2,63}"
                  placeholder={t("projects.id_placeholder")}
                  value={newId}
                  onChange={(ev) => setNewId(ev.target.value)}
                />
              </div>
              <div className="syn-field">
                <label className="syn-label" htmlFor="proj-new-name">
                  {t("projects.name_label")}
                </label>
                <input
                  id="proj-new-name"
                  className="syn-input"
                  required
                  placeholder={t("projects.name_placeholder")}
                  value={newName}
                  onChange={(ev) => setNewName(ev.target.value)}
                />
              </div>
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor="proj-new-desc">
                {t("projects.desc_label")}
              </label>
              <input
                id="proj-new-desc"
                className="syn-input"
                placeholder={t("projects.desc_placeholder")}
                value={newDesc}
                onChange={(ev) => setNewDesc(ev.target.value)}
              />
            </div>
            <button
              className="syn-btn syn-btn-primary"
              type="submit"
              disabled={creating}
            >
              {creating ? t("projects.create_submitting") : t("projects.create_submit")}
            </button>
          </form>
        </div>
      ) : null}
    </div>
  );
}

export interface ConnectServerPanelProps {
  projects: ProjectRecord[];
  csrfToken: string;
  onError: (err: unknown) => void;
}

export function ConnectServerPanel({
  projects,
  csrfToken,
  onError,
}: ConnectServerPanelProps): React.ReactElement {
  const { t, formatDateTime } = useI18n();
  const [projectId, setProjectId] = useState<string>(projects[0]?.id || "default");
  const [tier, setTier] = useState<AutonomyTierID>("TIER_2_WORKSPACE_JAIL");
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [issuing, setIssuing] = useState(false);
  const [issued, setIssued] = useState<IssuedTokenResponse | null>(null);
  const [copied, setCopied] = useState(false);

  async function handleConfirmIssue(): Promise<void> {
    setIssuing(true);
    onError(null);
    setCopied(false);
    try {
      const res = await requestApiV2<IssuedTokenResponse>("/tokens", {
        method: "POST",
        csrfToken,
        body: {
          project_id: projectId.trim() || "default",
          tier,
        },
      });
      setIssued(res);
      setConfirmOpen(false);
    } catch (err) {
      setConfirmOpen(false);
      onError(err);
    } finally {
      setIssuing(false);
    }
  }

  async function handleCopy(): Promise<void> {
    if (!issued?.token) return;
    try {
      await navigator.clipboard.writeText(issued.token);
      setCopied(true);
    } catch {
      setCopied(false);
    }
  }

  return (
    <div className="syn-stack">
      <div className="syn-card">
        <h2 className="syn-title">{t("enroll.title")}</h2>
        <p className="syn-subtitle">{t("enroll.subtitle")}</p>

        <div className="syn-grid">
          <div className="syn-field">
            <label className="syn-label" htmlFor="enroll-project">
              {t("enroll.project_label")}
            </label>
            <input
              id="enroll-project"
              className="syn-input syn-mono"
              list="enroll-project-options"
              value={projectId}
              onChange={(ev) => setProjectId(ev.target.value)}
            />
            <datalist id="enroll-project-options">
              <option value="default" />
              {projects.map((p) => (
                <option key={p.id} value={p.id} />
              ))}
            </datalist>
          </div>

          <div className="syn-field">
            <label className="syn-label" htmlFor="enroll-tier">
              {t("enroll.tier_label")}
            </label>
            <select
              id="enroll-tier"
              className="syn-input"
              value={tier}
              onChange={(ev) => setTier(ev.target.value as AutonomyTierID)}
            >
              <option value="TIER_2_WORKSPACE_JAIL">{t("enroll.tier_2")}</option>
              <option value="TIER_3_SUPERVISED">{t("enroll.tier_3")}</option>
              <option value="TIER_1_UNLEASHED">{t("enroll.tier_1")}</option>
            </select>
          </div>
        </div>

        <div className="syn-alert">{t("enroll.https_hint")}</div>

        <button
          id="enroll-open-confirm"
          className="syn-btn syn-btn-primary"
          type="button"
          disabled={issuing}
          onClick={() => setConfirmOpen(true)}
        >
          {issuing ? t("enroll.generating") : t("enroll.generate_button")}
        </button>
      </div>

      {issued ? (
        <div className="syn-card" role="region" aria-live="polite">
          <div className="syn-alert syn-alert-warn">{t("enroll.once_warning")}</div>
          <p className="syn-subtitle">
            {t("enroll.token_meta", {
              project: issued.project_id,
              tier: issued.tier,
              expires: formatDateTime(issued.expires_at),
            })}
          </p>
          <div className="syn-token-box">
            <code id="enroll-issued-token" className="syn-mono">
              {issued.token}
            </code>
            <div className="syn-actions">
              <button
                id="enroll-copy-token"
                className="syn-btn syn-btn-primary syn-btn-sm"
                type="button"
                onClick={() => void handleCopy()}
              >
                {copied ? t("enroll.copied_button") : t("enroll.copy_button")}
              </button>
              <button
                className="syn-btn syn-btn-sm"
                type="button"
                onClick={() => {
                  setIssued(null);
                  setCopied(false);
                }}
              >
                {t("enroll.dismiss_button")}
              </button>
            </div>
          </div>
        </div>
      ) : null}

      <ConfirmModal
        open={confirmOpen}
        title={t("enroll.confirm_title")}
        description={t("enroll.confirm_body", {
          project: projectId.trim() || "default",
          tier,
        })}
        confirmLabel={t("enroll.confirm_accept")}
        cancelLabel={t("enroll.confirm_cancel")}
        busy={issuing}
        onConfirm={() => void handleConfirmIssue()}
        onCancel={() => setConfirmOpen(false)}
      />
    </div>
  );
}
