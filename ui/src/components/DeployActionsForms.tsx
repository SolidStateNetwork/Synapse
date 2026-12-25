import React, { useEffect, useId, useState } from "react";
import type {
  DeployPipelineRecord,
  DeployReleaseRecord,
  DeployTopologyVerifyDriftResponse,
  ExecuteDeployRolloutRequest,
  ManualDeployRollbackRequest,
  TopologyBundle,
} from "../deployApi";
import {
  DEPLOY_DEFAULT_TOPOLOGY_SCHEMA,
  DEPLOY_SHA256_PATTERN,
  DEPLOY_SLUG_PATTERN,
  buildDeployRolloutPayload,
  buildManualDeployRollbackPayload,
  parseDeployTopologyDraft,
  requiresDeployTier3Approval,
  truncateDeployDigest,
  validateDeploySlug,
} from "../deployHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { DeployInput } from "./DeployForms";

export interface DeployRolloutAndRollbackSectionProps {
  pipeline: DeployPipelineRecord;
  releases: DeployReleaseRecord[];
  moduleAvailable: boolean;
  targetsAvailable: boolean;
  busyAction: boolean;
  rollbackResetSeq: number;
  actionNotice: string | null;
  onRollout: (payload: ExecuteDeployRolloutRequest) => Promise<void>;
  onRequestRollback: (payload: ManualDeployRollbackRequest) => void;
}

