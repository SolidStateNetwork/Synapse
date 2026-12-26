import React, { useId, useState } from "react";
import type {
  ArchiveMetricKind,
  ArchiveWindowKind,
  CompactArchiveRollupRequest,
  GenerateArchiveReportRequest,
  SealArchiveSnapshotRequest,
} from "../archiveApi";
import {
  ARCHIVE_METRIC_KINDS,
  ARCHIVE_PERIOD_PATTERN,
  ARCHIVE_SHA256_PATTERN,
  ARCHIVE_SLUG_PATTERN,
  ARCHIVE_WINDOW_KINDS,
  buildCompactRollupPayload,
  buildGenerateReportPayload,
  buildSealSnapshotPayload,
} from "../archiveHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { ArchiveInput } from "./ArchiveForms";

export interface ArchiveActionsFormsProps {
  moduleAvailable: boolean;
  busy: boolean;
  actionNotice: string | null;
  onCompactRollup: (payload: CompactArchiveRollupRequest) => Promise<boolean>;
  onSealSnapshot: (payload: SealArchiveSnapshotRequest) => Promise<boolean>;
  onGenerateReport: (payload: GenerateArchiveReportRequest) => Promise<boolean>;
}

export function ArchiveActionsForms({
  moduleAvailable,
  busy,
  actionNotice,
  onCompactRollup,
  onSealSnapshot,
  onGenerateReport,
}: ArchiveActionsFormsProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const fid = (s: string): string => `${uid}-${s}`;

  const [rId, setRId] = useState("");
  const [rTenant, setRTenant] = useState("");
  const [rProject, setRProject] = useState("core-ops");
  const [rNode, setRNode] = useState("local-node");
  const [rPolicy, setRPolicy] = useState("");
  const [rMetric, setRMetric] = useState<ArchiveMetricKind>("cpu_pct");
  const [rWindow, setRWindow] = useState<ArchiveWindowKind>("hourly");
  const [rStart, setRStart] = useState("2026-12-01T00:00:00Z");
  const [rEnd, setREnd] = useState("2026-12-01T01:00:00Z");
  const [rSamples, setRSamples] = useState("");
  const [rErr, setRErr] = useState<TranslationKey | null>(null);

  const [sId, setSId] = useState("");
  const [sTenant, setSTenant] = useState("");
  const [sProject, setSProject] = useState("core-ops");
  const [sPolicy, setSPolicy] = useState("");
  const [sFromSeq, setSFromSeq] = useState("");
  const [sToSeq, setSToSeq] = useState("");
  const [sPrevSha, setSPrevSha] = useState("");
  const [sErr, setSErr] = useState<TranslationKey | null>(null);

  const [repId, setRepId] = useState("");
  const [repTenant, setRepTenant] = useState("");
  const [repProject, setRepProject] = useState("core-ops");
  const [repPolicy, setRepPolicy] = useState("");
  const [repPeriod, setRepPeriod] = useState("2026-Q4");
  const [repNotes, setRepNotes] = useState("");
  const [repErr, setRepErr] = useState<TranslationKey | null>(null);

  return (
    <div className="syn-stack">
      {actionNotice ? (
        <div className="syn-alert syn-alert-ok" role="status">
          {actionNotice}
        </div>
      ) : null}

      <section className="syn-card" aria-labelledby={fid("rollup-h")}>
        <div className="syn-stack">
          <h3 id={fid("rollup-h")} className="syn-title">{t("archive.actions_rollup_title")}</h3>
          {rErr ? <div className="syn-alert syn-alert-err" role="alert">{t(rErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildCompactRollupPayload({
                id: rId, tenantId: rTenant, projectId: rProject, nodeId: rNode, policyId: rPolicy,
                metricKind: rMetric, windowKind: rWindow,
                bucketStart: rStart, bucketEnd: rEnd, samplesText: rSamples,
              });
              if (!built.ok) { setRErr(built.errorKey); return; }
              setRErr(null);
              void onCompactRollup(built.payload).then((ok) => {
                if (ok) { setRId(""); setRSamples(""); }
              });
            }}
          >
            <div className="syn-grid">
              <ArchiveInput id={fid("r-id")} name="archive_rollup_id" label={t("archive.actions_rollup_id")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={rId} onChange={(e) => { setRErr(null); setRId(e.target.value); }} />
              <ArchiveInput id={fid("r-tenant")} name="archive_rollup_tenant" label={t("archive.policy_form_tenant")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={rTenant} onChange={(e) => { setRErr(null); setRTenant(e.target.value); }} />
              <ArchiveInput id={fid("r-proj")} name="archive_rollup_project" label={t("archive.policy_form_project")} mono required pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={rProject} onChange={(e) => { setRErr(null); setRProject(e.target.value); }} />
              <ArchiveInput id={fid("r-node")} name="archive_rollup_node" label={t("archive.policy_form_node")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={rNode} onChange={(e) => { setRErr(null); setRNode(e.target.value); }} />
              <ArchiveInput id={fid("r-pol")} name="archive_rollup_policy" label={t("archive.actions_rollup_policy")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={rPolicy} onChange={(e) => { setRErr(null); setRPolicy(e.target.value); }} />
              <div className="syn-field">
                <label className="syn-label" htmlFor={fid("r-metric")}>{t("archive.policy_form_metric")}</label>
                <select id={fid("r-metric")} name="archive_rollup_metric" className="syn-input" value={rMetric} onChange={(e) => { setRErr(null); setRMetric(e.target.value as ArchiveMetricKind); }}>
                  {ARCHIVE_METRIC_KINDS.map((m) => <option key={m} value={m}>{m}</option>)}
                </select>
              </div>
              <div className="syn-field">
                <label className="syn-label" htmlFor={fid("r-window")}>{t("archive.policy_form_window")}</label>
                <select id={fid("r-window")} name="archive_rollup_window" className="syn-input" value={rWindow} onChange={(e) => { setRErr(null); setRWindow(e.target.value as ArchiveWindowKind); }}>
                  {ARCHIVE_WINDOW_KINDS.map((w) => <option key={w} value={w}>{w}</option>)}
                </select>
              </div>
              <ArchiveInput id={fid("r-start")} name="archive_rollup_bucket_start" label={t("archive.actions_rollup_bucket_start")} mono required maxLength={64} autoComplete="off" value={rStart} onChange={(e) => { setRErr(null); setRStart(e.target.value); }} />
              <ArchiveInput id={fid("r-end")} name="archive_rollup_bucket_end" label={t("archive.actions_rollup_bucket_end")} mono required maxLength={64} autoComplete="off" value={rEnd} onChange={(e) => { setRErr(null); setREnd(e.target.value); }} />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("r-samples")}>{t("archive.actions_rollup_samples")}</label>
              <textarea id={fid("r-samples")} name="archive_rollup_samples" className="syn-input syn-textarea syn-mono" rows={3} placeholder="12.5&#10;18.0&#10;24.2" value={rSamples} onChange={(e) => { setRErr(null); setRSamples(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>
                {t("archive.actions_rollup_submit")}
              </button>
            </div>
          </form>
        </div>
      </section>

      <section className="syn-card" aria-labelledby={fid("snap-h")}>
        <div className="syn-stack">
          <h3 id={fid("snap-h")} className="syn-title">{t("archive.actions_snapshot_title")}</h3>
          {sErr ? <div className="syn-alert syn-alert-err" role="alert">{t(sErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildSealSnapshotPayload({
                snapshotId: sId, tenantId: sTenant, projectId: sProject, policyId: sPolicy,
                fromSeq: sFromSeq, toSeq: sToSeq, prevSnapshotSha256: sPrevSha,
              });
              if (!built.ok) { setSErr(built.errorKey); return; }
              setSErr(null);
              void onSealSnapshot(built.payload).then((ok) => {
                if (ok) { setSId(""); setSFromSeq(""); setSToSeq(""); setSPrevSha(""); }
              });
            }}
          >
            <div className="syn-grid">
              <ArchiveInput id={fid("s-id")} name="archive_snapshot_id" label={t("archive.actions_snapshot_id")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={sId} onChange={(e) => { setSErr(null); setSId(e.target.value); }} />
              <ArchiveInput id={fid("s-tenant")} name="archive_snapshot_tenant" label={t("archive.policy_form_tenant")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={sTenant} onChange={(e) => { setSErr(null); setSTenant(e.target.value); }} />
              <ArchiveInput id={fid("s-proj")} name="archive_snapshot_project" label={t("archive.policy_form_project")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={sProject} onChange={(e) => { setSErr(null); setSProject(e.target.value); }} />
              <ArchiveInput id={fid("s-pol")} name="archive_snapshot_policy" label={t("archive.actions_rollup_policy")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={sPolicy} onChange={(e) => { setSErr(null); setSPolicy(e.target.value); }} />
              <ArchiveInput id={fid("s-from")} name="archive_snapshot_from_seq" type="number" min={0} step={1} label={t("archive.actions_snapshot_from_seq")} value={sFromSeq} onChange={(e) => { setSErr(null); setSFromSeq(e.target.value); }} />
              <ArchiveInput id={fid("s-to")} name="archive_snapshot_to_seq" type="number" min={0} step={1} label={t("archive.actions_snapshot_to_seq")} value={sToSeq} onChange={(e) => { setSErr(null); setSToSeq(e.target.value); }} />
              <ArchiveInput id={fid("s-prev")} name="archive_snapshot_prev_sha" label={t("archive.actions_snapshot_prev_sha")} mono pattern={ARCHIVE_SHA256_PATTERN} maxLength={64} spellCheck={false} autoComplete="off" value={sPrevSha} onChange={(e) => { setSErr(null); setSPrevSha(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>
                {t("archive.actions_snapshot_submit")}
              </button>
            </div>
          </form>
        </div>
      </section>

      <section className="syn-card" aria-labelledby={fid("rep-h")}>
        <div className="syn-stack">
          <h3 id={fid("rep-h")} className="syn-title">{t("archive.actions_report_title")}</h3>
          {repErr ? <div className="syn-alert syn-alert-err" role="alert">{t(repErr)}</div> : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildGenerateReportPayload({
                reportId: repId, tenantId: repTenant, projectId: repProject, policyId: repPolicy,
                periodLabel: repPeriod, notes: repNotes,
              });
              if (!built.ok) { setRepErr(built.errorKey); return; }
              setRepErr(null);
              void onGenerateReport(built.payload).then((ok) => {
                if (ok) { setRepId(""); setRepNotes(""); }
              });
            }}
          >
            <div className="syn-grid">
              <ArchiveInput id={fid("rep-id")} name="archive_report_id" label={t("archive.actions_report_id")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={repId} onChange={(e) => { setRepErr(null); setRepId(e.target.value); }} />
              <ArchiveInput id={fid("rep-tenant")} name="archive_report_tenant" label={t("archive.policy_form_tenant")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={repTenant} onChange={(e) => { setRepErr(null); setRepTenant(e.target.value); }} />
              <ArchiveInput id={fid("rep-proj")} name="archive_report_project" label={t("archive.policy_form_project")} mono required pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={repProject} onChange={(e) => { setRepErr(null); setRepProject(e.target.value); }} />
              <ArchiveInput id={fid("rep-pol")} name="archive_report_policy" label={t("archive.actions_rollup_policy")} mono pattern={ARCHIVE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={repPolicy} onChange={(e) => { setRepErr(null); setRepPolicy(e.target.value); }} />
              <ArchiveInput id={fid("rep-period")} name="archive_report_period" label={t("archive.actions_report_period")} mono required pattern={ARCHIVE_PERIOD_PATTERN} maxLength={64} autoComplete="off" value={repPeriod} onChange={(e) => { setRepErr(null); setRepPeriod(e.target.value); }} />
            </div>
            <div className="syn-field">
              <label className="syn-label" htmlFor={fid("rep-notes")}>{t("archive.actions_report_notes")}</label>
              <textarea id={fid("rep-notes")} name="archive_report_notes" className="syn-input syn-textarea" rows={2} maxLength={1000} value={repNotes} onChange={(e) => { setRepErr(null); setRepNotes(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>
                {t("archive.actions_report_submit")}
              </button>
            </div>
          </form>
        </div>
      </section>
    </div>
  );
}
