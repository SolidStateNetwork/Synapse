// Pure validators, parsers, payload/query builders, and display helpers for /api/v2/archive* (0 any).
import type {
  ArchiveComplianceStatus,
  ArchiveDownloadResult,
  ArchiveMetricKind,
  ArchivePolicyRecord,
  ArchiveRollupSampleInput,
  ArchiveWindowKind,
  CompactArchiveRollupRequest,
  CreateArchivePolicyRequest,
  GenerateArchiveReportRequest,
  PruneArchiveRequest,
  SealArchiveSnapshotRequest,
  UpdateArchivePolicyRequest,
  VerifyArchiveSnapshotRequest,
} from "./archiveApi.ts";
import type { TranslationKey } from "./i18n/en.ts";

export const ARCHIVE_SLUG_PATTERN = "[A-Za-z0-9][A-Za-z0-9._\\-]{0,63}";
export const ARCHIVE_SHA256_PATTERN = "[0-9a-f]{64}";
export const ARCHIVE_PERIOD_PATTERN = "[\\x20-\\x7e]{1,64}";

export const ARCHIVE_METRIC_KINDS: readonly ArchiveMetricKind[] = [
  "cpu_pct",
  "ram_pct",
  "disk_pct",
  "availability_pct",
  "latency_ms",
];
export const ARCHIVE_WINDOW_KINDS: readonly ArchiveWindowKind[] = ["hourly", "daily", "monthly"];
export const ARCHIVE_COMPLIANCE_STATUSES: readonly ArchiveComplianceStatus[] = [
  "compliant",
  "attention_required",
  "non_compliant",
];
export const ARCHIVE_MIN_RETENTION_DAYS = 1;
export const ARCHIVE_MAX_RETENTION_DAYS = 3650;
export const ARCHIVE_MAX_SAMPLES = 5000;
export const ARCHIVE_MAX_NOTES_RUNES = 1000;

const SLUG_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
const SHA256_RE = /^[0-9a-f]{64}$/;
const CONTROL_CHAR_RE = /[\x00-\x1f\x7f-\x9f]/;
const PRINTABLE_ASCII_RE = /^[\x20-\x7e]{1,64}$/;
const RFC3339_UTC_RE = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?Z$/;
const IPV4_RE = /\b(?:\d{1,3}\.){3}\d{1,3}\b/;
const IPV6_CANDIDATE_RE = /(?:\[[0-9A-Fa-f:.]+\]|[0-9A-Fa-f]{0,4}(?::[0-9A-Fa-f]{0,4}){2,7})/;
const HOME_PATH_RE = /(?:\/home\/[A-Za-z0-9._-]+|\/Users\/[A-Za-z0-9._-]+)/;
const ABS_PATH_RE = /(?:^|\s)(?:\/[A-Za-z0-9._-]+|[A-Za-z]:\\)/;

export type ArchiveValidationResult<T> = { ok: true; payload: T } | { ok: false; errorKey: TranslationKey };

export interface ArchivePolicyFormState {
  id: string;
  tenantId: string;
  projectId: string;
  nodeId: string;
  name: string;
  metricKind: ArchiveMetricKind;
  windowKind: ArchiveWindowKind;
  retentionDays: string;
  enabled: boolean;
}

export const EMPTY_ARCHIVE_POLICY_FORM: ArchivePolicyFormState = {
  id: "",
  tenantId: "",
  projectId: "core-ops",
  nodeId: "local-node",
  name: "",
  metricKind: "cpu_pct",
  windowKind: "daily",
  retentionDays: "90",
  enabled: true,
};

export const hasArchiveControlChars = (raw: string): boolean => CONTROL_CHAR_RE.test(raw);

export function isValidArchiveSlug(raw: string): boolean {
  return Boolean(raw) && !hasArchiveControlChars(raw) && raw === raw.trim() && SLUG_RE.test(raw) && !raw.includes("..");
}

export const isValidArchiveSHA256 = (raw: string): boolean => SHA256_RE.test(raw);

export function isValidArchiveRetentionDays(n: number): boolean {
  return Number.isInteger(n) && n >= ARCHIVE_MIN_RETENTION_DAYS && n <= ARCHIVE_MAX_RETENTION_DAYS;
}

export function isValidArchivePeriodLabel(raw: string): boolean {
  if (!raw || hasArchiveControlChars(raw)) return false;
  const trimmed = raw.trim();
  if (!trimmed || Array.from(trimmed).length > 64 || !PRINTABLE_ASCII_RE.test(trimmed)) return false;
  if (trimmed.includes("://") || IPV4_RE.test(trimmed) || HOME_PATH_RE.test(trimmed) || ABS_PATH_RE.test(trimmed)) {
    return false;
  }
  const v6 = trimmed.match(IPV6_CANDIDATE_RE);
  if (v6 && (v6[0].includes("::") || (v6[0].match(/:/g)?.length ?? 0) >= 3)) return false;
  return true;
}