export function DeployRolloutAndRollbackSection({
  pipeline,
  releases,
  moduleAvailable,
  targetsAvailable,
  busyAction,
  rollbackResetSeq,
  actionNotice,
  onRollout,
  onRequestRollback,
}: DeployRolloutAndRollbackSectionProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const [artifactRef, setArtifactRef] = useState("");
  const [artifactSha256, setArtifactSha256] = useState("");
  const [rolloutApprovalId, setRolloutApprovalId] = useState("");
  const [allowSameDigest, setAllowSameDigest] = useState(false);
  const [summary, setSummary] = useState("");
  const [targetReleaseId, setTargetReleaseId] = useState("");
  const [rollbackApprovalId, setRollbackApprovalId] = useState("");
  const [reason, setReason] = useState("");
  const [verifyCanary, setVerifyCanary] = useState(true);
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => {
    setRollbackApprovalId("");
  }, [rollbackResetSeq, pipeline.id]);

  useEffect(() => {
    setRolloutApprovalId("");
    setArtifactRef("");
    setArtifactSha256("");
    setSummary("");
    setTargetReleaseId("");
    setReason("");
    setValError(null);
  }, [pipeline.id]);

  useEffect(
    () => () => {
      setRolloutApprovalId("");
      setRollbackApprovalId("");
    },
    []
  );

  const requireTier3 = requiresDeployTier3Approval(
    pipeline.environment,
    pipeline.strategy,
    pipeline.target_nodes?.length ?? 0
  );
  const canMutateLive = moduleAvailable && targetsAvailable && !busyAction;
  const fid = (suffix: string): string => `${uid}-${suffix}`;

  return (
    <section className="syn-card" aria-labelledby="deploy-actions-heading">
      <div className="syn-stack">
        <div>
          <h3 id="deploy-actions-heading" className="syn-title">
            {t("deploy.rollout_title", { pipeline: pipeline.id })}
          </h3>
          <p className="syn-subtitle">{t("deploy.rollout_subtitle")}</p>
        </div>
        {requireTier3 ? (
          <div className="syn-alert syn-alert-warn" role="note">
            {t("deploy.rollout_tier_hint")}
          </div>
        ) : null}
        <form
          onSubmit={(ev) => {
            ev.preventDefault();
            const built = buildDeployRolloutPayload({
              artifactRef,
              artifactSha256,
              approvalId: rolloutApprovalId,
              autonomyTier: requireTier3 ? "TIER_3_SUPERVISED" : "TIER_2_WORKSPACE_JAIL",
              requireTier3Approval: requireTier3,
              allowSameDigest,
              summary,
            });
            setRolloutApprovalId("");
            if (!built.ok) {
              setValError(built.errorKey);
              return;
            }
            setValError(null);
            void onRollout(built.payload);
          }}
        >
          <div className="syn-grid">
            <DeployInput
              id="deploy-rollout-artifact-ref"
              name="deploy_artifact_ref"
              label={t("deploy.rollout_artifact_ref_label")}
              mono
              required
              maxLength={512}
              spellCheck={false}
              autoComplete="off"
              value={artifactRef}
              onChange={(ev) => {
                setValError(null);
                setArtifactRef(ev.target.value);
              }}
            />
            <DeployInput
              id="deploy-rollout-artifact-sha"
              name="deploy_artifact_sha256"
              label={t("deploy.rollout_artifact_sha_label")}
              mono
              required
              pattern={DEPLOY_SHA256_PATTERN}
              maxLength={64}
              spellCheck={false}
              autoComplete="off"
              value={artifactSha256}
              onChange={(ev) => {
                setValError(null);
                setArtifactSha256(ev.target.value);
              }}
            />
            <DeployInput
              id="deploy-rollout-approval-id"
              name="deploy_rollout_approval_id"
              label={t("deploy.rollout_approval_label")}
              mono
              autoComplete="off"
              spellCheck={false}
              value={rolloutApprovalId}
              onChange={(ev) => {
                setValError(null);
                setRolloutApprovalId(ev.target.value);
              }}
            />
            <DeployInput
              id={fid("rollout-summary")}
              name="deploy_rollout_summary"
              label={t("deploy.rollout_summary_label")}
              maxLength={256}
              autoComplete="off"
              value={summary}
              onChange={(ev) => {
                setValError(null);
                setSummary(ev.target.value);
              }}
            />
          </div>
          <div className="syn-actions">
            <label className="syn-checkbox-row">
              <input
                type="checkbox"
                name="deploy_allow_same_digest"
                checked={allowSameDigest}
                onChange={(ev) => setAllowSameDigest(ev.target.checked)}
              />
              <span>{t("deploy.rollout_allow_same_label")}</span>
            </label>
          </div>
          <div className="syn-actions">
            <button
              className="syn-btn syn-btn-primary syn-btn-sm"
              type="submit"
              disabled={!canMutateLive}
            >
              {busyAction ? t("deploy.rollout_running") : t("deploy.rollout_submit")}
            </button>
          </div>
        </form>

        <div className="syn-stack">
          <h4 className="syn-title">{t("deploy.rollback_heading")}</h4>
          <div className="syn-grid">
            <div className="syn-field">
              <label className="syn-label" htmlFor="deploy-rollback-target">
                {t("deploy.rollback_target_label")}
              </label>
              <select
                id="deploy-rollback-target"
                name="deploy_rollback_target"
                className="syn-input"
                value={targetReleaseId}
                onChange={(ev) => {
                  setValError(null);
                  setTargetReleaseId(ev.target.value);
                }}
              >
                <option value="">
                  {pipeline.last_known_good_release_id || "—"}
                </option>
                {releases.map((rel) => (
                  <option key={rel.id} value={rel.id}>
                    #{rel.release_number} — {truncateDeployDigest(rel.artifact_sha256, 8)}
                  </option>
                ))}
              </select>
            </div>
            <DeployInput
              id="deploy-rollback-approval-id"
              name="deploy_rollback_approval_id"
              label={t("deploy.rollback_approval_label")}
              mono
              autoComplete="off"
              spellCheck={false}
              value={rollbackApprovalId}
              onChange={(ev) => {
                setValError(null);
                setRollbackApprovalId(ev.target.value);
              }}
            />
            <DeployInput
              id={fid("rollback-reason")}
              name="deploy_rollback_reason"
              label={t("deploy.rollback_reason_label")}
              maxLength={256}
              autoComplete="off"
              value={reason}
              onChange={(ev) => {
                setValError(null);
                setReason(ev.target.value);
              }}
            />
          </div>
          <div className="syn-actions">
            <label className="syn-checkbox-row">
              <input
                type="checkbox"
                name="deploy_rollback_verify_canary"
                checked={verifyCanary}
                onChange={(ev) => setVerifyCanary(ev.target.checked)}
              />
              <span>{t("deploy.rollback_verify_canary_label")}</span>
            </label>
          </div>
          <div className="syn-actions">
            <button
              id="deploy-rollback-btn"
              className="syn-btn syn-btn-sm"
              type="button"
              disabled={!canMutateLive}
              onClick={() => {
                const built = buildManualDeployRollbackPayload({
                  targetReleaseId,
                  approvalId: rollbackApprovalId,
                  autonomyTier: requireTier3 ? "TIER_3_SUPERVISED" : "TIER_2_WORKSPACE_JAIL",
                  reason,
                  verifyCanary,
                  requireTier3Approval: false,
                });
                if (!built.ok) {
                  setValError(built.errorKey);
                  return;
                }
                setValError(null);
                onRequestRollback(built.payload);
              }}
            >
              {busyAction ? t("deploy.rollback_running") : t("deploy.rollback_submit")}
            </button>
          </div>
        </div>

        {valError ? (
          <div className="syn-alert syn-alert-err" role="alert">
            {t(valError)}
          </div>
        ) : null}
        {actionNotice ? (
          <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
            {actionNotice}
          </div>
        ) : null}
      </div>
    </section>
  );
}

export interface DeployTopologySectionProps {
  defaultProjectId: string;
  moduleAvailable: boolean;
  busy: boolean;
  signedNotice: string | null;
  driftResult: DeployTopologyVerifyDriftResponse | null;
  onSign: (projectId: string, bundle: TopologyBundle) => Promise<TopologyBundle | null>;
  onVerifyDrift: (projectId: string, bundle: TopologyBundle) => Promise<void>;
}

