package vault

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/store"
	"golang.org/x/crypto/pbkdf2"
)

func TestMasterKeyValidationAndFileGeneration(t *testing.T) {
	for _, known := range KnownDefaultMasterKeys {
		t.Setenv(MasterKeyEnvVar, known)
		if _, err := ResolveMasterKey(t.TempDir()); !errors.Is(err, ErrInvalidMasterKey) {
			t.Fatalf("expected ErrInvalidMasterKey for known default, got %v", err)
		} else if strings.Contains(err.Error(), known) {
			t.Fatal("error message must never echo rejected master key")
		}
	}

	short := "too-short-31-chars-master-key!!"
	t.Setenv(MasterKeyEnvVar, short)
	if _, err := ResolveMasterKey(t.TempDir()); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("expected ErrInvalidMasterKey for short key, got %v", err)
	} else if strings.Contains(err.Error(), short) {
		t.Fatal("error message must never echo short master key")
	}

	t.Setenv(MasterKeyEnvVar, "")
	if _, err := ResolveMasterKey(""); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("expected ErrInvalidMasterKey when dataDir empty, got %v", err)
	}

	dataDir := t.TempDir()
	key1, err := ResolveMasterKey(dataDir)
	if err != nil {
		t.Fatalf("ResolveMasterKey auto-generate failed: %v", err)
	}
	if len(key1) < MinMasterKeyLength {
		t.Fatalf("expected generated key >= %d chars, got %d", MinMasterKeyLength, len(key1))
	}
	keyFile := filepath.Join(dataDir, MasterKeyFilename)
	info, err := os.Stat(keyFile)
	if err != nil {
		t.Fatalf("stat %s: %v", keyFile, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 on %s, got %o", keyFile, info.Mode().Perm())
	}

	// Second call reloads deterministically
	key2, err := ResolveMasterKey(dataDir)
	if err != nil || key2 != key1 {
		t.Fatalf("expected idempotent reload %q, got %q (%v)", key1, key2, err)
	}

	// Short key persisted in file must fail closed
	badDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badDir, MasterKeyFilename), []byte("short\n"), 0o600)
	if _, err := ResolveMasterKey(badDir); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("expected ErrInvalidMasterKey for short key file, got %v", err)
	}
}