export function isValidArchiveUTCTimestamp(raw: string): boolean {
  return Boolean(raw) && !hasArchiveControlChars(raw) && RFC3339_UTC_RE.test(raw) && Number.isFinite(Date.parse(raw));
}

function validateSampleValue(value: unknown, metricKind: ArchiveMetricKind): number | null {
  if (typeof value !== "number" || !Number.isFinite(value) || value < 0) return null;
  if (metricKind.endsWith("_pct") && value > 100) return null;
  return value;
}

function isValidOptionalTimestamp(ts: string): boolean {
  if (!ts || hasArchiveControlChars(ts) || ts !== ts.trim()) return false;
  return Number.isFinite(Date.parse(ts));
}

export function parseArchiveSamplesText(
  raw: string,
  metricKind: ArchiveMetricKind
): ArchiveValidationResult<ArchiveRollupSampleInput[]> {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: false, errorKey: "archive.val_samples" };

  if (trimmed.startsWith("[")) {
    let parsed: unknown;
    try {
      parsed = JSON.parse(trimmed);
    } catch {
      return { ok: false, errorKey: "archive.val_samples" };
    }
    if (!Array.isArray(parsed) || parsed.length === 0 || parsed.length > ARCHIVE_MAX_SAMPLES) {
      return { ok: false, errorKey: "archive.val_samples" };
    }
    const out: ArchiveRollupSampleInput[] = [];
    for (const item of parsed) {
      if (typeof item === "number") {
        const val = validateSampleValue(item, metricKind);
        if (val === null) return { ok: false, errorKey: "archive.val_samples" };
        out.push({ value: val });
        continue;
      }
      if (typeof item !== "object" || item === null || Array.isArray(item)) {
        return { ok: false, errorKey: "archive.val_samples" };
      }
      const rec = item as Record<string, unknown>;
      if (Object.keys(rec).some((k) => k !== "ts" && k !== "value")) {
        return { ok: false, errorKey: "archive.val_samples" };
      }
      const val = validateSampleValue(rec.value, metricKind);
      if (val === null) return { ok: false, errorKey: "archive.val_samples" };
      if (rec.ts !== undefined) {
        if (typeof rec.ts !== "string" || !isValidOptionalTimestamp(rec.ts)) {
          return { ok: false, errorKey: "archive.val_samples" };
        }
        out.push({ ts: rec.ts, value: val });
      } else {
        out.push({ value: val });
      }
    }
    return { ok: true, payload: out };
  }

  const out: ArchiveRollupSampleInput[] = [];
  for (const line of trimmed.split(/\r?\n/)) {
    const clean = line.trim();
    if (!clean) continue;
    const parts = clean.split(",").map((p) => p.trim());
    if (parts.length === 1) {
      const val = validateSampleValue(Number(parts[0]), metricKind);
      if (parts[0] === "" || val === null) return { ok: false, errorKey: "archive.val_samples" };
      out.push({ value: val });
    } else if (parts.length === 2) {
      const val = validateSampleValue(Number(parts[1]), metricKind);
      if (!isValidOptionalTimestamp(parts[0]) || parts[1] === "" || val === null) {
        return { ok: false, errorKey: "archive.val_samples" };
      }
      out.push({ ts: parts[0], value: val });
    } else {
      return { ok: false, errorKey: "archive.val_samples" };
    }
    if (out.length > ARCHIVE_MAX_SAMPLES) return { ok: false, errorKey: "archive.val_samples" };
  }
  return out.length > 0 ? { ok: true, payload: out } : { ok: false, errorKey: "archive.val_samples" };
}

export const policyToForm = (pol: ArchivePolicyRecord): ArchivePolicyFormState => ({
  id: pol.id,
  tenantId: pol.tenant_id || "",
  projectId: pol.project_id,
  nodeId: pol.node_id || "local-node",
  name: pol.name,
  metricKind: pol.metric_kind,
  windowKind: pol.window_kind,
  retentionDays: String(pol.retention_days),
  enabled: pol.enabled,
});

function parsePositiveInt(raw: string): number {
  const clean = raw.trim();
  if (!/^\d+$/.test(clean)) return NaN;
  return Number(clean);
}

