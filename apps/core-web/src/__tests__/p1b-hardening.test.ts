import assert from "node:assert/strict";
import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, afterEach, before, beforeEach, describe, it } from "node:test";
import { NextRequest } from "next/server";
import { GET as getProjects, POST as postProjects } from "../app/api/projects/route";
import {
  decryptSecretsMap,
  decryptSecretsStrict,
  deleteSecret,
  encryptSecretsWithSecret,
  ensureProjectVault,
  getDecryptedSecrets,
  getProjectDir,
  KNOWN_DEFAULT_MASTER_KEYS,
  listSecretKeys,
  readAuditLogs,
  resetMasterSecretCacheForTests,
  resetVaultMigrationCacheForTests,
  resolveMasterKeyFilePath,
  resolveMasterSecret,
  resolveVaultBaseDir,
  setSecret,
  VaultKeyMismatchError,
  VaultMasterKeyError,
  verifyAuditChain,
  verifyMcpRequestSignature,
} from "../lib/vault";
import { formatPreRekeyUtcTimestamp } from "../lib/vault/secretsMigration";

function createLegacySha256Ciphertext(
  secrets: Record<string, string>,
  rawSecret: string
): string {
  const key = crypto.createHash("sha256").update(rawSecret).digest();
  const iv = crypto.randomBytes(12);
  const cipher = crypto.createCipheriv("aes-256-gcm", key, iv);
  const pt = Buffer.from(JSON.stringify(secrets), "utf8");
  const ct = Buffer.concat([cipher.update(pt), cipher.final()]);
  return JSON.stringify({
    alg: "AES-256-GCM",
    iv: iv.toString("hex"),
    tag: cipher.getAuthTag().toString("hex"),
    ciphertext: ct.toString("base64"),
  });
}

