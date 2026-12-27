import React, { useEffect, useId, useRef, useState } from "react";
import { isValidCockpitSlug, isValidUnitName, parsePackagesList } from "../cockpitHelpers";
import { useI18n } from "../i18n";
import { ConfirmModal } from "./ConfirmModal";

export type CockpitConfirmState =
  | { kind: "restart"; id: string; label: string }
  | { kind: "apply"; id: string; label: string }
  | { kind: "delete_service"; id: string; label: string }
  | { kind: "delete_upgrade"; id: string; label: string }
  | { kind: "delete_gateway"; id: string; label: string }
  | null;

export interface CockpitFormsProps {
  busy: boolean;
  onCreateService: (body: { project_id: string; node_id: string; unit_name: string; display_name: string }) => Promise<boolean>;
  onCreateUpgrade: (body: { project_id: string; node_id: string; mode: string; reboot_policy: string; packages: string[] }) => Promise<boolean>;
  onCreateGateway: (body: { kind: string; display_name: string; base_url: string; api_key?: string; allow_loopback_http: boolean }) => Promise<boolean>;
  confirm: CockpitConfirmState;
  onConfirmExecute: (confirm: NonNullable<CockpitConfirmState>, approvalId: string) => Promise<void>;
  onConfirmCancel: () => void;
}