export function buildCreateArchivePolicyPayload(
  form: ArchivePolicyFormState
): ArchiveValidationResult<CreateArchivePolicyRequest> {
  const id = form.id.trim();
  const tenantId = form.tenantId.trim();
  const projectId = form.projectId.trim();
  const nodeId = form.nodeId.trim();
  const name = form.name.trim();
  const retention = parsePositiveInt(form.retentionDays);

  if (!isValidArchiveSlug(id) || id === "prune" || !isValidArchiveSlug(projectId)) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  if ((tenantId && !isValidArchiveSlug(tenantId)) || (nodeId && !isValidArchiveSlug(nodeId))) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  if (!name || Array.from(name).length > 120 || hasArchiveControlChars(form.name)) {
    return { ok: false, errorKey: "archive.val_name" };
  }
  if (!ARCHIVE_METRIC_KINDS.includes(form.metricKind) || !ARCHIVE_WINDOW_KINDS.includes(form.windowKind)) {
    return { ok: false, errorKey: "archive.val_metric_window" };
  }
  if (!isValidArchiveRetentionDays(retention)) {
    return { ok: false, errorKey: "archive.val_retention" };
  }
  const payload: CreateArchivePolicyRequest = {
    id,
    project_id: projectId,
    name,
    metric_kind: form.metricKind,
    window_kind: form.windowKind,
    retention_days: retention,
    enabled: form.enabled,
  };
  if (tenantId) payload.tenant_id = tenantId;
  if (nodeId) payload.node_id = nodeId;
  return { ok: true, payload };
}

export function buildUpdateArchivePolicyPayload(
  form: ArchivePolicyFormState
): ArchiveValidationResult<UpdateArchivePolicyRequest> {
  const nodeId = form.nodeId.trim();
  const name = form.name.trim();
  const retention = parsePositiveInt(form.retentionDays);

  if (nodeId && !isValidArchiveSlug(nodeId)) return { ok: false, errorKey: "archive.val_slug" };
  if (!name || Array.from(name).length > 120 || hasArchiveControlChars(form.name)) return { ok: false, errorKey: "archive.val_name" };
  if (!ARCHIVE_METRIC_KINDS.includes(form.metricKind) || !ARCHIVE_WINDOW_KINDS.includes(form.windowKind)) {
    return { ok: false, errorKey: "archive.val_metric_window" };
  }
  if (!isValidArchiveRetentionDays(retention)) return { ok: false, errorKey: "archive.val_retention" };
  const payload: UpdateArchivePolicyRequest = {
    name,
    metric_kind: form.metricKind,
    window_kind: form.windowKind,
    retention_days: retention,
    enabled: form.enabled,
  };
  if (nodeId) payload.node_id = nodeId;
  return { ok: true, payload };
}

export function buildPruneArchivePayload(policyId: string): ArchiveValidationResult<PruneArchiveRequest> {
  const clean = policyId.trim();
  if (!clean) return { ok: true, payload: {} };
  if (!isValidArchiveSlug(clean) || clean === "prune") return { ok: false, errorKey: "archive.val_slug" };
  return { ok: true, payload: { policy_id: clean } };
}

export function buildCompactRollupPayload(input: {
  id: string;
  tenantId: string;
  projectId: string;
  nodeId: string;
  policyId: string;
  metricKind: ArchiveMetricKind;
  windowKind: ArchiveWindowKind;
  bucketStart: string;
  bucketEnd: string;
  samplesText: string;
}): ArchiveValidationResult<CompactArchiveRollupRequest> {
  const id = input.id.trim();
  const tenantId = input.tenantId.trim();
  const projectId = input.projectId.trim();
  const nodeId = input.nodeId.trim();
  const policyId = input.policyId.trim();
  const start = input.bucketStart.trim();
  const end = input.bucketEnd.trim();

  if ((id && (!isValidArchiveSlug(id) || id === "compact")) || !isValidArchiveSlug(projectId)) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  if (
    (tenantId && !isValidArchiveSlug(tenantId)) ||
    (nodeId && !isValidArchiveSlug(nodeId)) ||
    (policyId && !isValidArchiveSlug(policyId))
  ) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  if (!ARCHIVE_METRIC_KINDS.includes(input.metricKind) || !ARCHIVE_WINDOW_KINDS.includes(input.windowKind)) {
    return { ok: false, errorKey: "archive.val_metric_window" };
  }
  const startMs = isValidArchiveUTCTimestamp(start) ? Date.parse(start) : NaN;
  const endMs = isValidArchiveUTCTimestamp(end) ? Date.parse(end) : NaN;
  if (!Number.isFinite(startMs) || !Number.isFinite(endMs) || Math.floor(startMs / 1000) >= Math.floor(endMs / 1000)) {
    return { ok: false, errorKey: "archive.val_bucket" };
  }
  const samples = parseArchiveSamplesText(input.samplesText, input.metricKind);
  if (!samples.ok) return samples;
  const payload: CompactArchiveRollupRequest = {
    project_id: projectId,
    metric_kind: input.metricKind,
    window_kind: input.windowKind,
    bucket_start: start,
    bucket_end: end,
    samples: samples.payload,
  };
  if (id) payload.id = id;
  if (tenantId) payload.tenant_id = tenantId;
  if (nodeId) payload.node_id = nodeId;
  if (policyId) payload.policy_id = policyId;
  return { ok: true, payload };
}

