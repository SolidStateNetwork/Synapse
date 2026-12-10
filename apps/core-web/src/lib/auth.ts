import crypto from "crypto";
import fs from "fs";
import path from "path";
import type { NextResponse } from "next/server";
import {
  atomicWriteJsonSync,
  resolveVaultBaseDir,
  safeReadJsonWithBackupSync,
} from "@/lib/vault";

export type UserRole = "admin" | "operator";

export const DEFAULT_SESSION_TTL_MS = 12 * 60 * 60 * 1000;
export const SESSION_COOKIE_NAME = "synapse_session";
export const SETUP_TOKEN_FILENAME = ".synapse-setup.token";
export const MIN_ADMIN_PASSWORD_LENGTH = 8;

export interface AuthSession {
  token: string;
  role: UserRole;
  label: string;
  created_at: string;
  last_active_at: string;
  expires_at: string;
}

export interface AuthConfig {
  enabled: boolean;
  admin_password_hash: string;
  operator_password_hash?: string;
  totp_pin?: string;
  updated_at: string;
  sessions: AuthSession[];
}

let lastLoggedSetupToken: string | null = null;

export function constantTimeEqual(expected: string, candidate: string): boolean {
  if (!expected || !candidate) {
    return false;
  }
  const expBuf = Buffer.from(expected, "utf8");
  const candBuf = Buffer.from(candidate, "utf8");
  const expHash = crypto.createHash("sha256").update(expBuf).digest();
  const candHash = crypto.createHash("sha256").update(candBuf).digest();
  const hashEq = crypto.timingSafeEqual(expHash, candHash);
  const lenEq = expBuf.length === candBuf.length;
  return hashEq && lenEq;
}

export function resolveSessionTtlMs(): number {
  const rawSec = Number(process.env.SYNAPSE_SESSION_TTL_SEC || 0);
  if (Number.isFinite(rawSec) && rawSec > 0) {
    return Math.floor(rawSec * 1000);
  }
  return DEFAULT_SESSION_TTL_MS;
}

function getAuthFilePath(): string {
  const vaultRoot = resolveVaultBaseDir();
  fs.mkdirSync(vaultRoot, { recursive: true });
  return path.join(vaultRoot, ".synapse-auth.json");
}

function resolveSetupTokenFilePath(): string {
  const explicitDataDir = (process.env.SYNAPSE_DATA_DIR || "").trim();
  const baseDir =
    explicitDataDir || path.dirname(path.resolve(resolveVaultBaseDir()));
  fs.mkdirSync(baseDir, { recursive: true });
  return path.join(baseDir, SETUP_TOKEN_FILENAME);
}

export function hashPassword(password: string): string {
  return crypto
    .createHash("sha256")
    .update(`synapse-zero-trust-salt:${password}`)
    .digest("hex");
}

export function isSessionExpired(
  session: Partial<AuthSession>,
  nowMs = Date.now()
): boolean {
  if (session.expires_at) {
    const expMs = Date.parse(session.expires_at);
    return !Number.isFinite(expMs) || expMs <= nowMs;
  }
  if (session.created_at) {
    const createdMs = Date.parse(session.created_at);
    if (Number.isFinite(createdMs)) {
      return createdMs + resolveSessionTtlMs() <= nowMs;
    }
  }
  return true;
}

export function loadAuthConfig(): AuthConfig {
  const filePath = getAuthFilePath();
  const parsed = safeReadJsonWithBackupSync<Partial<AuthConfig> | null>(
    filePath,
    null
  );
  const nowMs = Date.now();
  if (parsed && typeof parsed === "object") {
    const rawSessions = Array.isArray(parsed.sessions) ? parsed.sessions : [];
    const activeSessions = rawSessions
      .filter((s) => s && typeof s.token === "string" && !isSessionExpired(s, nowMs))
      .map((s) => ({
        ...s,
        expires_at:
          s.expires_at ||
          new Date(Date.parse(s.created_at) + resolveSessionTtlMs()).toISOString(),
      }));
    return {
      enabled: true,
      admin_password_hash: parsed.admin_password_hash || "",
      operator_password_hash: parsed.operator_password_hash || "",
      totp_pin: parsed.totp_pin || "",
      updated_at: parsed.updated_at || new Date().toISOString(),
      sessions: activeSessions,
    };
  }
  return {
    enabled: true,
    admin_password_hash: "",
    operator_password_hash: "",
    totp_pin: "",
    updated_at: new Date().toISOString(),
    sessions: [],
  };
}

export function isInitialSetupRequired(cfg = loadAuthConfig()): boolean {
  return !cfg.admin_password_hash || cfg.admin_password_hash.trim() === "";
}

export function saveAuthConfig(cfg: AuthConfig): void {
  const filePath = getAuthFilePath();
  cfg.enabled = true;
  cfg.sessions = (cfg.sessions || []).filter((s) => !isSessionExpired(s));
  cfg.updated_at = new Date().toISOString();
  atomicWriteJsonSync(filePath, cfg);
  try {
    fs.chmodSync(filePath, 0o600);
  } catch {
    // ignore chmod on platforms without POSIX permissions
  }
}