export function DeployTopologySection({
  defaultProjectId,
  moduleAvailable,
  busy,
  signedNotice,
  driftResult,
  onSign,
  onVerifyDrift,
}: DeployTopologySectionProps): React.ReactElement {
  const { t, formatNumber } = useI18n();
  const [projectId, setProjectId] = useState(defaultProjectId);
  const [bundleJson, setBundleJson] = useState(() =>
    JSON.stringify(
      {
        schema_version: DEPLOY_DEFAULT_TOPOLOGY_SCHEMA,
        project_id: defaultProjectId || "edge-lab",
        services: [],
        active_cartridges: [],
        routes: [],
      },
      null,
      2
    )
  );
  const [valError, setValError] = useState<TranslationKey | null>(null);

  useEffect(() => {
    if (defaultProjectId && !projectId) setProjectId(defaultProjectId);
  }, [defaultProjectId, projectId]);

  const parseInputs = (): { cleanProject: string; bundle: TopologyBundle } | null => {
    const cleanProject = validateDeploySlug(projectId);
    if (!cleanProject) {
      setValError("deploy.val_project_id");
      return null;
    }
    const parsed = parseDeployTopologyDraft(bundleJson);
    if (!parsed.ok) {
      setValError(parsed.errorKey);
      return null;
    }
    setValError(null);
    return { cleanProject, bundle: parsed.bundle };
  };

  return (
    <section className="syn-card" aria-labelledby="deploy-topology-heading">
      <div className="syn-stack">
        <div>
          <h3 id="deploy-topology-heading" className="syn-title">
            {t("deploy.topology_title")}
          </h3>
          <p className="syn-subtitle">{t("deploy.topology_subtitle")}</p>
        </div>
        <div className="syn-grid">
          <DeployInput
            id="deploy-topology-project"
            name="deploy_topology_project_id"
            label={t("deploy.topology_project_label")}
            mono
            pattern={DEPLOY_SLUG_PATTERN}
            spellCheck={false}
            autoComplete="off"
            value={projectId}
            onChange={(ev) => {
              setValError(null);
              setProjectId(ev.target.value);
            }}
          />
        </div>
        <div className="syn-field">
          <label className="syn-label" htmlFor="deploy-topology-json">
            {t("deploy.topology_json_label")}
          </label>
          <textarea
            id="deploy-topology-json"
            name="deploy_topology_json"
            className="syn-input syn-mono"
            rows={6}
            spellCheck={false}
            value={bundleJson}
            onChange={(ev) => {
              setValError(null);
              setBundleJson(ev.target.value);
            }}
          />
        </div>
        {valError ? (
          <div className="syn-alert syn-alert-err" role="alert">
            {t(valError)}
          </div>
        ) : null}
        {signedNotice ? (
          <div className="syn-alert syn-alert-ok" role="status" aria-live="polite">
            {signedNotice}
          </div>
        ) : null}
        <div className="syn-actions">
          <button
            className="syn-btn syn-btn-sm"
            type="button"
            disabled={busy}
            onClick={() => {
              const ok = parseInputs();
              if (!ok) return;
              void onSign(ok.cleanProject, ok.bundle).then((signed) => {
                if (signed) setBundleJson(JSON.stringify(signed, null, 2));
              });
            }}
          >
            {busy ? t("deploy.topology_signing") : t("deploy.topology_sign_button")}
          </button>
          <button
            className="syn-btn syn-btn-primary syn-btn-sm"
            type="button"
            disabled={busy || !moduleAvailable}
            onClick={() => {
              const ok = parseInputs();
              if (!ok) return;
              void onVerifyDrift(ok.cleanProject, ok.bundle);
            }}
          >
            {busy ? t("deploy.topology_verifying") : t("deploy.topology_verify_button")}
          </button>
        </div>
        {driftResult ? (
          <div className="syn-stack" role="status" aria-live="polite">
            <div className="syn-actions">
              <span
                className={`syn-badge ${driftResult.signature_valid ? "syn-badge-ok" : "syn-badge-err"} syn-nowrap`}
              >
                {driftResult.signature_valid
                  ? t("deploy.topology_sig_valid")
                  : t("deploy.topology_sig_invalid")}
              </span>
              <span
                className={`syn-badge ${driftResult.drift_detected ? "syn-badge-warn" : "syn-badge-ok"} syn-nowrap`}
              >
                {driftResult.drift_detected
                  ? t("deploy.topology_drift_yes", {
                      count: formatNumber(driftResult.total_changes),
                    })
                  : t("deploy.topology_drift_no")}
              </span>
            </div>
            <div className="syn-subtitle syn-mono syn-ref syn-project-id">
              {t("deploy.topology_diff_services")}: +{driftResult.services_to_add.length} / ~
              {driftResult.services_to_update.length} / -{driftResult.services_to_remove.length} ·{" "}
              {t("deploy.topology_diff_cartridges")}: +{driftResult.cartridges_to_add.length} / -
              {driftResult.cartridges_to_remove.length} · {t("deploy.topology_diff_routes")}: +
              {driftResult.routes_to_add.length} / ~{driftResult.routes_to_update.length} / -
              {driftResult.routes_to_remove.length}
            </div>
          </div>
        ) : null}
      </div>
    </section>
  );
}