export function buildSealSnapshotPayload(input: {
  snapshotId: string;
  tenantId: string;
  projectId: string;
  policyId: string;
  fromSeq: string;
  toSeq: string;
  prevSnapshotSha256: string;
}): ArchiveValidationResult<SealArchiveSnapshotRequest> {
  const snapshotId = input.snapshotId.trim();
  const tenantId = input.tenantId.trim();
  const projectId = input.projectId.trim();
  const policyId = input.policyId.trim();
  const prevSha = input.prevSnapshotSha256.trim();

  if (snapshotId && (!isValidArchiveSlug(snapshotId) || snapshotId === "seal")) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  if (
    (tenantId && !isValidArchiveSlug(tenantId)) ||
    (projectId && !isValidArchiveSlug(projectId)) ||
    (policyId && !isValidArchiveSlug(policyId))
  ) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  const fromRaw = input.fromSeq.trim();
  const toRaw = input.toSeq.trim();
  const fromSeq = fromRaw ? parsePositiveInt(fromRaw) : 0;
  const toSeq = toRaw ? parsePositiveInt(toRaw) : 0;
  if (!Number.isInteger(fromSeq) || fromSeq < 0 || !Number.isInteger(toSeq) || toSeq < 0) {
    return { ok: false, errorKey: "archive.val_seq_range" };
  }
  if (fromSeq > 0 && toSeq > 0 && toSeq < fromSeq) {
    return { ok: false, errorKey: "archive.val_seq_range" };
  }
  if (prevSha && !isValidArchiveSHA256(prevSha)) {
    return { ok: false, errorKey: "archive.val_sha256" };
  }
  const payload: SealArchiveSnapshotRequest = {};
  if (snapshotId) payload.snapshot_id = snapshotId;
  if (tenantId) payload.tenant_id = tenantId;
  if (projectId) payload.project_id = projectId;
  if (policyId) payload.policy_id = policyId;
  if (fromSeq > 0) payload.from_seq = fromSeq;
  if (toSeq > 0) payload.to_seq = toSeq;
  if (prevSha) payload.prev_snapshot_sha256 = prevSha;
  return { ok: true, payload };
}

export function buildVerifySnapshotPayload(input: {
  expectedSnapshotSha256?: string;
  expectedPrevSnapshotSha256?: string;
}): ArchiveValidationResult<VerifyArchiveSnapshotRequest> {
  const snapSha = (input.expectedSnapshotSha256 ?? "").trim();
  const prevSha = (input.expectedPrevSnapshotSha256 ?? "").trim();
  if ((snapSha && !isValidArchiveSHA256(snapSha)) || (prevSha && !isValidArchiveSHA256(prevSha))) {
    return { ok: false, errorKey: "archive.val_sha256" };
  }
  const payload: VerifyArchiveSnapshotRequest = {};
  if (snapSha) payload.expected_snapshot_sha256 = snapSha;
  if (prevSha) payload.expected_prev_snapshot_sha256 = prevSha;
  return { ok: true, payload };
}

export function buildGenerateReportPayload(input: {
  reportId: string;
  tenantId: string;
  projectId: string;
  policyId: string;
  periodLabel: string;
  notes: string;
}): ArchiveValidationResult<GenerateArchiveReportRequest> {
  const reportId = input.reportId.trim();
  const tenantId = input.tenantId.trim();
  const projectId = input.projectId.trim();
  const policyId = input.policyId.trim();
  const periodLabel = input.periodLabel.trim();
  const notes = input.notes.trim();

  if ((reportId && (!isValidArchiveSlug(reportId) || reportId === "generate")) || !isValidArchiveSlug(projectId)) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  if ((tenantId && !isValidArchiveSlug(tenantId)) || (policyId && !isValidArchiveSlug(policyId))) {
    return { ok: false, errorKey: "archive.val_slug" };
  }
  if (!isValidArchivePeriodLabel(periodLabel)) return { ok: false, errorKey: "archive.val_period" };
  if (Array.from(notes).length > ARCHIVE_MAX_NOTES_RUNES || hasArchiveControlChars(input.notes.replace(/[\r\n\t]/g, ""))) {
    return { ok: false, errorKey: "archive.val_notes" };
  }
  const payload: GenerateArchiveReportRequest = { project_id: projectId, period_label: periodLabel };
  if (reportId) payload.report_id = reportId;
  if (tenantId) payload.tenant_id = tenantId;
  if (policyId) payload.policy_id = policyId;
  if (notes) payload.notes = notes;
  return { ok: true, payload };
}