export function CockpitForms({
  busy,
  onCreateService,
  onCreateUpgrade,
  onCreateGateway,
  confirm,
  onConfirmExecute,
  onConfirmCancel,
}: CockpitFormsProps): React.ReactElement {
  const { t } = useI18n();
  const [svcProject, setSvcProject] = useState("default");
  const [svcNode, setSvcNode] = useState("node-1");
  const [svcUnit, setSvcUnit] = useState("");
  const [svcDisplay, setSvcDisplay] = useState("");
  const [svcErr, setSvcErr] = useState<string | null>(null);

  const [upgProject, setUpgProject] = useState("default");
  const [upgNode, setUpgNode] = useState("node-1");
  const [upgMode, setUpgMode] = useState("security_only");
  const [upgReboot, setUpgReboot] = useState("never");
  const [upgPackages, setUpgPackages] = useState("");
  const [upgErr, setUpgErr] = useState<string | null>(null);

  const [gwKind, setGwKind] = useState("litellm");
  const [gwDisplay, setGwDisplay] = useState("");
  const [gwUrl, setGwUrl] = useState("");
  const [gwKey, setGwKey] = useState("");
  const [gwLoopback, setGwLoopback] = useState(false);
  const [gwErr, setGwErr] = useState<string | null>(null);

  const [approvalId, setApprovalId] = useState("");
  const modalTitleId = useId();
  const modalDescId = useId();
  const approvalInputRef = useRef<HTMLInputElement | null>(null);
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const previousFocusRef = useRef<HTMLElement | null>(null);

  const isApprovalOpen = confirm !== null && (confirm.kind === "restart" || confirm.kind === "apply");

  useEffect(() => {
    setApprovalId("");
    if (!isApprovalOpen) return;
    previousFocusRef.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    approvalInputRef.current?.focus();
    function onKey(e: KeyboardEvent): void {
      if (e.key === "Escape" && !busy) {
        e.preventDefault();
        setApprovalId("");
        onConfirmCancel();
        return;
      }
      if (e.key === "Tab" && dialogRef.current) {
        const focusable = Array.from(
          dialogRef.current.querySelectorAll<HTMLElement>("button:not([disabled]), input:not([disabled]), [tabindex]:not([tabindex='-1'])")
        );
        if (focusable.length === 0) return;
        const first = focusable[0];
        const last = focusable[focusable.length - 1];
        if (e.shiftKey && (document.activeElement === first || !dialogRef.current.contains(document.activeElement))) {
          e.preventDefault();
          last.focus();
        } else if (!e.shiftKey && (document.activeElement === last || !dialogRef.current.contains(document.activeElement))) {
          e.preventDefault();
          first.focus();
        }
      }
    }
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      previousFocusRef.current?.focus();
      previousFocusRef.current = null;
    };
  }, [isApprovalOpen, busy, onConfirmCancel]);

  async function handleServiceSubmit(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    if (!isValidCockpitSlug(svcProject) || !isValidCockpitSlug(svcNode) || !isValidUnitName(svcUnit)) {
      setSvcErr(t("cockpit.val_invalid_input"));
      return;
    }
    setSvcErr(null);
    const ok = await onCreateService({
      project_id: svcProject.trim(),
      node_id: svcNode.trim(),
      unit_name: svcUnit.trim(),
      display_name: svcDisplay.trim(),
    });
    if (ok) {
      setSvcUnit("");
      setSvcDisplay("");
    }
  }

  async function handleUpgradeSubmit(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    const pkgs = parsePackagesList(upgPackages);
    if (!isValidCockpitSlug(upgProject) || !isValidCockpitSlug(upgNode) || pkgs === null) {
      setUpgErr(t("cockpit.val_invalid_input"));
      return;
    }
    setUpgErr(null);
    const ok = await onCreateUpgrade({
      project_id: upgProject.trim(),
      node_id: upgNode.trim(),
      mode: upgMode,
      reboot_policy: upgReboot,
      packages: pkgs,
    });
    if (ok) setUpgPackages("");
  }

  async function handleGatewaySubmit(e: React.FormEvent): Promise<void> {
    e.preventDefault();
    const urlVal = gwUrl.trim();
    const keyVal = gwKey;
    if (!gwDisplay.trim() || !urlVal) {
      setGwErr(t("cockpit.val_gateway_required"));
      return;
    }
    setGwErr(null);
    // Wipe write-only credential fields immediately before awaiting network response.
    setGwUrl("");
    setGwKey("");
    const ok = await onCreateGateway({
      kind: gwKind,
      display_name: gwDisplay.trim(),
      base_url: urlVal,
      api_key: keyVal.trim() ? keyVal : undefined,
      allow_loopback_http: gwLoopback,
    });
    if (ok) {
      setGwDisplay("");
      setGwLoopback(false);
    }
  }

  const isApprovalModal = confirm !== null && (confirm.kind === "restart" || confirm.kind === "apply");
  const isDeleteModal = confirm !== null && !isApprovalModal;

  const deleteMeta =
    confirm?.kind === "delete_service"
      ? { title: t("cockpit.confirm_delete_service_title"), desc: t("cockpit.confirm_delete_service_desc", { target: confirm.label }) }
      : confirm?.kind === "delete_upgrade"
        ? { title: t("cockpit.confirm_delete_upgrade_title"), desc: t("cockpit.confirm_delete_upgrade_desc", { target: confirm.label }) }
        : { title: t("cockpit.confirm_delete_gateway_title"), desc: t("cockpit.confirm_delete_gateway_desc", { target: confirm?.label ?? "" }) };

  return (
    <div className="syn-stack">
      <div className="syn-grid">
        <form className="syn-card syn-stack" aria-label={t("cockpit.form_service_title")} onSubmit={(e) => { void handleServiceSubmit(e); }}>
          <h3 className="syn-title">{t("cockpit.form_service_title")}</h3>
          {svcErr ? <div className="syn-alert syn-alert-err">{svcErr}</div> : null}
          <label className="syn-field" htmlFor="cockpit-svc-project">
            <span className="syn-label">{t("cockpit.form_project_label")}</span>
            <input id="cockpit-svc-project" name="cockpit_svc_project" type="text" className="syn-input" value={svcProject} onChange={(e) => setSvcProject(e.target.value)} required />
          </label>
          <label className="syn-field" htmlFor="cockpit-svc-node">
            <span className="syn-label">{t("cockpit.form_node_label")}</span>
            <input id="cockpit-svc-node" name="cockpit_svc_node" type="text" className="syn-input" value={svcNode} onChange={(e) => setSvcNode(e.target.value)} required />
          </label>
          <label className="syn-field" htmlFor="cockpit-svc-unit">
            <span className="syn-label">{t("cockpit.form_unit_label")}</span>
            <input id="cockpit-svc-unit" name="cockpit_svc_unit" type="text" className="syn-input" placeholder="nginx.service" value={svcUnit} onChange={(e) => setSvcUnit(e.target.value)} required />
          </label>
          <label className="syn-field" htmlFor="cockpit-svc-display">
            <span className="syn-label">{t("cockpit.form_display_label")}</span>
            <input id="cockpit-svc-display" name="cockpit_svc_display" type="text" className="syn-input" value={svcDisplay} onChange={(e) => setSvcDisplay(e.target.value)} />
          </label>
          <button type="submit" className="syn-btn syn-btn-primary" disabled={busy}>{t("cockpit.form_service_submit")}</button>
        </form>

        <form className="syn-card syn-stack" aria-label={t("cockpit.form_upgrade_title")} onSubmit={(e) => { void handleUpgradeSubmit(e); }}>
          <h3 className="syn-title">{t("cockpit.form_upgrade_title")}</h3>
          {upgErr ? <div className="syn-alert syn-alert-err">{upgErr}</div> : null}
          <label className="syn-field" htmlFor="cockpit-upg-project">
            <span className="syn-label">{t("cockpit.form_project_label")}</span>
            <input id="cockpit-upg-project" name="cockpit_upg_project" type="text" className="syn-input" value={upgProject} onChange={(e) => setUpgProject(e.target.value)} required />
          </label>
          <label className="syn-field" htmlFor="cockpit-upg-node">
            <span className="syn-label">{t("cockpit.form_node_label")}</span>
            <input id="cockpit-upg-node" name="cockpit_upg_node" type="text" className="syn-input" value={upgNode} onChange={(e) => setUpgNode(e.target.value)} required />
          </label>
          <label className="syn-field" htmlFor="cockpit-upg-mode">
            <span className="syn-label">{t("cockpit.form_mode_label")}</span>
            <select id="cockpit-upg-mode" name="cockpit_upg_mode" className="syn-input" value={upgMode} onChange={(e) => setUpgMode(e.target.value)}>
              <option value="security_only">{t("cockpit.mode_security_only")}</option>
              <option value="full_minor">{t("cockpit.mode_full_minor")}</option>
            </select>
          </label>
          <label className="syn-field" htmlFor="cockpit-upg-reboot">
            <span className="syn-label">{t("cockpit.form_reboot_label")}</span>
            <select id="cockpit-upg-reboot" name="cockpit_upg_reboot" className="syn-input" value={upgReboot} onChange={(e) => setUpgReboot(e.target.value)}>
              <option value="never">{t("cockpit.reboot_never")}</option>
              <option value="maintenance_window">{t("cockpit.reboot_maintenance_window")}</option>
            </select>
          </label>
          <label className="syn-field" htmlFor="cockpit-upg-packages">
            <span className="syn-label">{t("cockpit.form_packages_label")}</span>
            <input id="cockpit-upg-packages" name="cockpit_upg_packages" type="text" className="syn-input" placeholder="nginx,openssl" value={upgPackages} onChange={(e) => setUpgPackages(e.target.value)} />
          </label>
          <button type="submit" className="syn-btn syn-btn-primary" disabled={busy}>{t("cockpit.form_upgrade_submit")}</button>
        </form>

        <form className="syn-card syn-stack" aria-label={t("cockpit.form_gateway_title")} onSubmit={(e) => { void handleGatewaySubmit(e); }} autoComplete="off">
          <h3 className="syn-title">{t("cockpit.form_gateway_title")}</h3>
          {gwErr ? <div className="syn-alert syn-alert-err">{gwErr}</div> : null}
          <label className="syn-field" htmlFor="cockpit-gw-kind">
            <span className="syn-label">{t("cockpit.form_gw_kind_label")}</span>
            <select id="cockpit-gw-kind" name="cockpit_gw_kind" className="syn-input" value={gwKind} onChange={(e) => setGwKind(e.target.value)}>
              <option value="litellm">litellm</option>
              <option value="bifrost">bifrost</option>
            </select>
          </label>
          <label className="syn-field" htmlFor="cockpit-gw-display">
            <span className="syn-label">{t("cockpit.form_display_label")}</span>
            <input id="cockpit-gw-display" name="cockpit_gw_display" type="text" className="syn-input" value={gwDisplay} onChange={(e) => setGwDisplay(e.target.value)} required />
          </label>
          <label className="syn-field" htmlFor="cockpit-gw-url">
            <span className="syn-label">{t("cockpit.form_gw_url_label")}</span>
            <input id="cockpit-gw-url" name="cockpit_gw_url" type="password" autoComplete="new-password" className="syn-input" value={gwUrl} onChange={(e) => setGwUrl(e.target.value)} required />
          </label>
          <label className="syn-field" htmlFor="cockpit-gw-key">
            <span className="syn-label">{t("cockpit.form_gw_key_label")}</span>
            <input id="cockpit-gw-key" name="cockpit_gw_key" type="password" autoComplete="new-password" className="syn-input" value={gwKey} onChange={(e) => setGwKey(e.target.value)} />
          </label>
          <label className="syn-checkbox-row" htmlFor="cockpit-gw-loopback">
            <input id="cockpit-gw-loopback" name="cockpit_gw_loopback" type="checkbox" checked={gwLoopback} onChange={(e) => setGwLoopback(e.target.checked)} />
            <span>{t("cockpit.form_gw_loopback_label")}</span>
          </label>
          <button type="submit" className="syn-btn syn-btn-primary" disabled={busy}>{t("cockpit.form_gateway_submit")}</button>
        </form>
      </div>

      {isApprovalModal && confirm ? (
        <div
          className="syn-modal-backdrop"
          onClick={(e) => {
            if (e.target === e.currentTarget && !busy) {
              setApprovalId("");
              onConfirmCancel();
            }
          }}
        >
          <div ref={dialogRef} className="syn-card syn-modal-card" role="dialog" aria-modal="true" aria-labelledby={modalTitleId} aria-describedby={modalDescId}>
            <h2 id={modalTitleId} className="syn-title">
              {confirm.kind === "restart" ? t("cockpit.confirm_restart_title") : t("cockpit.confirm_upgrade_title")}
            </h2>
            <p id={modalDescId} className="syn-subtitle">
              {confirm.kind === "restart"
                ? t("cockpit.confirm_restart_desc", { target: confirm.label })
                : t("cockpit.confirm_upgrade_desc", { target: confirm.label })}
            </p>
            <label className="syn-field" htmlFor="cockpit-confirm-approval-id">
              <span className="syn-label">{t("cockpit.confirm_approval_label")}</span>
              <input
                ref={approvalInputRef}
                id="cockpit-confirm-approval-id"
                name="cockpit_confirm_approval_id"
                type="text"
                className="syn-input"
                autoComplete="off"
                value={approvalId}
                onChange={(e) => setApprovalId(e.target.value)}
              />
            </label>
            <div className="syn-actions">
              <button type="button" className="syn-btn" disabled={busy} onClick={() => { setApprovalId(""); onConfirmCancel(); }}>
                {t("cockpit.confirm_cancel")}
              </button>
              <button
                type="button"
                className="syn-btn syn-btn-primary"
                disabled={busy}
                onClick={() => {
                  const val = approvalId.trim();
                  setApprovalId("");
                  void onConfirmExecute(confirm, val);
                }}
              >
                {t("cockpit.confirm_submit")}
              </button>
            </div>
          </div>
        </div>
      ) : null}

      <ConfirmModal
        open={isDeleteModal}
        title={deleteMeta.title}
        description={deleteMeta.desc}
        confirmLabel={t("cockpit.confirm_submit")}
        cancelLabel={t("cockpit.confirm_cancel")}
        busy={busy}
        onCancel={onConfirmCancel}
        onConfirm={() => {
          if (confirm) void onConfirmExecute(confirm, "");
        }}
      />
    </div>
  );
}
