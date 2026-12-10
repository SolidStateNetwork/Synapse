import crypto from "crypto";
import fs from "fs";
import path from "path";
import { resolveVaultBaseDir } from "./vault";

export const INTERNAL_TOKEN_ENV_VAR = "SYNAPSE_INTERNAL_TOKEN";
export const INTERNAL_TOKEN_FILENAME = ".synapse-internal.token";
export const MIN_INTERNAL_TOKEN_LENGTH = 32;

interface CachedInternalToken {
  token: string;
  envSnapshot: string;
  fileMtimeMs: number;
}

let cachedInternalToken: CachedInternalToken | null = null;

export function validateInternalToken(
  rawCandidate: string,
  sourceLabel: string
): string {
  const trimmed = rawCandidate.trim();
  if (trimmed.length < MIN_INTERNAL_TOKEN_LENGTH) {
    throw new Error(
      `Invalid internal token from ${sourceLabel}: token length must be at least ${MIN_INTERNAL_TOKEN_LENGTH} characters (received ${trimmed.length} characters).`
    );
  }
  return trimmed;
}

export function resolveInternalTokenFilePath(
  vaultBaseDir = resolveVaultBaseDir()
): string {
  const explicitDataDir = (process.env.SYNAPSE_DATA_DIR || "").trim();
  const baseDir = explicitDataDir || path.dirname(path.resolve(vaultBaseDir));
  return path.join(baseDir, INTERNAL_TOKEN_FILENAME);
}

function buildEnvSnapshot(): string {
  const envTok = (process.env.SYNAPSE_INTERNAL_TOKEN || "").trim();
  const dataDir = (process.env.SYNAPSE_DATA_DIR || "").trim();
  const vaultDir = (process.env.SYNAPSE_VAULT_DIR || "").trim();
  return `${envTok}|${dataDir}|${vaultDir}`;
}

export function resetInternalTokenCacheForTests(): void {
  cachedInternalToken = null;
}

export function resolveInternalToken(): string {
  const snapshot = buildEnvSnapshot();
  const rawEnv = (process.env.SYNAPSE_INTERNAL_TOKEN || "").trim();
  if (rawEnv.length > 0) {
    if (
      cachedInternalToken &&
      cachedInternalToken.envSnapshot === snapshot &&
      cachedInternalToken.fileMtimeMs === -1
    ) {
      return cachedInternalToken.token;
    }
    const validatedEnv = validateInternalToken(rawEnv, INTERNAL_TOKEN_ENV_VAR);
    cachedInternalToken = {
      token: validatedEnv,
      envSnapshot: snapshot,
      fileMtimeMs: -1,
    };
    return validatedEnv;
  }

  const tokenFilePath = resolveInternalTokenFilePath();
  fs.mkdirSync(path.dirname(tokenFilePath), { recursive: true });

  if (fs.existsSync(tokenFilePath)) {
    const stat = fs.statSync(tokenFilePath);
    if (
      cachedInternalToken &&
      cachedInternalToken.envSnapshot === snapshot &&
      cachedInternalToken.fileMtimeMs === stat.mtimeMs
    ) {
      return cachedInternalToken.token;
    }
    const existingRaw = fs.readFileSync(tokenFilePath, "utf8");
    const validatedFile = validateInternalToken(
      existingRaw,
      `internal token file (${tokenFilePath})`
    );
    try {
      fs.chmodSync(tokenFilePath, 0o600);
    } catch {
      // POSIX permissions are not enforced on Windows/NTFS
    }
    const refreshedStat = fs.statSync(tokenFilePath);
    cachedInternalToken = {
      token: validatedFile,
      envSnapshot: snapshot,
      fileMtimeMs: refreshedStat.mtimeMs,
    };
    return validatedFile;
  }

  const generated = crypto.randomBytes(48).toString("base64url");
  let createdExclusively = false;
  try {
    const fd = fs.openSync(tokenFilePath, "wx", 0o600);
    try {
      fs.writeSync(fd, `${generated}\n`, undefined, "utf8");
    } finally {
      fs.closeSync(fd);
    }
    createdExclusively = true;
  } catch (err) {
    const code = (err as NodeJS.ErrnoException)?.code;
    if (code !== "EEXIST") {
      throw err;
    }
  }

  try {
    fs.chmodSync(tokenFilePath, 0o600);
  } catch {
    // POSIX permissions are not enforced on Windows/NTFS
  }

  const finalRaw = createdExclusively
    ? generated
    : validateInternalToken(
        fs.readFileSync(tokenFilePath, "utf8"),
        `internal token file (${tokenFilePath})`
      );
  const finalStat = fs.statSync(tokenFilePath);
  cachedInternalToken = {
    token: finalRaw,
    envSnapshot: snapshot,
    fileMtimeMs: finalStat.mtimeMs,
  };
  return finalRaw;
}

export function buildGatewayInternalHeaders(
  extra?: HeadersInit
): Record<string, string> {
  const normalized: Record<string, string> = {};
  if (extra) {
    if (extra instanceof Headers) {
      extra.forEach((value, key) => {
        normalized[key] = value;
      });
    } else if (Array.isArray(extra)) {
      for (const [key, value] of extra) {
        normalized[key] = value;
      }
    } else {
      Object.assign(normalized, extra);
    }
  }
  const internalToken = resolveInternalToken();
  normalized["Authorization"] = `Bearer ${internalToken}`;
  normalized["X-Synapse-Internal-Token"] = internalToken;
  return normalized;
}
