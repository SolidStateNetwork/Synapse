import React, { useEffect, useId, useState } from "react";
import { type TranslationKey, useI18n } from "../i18n";
import type {
  EvaluateSecurityIntrusionRequest,
  EvaluateSecurityScoreRequest,
  PublishSecurityAnomalyRequest,
  SecurityBlocklistProtocol,
  SecurityFIMFileEntry,
  SecuritySeverity,
  UpsertSecurityBlocklistRequest,
  UpsertSecurityFIMBaselineRequest,
} from "../securityApi";
import {
  SECURITY_BLOCKLIST_PROTOCOLS,
  SECURITY_SEVERITIES,
  SECURITY_SLUG_PATTERN,
  buildEvaluateFIMPayload,
  buildEvaluateIntrusionPayload,
  buildEvaluateScorePayload,
  buildPublishAnomalyPayload,
  buildUpsertBlocklistPayload,
  buildUpsertFIMPayload,
} from "../securityHelpers";
import { SecOpsInput } from "./SecurityForms";

export interface SecurityActionsFormsProps {
  moduleAvailable: boolean;
  busy: boolean;
  evalBaselineId: string | null;
  onCancelEvalBaseline: () => void;
  onUpsertFIM: (payload: UpsertSecurityFIMBaselineRequest) => Promise<boolean>;
  onEvaluateFIM: (id: string, observed: SecurityFIMFileEntry[]) => Promise<boolean>;
  onUpsertBlocklist: (payload: UpsertSecurityBlocklistRequest) => Promise<boolean>;
  onEvaluateIntrusion: (payload: EvaluateSecurityIntrusionRequest) => Promise<boolean>;
  onPublishAnomaly: (payload: PublishSecurityAnomalyRequest) => Promise<boolean>;
  onEvaluateScore: (payload: EvaluateSecurityScoreRequest) => Promise<boolean>;
  actionNotice: string | null;
}

