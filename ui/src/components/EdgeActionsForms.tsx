import React, { useEffect, useId, useState } from "react";
import type {
  EdgeDNSRecordType,
  EdgeTLSMode,
  UpsertEdgeCertificateRequest,
  UpsertEdgeDNSRecordRequest,
  UpsertEdgeRouteRequest,
} from "../edgeApi";
import {
  EDGE_DNS_TYPES,
  EDGE_SLUG_PATTERN,
  EDGE_TLS_MODES,
  buildUpsertEdgeCertPayload,
  buildUpsertEdgeDNSPayload,
  buildUpsertEdgeRoutePayload,
  isValidEdgeRFC3339,
  isValidEdgeSlug,
  requiresEdgeDNSTier3,
  requiresEdgeRouteTier3,
} from "../edgeHelpers";
import { type TranslationKey, useI18n } from "../i18n";
import { EdgeInput } from "./EdgeForms";

export interface EdgeActionsFormsProps {
  moduleAvailable: boolean;
  busy: boolean;
  renewCertId: string | null;
  onCancelRenew: () => void;
  onUpsertRoute: (payload: UpsertEdgeRouteRequest) => Promise<boolean>;
  onUpsertDNS: (payload: UpsertEdgeDNSRecordRequest) => Promise<boolean>;
  onUpsertCert: (payload: UpsertEdgeCertificateRequest) => Promise<boolean>;
  onRenewCert: (id: string, notAfter: string) => Promise<boolean>;
  onImportLegacy: (projectId: string) => Promise<boolean>;
  actionNotice: string | null;
}

