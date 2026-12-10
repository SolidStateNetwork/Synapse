import crypto from "crypto";

export const PBKDF2_ITERATIONS = 100_000;

export class VaultKeyMismatchError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "VaultKeyMismatchError";
  }
}

export function derivePbkdf2KeyFromSecret(
  secret: string,
  salt: Buffer = Buffer.alloc(16, 0),
  iterations = PBKDF2_ITERATIONS
): Buffer {
  return crypto.pbkdf2Sync(secret, salt, iterations, 32, "sha256");
}

export function deriveLegacySha256KeyFromSecret(secret: string): Buffer {
  return crypto.createHash("sha256").update(secret).digest();
}

export function encryptSecretsWithSecret(
  secrets: Record<string, string>,
  secret: string
): string {
  const salt = crypto.randomBytes(16);
  const key = derivePbkdf2KeyFromSecret(secret, salt, PBKDF2_ITERATIONS);
  const iv = crypto.randomBytes(12);
  const cipher = crypto.createCipheriv("aes-256-gcm", key, iv);
  const plaintext = Buffer.from(JSON.stringify(secrets), "utf8");
  const encrypted = Buffer.concat([cipher.update(plaintext), cipher.final()]);
  const authTag = cipher.getAuthTag();
  return JSON.stringify({
    alg: "AES-256-GCM",
    kdf: "PBKDF2-SHA256",
    iterations: PBKDF2_ITERATIONS,
    salt: salt.toString("hex"),
    iv: iv.toString("hex"),
    tag: authTag.toString("hex"),
    ciphertext: encrypted.toString("base64"),
  });
}

export function decryptSecretsStrict(
  rawEnc: string,
  secret: string
): Record<string, string> {
  if (!rawEnc || !rawEnc.trim()) {
    return {};
  }
  try {
    const parsed: unknown = JSON.parse(rawEnc);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
      throw new VaultKeyMismatchError("Malformed encrypted vault envelope");
    }
    const envelope = parsed as Record<string, unknown>;
    if (
      typeof envelope.iv !== "string" ||
      typeof envelope.tag !== "string" ||
      typeof envelope.ciphertext !== "string"
    ) {
      throw new VaultKeyMismatchError("Encrypted vault envelope missing iv, tag, or ciphertext");
    }

    const key =
      envelope.kdf === "PBKDF2-SHA256" && typeof envelope.salt === "string"
        ? derivePbkdf2KeyFromSecret(
            secret,
            Buffer.from(envelope.salt, "hex"),
            Math.max(10_000, Number(envelope.iterations) || PBKDF2_ITERATIONS)
          )
        : deriveLegacySha256KeyFromSecret(secret);

    const iv = Buffer.from(envelope.iv, "hex");
    const tag = Buffer.from(envelope.tag, "hex");
    if (iv.length !== 12 || tag.length !== 16) {
      throw new VaultKeyMismatchError("Invalid AES-256-GCM IV or authentication tag length");
    }
    const ciphertext = Buffer.from(envelope.ciphertext, "base64");
    const decipher = crypto.createDecipheriv("aes-256-gcm", key, iv);
    decipher.setAuthTag(tag);
    const decrypted = Buffer.concat([
      decipher.update(ciphertext),
      decipher.final(),
    ]);
    const mapCandidate: unknown = JSON.parse(decrypted.toString("utf8"));
    if (
      !mapCandidate ||
      typeof mapCandidate !== "object" ||
      Array.isArray(mapCandidate)
    ) {
      throw new VaultKeyMismatchError("Decrypted vault payload is not a key-value object");
    }
    const out: Record<string, string> = {};
    for (const [k, v] of Object.entries(mapCandidate as Record<string, unknown>)) {
      out[k] = typeof v === "string" ? v : String(v ?? "");
    }
    return out;
  } catch (err) {
    if (err instanceof VaultKeyMismatchError) {
      throw err;
    }
    throw new VaultKeyMismatchError(
      "Failed to decrypt Secrets.enc: master key mismatch or corrupted ciphertext. Set SYNAPSE_OLD_MASTER_KEY to migrate from a previous custom key, or restore the original SYNAPSE_MASTER_KEY."
    );
  }
}