describe("Synapse P1b Runtime Hardening — Vault Master Key, Strict Decryption & Auto-Migration", () => {
  let savedMasterKey: string | undefined;
  let savedOldMasterKey: string | undefined;
  let savedDataDir: string | undefined;
  let savedVaultDir: string | undefined;
  let caseTmpDir = "";

  before(() => {
    savedMasterKey = process.env.SYNAPSE_MASTER_KEY;
    savedOldMasterKey = process.env.SYNAPSE_OLD_MASTER_KEY;
    savedDataDir = process.env.SYNAPSE_DATA_DIR;
    savedVaultDir = process.env.SYNAPSE_VAULT_DIR;
  });

  beforeEach(() => {
    caseTmpDir = fs.mkdtempSync(path.join(os.tmpdir(), "synapse-p1b-test-"));
    process.env.SYNAPSE_DATA_DIR = caseTmpDir;
    process.env.SYNAPSE_VAULT_DIR = path.join(caseTmpDir, "projects");
    delete process.env.SYNAPSE_MASTER_KEY;
    delete process.env.SYNAPSE_OLD_MASTER_KEY;
    resetMasterSecretCacheForTests();
    resetVaultMigrationCacheForTests();
  });

  afterEach(() => {
    resetMasterSecretCacheForTests();
    resetVaultMigrationCacheForTests();
    try {
      fs.rmSync(caseTmpDir, { recursive: true, force: true });
    } catch {
      // ignore temp cleanup errors
    }
  });

  after(() => {
    if (savedMasterKey !== undefined) {
      process.env.SYNAPSE_MASTER_KEY = savedMasterKey;
    } else {
      delete process.env.SYNAPSE_MASTER_KEY;
    }
    if (savedOldMasterKey !== undefined) {
      process.env.SYNAPSE_OLD_MASTER_KEY = savedOldMasterKey;
    } else {
      delete process.env.SYNAPSE_OLD_MASTER_KEY;
    }
    if (savedDataDir !== undefined) {
      process.env.SYNAPSE_DATA_DIR = savedDataDir;
    } else {
      delete process.env.SYNAPSE_DATA_DIR;
    }
    if (savedVaultDir !== undefined) {
      process.env.SYNAPSE_VAULT_DIR = savedVaultDir;
    } else {
      delete process.env.SYNAPSE_VAULT_DIR;
    }
    resetMasterSecretCacheForTests();
    resetVaultMigrationCacheForTests();
  });

  it("60. P1b (1): Rejects all four known default master key strings fail-closed without leaking values", () => {
    assert.equal(KNOWN_DEFAULT_MASTER_KEYS.length, 4);
    for (const defaultKey of KNOWN_DEFAULT_MASTER_KEYS) {
      process.env.SYNAPSE_MASTER_KEY = defaultKey;
      resetMasterSecretCacheForTests();
      assert.throws(
        () => resolveMasterSecret(resolveVaultBaseDir),
        (err: unknown) => {
          assert.ok(err instanceof VaultMasterKeyError);
          assert.equal(
            err.message.includes(defaultKey),
            false,
            "Error message must never echo the rejected master key"
          );
          return true;
        }
      );
    }
  });

  it("61. P1b (2): Rejects short master keys (< 32 characters) in both env and key file", () => {
    const shortSecret = "too-short-vault-secret-31-chars";
    assert.equal(shortSecret.length, 31);
    process.env.SYNAPSE_MASTER_KEY = shortSecret;
    resetMasterSecretCacheForTests();

    assert.throws(
      () => ensureProjectVault("short-key-proj"),
      (err: unknown) => {
        assert.ok(err instanceof VaultMasterKeyError);
        assert.equal(err.message.includes(shortSecret), false);
        assert.ok(err.message.includes("at least 32 characters"));
        return true;
      }
    );

    delete process.env.SYNAPSE_MASTER_KEY;
    resetMasterSecretCacheForTests();
    const keyFile = resolveMasterKeyFilePath(resolveVaultBaseDir());
    fs.mkdirSync(path.dirname(keyFile), { recursive: true });
    fs.writeFileSync(keyFile, "short-file-key\n", { encoding: "utf8", mode: 0o600 });

    assert.throws(
      () => resolveMasterSecret(resolveVaultBaseDir),
      (err: unknown) => err instanceof VaultMasterKeyError
    );
  });

  it("62. P1b (3): Generates a random 0600 .synapse-master.key on first access when env is unset and reuses it", () => {
    const capturedInfo: string[] = [];
    const origInfo = console.info;
    console.info = (...args: unknown[]) => {
      capturedInfo.push(args.map((a) => String(a)).join(" "));
    };

    let firstResolved = "";
    try {
      firstResolved = resolveMasterSecret(resolveVaultBaseDir);
    } finally {
      console.info = origInfo;
    }

    assert.ok(firstResolved.length >= 32);
    const keyFile = resolveMasterKeyFilePath(resolveVaultBaseDir());
    assert.equal(fs.existsSync(keyFile), true);
    assert.equal(fs.readFileSync(keyFile, "utf8").trim(), firstResolved);

    assert.equal(capturedInfo.length, 1);
    assert.ok(
      capturedInfo[0].includes("generated new vault master key file at") &&
        capturedInfo[0].includes("(mode 0600), back it up")
    );
    assert.equal(
      capturedInfo[0].includes(firstResolved),
      false,
      "Generated master key value must never appear in console logs"
    );

    if (process.platform !== "win32") {
      const mode = fs.statSync(keyFile).mode & 0o777;
      assert.equal(mode, 0o600);
    }

    resetMasterSecretCacheForTests();
    const secondResolved = resolveMasterSecret(resolveVaultBaseDir);
    assert.equal(secondResolved, firstResolved);
  });

  it("63. P1b (4): Automatically migrates Secrets.enc from each of the 4 legacy defaults with backup and idempotency", () => {
    process.env.SYNAPSE_MASTER_KEY =
      "p1b-strong-random-active-master-key-for-migration-tests-2026";

    for (let idx = 0; idx < KNOWN_DEFAULT_MASTER_KEYS.length; idx += 1) {
      const legacyDefault = KNOWN_DEFAULT_MASTER_KEYS[idx];
      const projId = `legacy-default-proj-${idx}`;
      const projDir = getProjectDir(projId);
      fs.mkdirSync(projDir, { recursive: true });

      const originalSecrets = {
        DB_PASS: `db-secret-for-default-${idx}`,
        WEBHOOK_TOK: `webhook-secret-for-default-${idx}`,
      };
      const legacyCiphertext = encryptSecretsWithSecret(
        originalSecrets,
        legacyDefault
      );
      const secPath = path.join(projDir, "Secrets.enc");
      fs.writeFileSync(secPath, legacyCiphertext, {
        encoding: "utf8",
        mode: 0o600,
      });

      resetVaultMigrationCacheForTests();
      ensureProjectVault(projId);

      const migratedSecrets = getDecryptedSecrets(projId);
      assert.deepEqual(migratedSecrets, originalSecrets);

      const backups = fs
        .readdirSync(projDir)
        .filter((f) => f.startsWith("Secrets.enc.pre-rekey-") && f.endsWith(".bak"));
      assert.equal(backups.length, 1);

      const backupPath = path.join(projDir, backups[0]);
      const backupRaw = fs.readFileSync(backupPath, "utf8");
      assert.equal(backupRaw, legacyCiphertext);
      assert.deepEqual(
        decryptSecretsStrict(backupRaw, legacyDefault),
        originalSecrets
      );
      if (process.platform !== "win32") {
        assert.equal(fs.statSync(backupPath).mode & 0o777, 0o600);
        assert.equal(fs.statSync(secPath).mode & 0o777, 0o600);
      }

      const audits = readAuditLogs(projId, 20);
      assert.ok(
        audits.some((e) =>
          e.summary.includes("vault re-keyed from a legacy/default master key")
        )
      );
      assert.equal(verifyAuditChain(projId).valid, true);

      const postRekeyBytes = fs.readFileSync(secPath, "utf8");
      resetVaultMigrationCacheForTests();
      ensureProjectVault(projId);
      assert.equal(fs.readFileSync(secPath, "utf8"), postRekeyBytes);
      const backupsAfterSecondRun = fs
        .readdirSync(projDir)
        .filter((f) => f.startsWith("Secrets.enc.pre-rekey-") && f.endsWith(".bak"));
      assert.equal(backupsAfterSecondRun.length, 1);
    }
  });

  it("64. P1b (5): Automatically migrates legacy SHA-256 format (without kdf/salt) to PBKDF2-SHA256 under the new key", () => {
    const legacyDefault = KNOWN_DEFAULT_MASTER_KEYS[2];
    const projId = "legacy-sha256-format-proj";
    const projDir = getProjectDir(projId);
    fs.mkdirSync(projDir, { recursive: true });

    const originalSecrets = {
      LEGACY_API_SECRET: "legacy-sha256-preserved-value",
      SECOND_TOKEN: "second-preserved-value",
    };
    const legacyRaw = createLegacySha256Ciphertext(
      originalSecrets,
      legacyDefault
    );
    const secPath = path.join(projDir, "Secrets.enc");
    fs.writeFileSync(secPath, legacyRaw, "utf8");

    ensureProjectVault(projId);

    const upgradedEnvelope = JSON.parse(fs.readFileSync(secPath, "utf8")) as Record<
      string,
      unknown
    >;
    assert.equal(upgradedEnvelope.kdf, "PBKDF2-SHA256");
    assert.equal(upgradedEnvelope.iterations, 100_000);
    assert.deepEqual(getDecryptedSecrets(projId), originalSecrets);
  });

  it("65. P1b (6): Migrates from custom previous key via comma-separated SYNAPSE_OLD_MASTER_KEY", () => {
    const oldCustomKey = "previous-custom-production-key-32-chars-minimum-ok";
    const activeNewKey = "rotated-new-production-master-key-32-chars-minimum";
    const projId = "custom-old-key-rotation";
    const projDir = getProjectDir(projId);
    fs.mkdirSync(projDir, { recursive: true });

    const expected = { ROTATED_SECRET: "kept-intact-across-custom-rotation" };
    fs.writeFileSync(
      path.join(projDir, "Secrets.enc"),
      encryptSecretsWithSecret(expected, oldCustomKey),
      "utf8"
    );

    process.env.SYNAPSE_MASTER_KEY = activeNewKey;
    process.env.SYNAPSE_OLD_MASTER_KEY = `unrelated-older-key-value-padding-32c, ${oldCustomKey}`;

    ensureProjectVault(projId);
    assert.deepEqual(getDecryptedSecrets(projId), expected);
  });

  it("66. P1b (7): Unknown old key fails closed without altering Secrets.enc bytes, and API routes return clean JSON 500", async () => {
    const unknownOldKey = "completely-unknown-prior-master-key-not-in-env-2026";
    const activeKey = "current-active-master-key-cannot-decrypt-unknown-old";
    const projId = "unknown-key-no-overwrite";
    const projDir = getProjectDir(projId);
    fs.mkdirSync(projDir, { recursive: true });

    const originalCiphertext = encryptSecretsWithSecret(
      { CRITICAL_SECRET: "must-never-be-wiped" },
      unknownOldKey
    );
    const secPath = path.join(projDir, "Secrets.enc");
    fs.writeFileSync(secPath, originalCiphertext, "utf8");

    process.env.SYNAPSE_MASTER_KEY = activeKey;

    assert.throws(
      () => setSecret(projId, "NEW_SECRET", "would-have-overwritten"),
      (err: unknown) => err instanceof VaultKeyMismatchError
    );
    assert.equal(fs.readFileSync(secPath, "utf8"), originalCiphertext);

    assert.throws(
      () => deleteSecret(projId, "CRITICAL_SECRET"),
      (err: unknown) => err instanceof VaultKeyMismatchError
    );
    assert.equal(fs.readFileSync(secPath, "utf8"), originalCiphertext);

    assert.throws(
      () => listSecretKeys(projId),
      (err: unknown) => err instanceof VaultKeyMismatchError
    );
    assert.throws(
      () => decryptSecretsMap("{\"malformed\":true}"),
      (err: unknown) => err instanceof VaultKeyMismatchError
    );

    const getRes = await getProjects(
      new NextRequest(`http://127.0.0.1:3000/api/projects?project_id=${projId}`)
    );
    assert.equal(getRes.status, 500);
    const getBody = (await getRes.json()) as { ok: boolean; error: string };
    assert.equal(getBody.ok, false);
    assert.ok(getBody.error.includes("Unable to decrypt"));

    const postRes = await postProjects(
      new NextRequest("http://127.0.0.1:3000/api/projects", {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({
          action: "set_secret",
          project_id: projId,
          key: "ANOTHER",
          value: "blocked",
        }),
      })
    );
    assert.equal(postRes.status, 500);
    assert.equal(fs.readFileSync(secPath, "utf8"), originalCiphertext);
  });

  it("67. P1b (8): Aborts migration without modifying Secrets.enc when pre-rekey backup creation fails", () => {
    const legacyDefault = KNOWN_DEFAULT_MASTER_KEYS[0];
    process.env.SYNAPSE_MASTER_KEY =
      "active-master-key-for-backup-failure-abort-test-2026";

    const projId = "backup-write-failure-proj";
    const projDir = getProjectDir(projId);
    fs.mkdirSync(projDir, { recursive: true });

    const originalCiphertext = encryptSecretsWithSecret(
      { PROTECTED_KEY: "protected-value" },
      legacyDefault
    );
    const secPath = path.join(projDir, "Secrets.enc");
    fs.writeFileSync(secPath, originalCiphertext, "utf8");

    const fixedIso = "2026-12-10T12:00:00.000Z";
    const expectedStamp = formatPreRekeyUtcTimestamp(new Date(fixedIso));
    const collidingBackupPath = path.join(
      projDir,
      `Secrets.enc.pre-rekey-${expectedStamp}.bak`
    );
    fs.writeFileSync(collidingBackupPath, "existing-backup-do-not-clobber", "utf8");

    const origToISOString = Date.prototype.toISOString;
    Date.prototype.toISOString = () => fixedIso;
    try {
      assert.throws(() => ensureProjectVault(projId));
    } finally {
      Date.prototype.toISOString = origToISOString;
    }

    assert.equal(fs.readFileSync(secPath, "utf8"), originalCiphertext);
    assert.equal(
      fs.readFileSync(collidingBackupPath, "utf8"),
      "existing-backup-do-not-clobber"
    );
  });

  it("68. P1b (9): Rejects X-Synapse-Signature fail-closed when no MCP HMAC secret or token is present", () => {
    const savedHmacEnv = process.env.SYNAPSE_MCP_HMAC_SECRET;
    delete process.env.SYNAPSE_MCP_HMAC_SECRET;
    try {
      const ts = String(Math.floor(Date.now() / 1000));
      const body = JSON.stringify({ jsonrpc: "2.0", id: 1, method: "ping" });
      const forgedWithFormerConstant = crypto
        .createHmac("sha256", "synapse-mcp-hmac")
        .update(`${ts}.${body}`)
        .digest("hex");
      const check = verifyMcpRequestSignature(
        "",
        body,
        forgedWithFormerConstant,
        ts
      );
      assert.equal(check.valid, false);
      assert.ok((check.reason || "").includes("Missing HMAC signing secret"));
    } finally {
      if (savedHmacEnv !== undefined) {
        process.env.SYNAPSE_MCP_HMAC_SECRET = savedHmacEnv;
      } else {
        delete process.env.SYNAPSE_MCP_HMAC_SECRET;
      }
    }
  });
});
