import React from "react";
import { useI18n } from "../i18n";
import type { GateCriterionResult, GateTrackReport } from "../readinessApi";
import { badgeClassForCriterionStatus, badgeClassForVerdict } from "../readinessHelpers";

export interface ReadinessTracksTableProps {
  tracks: GateTrackReport[];
}

function findCriterion(track: GateTrackReport, name: string): GateCriterionResult | undefined {
  return track.criteria.find((c) => c.name === name);
}

export function ReadinessTracksTable({ tracks }: ReadinessTracksTableProps): React.ReactElement {
  const { t, formatNumber } = useI18n();

  const criterionStatusLabel = (status: string | undefined): string => {
    switch (status) {
      case "passed":
        return t("readiness.status_passed");
      case "blocked":
        return t("readiness.status_blocked");
      case "pending_owner_signoff":
        return t("readiness.status_pending_owner_signoff");
      case "parallel_active":
        return t("readiness.status_parallel_active");
      default:
        return "—";
    }
  };

  const renderCriterionChip = (track: GateTrackReport, name: string, label: string, extra?: string): React.ReactElement => {
    const crit = findCriterion(track, name);
    const statusText = criterionStatusLabel(crit?.status);
    return (
      <li key={name}>
        <span className={`${badgeClassForCriterionStatus(crit?.status ?? "")} syn-nowrap`}>
          {label}: {statusText}
          {extra ? ` (${extra})` : ""}
        </span>
      </li>
    );
  };

  return (
    <section className="syn-card" aria-labelledby="readiness-tracks-heading">
      <div className="syn-stack">
        <div>
          <h3 id="readiness-tracks-heading" className="syn-title">{t("readiness.tracks_title")}</h3>
          <p className="syn-subtitle">{t("readiness.tracks_subtitle")}</p>
        </div>
        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("readiness.tracks_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("readiness.tracks_col_track")}</th>
                <th scope="col">{t("readiness.tracks_col_status")}</th>
                <th scope="col">{t("readiness.tracks_col_criteria")}</th>
                <th scope="col">{t("readiness.tracks_col_rollback")}</th>
                <th scope="col">{t("readiness.tracks_col_notes")}</th>
              </tr>
            </thead>
            <tbody>
              {tracks.length === 0 ? (
                <tr>
                  <td colSpan={5}>{t("readiness.tracks_empty")}</td>
                </tr>
              ) : (
                tracks.map((tr) => {
                  const standby = findCriterion(tr, "warm_standby");
                  const standbyExtra =
                    standby?.target_days !== undefined && standby.target_days > 0
                      ? t("readiness.standby_target", { days: formatNumber(standby.target_days) })
                      : undefined;
                  const shadowExtra = t("readiness.shadow_progress", {
                    observed: formatNumber(tr.observed_shadow_days),
                    target: formatNumber(tr.shadow_days_target),
                  });
                  return (
                    <tr key={tr.id}>
                      <td data-label={t("readiness.tracks_col_track")}>
                        <div className="syn-stack">
                          <span className="syn-mono syn-ref syn-nowrap">{tr.id}</span>
                          <span className="syn-badge syn-badge-muted syn-nowrap">{tr.phase}</span>
                        </div>
                      </td>
                      <td data-label={t("readiness.tracks_col_status")}>
                        <span className={`${badgeClassForVerdict(tr.verdict)} syn-nowrap`}>
                          {tr.verdict === "ready_for_owner_review"
                            ? t("readiness.verdict_ready_for_owner_review")
                            : t("readiness.verdict_blocked")}
                        </span>
                      </td>
                      <td data-label={t("readiness.tracks_col_criteria")}>
                        <ul className="syn-plain-list">
                          {renderCriterionChip(tr, "shadow_run", t("readiness.criterion_shadow_run"), shadowExtra)}
                          {renderCriterionChip(tr, "live_drill", t("readiness.criterion_live_drill"))}
                          {renderCriterionChip(tr, "rollback_plan", t("readiness.criterion_rollback_plan"))}
                          {renderCriterionChip(tr, "owner_signoff", t("readiness.criterion_owner_signoff"))}
                          {renderCriterionChip(tr, "warm_standby", t("readiness.criterion_warm_standby"), standbyExtra)}
                          {renderCriterionChip(tr, "blackbox_audit", t("readiness.criterion_blackbox_audit"))}
                        </ul>
                      </td>
                      <td data-label={t("readiness.tracks_col_rollback")}>
                        {tr.rollback_anchor ? (
                          <code className="syn-mono syn-ref">
                            {tr.rollback_anchor.split(/(?=[/#])/).map((seg, i) => (
                              <React.Fragment key={i}>
                                {i > 0 ? <wbr /> : null}
                                <span className="syn-nowrap">{seg}</span>
                              </React.Fragment>
                            ))}
                          </code>
                        ) : (
                          <code className="syn-mono syn-ref">—</code>
                        )}
                      </td>
                      <td data-label={t("readiness.tracks_col_notes")}>
                        {tr.reason_codes.length === 0 && tr.notes.length === 0 ? (
                          <span className="syn-subtitle">{t("readiness.tracks_notes_none")}</span>
                        ) : (
                          <ul className="syn-plain-list">
                            {tr.reason_codes.map((rc) => (
                              <li key={`rc-${rc}`}>
                                <code className="syn-mono syn-ref syn-nowrap">{rc}</code>
                              </li>
                            ))}
                            {tr.notes.map((note, idx) => (
                              <li key={`note-${idx}`}>{note}</li>
                            ))}
                          </ul>
                        )}
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </div>
    </section>
  );
}