const clampLimit = (limit?: number): number | undefined =>
  limit === undefined || !Number.isFinite(limit) ? undefined : Math.max(1, Math.min(500, Math.trunc(limit)));

function buildQuery(entries: Array<[string, string | number | undefined]>): string {
  const params = new URLSearchParams();
  for (const [k, v] of entries) {
    if (v !== undefined && String(v) !== "") params.set(k, String(v));
  }
  const qs = params.toString();
  return qs ? `?${qs}` : "";
}

export const archivePoliciesQuery = (opts: { tenantId?: string; projectId?: string; limit?: number } = {}): string =>
  buildQuery([["tenant_id", opts.tenantId?.trim()], ["project_id", opts.projectId?.trim()], ["limit", clampLimit(opts.limit)]]);

export const archiveRollupsQuery = (
  opts: { tenantId?: string; projectId?: string; nodeId?: string; metricKind?: string; windowKind?: string; limit?: number } = {}
): string =>
  buildQuery([
    ["tenant_id", opts.tenantId?.trim()],
    ["project_id", opts.projectId?.trim()],
    ["node_id", opts.nodeId?.trim()],
    ["metric_kind", opts.metricKind?.trim()],
    ["window_kind", opts.windowKind?.trim()],
    ["limit", clampLimit(opts.limit)],
  ]);

export const archiveSnapshotsQuery = (opts: { tenantId?: string; projectId?: string; limit?: number } = {}): string =>
  buildQuery([["tenant_id", opts.tenantId?.trim()], ["project_id", opts.projectId?.trim()], ["limit", clampLimit(opts.limit)]]);

export const archiveReportsQuery = (
  opts: { tenantId?: string; projectId?: string; status?: string; limit?: number } = {}
): string =>
  buildQuery([
    ["tenant_id", opts.tenantId?.trim()],
    ["project_id", opts.projectId?.trim()],
    ["status", opts.status?.trim()],
    ["limit", clampLimit(opts.limit)],
  ]);

export const badgeClassForPolicyEnabled = (enabled: boolean): string =>
  enabled ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-muted";

export const badgeClassForVerified = (verified: boolean): string =>
  verified ? "syn-badge syn-badge-ok" : "syn-badge syn-badge-warn";

export const badgeClassForComplianceStatus = (status: string): string =>
  status === "compliant"
    ? "syn-badge syn-badge-ok"
    : status === "attention_required"
      ? "syn-badge syn-badge-warn"
      : status === "non_compliant"
        ? "syn-badge syn-badge-danger"
        : "syn-badge syn-badge-muted";

export const truncateArchiveHash = (hash: string): string =>
  !hash ? "—" : hash.length <= 12 ? hash : `${hash.slice(0, 12)}…`;

export function parseReportSummaryCounts(raw?: string): string {
  if (!raw) return "—";
  let parsed: unknown;
  try {
    parsed = JSON.parse(raw);
  } catch {
    return "—";
  }
  if (typeof parsed !== "object" || parsed === null || Array.isArray(parsed)) return "—";
  const s = parsed as Record<string, unknown>;
  const num = (k: string): number => (typeof s[k] === "number" && Number.isFinite(s[k]) ? s[k] : 0);
  return `audit ${num("audit_total_entries")} (${num("audit_verified_snapshots")} snap) · backups ${num("backup_drills_passed")}/${num("backup_drills_total")} · panic ${num("panic_drills_passed")}/${num("panic_drills_total")} · rollups ${num("sla_rollups_count")}`;
}

export function sanitizeArchiveFilename(raw: string | null | undefined, fallback: string): string {
  const base = (raw ?? "").split(/[\\/]/).pop()?.trim() ?? "";
  const cleaned = base.replace(/[^A-Za-z0-9._-]/g, "_").replace(/\.{2,}/g, ".").replace(/^[._-]+/, "");
  return cleaned || fallback;
}

export function triggerArchiveDownload(dl: ArchiveDownloadResult): void {
  const blob = new Blob([dl.text], { type: dl.contentType });
  const href = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = href;
  link.download = sanitizeArchiveFilename(dl.filename, "archive-export");
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}