export function SecurityActionsForms({
  moduleAvailable,
  busy,
  evalBaselineId,
  onCancelEvalBaseline,
  onUpsertFIM,
  onEvaluateFIM,
  onUpsertBlocklist,
  onEvaluateIntrusion,
  onPublishAnomaly,
  onEvaluateScore,
  actionNotice,
}: SecurityActionsFormsProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const fid = (s: string): string => `${uid}-${s}`;

  const [fimId, setFimId] = useState("");
  const [fimProject, setFimProject] = useState("sec-lab");
  const [fimNode, setFimNode] = useState("local-node");
  const [fimName, setFimName] = useState("");
  const [fimFiles, setFimFiles] = useState("");
  const [fimErr, setFimErr] = useState<TranslationKey | null>(null);
  const [fimObserved, setFimObserved] = useState("");
  const [fimEvalErr, setFimEvalErr] = useState<TranslationKey | null>(null);

  const [blId, setBlId] = useState("");
  const [blProject, setBlProject] = useState("sec-lab");
  const [blNode, setBlNode] = useState("local-node");
  const [blCidr, setBlCidr] = useState("");
  const [blProto, setBlProto] = useState<SecurityBlocklistProtocol>("any");
  const [blPort, setBlPort] = useState("0");
  const [blSshPort, setBlSshPort] = useState("22");
  const [blReason, setBlReason] = useState("");
  const [blProtected, setBlProtected] = useState("");
  const [blApproval, setBlApproval] = useState("");
  const [blErr, setBlErr] = useState<TranslationKey | null>(null);

  const [intProject, setIntProject] = useState("sec-lab");
  const [intNode, setIntNode] = useState("local-node");
  const [intWindow, setIntWindow] = useState("300");
  const [intBurst, setIntBurst] = useState("5");
  const [intCritical, setIntCritical] = useState("10");
  const [intEvents, setIntEvents] = useState("");
  const [intErr, setIntErr] = useState<TranslationKey | null>(null);

  const [anomProject, setAnomProject] = useState("sec-lab");
  const [anomNode, setAnomNode] = useState("local-node");
  const [anomCode, setAnomCode] = useState("");
  const [anomSeverity, setAnomSeverity] = useState<SecuritySeverity>("medium");
  const [anomMessage, setAnomMessage] = useState("");
  const [anomErr, setAnomErr] = useState<TranslationKey | null>(null);

  const [scoreProject, setScoreProject] = useState("sec-lab");
  const [scoreNode, setScoreNode] = useState("local-node");
  const [scoreGuard, setScoreGuard] = useState(true);
  const [scoreErr, setScoreErr] = useState<TranslationKey | null>(null);

  useEffect(() => () => { setBlApproval(""); }, []);

  return (
    <div className="syn-stack">
      {actionNotice ? (
        <div className="syn-alert syn-alert-ok" role="status">
          {actionNotice}
        </div>
      ) : null}

      <section className="syn-card" aria-labelledby={fid("fim-h")}>
        <div className="syn-stack">
          <h3 id={fid("fim-h")} className="syn-title">{t("secops.actions_fim_title")}</h3>
          {fimErr ? <div className="syn-alert syn-alert-err" role="alert">{t(fimErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildUpsertFIMPayload({ id: fimId, projectId: fimProject, nodeId: fimNode, name: fimName, filesText: fimFiles });
              if (!built.ok) { setFimErr(built.errorKey); return; }
              setFimErr(null);
              void onUpsertFIM(built.payload).then((ok) => {
                if (ok) { setFimId(""); setFimName(""); setFimFiles(""); }
              });
            }}
          >
            <div className="syn-grid">
              <SecOpsInput id={fid("f-id")} name="secops_fim_id" label={t("secops.actions_fim_id")} mono required pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={fimId} onChange={(e) => { setFimErr(null); setFimId(e.target.value); }} />
              <SecOpsInput id={fid("f-proj")} name="secops_fim_project" label={t("secops.actions_project_id")} mono required pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={fimProject} onChange={(e) => { setFimErr(null); setFimProject(e.target.value); }} />
              <SecOpsInput id={fid("f-node")} name="secops_fim_node" label={t("secops.actions_node_id")} mono pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={fimNode} onChange={(e) => { setFimErr(null); setFimNode(e.target.value); }} />
              <SecOpsInput id={fid("f-name")} name="secops_fim_name" label={t("secops.actions_fim_name")} required maxLength={120} autoComplete="off" value={fimName} onChange={(e) => { setFimErr(null); setFimName(e.target.value); }} />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("f-files")}>{t("secops.actions_fim_files")}</label>
              <textarea id={fid("f-files")} name="secops_fim_files" className="syn-input syn-textarea syn-mono" rows={3} value={fimFiles} onChange={(e) => { setFimErr(null); setFimFiles(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>{t("secops.actions_fim_submit")}</button>
            </div>
          </form>

          {evalBaselineId ? (
            <form
              onSubmit={(ev) => {
                ev.preventDefault();
                const built = buildEvaluateFIMPayload(fimObserved);
                if (!built.ok) { setFimEvalErr(built.errorKey); return; }
                setFimEvalErr(null);
                void onEvaluateFIM(evalBaselineId, built.payload).then((ok) => {
                  if (ok) { setFimObserved(""); onCancelEvalBaseline(); }
                });
              }}
            >
              <div className="syn-field">
                <label className="syn-label" htmlFor="secops-fim-eval-observed">{t("secops.actions_fim_eval_title", { id: evalBaselineId })}</label>
                <textarea id="secops-fim-eval-observed" name="secops_fim_observed" className="syn-input syn-textarea syn-mono" rows={3} placeholder={t("secops.actions_fim_observed")} value={fimObserved} onChange={(e) => { setFimEvalErr(null); setFimObserved(e.target.value); }} />
              </div>
              {fimEvalErr ? <div className="syn-alert syn-alert-err" role="alert">{t(fimEvalErr)}</div> : null}
              <div className="syn-actions">
                <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>{t("secops.actions_fim_eval_submit")}</button>
                <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => { setFimObserved(""); onCancelEvalBaseline(); }}>{t("secops.form_cancel")}</button>
              </div>
            </form>
          ) : null}
        </div>
      </section>

      <section className="syn-card" aria-labelledby={fid("bl-h")}>
        <div className="syn-stack">
          <h3 id={fid("bl-h")} className="syn-title">{t("secops.actions_bl_title")}</h3>
          <div className="syn-alert syn-alert-warn" role="note">{t("secops.actions_bl_guard_hint")}</div>
          {blErr ? <div className="syn-alert syn-alert-err" role="alert">{t(blErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildUpsertBlocklistPayload({
                entryId: blId, projectId: blProject, nodeId: blNode, cidrOrIp: blCidr,
                protocol: blProto, port: Number(blPort), sshPort: Number(blSshPort),
                reason: blReason, protectedCidrsText: blProtected, approvalId: blApproval,
              });
              setBlApproval("");
              if (!built.ok) { setBlErr(built.errorKey); return; }
              setBlErr(null);
              void onUpsertBlocklist(built.payload).then((ok) => {
                if (ok) { setBlId(""); setBlCidr(""); setBlReason(""); setBlProtected(""); }
              });
            }}
          >
            <div className="syn-grid">
              <SecOpsInput id={fid("b-id")} name="secops_bl_id" label={t("secops.actions_bl_id")} mono required pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={blId} onChange={(e) => { setBlErr(null); setBlId(e.target.value); }} />
              <SecOpsInput id={fid("b-proj")} name="secops_bl_project" label={t("secops.actions_project_id")} mono required pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={blProject} onChange={(e) => { setBlErr(null); setBlProject(e.target.value); }} />
              <SecOpsInput id={fid("b-node")} name="secops_bl_node" label={t("secops.actions_node_id")} mono pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={blNode} onChange={(e) => { setBlErr(null); setBlNode(e.target.value); }} />
              <SecOpsInput id={fid("b-cidr")} name="secops_bl_cidr" label={t("secops.actions_bl_cidr")} mono required maxLength={64} placeholder="203.0.113.10" autoComplete="off" value={blCidr} onChange={(e) => { setBlErr(null); setBlCidr(e.target.value); }} />
              <div className="syn-field">
                <label className="syn-label" htmlFor={fid("b-proto")}>{t("secops.actions_bl_protocol")}</label>
                <select id={fid("b-proto")} name="secops_bl_protocol" className="syn-input" value={blProto} onChange={(e) => { setBlErr(null); setBlProto(e.target.value as SecurityBlocklistProtocol); }}>
                  {SECURITY_BLOCKLIST_PROTOCOLS.map((p) => <option key={p} value={p}>{p}</option>)}
                </select>
              </div>
              <SecOpsInput id={fid("b-port")} name="secops_bl_port" type="number" min={0} max={65535} label={t("secops.actions_bl_port")} required value={blPort} onChange={(e) => { setBlErr(null); setBlPort(e.target.value); }} />
              <SecOpsInput id={fid("b-ssh")} name="secops_bl_ssh_port" type="number" min={1} max={65535} label={t("secops.actions_bl_ssh_port")} value={blSshPort} onChange={(e) => { setBlErr(null); setBlSshPort(e.target.value); }} />
              <SecOpsInput id={fid("b-reason")} name="secops_bl_reason" label={t("secops.actions_bl_reason")} maxLength={240} autoComplete="off" value={blReason} onChange={(e) => { setBlErr(null); setBlReason(e.target.value); }} />
              <SecOpsInput id={fid("b-apr")} name="secops_bl_approval" label={t("secops.actions_approval_id")} mono maxLength={128} autoComplete="off" value={blApproval} onChange={(e) => { setBlErr(null); setBlApproval(e.target.value); }} />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("b-prot")}>{t("secops.actions_bl_protected")}</label>
              <textarea id={fid("b-prot")} name="secops_bl_protected" className="syn-input syn-textarea syn-mono" rows={2} placeholder="192.0.2.0/24, 2001:db8::/32" value={blProtected} onChange={(e) => { setBlErr(null); setBlProtected(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>{t("secops.actions_bl_submit")}</button>
            </div>
          </form>
        </div>
      </section>

      <section className="syn-card" aria-labelledby={fid("int-h")}>
        <div className="syn-stack">
          <h3 id={fid("int-h")} className="syn-title">{t("secops.actions_int_title")}</h3>
          {intErr ? <div className="syn-alert syn-alert-err" role="alert">{t(intErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildEvaluateIntrusionPayload({
                projectId: intProject, nodeId: intNode,
                windowSeconds: Number(intWindow), burstThreshold: Number(intBurst), criticalThreshold: Number(intCritical),
                eventsText: intEvents,
              });
              if (!built.ok) { setIntErr(built.errorKey); return; }
              setIntErr(null);
              void onEvaluateIntrusion(built.payload).then((ok) => { if (ok) setIntEvents(""); });
            }}
          >
            <div className="syn-grid">
              <SecOpsInput id={fid("i-proj")} name="secops_int_project" label={t("secops.actions_project_id")} mono pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={intProject} onChange={(e) => { setIntErr(null); setIntProject(e.target.value); }} />
              <SecOpsInput id={fid("i-node")} name="secops_int_node" label={t("secops.actions_node_id")} mono pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={intNode} onChange={(e) => { setIntErr(null); setIntNode(e.target.value); }} />
              <SecOpsInput id={fid("i-win")} name="secops_int_window" type="number" min={30} max={3600} label={t("secops.actions_int_window")} value={intWindow} onChange={(e) => { setIntErr(null); setIntWindow(e.target.value); }} />
              <SecOpsInput id={fid("i-burst")} name="secops_int_burst" type="number" min={2} max={500} label={t("secops.actions_int_burst")} value={intBurst} onChange={(e) => { setIntErr(null); setIntBurst(e.target.value); }} />
              <SecOpsInput id={fid("i-crit")} name="secops_int_critical" type="number" min={2} max={1000} label={t("secops.actions_int_critical")} value={intCritical} onChange={(e) => { setIntErr(null); setIntCritical(e.target.value); }} />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("i-events")}>{t("secops.actions_int_events")}</label>
              <textarea id={fid("i-events")} name="secops_int_events" className="syn-input syn-textarea syn-mono" rows={3} value={intEvents} onChange={(e) => { setIntErr(null); setIntEvents(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>{t("secops.actions_int_submit")}</button>
            </div>
          </form>

          <h4 className="syn-title">{t("secops.actions_anom_title")}</h4>
          {anomErr ? <div className="syn-alert syn-alert-err" role="alert">{t(anomErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildPublishAnomalyPayload({ topic: "", projectId: anomProject, nodeId: anomNode, code: anomCode, severity: anomSeverity, message: anomMessage });
              if (!built.ok) { setAnomErr(built.errorKey); return; }
              setAnomErr(null);
              void onPublishAnomaly(built.payload).then((ok) => { if (ok) { setAnomCode(""); setAnomMessage(""); } });
            }}
          >
            <div className="syn-grid">
              <SecOpsInput id={fid("a-proj")} name="secops_anom_project" label={t("secops.actions_project_id")} mono pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={anomProject} onChange={(e) => { setAnomErr(null); setAnomProject(e.target.value); }} />
              <SecOpsInput id={fid("a-node")} name="secops_anom_node" label={t("secops.actions_node_id")} mono pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={anomNode} onChange={(e) => { setAnomErr(null); setAnomNode(e.target.value); }} />
              <SecOpsInput id={fid("a-code")} name="secops_anom_code" label={t("secops.actions_anom_code")} mono required pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={anomCode} onChange={(e) => { setAnomErr(null); setAnomCode(e.target.value); }} />
              <div className="syn-field">
                <label className="syn-label" htmlFor={fid("a-sev")}>{t("secops.actions_anom_severity")}</label>
                <select id={fid("a-sev")} name="secops_anom_severity" className="syn-input" value={anomSeverity} onChange={(e) => setAnomSeverity(e.target.value as SecuritySeverity)}>
                  {SECURITY_SEVERITIES.map((s) => <option key={s} value={s}>{s}</option>)}
                </select>
              </div>
              <SecOpsInput id={fid("a-msg")} name="secops_anom_message" label={t("secops.actions_anom_message")} required maxLength={240} autoComplete="off" value={anomMessage} onChange={(e) => { setAnomErr(null); setAnomMessage(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>{t("secops.actions_anom_submit")}</button>
            </div>
          </form>

          <h4 className="syn-title">{t("secops.actions_score_title")}</h4>
          {scoreErr ? <div className="syn-alert syn-alert-err" role="alert">{t(scoreErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildEvaluateScorePayload({ projectId: scoreProject, nodeId: scoreNode, antiLockoutActive: scoreGuard });
              if (!built.ok) { setScoreErr(built.errorKey); return; }
              setScoreErr(null);
              void onEvaluateScore(built.payload);
            }}
          >
            <div className="syn-grid">
              <SecOpsInput id={fid("s-proj")} name="secops_score_project" label={t("secops.actions_project_id")} mono required pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={scoreProject} onChange={(e) => { setScoreErr(null); setScoreProject(e.target.value); }} />
              <SecOpsInput id={fid("s-node")} name="secops_score_node" label={t("secops.actions_node_id")} mono pattern={SECURITY_SLUG_PATTERN} maxLength={64} autoComplete="off" value={scoreNode} onChange={(e) => { setScoreErr(null); setScoreNode(e.target.value); }} />
            </div>
            <label className="syn-checkbox-row" htmlFor={fid("s-guard")}>
              <input id={fid("s-guard")} name="secops_score_guard" type="checkbox" checked={scoreGuard} onChange={(e) => setScoreGuard(e.target.checked)} />
              <span>{t("secops.actions_score_guard")}</span>
            </label>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>{t("secops.actions_score_submit")}</button>
            </div>
          </form>
        </div>
      </section>
    </div>
  );
}
