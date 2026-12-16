import React, { useCallback, useEffect, useRef, useState } from "react";
import {
  type HealthHostMetric,
  type HealthHostMetricsResponse,
  type HealthHostsResponse,
  badgeClassForHostOnline,
  requestApiV2,
} from "../api";
import {
  formatBytes,
  formatHealthyRatio,
  formatPercent,
  hostMetricsPath,
} from "../healthHelpers";
import { useI18n } from "../i18n";
import { cancelFormOnEscape, restoreFormFocus } from "../viewHelpers";

export interface HealthHostsSectionProps {
  refreshSignal: number;
  reloadToken: unknown;
}

const HISTORY_PAGE_LIMIT = 25;

export function HealthHostsSection({
  refreshSignal,
  reloadToken,
}: HealthHostsSectionProps): React.ReactElement {
  const { t, formatNumber, formatDateTime, localizeError } = useI18n();
  const [hosts, setHosts] = useState<HealthHostMetric[]>([]);
  const [hostsLoading, setHostsLoading] = useState(true);
  const [hostsError, setHostsError] = useState<string | null>(null);

  const [selectedNodeId, setSelectedNodeId] = useState<string | null>(null);
  const [historyMetrics, setHistoryMetrics] = useState<HealthHostMetric[]>([]);
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyError, setHistoryError] = useState<string | null>(null);

  const historyOpenerRef = useRef<HTMLButtonElement | null>(null);
  const closeButtonRef = useRef<HTMLButtonElement | null>(null);
  const focusedNodeRef = useRef<string | null>(null);
  const hostsReqSeqRef = useRef(0);
  const historyReqSeqRef = useRef(0);

  const loadHosts = useCallback(async () => {
    const seq = ++hostsReqSeqRef.current;
    setHostsLoading(true);
    try {
      const res = await requestApiV2<HealthHostsResponse>("/health/hosts");
      if (seq !== hostsReqSeqRef.current) return;
      setHosts(res.hosts || []);
      setHostsError(null);
    } catch (err) {
      if (seq !== hostsReqSeqRef.current) return;
      setHostsError(localizeError(err));
    } finally {
      if (seq === hostsReqSeqRef.current) {
        setHostsLoading(false);
      }
    }
  }, [localizeError]);

  const loadHistory = useCallback(
    async (nodeId: string) => {
      const seq = ++historyReqSeqRef.current;
      setHistoryLoading(true);
      setHistoryError(null);
      try {
        const res = await requestApiV2<HealthHostMetricsResponse>(
          hostMetricsPath(nodeId, HISTORY_PAGE_LIMIT)
        );
        if (seq !== historyReqSeqRef.current) return;
        setHistoryMetrics(res.metrics || []);
      } catch (err) {
        if (seq !== historyReqSeqRef.current) return;
        setHistoryMetrics([]);
        setHistoryError(localizeError(err));
      } finally {
        if (seq === historyReqSeqRef.current) {
          setHistoryLoading(false);
        }
      }
    },
    [localizeError]
  );

  useEffect(() => {
    void loadHosts();
  }, [loadHosts, refreshSignal, reloadToken]);

  useEffect(() => {
    if (!selectedNodeId) {
      historyReqSeqRef.current += 1;
      setHistoryMetrics([]);
      setHistoryError(null);
      setHistoryLoading(false);
      return;
    }
    void loadHistory(selectedNodeId);
  }, [loadHistory, selectedNodeId, refreshSignal, reloadToken]);

  useEffect(() => {
    if (selectedNodeId) {
      if (focusedNodeRef.current !== selectedNodeId) {
        focusedNodeRef.current = selectedNodeId;
        closeButtonRef.current?.focus();
      }
      return;
    }
    focusedNodeRef.current = null;
    if (historyOpenerRef.current) {
      restoreFormFocus(historyOpenerRef.current);
      historyOpenerRef.current = null;
    }
  }, [selectedNodeId]);

  function handleSelectHost(nodeId: string, opener: HTMLButtonElement): void {
    historyOpenerRef.current = opener;
    if (selectedNodeId === nodeId) {
      void loadHistory(nodeId);
      closeButtonRef.current?.focus();
      return;
    }
    setSelectedNodeId(nodeId);
  }

  function handleCloseHistory(): void {
    setSelectedNodeId(null);
  }

  return (
    <>
      <section className="syn-card" aria-labelledby="health-hosts-heading">
        <div className="syn-section-head">
          <div>
            <h3 id="health-hosts-heading" className="syn-title">
              {t("health.hosts_title")}
            </h3>
            <p className="syn-subtitle">{t("health.hosts_subtitle")}</p>
          </div>
          <div className="syn-actions">
            <span className="syn-badge syn-nowrap">
              {t("health.hosts_count_badge", { count: formatNumber(hosts.length) })}
            </span>
          </div>
        </div>

        {hostsError ? (
          <div className="syn-alert syn-alert-err" role="alert">
            {t("health.hosts_error", { error: hostsError })}
          </div>
        ) : null}

        {hostsLoading && hosts.length === 0 ? (
          <p className="syn-subtitle" role="status">
            {t("health.hosts_loading")}
          </p>
        ) : null}

        <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("health.hosts_region_label")}>
          <table className="syn-table syn-table-stack">
            <thead>
              <tr>
                <th scope="col">{t("health.hosts_col_node")}</th>
                <th scope="col">{t("health.hosts_col_status")}</th>
                <th scope="col">{t("health.hosts_col_cpu")}</th>
                <th scope="col">{t("health.hosts_col_ram")}</th>
                <th scope="col">{t("health.hosts_col_disk")}</th>
                <th scope="col">{t("health.hosts_col_services")}</th>
                <th scope="col">{t("health.hosts_col_containers")}</th>
                <th scope="col">{t("health.hosts_col_arch")}</th>
                <th scope="col">{t("health.hosts_col_snapshot")}</th>
                <th scope="col">{t("health.hosts_col_actions")}</th>
              </tr>
            </thead>
            <tbody>
              {hosts.length === 0 ? (
                <tr>
                  <td colSpan={10}>{t("health.hosts_empty")}</td>
                </tr>
              ) : (
                hosts.map((host) => {
                  const isSelected = selectedNodeId === host.node_id;
                  return (
                    <tr key={host.node_id}>
                      <td data-label={t("health.hosts_col_node")}>
                        <div>
                          <strong className="syn-mono syn-ref syn-project-id">{host.node_id}</strong>
                        </div>
                        {host.hostname ? (
                          <p className="syn-subtitle syn-mono syn-ref syn-project-id">
                            {host.hostname}
                          </p>
                        ) : null}
                      </td>
                      <td data-label={t("health.hosts_col_status")}>
                        <span className={`${badgeClassForHostOnline(host.online)} syn-nowrap`}>
                          {t(
                            host.online
                              ? "health.hosts_status_online"
                              : "health.hosts_status_offline"
                          )}
                        </span>
                      </td>
                      <td data-label={t("health.hosts_col_cpu")}>
                        <strong className="syn-nowrap">
                          {formatPercent(host.cpu_percent, formatNumber)}
                        </strong>
                      </td>
                      <td data-label={t("health.hosts_col_ram")}>
                        <div>
                          <strong className="syn-nowrap">
                            {formatPercent(host.ram_percent, formatNumber)}
                          </strong>
                        </div>
                        <p className="syn-subtitle syn-nowrap">
                          {formatBytes(host.ram_used_bytes, formatNumber)}
                          {" / "}
                          {formatBytes(host.ram_total_bytes, formatNumber)}
                        </p>
                      </td>
                      <td data-label={t("health.hosts_col_disk")}>
                        <div>
                          <strong className="syn-nowrap">
                            {formatPercent(host.disk_percent, formatNumber)}
                          </strong>
                        </div>
                        <p className="syn-subtitle syn-nowrap">
                          {formatBytes(host.disk_used_bytes, formatNumber)}
                          {" / "}
                          {formatBytes(host.disk_total_bytes, formatNumber)}
                        </p>
                      </td>
                      <td data-label={t("health.hosts_col_services")}>
                        <span className="syn-nowrap">
                          {formatHealthyRatio(
                            host.services_healthy,
                            host.services_total,
                            formatNumber
                          )}
                        </span>
                      </td>
                      <td data-label={t("health.hosts_col_containers")}>
                        <span className="syn-nowrap">
                          {formatHealthyRatio(
                            host.containers_healthy,
                            host.containers_total,
                            formatNumber
                          )}
                        </span>
                      </td>
                      <td data-label={t("health.hosts_col_arch")}>
                        <span className="syn-mono syn-nowrap">{host.os_arch || "—"}</span>
                      </td>
                      <td data-label={t("health.hosts_col_snapshot")}>
                        <span className="syn-mono syn-ref syn-project-id">
                          {formatDateTime(host.ts)}
                        </span>
                      </td>
                      <td data-label={t("health.hosts_col_actions")}>
                        <button
                          className={
                            isSelected
                              ? "syn-btn syn-btn-sm syn-btn-active syn-nowrap"
                              : "syn-btn syn-btn-sm syn-nowrap"
                          }
                          type="button"
                          aria-pressed={isSelected}
                          onClick={(ev) => handleSelectHost(host.node_id, ev.currentTarget)}
                        >
                          {t("health.hosts_action_history")}
                        </button>
                      </td>
                    </tr>
                  );
                })
              )}
            </tbody>
          </table>
        </div>
      </section>

      {selectedNodeId !== null ? (
        <section
          className="syn-card"
          aria-labelledby="health-host-history-heading"
          onKeyDown={(ev) => cancelFormOnEscape(ev.nativeEvent, false, handleCloseHistory)}
        >
          <div className="syn-section-head">
            <div>
              <h3 id="health-host-history-heading" className="syn-title">
                {t("health.hosts_history_title", { node: selectedNodeId })}
              </h3>
              <p className="syn-subtitle">
                {t("health.hosts_history_subtitle", { count: formatNumber(historyMetrics.length) })}
              </p>
            </div>
            <div className="syn-actions">
              <button
                ref={closeButtonRef}
                className="syn-btn syn-btn-sm syn-nowrap"
                type="button"
                onClick={handleCloseHistory}
              >
                {t("health.hosts_history_close")}
              </button>
            </div>
          </div>

          {historyError ? (
            <div className="syn-alert syn-alert-err" role="alert">
              {t("health.hosts_history_error", { node: selectedNodeId, error: historyError })}
            </div>
          ) : null}

          {historyLoading ? (
            <p className="syn-subtitle" role="status">
              {t("health.hosts_history_loading")}
            </p>
          ) : null}

          <div className="syn-table-wrap" role="region" tabIndex={0} aria-label={t("health.hosts_history_region_label", { node: selectedNodeId })}>
            <table className="syn-table syn-table-stack">
              <thead>
                <tr>
                  <th scope="col">{t("health.col_timestamp")}</th>
                  <th scope="col">{t("health.hosts_col_status")}</th>
                  <th scope="col">{t("health.hosts_col_cpu")}</th>
                  <th scope="col">{t("health.hosts_col_ram")}</th>
                  <th scope="col">{t("health.hosts_col_disk")}</th>
                  <th scope="col">{t("health.hosts_col_services")}</th>
                  <th scope="col">{t("health.hosts_col_containers")}</th>
                </tr>
              </thead>
              <tbody>
                {!historyLoading && historyMetrics.length === 0 ? (
                  <tr>
                    <td colSpan={7}>
                      {t("health.hosts_history_empty", { node: selectedNodeId })}
                    </td>
                  </tr>
                ) : (
                  historyMetrics.map((metric) => (
                    <tr key={metric.id}>
                      <td className="syn-mono syn-nowrap" data-label={t("health.col_timestamp")}>
                        {formatDateTime(metric.ts)}
                      </td>
                      <td data-label={t("health.hosts_col_status")}>
                        <span className={`${badgeClassForHostOnline(metric.online)} syn-nowrap`}>
                          {t(
                            metric.online
                              ? "health.hosts_status_online"
                              : "health.hosts_status_offline"
                          )}
                        </span>
                      </td>
                      <td data-label={t("health.hosts_col_cpu")}>
                        <span className="syn-nowrap">
                          {formatPercent(metric.cpu_percent, formatNumber)}
                        </span>
                      </td>
                      <td data-label={t("health.hosts_col_ram")}>
                        <span className="syn-nowrap">
                          {formatPercent(metric.ram_percent, formatNumber)}
                        </span>
                        <p className="syn-subtitle syn-nowrap">
                          {formatBytes(metric.ram_used_bytes, formatNumber)}
                          {" / "}
                          {formatBytes(metric.ram_total_bytes, formatNumber)}
                        </p>
                      </td>
                      <td data-label={t("health.hosts_col_disk")}>
                        <span className="syn-nowrap">
                          {formatPercent(metric.disk_percent, formatNumber)}
                        </span>
                        <p className="syn-subtitle syn-nowrap">
                          {formatBytes(metric.disk_used_bytes, formatNumber)}
                          {" / "}
                          {formatBytes(metric.disk_total_bytes, formatNumber)}
                        </p>
                      </td>
                      <td data-label={t("health.hosts_col_services")}>
                        <span className="syn-nowrap">
                          {formatHealthyRatio(
                            metric.services_healthy,
                            metric.services_total,
                            formatNumber
                          )}
                        </span>
                      </td>
                      <td data-label={t("health.hosts_col_containers")}>
                        <span className="syn-nowrap">
                          {formatHealthyRatio(
                            metric.containers_healthy,
                            metric.containers_total,
                            formatNumber
                          )}
                        </span>
                      </td>
                    </tr>
                  ))
                )}
              </tbody>
            </table>
          </div>
        </section>
      ) : null}
    </>
  );
}
