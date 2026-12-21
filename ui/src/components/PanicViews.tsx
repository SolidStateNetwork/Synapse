import React, { useCallback, useEffect, useState } from "react";
import {
  type PanicActionRecord, type PanicBundleExportRequest, type PanicDrillRecord,
  type PanicDrillRunRequest, type PanicStateRecord, type PanicTOTPActivateRequest,
  type PanicTOTPEnrollRequest, type PanicTOTPEnrollment, type PanicTOTPVerificationRecord,
  type PanicTransitionRequest, type SealedBreakGlassBundle, activatePanicTOTP,
  enrollPanicTOTP, exportPanicBundle, getPanicStatus, listPanicActions, listPanicDrills,
  listPanicVerifications, runPanicDrill, transitionPanicLevel,
} from "../panicApi";
import {
  badgeClassForChainIntegrity, badgeClassForDefconLevel, badgeClassForPanicDrill,
  badgeClassForTOTPVerified, formatPortList, panicActionLabelKey, panicPurposeLabelKey,
  truncateHash,
} from "../panicHelpers";
import { useI18n } from "../i18n";
import { ConfirmModal } from "./ConfirmModal";
import { PanicBundleAndDrillSection, PanicTOTPSection, PanicTransitionForm } from "./PanicForms";

export interface PanicPanelProps {
  states: PanicStateRecord[];
  moduleAvailable: boolean;
  actionChainValid: boolean;
  actionCount: number;
  isAdmin: boolean;
  csrfToken: string;
  onReload: () => Promise<void>;
  onError: (err: unknown) => void;
}

