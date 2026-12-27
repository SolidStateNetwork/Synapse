import { ApiV2Error, type FetchLike, requestApiV2 } from "./api.ts";

export interface CockpitStatusSnapshot {
  applier_available: boolean;
  approvals_available: boolean;
  vault_available: boolean;
  loopback_http_allowed: boolean;
  metrics: string[];
  windows: string[];
  service_units_count: number;
  upgrade_plans_count: number;
  gateways_count: number;
  usage_exports_count: number;
  generated_at: string;
}

export interface CockpitChartBucket {
  bucket_start: string;
  bucket_end: string;
  value: number | null;
  sample_count: number;
}

export interface CockpitChartSummary {
  min: number | null;
  max: number | null;
  avg: number | null;
  latest: number | null;
  sum: number;
  count: number;
}

export interface CockpitChartSeries {
  metric: string;
  unit: string;
  window: string;
  aggregation: string;
  node_id?: string;
  buckets: CockpitChartBucket[];
  summary: CockpitChartSummary;
  generated_at: string;
}

export interface CockpitServiceUnit {
  id: string;
  project_id: string;
  node_id: string;
  unit_name: string;
  display_name: string;
  autonomy_tier: string;
  life_support: boolean;
  last_action: string;
  last_status: string;
  last_checkpoint_id: string;
  last_plan_sha256: string;
  updated_at: string;
}

export interface CockpitUpgradePlan {
  id: string;
  project_id: string;
  node_id: string;
  mode: string;
  reboot_policy: string;
  packages_json: string;
  package_count: number;
  autonomy_tier: string;
  plan_sha256: string;
  approval_id: string;
  checkpoint_id: string;
  status: string;
  actor: string;
  created_at: string;
  applied_at: string;
}

export interface CockpitGatewayCheck {
  id: string;
  gateway_id: string;
  gateway_kind: string;
  display_name: string;
  reachable: boolean;
  health_status: number;
  models_status: number;
  latency_ms: number;
  model_count: number;
  error_class: string;
  checked_at: string;
}

export interface CockpitGatewayView {
  id: string;
  kind: string;
  display_name: string;
  has_api_key: boolean;
  allow_loopback_http: boolean;
  enabled: boolean;
  updated_at: string;
  last_check?: CockpitGatewayCheck;
}

export interface CockpitUsageExport {
  id: string;
  tenant_id: string;
  period_start: string;
  period_end: string;
  format: string;
  total_ai_units: number;
  total_cost_micro_usd: number;
  host_metric_samples: number;
  probe_samples: number;
  archive_rollups: number;
  row_count: number;
  content_hash: string;
  actor: string;
  created_at: string;
}

export interface CockpitOverviewResponse {
  ok: boolean;
  status: CockpitStatusSnapshot;
  services: CockpitServiceUnit[];
  upgrades: CockpitUpgradePlan[];
  gateways: CockpitGatewayView[];
  gateway_checks: CockpitGatewayCheck[];
  usage_exports: CockpitUsageExport[];
}

export interface CockpitProbeResult {
  ok: boolean;
  reachable: boolean;
  kind: string;
  health_status: number;
  models_status: number;
  latency_ms: number;
  model_count: number;
  model_ids: string[];
  error_class: string;
}

export interface CockpitProbeResponse {
  ok: boolean;
  result: CockpitProbeResult;
  check: CockpitGatewayCheck;
}

export interface CockpitUsageExportResponse {
  ok: boolean;
  export: CockpitUsageExport;
  content_hash: string;
  row_count: number;
  total_ai_units: number;
  total_cost_micro_usd: number;
  total_cost_usd: string;
}

export interface CockpitDownloadResult {
  blob: Blob;
  filename: string;
  sha256: string;
  contentType: string;
}

export interface CockpitCallOpts {
  fetchImpl?: FetchLike;
}

export function getCockpitOverview(opts: CockpitCallOpts = {}): Promise<CockpitOverviewResponse> {
  return requestApiV2<CockpitOverviewResponse>("/cockpit", { fetchImpl: opts.fetchImpl });
}

export function getCockpitChart(
  params: { metric: string; window: string; node_id?: string },
  opts: CockpitCallOpts = {}
): Promise<{ ok: boolean; series: CockpitChartSeries }> {
  const q = new URLSearchParams({ metric: params.metric, window: params.window });
  if (params.node_id && params.node_id.trim()) q.set("node_id", params.node_id.trim());
  return requestApiV2<{ ok: boolean; series: CockpitChartSeries }>(
    `/cockpit/charts?${q.toString()}`,
    { fetchImpl: opts.fetchImpl }
  );
}

export function registerCockpitService(
  body: { project_id: string; node_id: string; unit_name: string; display_name: string },
  csrfToken: string
): Promise<{ ok: boolean; service: CockpitServiceUnit }> {
  return requestApiV2("/cockpit/services", { method: "POST", body, csrfToken });
}

export function deleteCockpitService(id: string, csrfToken: string): Promise<{ ok: boolean; deleted: string }> {
  return requestApiV2(`/cockpit/services/${encodeURIComponent(id)}`, { method: "DELETE", csrfToken });
}

