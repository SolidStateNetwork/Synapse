// Strict TypeScript wire contracts and requestApiV2 wrappers for /api/v2/panic/* (ADR-018, ADR-032; 0 any).
import { type FetchLike, requestApiV2 } from "./api.ts";
import { panicListQuery, panicStatusQuery } from "./panicHelpers.ts";

export type DefconLevel = "DEFCON_5" | "DEFCON_4" | "DEFCON_3" | "DEFCON_2" | "DEFCON_1";

/** Secret-free node posture row returned by /api/v2/panic/status (migration 0012). */
export interface PanicStateRecord {
  node_id: string;
  current_level: DefconLevel;
  lockdown_active: boolean;
  recommended_firewall_profile: string;
  pause_nonessential_jobs: boolean;
  freeze_ai_mutations: boolean;
  shield_ports: number[];
  protected_ports: number[];
  ssh_port: number;
  wireguard_port: number;
  core_tunnel_port: number;
  totp_configured: boolean;
  last_accepted_step: number;
  pre_lockdown_checkpoint_id: string;
  reason: string;
  updated_by: string;
  updated_at: string;
}

/** Hash-chained action ledger row returned by /api/v2/panic/actions. */
export interface PanicActionRecord {
  seq: number;
  node_id: string;
  actor: string;
  source: string;
  action: string;
  previous_level: string;
  target_level: string;
  reason: string;
  checkpoint_id: string;
  prev_hash: string;
  entry_hash: string;
  created_at: string;
}

/** Secret-free, code-free TOTP verification row returned by /api/v2/panic/verifications. */
export interface PanicTOTPVerificationRecord {
  id: number;
  node_id: string;
  actor: string;
  source: string;
  purpose: string;
  verified: boolean;
  matched_step: number;
  error_class: string;
  checked_at: string;
}

/** Sanitized offline break-glass drill row returned by /api/v2/panic/drills. */
export interface PanicDrillRecord {
  id: string;
  node_id: string;
  key_id: string;
  actor: string;
  verified: boolean;
  decrypt_ok: boolean;
  ai_blocked: boolean;
  lockdown_verified: boolean;
  protected_ports_preserved: boolean;
  replay_blocked: boolean;
  release_verified: boolean;
  action_chain_valid: boolean;
  action_count: number;
  final_chain_hash: string;
  error_class: string;
  checked_at: string;
}

/** One-time TOTP seed returned only on POST /api/v2/panic/totp/enroll (held strictly in memory). */
export interface PanicTOTPEnrollment {
  node_id: string;
  secret_base32: string;
  otpauth_uri: string;
}

/** Sealed offline no-core bundle returned by POST /api/v2/panic/bundle/export. */
export interface SealedBreakGlassBundle {
  format: string;
  node_id: string;
  key_id: string;
  issued_at: string;
  expires_at: string;
  nonce_base64: string;
  ciphertext_base64: string;
  ciphertext_sha256: string;
}

// Request payloads intentionally omit actor and source (server rejects them with HTTP 400).
export interface PanicTOTPEnrollRequest {
  node_id?: string;
  current_code?: string;
}
export interface PanicTOTPActivateRequest {
  node_id?: string;
  code: string;
}
export interface PanicTransitionRequest {
  project_id?: string;
  node_id?: string;
  target_level: DefconLevel;
  reason: string;
  totp_code: string;
  ssh_port?: number;
  wireguard_port?: number;
  core_tunnel_port?: number;
  candidate_app_ports?: number[];
  extra_shield_ports?: number[];
}
export interface PanicBundleExportRequest {
  node_id?: string;
  ttl_hours?: number;
}
export interface PanicDrillRunRequest {
  node_id?: string;
}

export interface PanicStatusResponse {
  ok: boolean;
  mode: "shadow";
  module_available: boolean;
  state: PanicStateRecord;
  states: PanicStateRecord[];
  action_chain_valid: boolean;
  action_count: number;
}
export interface PanicActionsResponse {
  ok: boolean;
  mode: "shadow";
  action_chain_valid: boolean;
  actions: PanicActionRecord[];
}
export interface PanicVerificationsResponse {
  ok: boolean;
  mode: "shadow";
  verifications: PanicTOTPVerificationRecord[];
}
export interface PanicDrillsResponse {
  ok: boolean;
  mode: "shadow";
  drills: PanicDrillRecord[];
}
export interface PanicTOTPEnrollResponse {
  ok: boolean;
  mode: "shadow";
  enrollment: PanicTOTPEnrollment;
}
export interface PanicStateMutationResponse {
  ok: boolean;
  mode: "shadow";
  state: PanicStateRecord;
}
export interface PanicBundleExportResponse {
  ok: boolean;
  mode: "shadow";
  bundle: SealedBreakGlassBundle;
}
export interface PanicDrillRunResponse {
  ok: boolean;
  mode: "shadow";
  drill: PanicDrillRecord;
}
export interface PanicApiOptions {
  csrfToken?: string;
  fetchImpl?: FetchLike;
}

export async function getPanicStatus(opts: PanicApiOptions & { nodeId?: string } = {}): Promise<PanicStatusResponse> {
  return requestApiV2<PanicStatusResponse>(`/panic/status${panicStatusQuery(opts.nodeId)}`, { fetchImpl: opts.fetchImpl });
}
export async function listPanicActions(opts: PanicApiOptions & { nodeId?: string; limit?: number } = {}): Promise<PanicActionsResponse> {
  return requestApiV2<PanicActionsResponse>(`/panic/actions${panicListQuery({ nodeId: opts.nodeId, limit: opts.limit })}`, { fetchImpl: opts.fetchImpl });
}
export async function listPanicVerifications(opts: PanicApiOptions & { nodeId?: string; limit?: number } = {}): Promise<PanicVerificationsResponse> {
  return requestApiV2<PanicVerificationsResponse>(`/panic/verifications${panicListQuery({ nodeId: opts.nodeId, limit: opts.limit })}`, { fetchImpl: opts.fetchImpl });
}
export async function listPanicDrills(opts: PanicApiOptions & { nodeId?: string; limit?: number } = {}): Promise<PanicDrillsResponse> {
  return requestApiV2<PanicDrillsResponse>(`/panic/drills${panicListQuery({ nodeId: opts.nodeId, limit: opts.limit })}`, { fetchImpl: opts.fetchImpl });
}
export async function enrollPanicTOTP(payload: PanicTOTPEnrollRequest, opts: PanicApiOptions = {}): Promise<PanicTOTPEnrollResponse> {
  return requestApiV2<PanicTOTPEnrollResponse>("/panic/totp/enroll", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function activatePanicTOTP(payload: PanicTOTPActivateRequest, opts: PanicApiOptions = {}): Promise<PanicStateMutationResponse> {
  return requestApiV2<PanicStateMutationResponse>("/panic/totp/activate", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function transitionPanicLevel(payload: PanicTransitionRequest, opts: PanicApiOptions = {}): Promise<PanicStateMutationResponse> {
  return requestApiV2<PanicStateMutationResponse>("/panic/transition", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function exportPanicBundle(payload: PanicBundleExportRequest, opts: PanicApiOptions = {}): Promise<PanicBundleExportResponse> {
  return requestApiV2<PanicBundleExportResponse>("/panic/bundle/export", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
export async function runPanicDrill(payload: PanicDrillRunRequest, opts: PanicApiOptions = {}): Promise<PanicDrillRunResponse> {
  return requestApiV2<PanicDrillRunResponse>("/panic/drills", { method: "POST", csrfToken: opts.csrfToken, body: { ...payload }, fetchImpl: opts.fetchImpl });
}