export function PanicPanel({
  states, moduleAvailable, actionChainValid, actionCount, isAdmin, csrfToken, onReload, onError,
}: PanicPanelProps): React.ReactElement {
  const { t, formatDateTime, formatNumber } = useI18n();
  const [filterNodeId, setFilterNodeId] = useState("");
  const [localStates, setLocalStates] = useState<PanicStateRecord[]>(states);
  const [localModuleAvailable, setLocalModuleAvailable] = useState(moduleAvailable);
  const [localChainValid, setLocalChainValid] = useState(actionChainValid);
  const [localActionCount, setLocalActionCount] = useState(actionCount);
  const [actions, setActions] = useState<PanicActionRecord[]>([]);
  const [drills, setDrills] = useState<PanicDrillRecord[]>([]);
  const [verifications, setVerifications] = useState<PanicTOTPVerificationRecord[]>([]);
  const [reloading, setReloading] = useState(false);

  const [pendingEnrollment, setPendingEnrollment] = useState<PanicTOTPEnrollment | null>(null);
  const [activatedNode, setActivatedNode] = useState<string | null>(null);
  const [busyEnroll, setBusyEnroll] = useState(false);
  const [busyActivate, setBusyActivate] = useState(false);
  const [exportedBundle, setExportedBundle] = useState<SealedBreakGlassBundle | null>(null);
  const [drillNotice, setDrillNotice] = useState<{ id: string; nodeId: string } | null>(null);
  const [busyExport, setBusyExport] = useState(false);
  const [busyDrill, setBusyDrill] = useState(false);
  const [pendingTransition, setPendingTransition] = useState<PanicTransitionRequest | null>(null);
  const [busyTransition, setBusyTransition] = useState(false);
  const [totpResetSeq, setTotpResetSeq] = useState(0);

  useEffect(() => {
    setLocalStates(states);
    setLocalModuleAvailable(moduleAvailable);
    setLocalChainValid(actionChainValid);
    setLocalActionCount(actionCount);
  }, [states, moduleAvailable, actionChainValid, actionCount]);

  useEffect(() => {
    if (filterNodeId && !localStates.some((s) => s.node_id === filterNodeId)) {
      setFilterNodeId("");
    }
  }, [filterNodeId, localStates]);

  // One-time TOTP seed and pending transition codes stay in memory only and clear on filter switch or unmount.
  useEffect(() => {
    setPendingEnrollment(null);
    setActivatedNode(null);
  }, [filterNodeId]);

  useEffect(() => () => {
    setPendingEnrollment(null);
    setPendingTransition(null);
  }, []);

  const loadPanelData = useCallback(async () => {
    const nodeId = filterNodeId || undefined;
    const [statusRes, actionsRes, drillsRes, verifsRes] = await Promise.allSettled([
      getPanicStatus({ nodeId }),
      listPanicActions({ nodeId, limit: 50 }),
      listPanicDrills({ nodeId, limit: 50 }),
      listPanicVerifications({ nodeId, limit: 50 }),
    ]);
    if (statusRes.status === "fulfilled") {
      setLocalModuleAvailable(Boolean(statusRes.value.module_available));
      setLocalStates(statusRes.value.states || []);
      setLocalChainValid(Boolean(statusRes.value.action_chain_valid));
      setLocalActionCount(statusRes.value.action_count ?? 0);
    } else onError(statusRes.reason);
    if (actionsRes.status === "fulfilled") {
      setActions(actionsRes.value.actions || []);
      setLocalChainValid(Boolean(actionsRes.value.action_chain_valid));
    } else onError(actionsRes.reason);
    if (drillsRes.status === "fulfilled") setDrills(drillsRes.value.drills || []);
    else onError(drillsRes.reason);
    if (verifsRes.status === "fulfilled") setVerifications(verifsRes.value.verifications || []);
    else onError(verifsRes.reason);
  }, [filterNodeId, onError]);

  useEffect(() => {
    void loadPanelData();
  }, [loadPanelData]);

  async function refreshAll(): Promise<void> {
    setReloading(true);
    onError(null);
    try {
      await onReload();
      await loadPanelData();
    } finally {
      setReloading(false);
    }
  }

  async function handleEnroll(payload: PanicTOTPEnrollRequest): Promise<boolean> {
    setBusyEnroll(true);
    onError(null);
    setPendingEnrollment(null);
    try {
      const res = await enrollPanicTOTP(payload, { csrfToken });
      setPendingEnrollment(res.enrollment);
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setBusyEnroll(false);
    }
  }

  async function handleActivate(payload: PanicTOTPActivateRequest): Promise<boolean> {
    setBusyActivate(true);
    onError(null);
    try {
      const res = await activatePanicTOTP(payload, { csrfToken });
      setPendingEnrollment(null);
      setActivatedNode(res.state.node_id);
      await onReload();
      await loadPanelData();
      return true;
    } catch (err) {
      onError(err);
      return false;
    } finally {
      setBusyActivate(false);
    }
  }

  async function handleExportBundle(payload: PanicBundleExportRequest): Promise<void> {
    setBusyExport(true);
    onError(null);
    setExportedBundle(null);
    try {
      const res = await exportPanicBundle(payload, { csrfToken });
      setExportedBundle(res.bundle);
      await onReload();
      await loadPanelData();
    } catch (err) {
      onError(err);
    } finally {
      setBusyExport(false);
    }
  }

  async function handleRunDrill(payload: PanicDrillRunRequest): Promise<void> {
    setBusyDrill(true);
    onError(null);
    setDrillNotice(null);
    try {
      const res = await runPanicDrill(payload, { csrfToken });
      setDrillNotice({ id: res.drill.id, nodeId: res.drill.node_id });
      await onReload();
      await loadPanelData();
    } catch (err) {
      onError(err);
    } finally {
      setBusyDrill(false);
    }
  }

  function closeTransitionModal(): void {
    setPendingTransition(null);
    setTotpResetSeq((prev) => prev + 1);
  }

  async function handleConfirmTransition(): Promise<void> {
    if (!pendingTransition) return;
    const payload = pendingTransition;
    setBusyTransition(true);
    onError(null);
    try {
      await transitionPanicLevel(payload, { csrfToken });
      closeTransitionModal();
      await onReload();
      await loadPanelData();
    } catch (err) {
      closeTransitionModal();
      onError(err);
    } finally {
      setBusyTransition(false);
    }
  }

  const displayedStates = filterNodeId ? localStates.filter((s) => s.node_id === filterNodeId) : localStates;

  return (
    <div className="syn-stack">
      <section className="syn-card" aria-labelledby="panic-heading">
        <div className="syn-section-head">
          <div>
            <h2 id="panic-heading" className="syn-title">{t("panic.title")}</h2>
            <p className="syn-subtitle">{t("panic.subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">{t("panic.count_badge", { count: formatNumber(localStates.length) })}</span>
            <span className={`${badgeClassForChainIntegrity(localChainValid)} syn-nowrap`}>
              {t(localChainValid ? "panic.chain_valid_badge" : "panic.chain_broken_badge", { count: formatNumber(localActionCount) })}
            </span>
            <button className="syn-btn syn-btn-sm" type="button" disabled={reloading} onClick={() => void refreshAll()}>
              {reloading ? t("panic.refreshing") : t("panic.refresh_button")}
            </button>
          </div>
        </div>
        <div className="syn-alert syn-alert-warn" role="note">{t("panic.shadow_banner")}</div>
        {!localModuleAvailable ? <div className="syn-alert" role="status">{t("panic.module_unavailable")}</div> : null}
        {!isAdmin ? <p className="syn-subtitle">{t("panic.operator_hint")}</p> : null}
        <div className="syn-field">
          <label className="syn-label" htmlFor="panic-node-filter">{t("panic.filter_label")}</label>
          <select id="panic-node-filter" name="panic_filter_node" className="syn-input" value={filterNodeId} onChange={(ev) => setFilterNodeId(ev.target.value)}>
            <option value="">{t("panic.filter_all")}</option>
            {localStates.map((st) => <option key={st.node_id} value={st.node_id}>{st.node_id}</option>)}
          </select>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="panic-states-heading">
        <div className="syn-stack">
          <div>
            <h3 id="panic-states-heading" className="syn-title">{t("panic.states_title")}</h3>
            <p className="syn-subtitle">{t("panic.states_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("panic.states_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("panic.states_col_node")}</th>
                  <th scope="col">{t("panic.states_col_level")}</th>
                  <th scope="col">{t("panic.states_col_profile")}</th>
                  <th scope="col">{t("panic.states_col_ports")}</th>
                  <th scope="col">{t("panic.states_col_totp")}</th>
                  <th scope="col">{t("panic.states_col_reason")}</th>
                  <th scope="col">{t("panic.states_col_updated")}</th>
                </tr>
              </thead>
              <tbody>
                {displayedStates.length === 0 ? (
                  <tr><td colSpan={7}>{t("panic.states_empty")}</td></tr>
                ) : displayedStates.map((st) => (
                  <tr key={st.node_id}>
                    <td data-label={t("panic.states_col_node")}>
                      <div className="syn-mono syn-ref syn-project-id">{st.node_id}</div>
                      {st.pre_lockdown_checkpoint_id ? <div className="syn-mono syn-ref syn-project-id syn-subtitle">{st.pre_lockdown_checkpoint_id}</div> : null}
                    </td>
                    <td data-label={t("panic.states_col_level")}>
                      <div className="syn-actions">
                        <span className={`${badgeClassForDefconLevel(st.current_level)} syn-nowrap`}>{st.current_level}</span>
                        <span className={`syn-badge ${st.lockdown_active ? "syn-badge-err" : "syn-badge-muted"} syn-nowrap`}>
                          {st.lockdown_active ? t("panic.lockdown_active") : t("panic.lockdown_inactive")}
                        </span>
                      </div>
                    </td>
                    <td data-label={t("panic.states_col_profile")} className="syn-mono syn-ref syn-project-id">{st.recommended_firewall_profile || "—"}</td>
                    <td data-label={t("panic.states_col_ports")}>
                      <div className="syn-mono syn-ref">{t("panic.ports_protected_prefix", { ports: formatPortList(st.protected_ports) })}</div>
                      <div className="syn-mono syn-ref syn-subtitle">{t("panic.ports_shield_prefix", { ports: formatPortList(st.shield_ports) })}</div>
                    </td>
                    <td data-label={t("panic.states_col_totp")}>
                      <div>
                        <span className={`syn-badge ${st.totp_configured ? "syn-badge-ok" : "syn-badge-warn"} syn-nowrap`}>
                          {st.totp_configured ? t("panic.totp_configured") : t("panic.totp_unconfigured")}
                        </span>
                      </div>
                    </td>
                    <td data-label={t("panic.states_col_reason")}>{st.reason || "—"}</td>
                    <td data-label={t("panic.states_col_updated")} className="syn-nowrap">{st.updated_at ? formatDateTime(st.updated_at) : "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      {isAdmin ? (
        <PanicTOTPSection
          states={localStates} moduleAvailable={localModuleAvailable} busyEnroll={busyEnroll}
          busyActivate={busyActivate} pendingEnrollment={pendingEnrollment} activatedNode={activatedNode}
          onEnroll={handleEnroll} onActivate={handleActivate}
          onClearPending={() => setPendingEnrollment(null)} onClearActivated={() => setActivatedNode(null)}
        />
      ) : null}

      {isAdmin ? (
        <PanicTransitionForm
          moduleAvailable={localModuleAvailable} busy={busyTransition} totpResetSeq={totpResetSeq}
          onRequestConfirm={(payload) => setPendingTransition(payload)}
        />
      ) : null}

      {isAdmin ? (
        <PanicBundleAndDrillSection
          moduleAvailable={localModuleAvailable} busyExport={busyExport} busyDrill={busyDrill}
          exportedBundle={exportedBundle} drillNotice={drillNotice}
          onExportBundle={handleExportBundle} onRunDrill={handleRunDrill}
          onDismissBundle={() => setExportedBundle(null)} onDismissDrill={() => setDrillNotice(null)}
        />
      ) : null}

      <section className="syn-card" aria-labelledby="panic-actions-heading">
        <div className="syn-stack">
          <div>
            <h3 id="panic-actions-heading" className="syn-title">{t("panic.actions_title")}</h3>
            <p className="syn-subtitle">{t("panic.actions_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("panic.actions_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("panic.actions_col_seq_node")}</th>
                  <th scope="col">{t("panic.actions_col_action")}</th>
                  <th scope="col">{t("panic.actions_col_actor")}</th>
                  <th scope="col">{t("panic.actions_col_checkpoint")}</th>
                  <th scope="col">{t("panic.actions_col_hash")}</th>
                  <th scope="col">{t("panic.actions_col_reason")}</th>
                  <th scope="col">{t("panic.actions_col_created")}</th>
                </tr>
              </thead>
              <tbody>
                {actions.length === 0 ? (
                  <tr><td colSpan={7}>{t("panic.actions_empty")}</td></tr>
                ) : actions.map((act) => (
                  <tr key={act.seq}>
                    <td data-label={t("panic.actions_col_seq_node")}>
                      <div className="syn-mono syn-nowrap">#{formatNumber(act.seq)}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{act.node_id}</div>
                    </td>
                    <td data-label={t("panic.actions_col_action")}>
                      <div><span className="syn-badge syn-nowrap">{t(panicActionLabelKey(act.action))}</span></div>
                      <div className="syn-mono syn-ref syn-subtitle">{act.previous_level} → {act.target_level}</div>
                    </td>
                    <td data-label={t("panic.actions_col_actor")}>
                      <div className="syn-mono syn-ref syn-project-id">{act.actor}</div>
                      <div className="syn-mono syn-ref syn-subtitle">{act.source}</div>
                    </td>
                    <td data-label={t("panic.actions_col_checkpoint")} className="syn-mono syn-ref syn-project-id">{act.checkpoint_id || "—"}</td>
                    <td data-label={t("panic.actions_col_hash")} className="syn-mono syn-ref syn-project-id">{truncateHash(act.entry_hash)}</td>
                    <td data-label={t("panic.actions_col_reason")}>{act.reason || "—"}</td>
                    <td data-label={t("panic.actions_col_created")} className="syn-nowrap">{formatDateTime(act.created_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="panic-drills-heading">
        <div className="syn-stack">
          <div>
            <h3 id="panic-drills-heading" className="syn-title">{t("panic.drills_title")}</h3>
            <p className="syn-subtitle">{t("panic.drills_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("panic.drills_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("panic.drills_col_drill")}</th>
                  <th scope="col">{t("panic.drills_col_result")}</th>
                  <th scope="col">{t("panic.drills_col_steps")}</th>
                  <th scope="col">{t("panic.drills_col_actions")}</th>
                  <th scope="col">{t("panic.drills_col_hash")}</th>
                  <th scope="col">{t("panic.drills_col_error")}</th>
                  <th scope="col">{t("panic.drills_col_checked")}</th>
                </tr>
              </thead>
              <tbody>
                {drills.length === 0 ? (
                  <tr><td colSpan={7}>{t("panic.drills_empty")}</td></tr>
                ) : drills.map((drl) => (
                  <tr key={drl.id}>
                    <td data-label={t("panic.drills_col_drill")}>
                      <div className="syn-mono syn-ref syn-project-id">{drl.id}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{drl.node_id}</div>
                    </td>
                    <td data-label={t("panic.drills_col_result")}>
                      <div>
                        <span className={`${badgeClassForPanicDrill(drl.verified)} syn-nowrap`}>
                          {drl.verified ? t("panic.drill_verified") : t("panic.drill_failed")}
                        </span>
                      </div>
                    </td>
                    <td data-label={t("panic.drills_col_steps")}>
                      <div className="syn-actions">
                        {([
                          [drl.decrypt_ok, "panic.step_decrypt"],
                          [drl.ai_blocked, "panic.step_ai_blocked"],
                          [drl.lockdown_verified, "panic.step_lockdown"],
                          [drl.protected_ports_preserved, "panic.step_ports"],
                          [drl.replay_blocked, "panic.step_replay"],
                          [drl.release_verified, "panic.step_release"],
                          [drl.action_chain_valid, "panic.step_chain"],
                        ] as const).map(([ok, labelKey]) => (
                          <span key={labelKey} className={`syn-badge ${ok ? "syn-badge-ok" : "syn-badge-err"} syn-nowrap`}>
                            {ok ? "✓" : "✕"} {t(labelKey)}
                          </span>
                        ))}
                      </div>
                    </td>
                    <td data-label={t("panic.drills_col_actions")}>{formatNumber(drl.action_count)}</td>
                    <td data-label={t("panic.drills_col_hash")} className="syn-mono syn-ref syn-project-id">{truncateHash(drl.final_chain_hash)}</td>
                    <td data-label={t("panic.drills_col_error")} className="syn-mono syn-ref syn-project-id">{drl.error_class || "—"}</td>
                    <td data-label={t("panic.drills_col_checked")} className="syn-nowrap">{formatDateTime(drl.checked_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <section className="syn-card" aria-labelledby="panic-verifications-heading">
        <div className="syn-stack">
          <div>
            <h3 id="panic-verifications-heading" className="syn-title">{t("panic.verifications_title")}</h3>
            <p className="syn-subtitle">{t("panic.verifications_subtitle")}</p>
          </div>
          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("panic.verifications_region_label")}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("panic.verifications_col_id_node")}</th>
                  <th scope="col">{t("panic.verifications_col_purpose")}</th>
                  <th scope="col">{t("panic.verifications_col_verified")}</th>
                  <th scope="col">{t("panic.verifications_col_actor")}</th>
                  <th scope="col">{t("panic.verifications_col_step")}</th>
                  <th scope="col">{t("panic.verifications_col_error")}</th>
                  <th scope="col">{t("panic.verifications_col_checked")}</th>
                </tr>
              </thead>
              <tbody>
                {verifications.length === 0 ? (
                  <tr><td colSpan={7}>{t("panic.verifications_empty")}</td></tr>
                ) : verifications.map((ver) => (
                  <tr key={ver.id}>
                    <td data-label={t("panic.verifications_col_id_node")}>
                      <div className="syn-mono syn-nowrap">#{formatNumber(ver.id)}</div>
                      <div className="syn-mono syn-ref syn-project-id syn-subtitle">{ver.node_id}</div>
                    </td>
                    <td data-label={t("panic.verifications_col_purpose")}>
                      <div><span className="syn-badge syn-nowrap">{t(panicPurposeLabelKey(ver.purpose))}</span></div>
                    </td>
                    <td data-label={t("panic.verifications_col_verified")}>
                      <div>
                        <span className={`${badgeClassForTOTPVerified(ver.verified)} syn-nowrap`}>
                          {ver.verified ? t("panic.verify_ok") : t("panic.verify_denied")}
                        </span>
                      </div>
                    </td>
                    <td data-label={t("panic.verifications_col_actor")}>
                      <div className="syn-mono syn-ref syn-project-id">{ver.actor}</div>
                      <div className="syn-mono syn-ref syn-subtitle">{ver.source}</div>
                    </td>
                    <td data-label={t("panic.verifications_col_step")} className="syn-mono syn-nowrap">
                      {ver.matched_step > 0 ? String(ver.matched_step) : "—"}
                    </td>
                    <td data-label={t("panic.verifications_col_error")} className="syn-mono syn-ref syn-project-id">{ver.error_class || "—"}</td>
                    <td data-label={t("panic.verifications_col_checked")} className="syn-nowrap">{formatDateTime(ver.checked_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      </section>

      <ConfirmModal
        open={pendingTransition !== null}
        title={t("panic.confirm_transition_title")}
        description={
          pendingTransition
            ? t("panic.confirm_transition_body", {
                node: pendingTransition.node_id ?? "global",
                level: pendingTransition.target_level,
                reason: pendingTransition.reason,
              })
            : ""
        }
        confirmLabel={t("panic.confirm_transition_accept")}
        cancelLabel={t("panic.confirm_cancel")}
        busy={busyTransition}
        onConfirm={() => void handleConfirmTransition()}
        onCancel={closeTransitionModal}
      />
    </div>
  );
}
