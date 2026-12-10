import crypto from "crypto";
import fs from "fs";
import path from "path";
import type { AuditEntry } from "./vaultTypes";
import { KNOWN_DEFAULT_MASTER_KEYS } from "./masterKey";
import {
  decryptSecretsStrict,
  encryptSecretsWithSecret,
  VaultKeyMismatchError,
} from "./secretsCrypto";

const verifiedMigrationStates = new Set<string>();

export function resetVaultMigrationCacheForTests(): void {
  verifiedMigrationStates.clear();
}

export function formatPreRekeyUtcTimestamp(date: Date = new Date()): string {
  return date.toISOString().slice(0, 19).replace(/[-:]/g, "") + "Z";
}

function computeShortDigest(input: string): string {
  return crypto.createHash("sha256").update(input).digest("hex").slice(0, 16);
}

function collectLegacyKeyCandidates(currentSecret: string): string[] {
  const candidates: string[] = [];
  const seen = new Set<string>([currentSecret]);

  const rawOldEnv = process.env.SYNAPSE_OLD_MASTER_KEY || "";
  for (const part of rawOldEnv.split(",")) {
    const trimmed = part.trim();
    if (trimmed.length > 0 && !seen.has(trimmed)) {
      seen.add(trimmed);
      candidates.push(trimmed);
    }
  }

  for (const knownDefault of KNOWN_DEFAULT_MASTER_KEYS) {
    if (!seen.has(knownDefault)) {
      seen.add(knownDefault);
      candidates.push(knownDefault);
    }
  }

  return candidates;
}

function writeExclusiveBackupFile(backupPath: string, rawContent: string): void {
  const fd = fs.openSync(backupPath, "wx", 0o600);
  try {
    fs.writeSync(fd, rawContent, undefined, "utf8");
  } finally {
    fs.closeSync(fd);
  }
  try {
    fs.chmodSync(backupPath, 0o600);
  } catch {
    // POSIX permissions are not enforced on Windows/NTFS
  }
}

function mapsAreIdentical(
  expected: Record<string, string>,
  actual: Record<string, string>
): boolean {
  const expKeys = Object.keys(expected).sort();
  const actKeys = Object.keys(actual).sort();
  if (expKeys.length !== actKeys.length) {
    return false;
  }
  for (let i = 0; i < expKeys.length; i += 1) {
    const key = expKeys[i];
    if (key !== actKeys[i] || expected[key] !== actual[key]) {
      return false;
    }
  }
  return true;
}

export interface MigrateProjectSecretsDeps {
  resolveCurrentSecret: () => string;
  atomicWriteText: (targetPath: string, content: string, mode?: number) => void;
  appendAudit: (projectId: string, entry: AuditEntry) => void;
}

export function migrateProjectSecretsIfNeeded(
  projectDir: string,
  projectId: string,
  deps: MigrateProjectSecretsDeps
): boolean {
  const secPath = path.resolve(projectDir, "Secrets.enc");
  if (!fs.existsSync(secPath)) {
    return false;
  }

  const rawEnc = fs.readFileSync(secPath, "utf8");
  if (!rawEnc.trim()) {
    return false;
  }

  const currentSecret = deps.resolveCurrentSecret();
  const keyFp = computeShortDigest(currentSecret);
  const initialCacheToken = `${secPath}|${keyFp}|${computeShortDigest(rawEnc)}`;
  if (verifiedMigrationStates.has(initialCacheToken)) {
    return false;
  }

  try {
    decryptSecretsStrict(rawEnc, currentSecret);
    verifiedMigrationStates.add(initialCacheToken);
    return false;
  } catch (err) {
    if (!(err instanceof VaultKeyMismatchError)) {
      throw err;
    }
  }

  const candidates = collectLegacyKeyCandidates(currentSecret);
  for (const candidate of candidates) {
    let decryptedLegacy: Record<string, string> | null = null;
    try {
      decryptedLegacy = decryptSecretsStrict(rawEnc, candidate);
    } catch {
      decryptedLegacy = null;
    }
    if (!decryptedLegacy) {
      continue;
    }

    const stamp = formatPreRekeyUtcTimestamp();
    const backupPath = path.join(
      projectDir,
      `Secrets.enc.pre-rekey-${stamp}.bak`
    );
    writeExclusiveBackupFile(backupPath, rawEnc);

    const reEncrypted = encryptSecretsWithSecret(
      decryptedLegacy,
      currentSecret
    );
    deps.atomicWriteText(secPath, reEncrypted, 0o600);
    try {
      fs.chmodSync(secPath, 0o600);
    } catch {
      // POSIX permissions are not enforced on Windows/NTFS
    }

    const persistedRaw = fs.readFileSync(secPath, "utf8");
    const verifiedRoundTrip = decryptSecretsStrict(persistedRaw, currentSecret);
    if (!mapsAreIdentical(decryptedLegacy, verifiedRoundTrip)) {
      throw new Error(
        `Vault re-key verification failed for project '${projectId}'; backup preserved at ${backupPath}`
      );
    }

    verifiedMigrationStates.add(
      `${secPath}|${keyFp}|${computeShortDigest(persistedRaw)}`
    );

    deps.appendAudit(projectId, {
      timestamp: new Date().toISOString(),
      actor: "user",
      tool_name: "vault_rekey_migration",
      status: "executed",
      summary: "vault re-keyed from a legacy/default master key",
    });

    console.info(
      `[synapse-vault] vault re-keyed from a legacy/default master key for project '${projectId}' (backup: ${backupPath})`
    );
    return true;
  }

  throw new VaultKeyMismatchError(
    `Unable to decrypt ${secPath} with the active master key or any known legacy/default master key. Set SYNAPSE_OLD_MASTER_KEY to the previous master key to migrate automatically, or restore the original SYNAPSE_MASTER_KEY.`
  );
}
