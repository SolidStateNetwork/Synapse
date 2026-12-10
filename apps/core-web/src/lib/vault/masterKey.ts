import crypto from "crypto";
import fs from "fs";
import path from "path";

export const KNOWN_DEFAULT_MASTER_KEYS = [
  "synapse-production-aes-256-gcm-master-key",
  "synapse-local-aes-256-gcm-master-key",
  "synapse-default-aes-256-gcm-master-secret-key-2026",
  "change-me-in-production-aes-256-gcm-master-key",
] as const;

export const MIN_MASTER_KEY_LENGTH = 32;
export const MASTER_KEY_FILENAME = ".synapse-master.key";

export class VaultMasterKeyError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "VaultMasterKeyError";
  }
}

interface CachedMasterSecret {
  secret: string;
  envSnapshot: string;
}

let cachedMasterSecret: CachedMasterSecret | null = null;

export function isKnownDefaultMasterKey(candidate: string): boolean {
  const trimmed = candidate.trim();
  return (KNOWN_DEFAULT_MASTER_KEYS as readonly string[]).includes(trimmed);
}

export function validateMasterSecret(
  rawCandidate: string,
  sourceLabel: string
): string {
  const trimmed = rawCandidate.trim();
  if (isKnownDefaultMasterKey(trimmed)) {
    throw new VaultMasterKeyError(
      `Refusing insecure known default master key from ${sourceLabel}. Configure a unique random SYNAPSE_MASTER_KEY (at least ${MIN_MASTER_KEY_LENGTH} characters) or unset SYNAPSE_MASTER_KEY so Synapse generates a random 0600 key file on first vault access.`
    );
  }
  if (trimmed.length < MIN_MASTER_KEY_LENGTH) {
    throw new VaultMasterKeyError(
      `Invalid master key from ${sourceLabel}: key length must be at least ${MIN_MASTER_KEY_LENGTH} characters (received ${trimmed.length} characters).`
    );
  }
  return trimmed;
}

export function resolveMasterKeyFilePath(vaultBaseDir: string): string {
  const explicitDataDir = (process.env.SYNAPSE_DATA_DIR || "").trim();
  const baseDir = explicitDataDir || path.dirname(path.resolve(vaultBaseDir));
  return path.join(baseDir, MASTER_KEY_FILENAME);
}

function buildEnvSnapshot(): string {
  const envKey = (process.env.SYNAPSE_MASTER_KEY || "").trim();
  const dataDir = (process.env.SYNAPSE_DATA_DIR || "").trim();
  const vaultDir = (process.env.SYNAPSE_VAULT_DIR || "").trim();
  return `${envKey}|${dataDir}|${vaultDir}`;
}

export function resetMasterSecretCacheForTests(): void {
  cachedMasterSecret = null;
}

export function resolveMasterSecret(
  resolveVaultBaseDirFn: () => string
): string {
  const snapshot = buildEnvSnapshot();
  if (cachedMasterSecret && cachedMasterSecret.envSnapshot === snapshot) {
    return cachedMasterSecret.secret;
  }

  const rawEnv = (process.env.SYNAPSE_MASTER_KEY || "").trim();
  if (rawEnv.length > 0) {
    const validatedEnv = validateMasterSecret(rawEnv, "SYNAPSE_MASTER_KEY");
    cachedMasterSecret = { secret: validatedEnv, envSnapshot: snapshot };
    return validatedEnv;
  }

  const keyFilePath = resolveMasterKeyFilePath(resolveVaultBaseDirFn());
  fs.mkdirSync(path.dirname(keyFilePath), { recursive: true });

  if (fs.existsSync(keyFilePath)) {
    const existingRaw = fs.readFileSync(keyFilePath, "utf8");
    const validatedFile = validateMasterSecret(
      existingRaw,
      `master key file (${keyFilePath})`
    );
    try {
      fs.chmodSync(keyFilePath, 0o600);
    } catch {
      // POSIX permissions are not enforced on Windows/NTFS; documented in SECURITY.md
    }
    cachedMasterSecret = { secret: validatedFile, envSnapshot: snapshot };
    return validatedFile;
  }

  const generated = crypto.randomBytes(48).toString("base64url");
  let createdExclusively = false;
  try {
    const fd = fs.openSync(keyFilePath, "wx", 0o600);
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
    fs.chmodSync(keyFilePath, 0o600);
  } catch {
    // POSIX permissions are not enforced on Windows/NTFS; documented in SECURITY.md
  }

  if (createdExclusively) {
    console.info(
      `generated new vault master key file at ${keyFilePath} (mode 0600), back it up`
    );
    cachedMasterSecret = { secret: generated, envSnapshot: snapshot };
    return generated;
  }

  const racedRaw = fs.readFileSync(keyFilePath, "utf8");
  const validatedRaced = validateMasterSecret(
    racedRaw,
    `master key file (${keyFilePath})`
  );
  cachedMasterSecret = { secret: validatedRaced, envSnapshot: snapshot };
  return validatedRaced;
}