export function EdgeActionsForms({
  moduleAvailable,
  busy,
  renewCertId,
  onCancelRenew,
  onUpsertRoute,
  onUpsertDNS,
  onUpsertCert,
  onRenewCert,
  onImportLegacy,
  actionNotice,
}: EdgeActionsFormsProps): React.ReactElement {
  const { t } = useI18n();
  const uid = useId();
  const fid = (s: string): string => `${uid}-${s}`;

  const [routeId, setRouteId] = useState("");
  const [routeProject, setRouteProject] = useState("edge-lab");
  const [routeNode, setRouteNode] = useState("local-node");
  const [routeDomain, setRouteDomain] = useState("");
  const [routePath, setRoutePath] = useState("/");
  const [routeSvc, setRouteSvc] = useState("");
  const [routePort, setRoutePort] = useState("8080");
  const [routeTls, setRouteTls] = useState<EdgeTLSMode>("internal_only");
  const [routeStrip, setRouteStrip] = useState(false);
  const [routeApproval, setRouteApproval] = useState("");
  const [routeErr, setRouteErr] = useState<TranslationKey | null>(null);

  const [dnsId, setDnsId] = useState("");
  const [dnsProject, setDnsProject] = useState("edge-lab");
  const [dnsZone, setDnsZone] = useState("");
  const [dnsName, setDnsName] = useState("");
  const [dnsType, setDnsType] = useState<EdgeDNSRecordType>("A");
  const [dnsValue, setDnsValue] = useState("");
  const [dnsTtl, setDnsTtl] = useState("300");
  const [dnsProxied, setDnsProxied] = useState(false);
  const [dnsApproval, setDnsApproval] = useState("");
  const [dnsErr, setDnsErr] = useState<TranslationKey | null>(null);

  const [certId, setCertId] = useState("");
  const [certProject, setCertProject] = useState("edge-lab");
  const [certDomain, setCertDomain] = useState("");
  const [certMonitor, setCertMonitor] = useState("");
  const [certNotAfter, setCertNotAfter] = useState("");
  const [certAutoRenew, setCertAutoRenew] = useState(true);
  const [certErr, setCertErr] = useState<TranslationKey | null>(null);

  const [renewNotAfter, setRenewNotAfter] = useState("");
  const [renewErr, setRenewErr] = useState<TranslationKey | null>(null);

  const [legacyProject, setLegacyProject] = useState("edge-lab");
  const [legacyErr, setLegacyErr] = useState<TranslationKey | null>(null);

  useEffect(
    () => () => {
      setRouteApproval("");
      setDnsApproval("");
    },
    []
  );

  const routeTier3 = requiresEdgeRouteTier3(routeTls);
  const dnsTier3 = requiresEdgeDNSTier3(dnsName, dnsZone, dnsProxied);

  return (
    <div className="syn-stack">
      {actionNotice ? (
        <div className="syn-alert syn-alert-ok" role="status">
          {actionNotice}
        </div>
      ) : null}

      <section className="syn-card" aria-labelledby={fid("route-h")}>
        <div className="syn-stack">
          <h3 id={fid("route-h")} className="syn-title">
            {t("edge.actions_route_title")}
          </h3>
          {routeTier3 ? (
            <div className="syn-alert syn-alert-warn" role="note">
              {t("edge.actions_route_tier_hint")}
            </div>
          ) : null}
          {routeErr ? (
            <div className="syn-alert syn-alert-err" role="alert">
              {t(routeErr)}
            </div>
          ) : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildUpsertEdgeRoutePayload({
                routeId,
                projectId: routeProject,
                nodeId: routeNode,
                domain: routeDomain,
                pathPrefix: routePath,
                upstreamService: routeSvc,
                upstreamPort: Number(routePort),
                tlsMode: routeTls,
                stripPrefix: routeStrip,
                approvalId: routeApproval,
                requireTier3: routeTier3,
              });
              setRouteApproval("");
              if (!built.ok) {
                setRouteErr(built.errorKey);
                return;
              }
              setRouteErr(null);
              void onUpsertRoute(built.payload).then((ok) => {
                if (ok) {
                  setRouteId("");
                  setRouteDomain("");
                  setRouteSvc("");
                }
              });
            }}
          >
            <div className="syn-grid">
              <EdgeInput id={fid("r-id")} name="edge_route_id" label={t("edge.actions_route_id")} mono required pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={routeId} onChange={(e) => { setRouteErr(null); setRouteId(e.target.value); }} />
              <EdgeInput id={fid("r-proj")} name="edge_route_project" label={t("edge.actions_project_id")} mono required pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={routeProject} onChange={(e) => { setRouteErr(null); setRouteProject(e.target.value); }} />
              <EdgeInput id={fid("r-node")} name="edge_route_node" label={t("edge.actions_node_id")} mono pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={routeNode} onChange={(e) => { setRouteErr(null); setRouteNode(e.target.value); }} />
              <EdgeInput id={fid("r-dom")} name="edge_route_domain" label={t("edge.actions_domain")} mono required maxLength={253} autoComplete="off" value={routeDomain} onChange={(e) => { setRouteErr(null); setRouteDomain(e.target.value); }} />
              <EdgeInput id={fid("r-path")} name="edge_route_path" label={t("edge.actions_path_prefix")} mono maxLength={256} autoComplete="off" value={routePath} onChange={(e) => { setRouteErr(null); setRoutePath(e.target.value); }} />
              <EdgeInput id={fid("r-svc")} name="edge_route_upstream" label={t("edge.actions_upstream_svc")} mono required pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={routeSvc} onChange={(e) => { setRouteErr(null); setRouteSvc(e.target.value); }} />
              <EdgeInput id={fid("r-port")} name="edge_route_port" type="number" min={1} max={65535} label={t("edge.actions_upstream_port")} required value={routePort} onChange={(e) => { setRouteErr(null); setRoutePort(e.target.value); }} />
              <div className="syn-field">
                <label className="syn-label" htmlFor={fid("r-tls")}>{t("edge.actions_tls_mode")}</label>
                <select id={fid("r-tls")} name="edge_route_tls" className="syn-input" value={routeTls} onChange={(e) => { setRouteErr(null); setRouteTls(e.target.value as EdgeTLSMode); }}>
                  {EDGE_TLS_MODES.map((m) => <option key={m} value={m}>{m}</option>)}
                </select>
              </div>
              <EdgeInput id={fid("r-apr")} name="edge_route_approval" label={t("edge.actions_approval_id")} mono maxLength={128} autoComplete="off" value={routeApproval} onChange={(e) => { setRouteErr(null); setRouteApproval(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <label className="syn-checkbox-row" htmlFor={fid("r-strip")}>
                <input id={fid("r-strip")} name="edge_route_strip" type="checkbox" checked={routeStrip} onChange={(e) => setRouteStrip(e.target.checked)} />
                <span>{t("edge.actions_strip_prefix")}</span>
              </label>
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>
                {t("edge.actions_route_submit")}
              </button>
            </div>
          </form>
        </div>
      </section>

      <section className="syn-card" aria-labelledby={fid("dns-h")}>
        <div className="syn-stack">
          <h3 id={fid("dns-h")} className="syn-title">
            {t("edge.actions_dns_title")}
          </h3>
          {dnsTier3 ? (
            <div className="syn-alert syn-alert-warn" role="note">
              {t("edge.actions_dns_tier_hint")}
            </div>
          ) : null}
          {dnsErr ? (
            <div className="syn-alert syn-alert-err" role="alert">
              {t(dnsErr)}
            </div>
          ) : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildUpsertEdgeDNSPayload({
                recordId: dnsId,
                projectId: dnsProject,
                zone: dnsZone,
                name: dnsName,
                recordType: dnsType,
                value: dnsValue,
                ttlSeconds: Number(dnsTtl),
                proxied: dnsProxied,
                approvalId: dnsApproval,
                requireTier3: dnsTier3,
              });
              setDnsApproval("");
              if (!built.ok) {
                setDnsErr(built.errorKey);
                return;
              }
              setDnsErr(null);
              void onUpsertDNS(built.payload).then((ok) => {
                if (ok) {
                  setDnsId("");
                  setDnsName("");
                  setDnsValue("");
                }
              });
            }}
          >
            <div className="syn-grid">
              <EdgeInput id={fid("d-id")} name="edge_dns_id" label={t("edge.actions_dns_id")} mono required pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={dnsId} onChange={(e) => { setDnsErr(null); setDnsId(e.target.value); }} />
              <EdgeInput id={fid("d-proj")} name="edge_dns_project" label={t("edge.actions_project_id")} mono required pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={dnsProject} onChange={(e) => { setDnsErr(null); setDnsProject(e.target.value); }} />
              <EdgeInput id={fid("d-zone")} name="edge_dns_zone" label={t("edge.actions_dns_zone")} mono required maxLength={253} autoComplete="off" value={dnsZone} onChange={(e) => { setDnsErr(null); setDnsZone(e.target.value); }} />
              <EdgeInput id={fid("d-name")} name="edge_dns_name" label={t("edge.actions_dns_name")} mono required maxLength={253} autoComplete="off" value={dnsName} onChange={(e) => { setDnsErr(null); setDnsName(e.target.value); }} />
              <div className="syn-field">
                <label className="syn-label" htmlFor={fid("d-type")}>{t("edge.actions_dns_type")}</label>
                <select id={fid("d-type")} name="edge_dns_type" className="syn-input" value={dnsType} onChange={(e) => { setDnsErr(null); setDnsType(e.target.value as EdgeDNSRecordType); }}>
                  {EDGE_DNS_TYPES.map((tp) => <option key={tp} value={tp}>{tp}</option>)}
                </select>
              </div>
              <EdgeInput id={fid("d-val")} name="edge_dns_value" label={t("edge.actions_dns_value")} mono required maxLength={255} autoComplete="off" value={dnsValue} onChange={(e) => { setDnsErr(null); setDnsValue(e.target.value); }} />
              <EdgeInput id={fid("d-ttl")} name="edge_dns_ttl" type="number" min={60} max={86400} label={t("edge.actions_dns_ttl")} required value={dnsTtl} onChange={(e) => { setDnsErr(null); setDnsTtl(e.target.value); }} />
              <EdgeInput id={fid("d-apr")} name="edge_dns_approval" label={t("edge.actions_approval_id")} mono maxLength={128} autoComplete="off" value={dnsApproval} onChange={(e) => { setDnsErr(null); setDnsApproval(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <label className="syn-checkbox-row" htmlFor={fid("d-proxied")}>
                <input id={fid("d-proxied")} name="edge_dns_proxied" type="checkbox" checked={dnsProxied} onChange={(e) => setDnsProxied(e.target.checked)} />
                <span>{t("edge.actions_dns_proxied")}</span>
              </label>
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>
                {t("edge.actions_dns_submit")}
              </button>
            </div>
          </form>
        </div>
      </section>

      <section className="syn-card" aria-labelledby={fid("cert-h")}>
        <div className="syn-stack">
          <h3 id={fid("cert-h")} className="syn-title">
            {t("edge.actions_cert_title")}
          </h3>
          {certErr ? (
            <div className="syn-alert syn-alert-err" role="alert">
              {t(certErr)}
            </div>
          ) : null}
          <form
            onSubmit={(ev) => {
              ev.preventDefault();
              const built = buildUpsertEdgeCertPayload({
                id: certId,
                projectId: certProject,
                domain: certDomain,
                monitorId: certMonitor,
                notAfter: certNotAfter,
                autoRenew: certAutoRenew,
              });
              if (!built.ok) {
                setCertErr(built.errorKey);
                return;
              }
              setCertErr(null);
              void onUpsertCert(built.payload).then((ok) => {
                if (ok) {
                  setCertId("");
                  setCertDomain("");
                  setCertNotAfter("");
                }
              });
            }}
          >
            <div className="syn-grid">
              <EdgeInput id={fid("c-id")} name="edge_cert_id" label={t("edge.actions_cert_id")} mono required pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={certId} onChange={(e) => { setCertErr(null); setCertId(e.target.value); }} />
              <EdgeInput id={fid("c-proj")} name="edge_cert_project" label={t("edge.actions_project_id")} mono pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={certProject} onChange={(e) => { setCertErr(null); setCertProject(e.target.value); }} />
              <EdgeInput id={fid("c-dom")} name="edge_cert_domain" label={t("edge.actions_domain")} mono required maxLength={253} autoComplete="off" value={certDomain} onChange={(e) => { setCertErr(null); setCertDomain(e.target.value); }} />
              <EdgeInput id={fid("c-mon")} name="edge_cert_monitor" label={t("edge.actions_cert_monitor")} mono pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={certMonitor} onChange={(e) => { setCertErr(null); setCertMonitor(e.target.value); }} />
              <EdgeInput id={fid("c-exp")} name="edge_cert_not_after" label={t("edge.actions_cert_not_after")} mono required maxLength={64} autoComplete="off" placeholder="2027-02-01T00:00:00Z" value={certNotAfter} onChange={(e) => { setCertErr(null); setCertNotAfter(e.target.value); }} />
            </div>
            <div className="syn-actions">
              <label className="syn-checkbox-row" htmlFor={fid("c-auto")}>
                <input id={fid("c-auto")} name="edge_cert_auto_renew" type="checkbox" checked={certAutoRenew} onChange={(e) => setCertAutoRenew(e.target.checked)} />
                <span>{t("edge.actions_cert_auto_renew")}</span>
              </label>
              <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy}>
                {t("edge.actions_cert_submit")}
              </button>
            </div>
          </form>

          {renewCertId ? (
            <form
              onSubmit={(ev) => {
                ev.preventDefault();
                if (!isValidEdgeRFC3339(renewNotAfter)) {
                  setRenewErr("edge.val_not_after");
                  return;
                }
                setRenewErr(null);
                void onRenewCert(renewCertId, renewNotAfter).then((ok) => {
                  if (ok) {
                    setRenewNotAfter("");
                    onCancelRenew();
                  }
                });
              }}
            >
              <div className="syn-grid">
                <EdgeInput id="edge-renew-not-after" name="edge_renew_not_after" label={t("edge.actions_renew_title", { id: renewCertId })} mono required maxLength={64} autoComplete="off" placeholder="2027-06-01T00:00:00Z" value={renewNotAfter} onChange={(e) => { setRenewErr(null); setRenewNotAfter(e.target.value); }} />
              </div>
              {renewErr ? <div className="syn-alert syn-alert-err" role="alert">{t(renewErr)}</div> : null}
              <div className="syn-actions">
                <button className="syn-btn syn-btn-primary syn-btn-sm" type="submit" disabled={busy || !moduleAvailable}>{t("edge.actions_renew_submit")}</button>
                <button className="syn-btn syn-btn-sm" type="button" disabled={busy} onClick={() => { setRenewNotAfter(""); onCancelRenew(); }}>{t("edge.form_cancel")}</button>
              </div>
            </form>
          ) : null}

          <div className="syn-stack">
            <h4 className="syn-title">{t("edge.actions_legacy_title")}</h4>
            <p className="syn-subtitle">{t("edge.actions_legacy_hint")}</p>
            {legacyErr ? <div className="syn-alert syn-alert-err" role="alert">{t(legacyErr)}</div> : null}
            <form
              onSubmit={(ev) => {
                ev.preventDefault();
                if (!isValidEdgeSlug(legacyProject)) {
                  setLegacyErr("edge.val_slug");
                  return;
                }
                setLegacyErr(null);
                void onImportLegacy(legacyProject);
              }}
            >
              <div className="syn-actions">
                <div className="syn-field">
                  <label className="syn-label" htmlFor={fid("leg-proj")}>{t("edge.actions_project_id")}</label>
                  <input id={fid("leg-proj")} name="edge_legacy_project" className="syn-input syn-mono" required pattern={EDGE_SLUG_PATTERN} maxLength={64} autoComplete="off" value={legacyProject} onChange={(e) => { setLegacyErr(null); setLegacyProject(e.target.value); }} />
                </div>
                <button className="syn-btn syn-btn-sm syn-align-end" type="submit" disabled={busy || !moduleAvailable}>
                  {t("edge.actions_legacy_submit")}
                </button>
              </div>
            </form>
          </div>
        </div>
      </section>
    </div>
  );
}