export function ensureFirstStartSetupToken(): string | null {
  const cfg = loadAuthConfig();
  const tokenPath = resolveSetupTokenFilePath();
  if (!isInitialSetupRequired(cfg)) {
    if (fs.existsSync(tokenPath)) {
      try {
        fs.unlinkSync(tokenPath);
      } catch {
        // ignore concurrent cleanup
      }
    }
    return null;
  }

  let activeToken = "";
  if (fs.existsSync(tokenPath)) {
    activeToken = fs.readFileSync(tokenPath, "utf8").trim();
  }
  if (!activeToken) {
    const generated = `syn_setup_${crypto.randomBytes(24).toString("hex")}`;
    try {
      const fd = fs.openSync(tokenPath, "wx", 0o600);
      try {
        fs.writeSync(fd, `${generated}\n`, undefined, "utf8");
      } finally {
        fs.closeSync(fd);
      }
      activeToken = generated;
    } catch (err) {
      const code = (err as NodeJS.ErrnoException)?.code;
      if (code === "EEXIST") {
        activeToken = fs.readFileSync(tokenPath, "utf8").trim();
      } else {
        throw err;
      }
    }
  }
  try {
    fs.chmodSync(tokenPath, 0o600);
  } catch {
    // ignore chmod on Windows/NTFS
  }
  if (activeToken && lastLoggedSetupToken !== activeToken) {
    lastLoggedSetupToken = activeToken;
    console.info(
      `[synapse-auth] Initial admin setup required. One-time setup token: ${activeToken}`
    );
  }
  return activeToken;
}

export function verifyAndConsumeSetupToken(candidate?: string | null): boolean {
  const clean = (candidate || "").trim();
  if (!clean || !isInitialSetupRequired()) {
    return false;
  }
  const expected = ensureFirstStartSetupToken();
  if (!expected || !constantTimeEqual(expected, clean)) {
    return false;
  }
  const tokenPath = resolveSetupTokenFilePath();
  try {
    fs.unlinkSync(tokenPath);
  } catch {
    // ignore if already unlinked
  }
  return true;
}

export function createSessionForRole(role: UserRole): AuthSession {
  const now = Date.now();
  const nowIso = new Date(now).toISOString();
  const expIso = new Date(now + resolveSessionTtlMs()).toISOString();
  return {
    token: `syn_sess_${crypto.randomBytes(24).toString("hex")}`,
    role,
    label:
      role === "admin"
        ? "Administrator (Full Control)"
        : "Operator (Read-Only)",
    created_at: nowIso,
    last_active_at: nowIso,
    expires_at: expIso,
  };
}

export function verifyLogin(
  password: string,
  pin?: string
): { ok: boolean; role?: UserRole; session?: AuthSession; error?: string } {
  const cfg = loadAuthConfig();
  if (isInitialSetupRequired(cfg)) {
    return {
      ok: false,
      error:
        "Initial admin setup required. Use the one-time setup token printed to the server log.",
    };
  }

  if (cfg.totp_pin && cfg.totp_pin.trim() !== "") {
    if (!constantTimeEqual(cfg.totp_pin.trim(), (pin || "").trim())) {
      return { ok: false, error: "Invalid 2FA / Security PIN" };
    }
  }

  const candidateHash = hashPassword(password);
  const isAdminMatch = constantTimeEqual(cfg.admin_password_hash, candidateHash);
  const isOperatorMatch = Boolean(
    cfg.operator_password_hash &&
      constantTimeEqual(cfg.operator_password_hash, candidateHash)
  );

  const matchedRole: UserRole | null = isAdminMatch
    ? "admin"
    : isOperatorMatch
    ? "operator"
    : null;

  if (!matchedRole) {
    return { ok: false, error: "Invalid password" };
  }

  const session = createSessionForRole(matchedRole);
  cfg.sessions = [session, ...(cfg.sessions || []).slice(0, 19)];
  saveAuthConfig(cfg);
  return { ok: true, role: matchedRole, session };
}

export function verifySessionToken(token?: string | null): {
  valid: boolean;
  role?: UserRole;
  session?: AuthSession;
} {
  const clean = (token || "").trim();
  if (!clean) {
    return { valid: false };
  }
  const cfg = loadAuthConfig();
  if (isInitialSetupRequired(cfg)) {
    return { valid: false };
  }
  let matched: AuthSession | null = null;
  for (const s of cfg.sessions || []) {
    if (!isSessionExpired(s) && constantTimeEqual(s.token, clean)) {
      matched = s;
    }
  }
  if (!matched) {
    return { valid: false };
  }
  return { valid: true, role: matched.role, session: matched };
}

export function extractRequestSessionToken(req: Request): string {
  const headerTok = (req.headers.get("x-synapse-session") || "").trim();
  if (headerTok) {
    return headerTok;
  }
  const authHdr = (req.headers.get("authorization") || "").trim();
  if (authHdr.toLowerCase().startsWith("bearer ")) {
    const bearerVal = authHdr.slice(7).trim();
    if (bearerVal.startsWith("syn_sess_")) {
      return bearerVal;
    }
  }
  const cookieHeader = req.headers.get("cookie") || "";
  if (cookieHeader) {
    for (const part of cookieHeader.split(";")) {
      const eqIdx = part.indexOf("=");
      if (eqIdx === -1) continue;
      const key = part.slice(0, eqIdx).trim();
      if (key === SESSION_COOKIE_NAME) {
        return decodeURIComponent(part.slice(eqIdx + 1).trim());
      }
    }
  }
  return "";
}

export function attachSessionCookie(
  res: NextResponse,
  session: AuthSession,
  req?: Request
): void {
  const ttlSec = Math.max(
    60,
    Math.floor((Date.parse(session.expires_at) - Date.now()) / 1000)
  );
  const isHttps =
    req?.headers.get("x-forwarded-proto") === "https" ||
    Boolean(req?.url && req.url.startsWith("https://"));
  res.cookies.set({
    name: SESSION_COOKIE_NAME,
    value: session.token,
    httpOnly: true,
    sameSite: "strict",
    secure: isHttps,
    path: "/",
    maxAge: ttlSec,
  });
}

export function clearSessionCookie(res: NextResponse): void {
  res.cookies.set({
    name: SESSION_COOKIE_NAME,
    value: "",
    httpOnly: true,
    sameSite: "strict",
    path: "/",
    maxAge: 0,
  });
}