func TestHKDFSubkeyIsolationAndStoreRoundTrip(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	t.Setenv(MasterKeyEnvVar, "")

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := New("short", st); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("expected ErrInvalidMasterKey, got %v", err)
	}

	v, err := NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatalf("NewFromDataDir: %v", err)
	}

	if _, err := v.DeriveSubkey("   "); !errors.Is(err, ErrInvalidPurpose) {
		t.Fatalf("expected ErrInvalidPurpose, got %v", err)
	}
	subProj, err := v.DeriveSubkey(PurposeProjectSecrets)
	if err != nil || len(subProj) != SubkeySize {
		t.Fatalf("DeriveSubkey project: %v", err)
	}
	subTOTP, err := v.DeriveSubkey(PurposeAuthTOTP)
	if err != nil || len(subTOTP) != SubkeySize {
		t.Fatalf("DeriveSubkey totp: %v", err)
	}
	if bytes.Equal(subProj, subTOTP) {
		t.Fatal("HKDF subkeys for distinct purposes must never collide")
	}

	// Cross-purpose and cross-AAD decryption must fail closed
	nonce, ct, err := v.Encrypt(PurposeAuthTOTP, "user:1", []byte("JBSWY3DPEHPK3PXP"))
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if _, err := v.Decrypt(PurposeProjectSecrets, "user:1", nonce, ct); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed across purpose boundary, got %v", err)
	}
	if _, err := v.Decrypt(PurposeAuthTOTP, "user:2", nonce, ct); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed across AAD boundary, got %v", err)
	}
	if _, err := v.Decrypt(PurposeAuthTOTP, "user:1", []byte("bad-nonce"), ct); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for invalid nonce length, got %v", err)
	}
	if _, err := v.Decrypt("   ", "user:1", nonce, ct); !errors.Is(err, ErrInvalidPurpose) {
		t.Fatalf("expected ErrInvalidPurpose, got %v", err)
	}

	// Store persistence & cross-purpose read rejection
	if err := v.Set(ctx, PurposeProjectSecrets, "", "k", []byte("x")); err == nil {
		t.Fatal("expected error for empty scope")
	}
	if err := v.Set(ctx, PurposeProjectSecrets, "project:p1", "DB_PASS", []byte("super-secret-value")); err != nil {
		t.Fatalf("Vault.Set: %v", err)
	}
	got, err := v.Get(ctx, PurposeProjectSecrets, "project:p1", "DB_PASS")
	if err != nil || string(got) != "super-secret-value" {
		t.Fatalf("Vault.Get mismatch: %q (%v)", string(got), err)
	}
	if _, err := v.Get(ctx, PurposeAuthTOTP, "project:p1", "DB_PASS"); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed when reading stored secret with wrong purpose, got %v", err)
	}
	keys, err := v.ListKeys(ctx, "project:p1")
	if err != nil || len(keys) != 1 || keys[0] != "DB_PASS" {
		t.Fatalf("Vault.ListKeys: %+v (%v)", keys, err)
	}
	if err := v.Delete(ctx, "project:p1", "DB_PASS"); err != nil {
		t.Fatalf("Vault.Delete: %v", err)
	}
	if _, err := v.Get(ctx, PurposeProjectSecrets, "project:p1", "DB_PASS"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected store.ErrNotFound after delete, got %v", err)
	}

	// Nil-store guardrails
	memVault, err := New(keyFromFile(t, filepath.Join(dataDir, MasterKeyFilename)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := memVault.Set(ctx, PurposeProjectSecrets, "s", "k", []byte("v")); !errors.Is(err, ErrStoreNotConfigured) {
		t.Fatalf("expected ErrStoreNotConfigured on Set, got %v", err)
	}
	if _, err := memVault.Get(ctx, PurposeProjectSecrets, "s", "k"); !errors.Is(err, ErrStoreNotConfigured) {
		t.Fatalf("expected ErrStoreNotConfigured on Get, got %v", err)
	}
	if err := memVault.Delete(ctx, "s", "k"); !errors.Is(err, ErrStoreNotConfigured) {
		t.Fatalf("expected ErrStoreNotConfigured on Delete, got %v", err)
	}
	if _, err := memVault.ListKeys(ctx, "s"); !errors.Is(err, ErrStoreNotConfigured) {
		t.Fatalf("expected ErrStoreNotConfigured on ListKeys, got %v", err)
	}
	if _, err := memVault.ImportLegacyV251DataDir(ctx, dataDir); !errors.Is(err, ErrStoreNotConfigured) {
		t.Fatalf("expected ErrStoreNotConfigured on ImportLegacyV251DataDir, got %v", err)
	}
}

func TestReadOnlyImportOfRealV251FixturesNeverModifiesLegacyFiles(t *testing.T) {
	ctx := context.Background()
	t.Setenv(MasterKeyEnvVar, "")

	masterFixture, err := os.ReadFile(filepath.Join("testdata", "v251", "master_key.fixture.txt"))
	if err != nil {
		t.Fatalf("read master_key fixture: %v", err)
	}
	pbkdf2Fixture, err := os.ReadFile(filepath.Join("testdata", "v251", "secrets_pbkdf2_v251.fixture.json"))
	if err != nil {
		t.Fatalf("read pbkdf2 fixture: %v", err)
	}
	legacyShaFixture, err := os.ReadFile(filepath.Join("testdata", "v251", "secrets_legacy_sha256.fixture.json"))
	if err != nil {
		t.Fatalf("read legacy sha256 fixture: %v", err)
	}

	// Stage a real v2.5.1 SYNAPSE_DATA_DIR layout with .synapse-master.key, projects/alpha/Secrets.enc, and projects/beta/secrets.enc
	legacyDataDir := t.TempDir()
	alphaDir := filepath.Join(legacyDataDir, "projects", "alpha")
	betaDir := filepath.Join(legacyDataDir, "projects", "beta")
	emptyProjDir := filepath.Join(legacyDataDir, "projects", "empty-proj")
	for _, d := range []string{alphaDir, betaDir, emptyProjDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	keyPath := filepath.Join(legacyDataDir, ".synapse-master.key")
	alphaEncPath := filepath.Join(alphaDir, "Secrets.enc")
	betaEncPath := filepath.Join(betaDir, "secrets.enc")

	if err := os.WriteFile(keyPath, masterFixture, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(alphaEncPath, pbkdf2Fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(betaEncPath, legacyShaFixture, 0o600); err != nil {
		t.Fatal(err)
	}

	beforeKeyHash := sha256File(t, keyPath)
	beforeAlphaHash := sha256File(t, alphaEncPath)
	beforeBetaHash := sha256File(t, betaEncPath)
	beforeAlphaStat, _ := os.Stat(alphaEncPath)
	beforeBetaStat, _ := os.Stat(betaEncPath)

	// Open SQLite store and Vault on the same data directory and run read-only v2.5.1 import
	st, err := store.OpenDataDir(ctx, legacyDataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v, err := NewFromDataDir(legacyDataDir, st)
	if err != nil {
		t.Fatal(err)
	}

	report, err := v.ImportLegacyV251DataDir(ctx, legacyDataDir)
	if err != nil {
		t.Fatalf("ImportLegacyV251DataDir failed: %v", err)
	}
	if report.ProjectsScanned != 3 || report.FilesImported != 2 || report.SecretsImported != 4 {
		t.Fatalf("unexpected import report: %+v", report)
	}

	// Verify decrypted values inside the new HKDF-SHA256 SQLite Vault match the Node.js plaintext values
	gotDB, err := v.Get(ctx, PurposeProjectSecrets, "project:alpha", "DATABASE_URL")
	if err != nil || string(gotDB) != "postgres://synapse_app:fixture-db-password-alpha-2026@127.0.0.1:5432/synapse" {
		t.Fatalf("imported DATABASE_URL mismatch: %q (%v)", string(gotDB), err)
	}
	gotHook, err := v.Get(ctx, PurposeProjectSecrets, "project:alpha", "WEBHOOK_HMAC_SECRET")
	if err != nil || string(gotHook) != "fixture-webhook-signing-secret-alpha-987654" {
		t.Fatalf("imported WEBHOOK_HMAC_SECRET mismatch: %q (%v)", string(gotHook), err)
	}
	gotLegacy, err := v.Get(ctx, PurposeProjectSecrets, "project:beta", "LEGACY_SERVICE_SECRET")
	if err != nil || string(gotLegacy) != "fixture-legacy-sha256-secret-beta-2026" {
		t.Fatalf("imported LEGACY_SERVICE_SECRET mismatch: %q (%v)", string(gotLegacy), err)
	}

	// Guarantee legacy files were NEVER modified
	if sha256File(t, keyPath) != beforeKeyHash {
		t.Fatal(".synapse-master.key was modified during read-only import")
	}
	if sha256File(t, alphaEncPath) != beforeAlphaHash {
		t.Fatal("alpha Secrets.enc was modified during read-only import")
	}
	if sha256File(t, betaEncPath) != beforeBetaHash {
		t.Fatal("beta secrets.enc was modified during read-only import")
	}
	afterAlphaStat, _ := os.Stat(alphaEncPath)
	afterBetaStat, _ := os.Stat(betaEncPath)
	if !afterAlphaStat.ModTime().Equal(beforeAlphaStat.ModTime()) || !afterBetaStat.ModTime().Equal(beforeBetaStat.ModTime()) {
		t.Fatal("legacy Secrets.enc modification timestamps changed during read-only import")
	}
}

func TestDecryptV251EnvelopeEdgeCases(t *testing.T) {
	validSecret := "v251_fixture_master_key_base64url_random_48bytes_0123456789abcdef"

	// Empty input returns empty map
	emptyMap, err := DecryptV251Envelope([]byte("   "), validSecret)
	if err != nil || len(emptyMap) != 0 {
		t.Fatalf("expected empty map on empty envelope, got %+v (%v)", emptyMap, err)
	}

	// Wrong master key on real PBKDF2 fixture fails closed with ErrDecryptFailed
	pbkdf2Fixture, err := os.ReadFile(filepath.Join("testdata", "v251", "secrets_pbkdf2_v251.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecryptV251Envelope(pbkdf2Fixture, "wrong_master_key_that_is_at_least_32_characters_long"); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed on wrong master key, got %v", err)
	}

	// Malformed envelopes
	badPayloads := []string{
		`{not-json`,
		`{"alg":"AES-256-GCM"}`,
		`{"kdf":"PBKDF2-SHA256","salt":"zz","iv":"a1b2c3d4e5f60718293a4b5c","tag":"00112233445566778899aabbccddeeff","ciphertext":"AA=="}`,
		`{"iv":"short","tag":"short","ciphertext":"AA=="}`,
		`{"iv":"a1b2c3d4e5f60718293a4b5c","tag":"00112233445566778899aabbccddeeff","ciphertext":"***not-base64***"}`,
	}
	for _, bad := range badPayloads {
		if _, err := DecryptV251Envelope([]byte(bad), validSecret); !errors.Is(err, ErrDecryptFailed) {
			t.Fatalf("expected ErrDecryptFailed for payload %q, got %v", bad, err)
		}
	}

	if _, err := DecryptV251Envelope([]byte(`{}`), "short"); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("expected ErrInvalidMasterKey, got %v", err)
	}
	if _, err := ReadMasterKeyFileReadOnly(filepath.Join(t.TempDir(), "missing.key")); err == nil {
		t.Fatal("expected error reading missing master key file")
	}
}

func TestLegacyImportAdditionalPathsAndEnvMasterKey(t *testing.T) {
	ctx := context.Background()
	validSecret := "v251_fixture_master_key_base64url_random_48bytes_0123456789abcdef"
	t.Setenv(MasterKeyEnvVar, validSecret)

	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v, err := NewFromDataDir(dataDir, st)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := v.ImportLegacyV251DataDir(ctx, "   "); err == nil {
		t.Fatal("expected error for empty dataDir")
	}

	// 1. DataDir without projects/ directory and with top-level secrets.enc succeeds cleanly
	topEncFixture, err := os.ReadFile(filepath.Join("testdata", "v251", "secrets_legacy_sha256.fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	noProjDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(noProjDir, "secrets.enc"), topEncFixture, 0o600); err != nil {
		t.Fatal(err)
	}
	rep, err := v.ImportLegacyV251DataDir(ctx, noProjDir)
	if err != nil || rep.FilesImported != 1 || rep.SecretsImported != 1 {
		t.Fatalf("expected top-level secrets.enc import, got %+v (%v)", rep, err)
	}
	gotDefault, err := v.Get(ctx, PurposeProjectSecrets, "project:default", "LEGACY_SERVICE_SECRET")
	if err != nil || string(gotDefault) != "fixture-legacy-sha256-secret-beta-2026" {
		t.Fatalf("expected imported project:default secret, got %q (%v)", string(gotDefault), err)
	}

	// 2. Corrupted project Secrets.enc surfaces error without modifying disk
	badProjRoot := t.TempDir()
	badProj := filepath.Join(badProjRoot, "projects", "broken")
	_ = os.MkdirAll(badProj, 0o700)
	_ = os.WriteFile(filepath.Join(badProjRoot, "projects", "readme.txt"), []byte("skip-file"), 0o600)
	_ = os.WriteFile(filepath.Join(badProj, "Secrets.enc"), []byte("{corrupt"), 0o600)
	if _, err := v.ImportLegacyV251DataDir(ctx, badProjRoot); err == nil {
		t.Fatal("expected error for corrupted project Secrets.enc")
	}

	// 3. Fallback to v.masterKey when neither .synapse-master.key nor SYNAPSE_MASTER_KEY is set
	t.Setenv(MasterKeyEnvVar, "")
	memDataDir := t.TempDir()
	repEmpty, err := v.ImportLegacyV251DataDir(ctx, memDataDir)
	if err != nil || repEmpty.FilesImported != 0 {
		t.Fatalf("expected 0 imported files on empty dir, got %+v (%v)", repEmpty, err)
	}

	// 4. Invalid NewFromDataDir when env master key is weak
	t.Setenv(MasterKeyEnvVar, "short")
	if _, err := NewFromDataDir(dataDir, st); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("expected ErrInvalidMasterKey on NewFromDataDir, got %v", err)
	}

	// 5. Invalid .synapse-master.key inside legacy dataDir fails ImportLegacyV251DataDir
	t.Setenv(MasterKeyEnvVar, "")
	badKeyDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badKeyDir, MasterKeyFilename), []byte("short"), 0o600)
	if _, err := v.ImportLegacyV251DataDir(ctx, badKeyDir); !errors.Is(err, ErrInvalidMasterKey) {
		t.Fatalf("expected ErrInvalidMasterKey on short legacy key file, got %v", err)
	}

	// 6. Set with empty purpose fails closed
	if err := v.Set(ctx, "", "project:x", "K", []byte("V")); !errors.Is(err, ErrInvalidPurpose) {
		t.Fatalf("expected ErrInvalidPurpose on Set, got %v", err)
	}

	// 7. ResolveMasterKey blocked directory error branch
	t.Setenv(MasterKeyEnvVar, "")
	blocker := filepath.Join(t.TempDir(), "blocker-file")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	if _, err := ResolveMasterKey(filepath.Join(blocker, "nested")); err == nil {
		t.Fatal("expected ResolveMasterKey error when dataDir parent is a file")
	}

	// 8. DecryptV251Envelope with non-object JSON payload (array) and non-string/null values + low PBKDF2 iterations clamping
	arrPlain := `[1,2,3]`
	nonStrPlain := `{"NUM":42,"EMPTY":null}`
	vLocal, _ := New(validSecret, nil)
	_ = vLocal
	arrEnv := buildTestLegacyShaEnvelope(t, validSecret, arrPlain)
	if _, err := DecryptV251Envelope(arrEnv, validSecret); !errors.Is(err, ErrDecryptFailed) {
		t.Fatalf("expected ErrDecryptFailed for JSON array payload, got %v", err)
	}
	nonStrEnv := buildTestPBKDF2Envelope(t, validSecret, nonStrPlain, 0)
	parsedMap, err := DecryptV251Envelope(nonStrEnv, validSecret)
	if err != nil || parsedMap["NUM"] != "42" || parsedMap["EMPTY"] != "" {
		t.Fatalf("expected coerced values from DecryptV251Envelope, got %+v (%v)", parsedMap, err)
	}
}

func buildTestLegacyShaEnvelope(t *testing.T, secret, rawJSON string) []byte {
	t.Helper()
	sum := sha256.Sum256([]byte(secret))
	return sealTestEnvelope(t, sum[:], rawJSON, "", "", 0)
}

func buildTestPBKDF2Envelope(t *testing.T, secret, rawJSON string, reportedIters int) []byte {
	t.Helper()
	salt := []byte("0123456789abcdef")
	key := deriveTestPBKDF2(secret, salt, 100_000)
	if reportedIters > 0 && reportedIters < 10_000 {
		key = deriveTestPBKDF2(secret, salt, 10_000)
	}
	return sealTestEnvelope(t, key, rawJSON, "PBKDF2-SHA256", "30313233343536373839616263646566", reportedIters)
}

func keyFromFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

func sha256File(t *testing.T, p string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func deriveTestPBKDF2(secret string, salt []byte, iters int) []byte {
	return pbkdf2.Key([]byte(secret), salt, iters, SubkeySize, sha256.New)
}

func sealTestEnvelope(t *testing.T, key []byte, rawPlain, kdf, saltHex string, iters int) []byte {
	t.Helper()
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	iv := []byte("123456789012")
	sealed := gcm.Seal(nil, iv, []byte(rawPlain), nil)
	ct := sealed[:len(sealed)-16]
	tag := sealed[len(sealed)-16:]
	out, err := json.Marshal(v251Envelope{
		Alg:        "AES-256-GCM",
		KDF:        kdf,
		Iterations: iters,
		Salt:       saltHex,
		IV:         hex.EncodeToString(iv),
		Tag:        hex.EncodeToString(tag),
		Ciphertext: base64.StdEncoding.EncodeToString(ct),
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