export function executeCockpitServiceAction(
  id: string,
  body: { action: "reload" | "restart"; approval_id?: string },
  csrfToken: string
): Promise<{ ok: boolean; result: { unit: CockpitServiceUnit; checkpoint_id: string } }> {
  return requestApiV2(`/cockpit/services/${encodeURIComponent(id)}/action`, {
    method: "POST",
    body,
    csrfToken,
  });
}

export function createCockpitUpgrade(
  body: { project_id: string; node_id: string; mode: string; reboot_policy: string; packages: string[] },
  csrfToken: string
): Promise<{ ok: boolean; upgrade: CockpitUpgradePlan }> {
  return requestApiV2("/cockpit/upgrades", { method: "POST", body, csrfToken });
}

export function deleteCockpitUpgrade(id: string, csrfToken: string): Promise<{ ok: boolean; deleted: string }> {
  return requestApiV2(`/cockpit/upgrades/${encodeURIComponent(id)}`, { method: "DELETE", csrfToken });
}

export function applyCockpitUpgrade(
  id: string,
  approvalId: string,
  csrfToken: string
): Promise<{ ok: boolean; upgrade: CockpitUpgradePlan }> {
  return requestApiV2(`/cockpit/upgrades/${encodeURIComponent(id)}/apply`, {
    method: "POST",
    body: { approval_id: approvalId },
    csrfToken,
  });
}

export function createCockpitGateway(
  body: { kind: string; display_name: string; base_url: string; api_key?: string; allow_loopback_http: boolean },
  csrfToken: string
): Promise<{ ok: boolean; gateway: CockpitGatewayView }> {
  return requestApiV2("/cockpit/gateways", { method: "POST", body, csrfToken });
}

export function patchCockpitGateway(
  id: string,
  body: { enabled: boolean },
  csrfToken: string,
  opts: CockpitCallOpts = {}
): Promise<{ ok: boolean; gateway: CockpitGatewayView }> {
  return requestApiV2(`/cockpit/gateways/${encodeURIComponent(id)}`, {
    method: "PATCH",
    body: { enabled: Boolean(body.enabled) },
    csrfToken,
    fetchImpl: opts.fetchImpl,
  });
}

export function deleteCockpitGateway(id: string, csrfToken: string): Promise<{ ok: boolean; deleted: string }> {
  return requestApiV2(`/cockpit/gateways/${encodeURIComponent(id)}`, { method: "DELETE", csrfToken });
}

export function probeCockpitGateway(id: string, csrfToken: string): Promise<CockpitProbeResponse> {
  return requestApiV2<CockpitProbeResponse>(`/cockpit/gateways/${encodeURIComponent(id)}/probe`, {
    method: "POST",
    body: {},
    csrfToken,
  });
}

export function createUsageExport(
  body: { tenant_id: string; period_start: string; period_end: string; format: "json" | "csv" },
  csrfToken: string
): Promise<CockpitUsageExportResponse> {
  return requestApiV2<CockpitUsageExportResponse>("/usage-export", {
    method: "POST",
    body,
    csrfToken,
  });
}

export async function downloadUsageExportRaw(
  params: { tenant_id: string; period_start: string; period_end: string; format: "json" | "csv" },
  opts: CockpitCallOpts = {}
): Promise<CockpitDownloadResult> {
  const f = opts.fetchImpl ?? fetch;
  const q = new URLSearchParams({
    format: params.format,
    period_start: params.period_start,
    period_end: params.period_end,
  });
  if (params.tenant_id.trim()) q.set("tenant_id", params.tenant_id.trim());
  let resp: Response;
  try {
    resp = await f(`/api/v2/usage-export/download?${q.toString()}`, {
      method: "GET",
      credentials: "same-origin",
    });
  } catch (err) {
    throw new ApiV2Error(err instanceof Error ? err.message : "network error", {
      status: 0,
      isNetworkError: true,
    });
  }
  if (!resp.ok) {
    let serverErr = "";
    try {
      const data = (await resp.json()) as { error?: string };
      serverErr = typeof data.error === "string" ? data.error : "";
    } catch {
      serverErr = "";
    }
    throw new ApiV2Error(serverErr || `HTTP ${resp.status}`, { status: resp.status, serverError: serverErr });
  }
  const blob = await resp.blob();
  const sha = resp.headers.get("X-Synapse-Content-SHA256") ?? "";
  const disp = resp.headers.get("Content-Disposition") ?? "";
  const match = disp.match(/filename="([^"]+)"/);
  const safeTenant = (params.tenant_id.trim() || "default").replace(/[^A-Za-z0-9._-]+/g, "-");
  const fallbackName = `synapse-usage-${safeTenant}.${params.format}`;
  const rawName = match ? match[1] : fallbackName;
  const filename = (rawName.split(/[/\\]/).pop() ?? "").replace(/[^A-Za-z0-9._-]+/g, "-").replace(/^\.+/, "") || fallbackName;
  return {
    blob,
    filename,
    sha256: sha,
    contentType: resp.headers.get("Content-Type") ?? "",
  };
}
