import crypto from "crypto";
import fs from "fs";
import type { NextRequest } from "next/server";
import type { UserRole } from "@/lib/auth";
import { MIN_INTERNAL_TOKEN_LENGTH, resolveInternalTokenFilePath } from "@/lib/internalToken";

export const FRONT_DOOR_ENV_VAR = "SYNAPSE_FRONT_DOOR";
export const HEADER_FD_USER = "x-synapse-fd-user";
export const HEADER_FD_ROLE = "x-synapse-fd-role";
export const HEADER_FD_TS = "x-synapse-fd-ts";
export const HEADER_FD_SIG = "x-synapse-fd-sig";

export const FD_SIGNATURE_WINDOW_SEC = 60;
const FD_HKDF_SALT = "synapse-frontdoor-hkdf-v1";
const FD_HKDF_INFO = "synapse-frontdoor-hmac-sha256";
const FD_KEY_BYTES = 32;

export interface FrontDoorAuthResult {
  valid: boolean;
  user?: string;
  role?: UserRole;
}

export function deriveFrontDoorSigningKey(rawInternalToken: string): Buffer | null {
  const trimmed = rawInternalToken.trim();
  if (trimmed.length < MIN_INTERNAL_TOKEN_LENGTH) {
    return null;
  }
  const derived = crypto.hkdfSync(
    "sha256",
    Buffer.from(trimmed, "utf8"),
    Buffer.from(FD_HKDF_SALT, "utf8"),
    Buffer.from(FD_HKDF_INFO, "utf8"),
    FD_KEY_BYTES
  );
  return Buffer.from(derived);
}

export function loadFrontDoorSigningKeyReadOnly(): Buffer | null {
  const envTok = (process.env.SYNAPSE_INTERNAL_TOKEN || "").trim();
  if (envTok.length > 0) {
    return deriveFrontDoorSigningKey(envTok);
  }
  try {
    const filePath = resolveInternalTokenFilePath();
    if (!fs.existsSync(filePath)) {
      return null;
    }
    const raw = fs.readFileSync(filePath, "utf8");
    return deriveFrontDoorSigningKey(raw);
  } catch {
    return null;
  }
}

export function computeFrontDoorSignature(
  signingKey: Buffer,
  user: string,
  role: UserRole,
  ts: string,
  method: string,
  pathname: string
): string {
  const canonical = `${user}|${role}|${ts}|${method.trim().toUpperCase()}|${pathname}`;
  return crypto.createHmac("sha256", signingKey).update(canonical, "utf8").digest("hex");
}

export function verifyFrontDoorRequest(req: NextRequest, nowMs = Date.now()): FrontDoorAuthResult {
  const key = loadFrontDoorSigningKeyReadOnly();
  if (!key || key.length !== FD_KEY_BYTES) {
    return { valid: false };
  }

  const user = (req.headers.get(HEADER_FD_USER) || "").trim();
  const roleRaw = (req.headers.get(HEADER_FD_ROLE) || "").trim();
  const tsRaw = (req.headers.get(HEADER_FD_TS) || "").trim();
  const sigHex = (req.headers.get(HEADER_FD_SIG) || "").trim().toLowerCase();

  if (!user || user.includes("|") || !/^[a-zA-Z0-9._-]{1,64}$/.test(user)) {
    return { valid: false };
  }
  if (roleRaw !== "admin" && roleRaw !== "operator") {
    return { valid: false };
  }
  if (!/^\d{1,12}$/.test(tsRaw)) {
    return { valid: false };
  }
  if (!/^[0-9a-f]{64}$/.test(sigHex)) {
    return { valid: false };
  }

  const tsSec = Number(tsRaw);
  const nowSec = Math.floor(nowMs / 1000);
  if (!Number.isFinite(tsSec) || Math.abs(nowSec - tsSec) > FD_SIGNATURE_WINDOW_SEC) {
    return { valid: false };
  }

  const expectedHex = computeFrontDoorSignature(
    key,
    user,
    roleRaw,
    tsRaw,
    req.method,
    req.nextUrl.pathname
  );
  const expectedBuf = Buffer.from(expectedHex, "hex");
  const candidateBuf = Buffer.from(sigHex, "hex");
  if (
    expectedBuf.length !== candidateBuf.length ||
    !crypto.timingSafeEqual(expectedBuf, candidateBuf)
  ) {
    return { valid: false };
  }

  return { valid: true, user, role: roleRaw };
}
