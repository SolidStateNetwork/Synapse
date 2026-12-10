package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/store"
	"golang.org/x/crypto/hkdf"
)

const (
	// MasterKeyEnvVar is the environment override for the Vault root secret.
	MasterKeyEnvVar = "SYNAPSE_MASTER_KEY"
	// MasterKeyFilename is the 0600 file inside SYNAPSE_DATA_DIR shared with v2.5.1.
	MasterKeyFilename = ".synapse-master.key"
	// MinMasterKeyLength enforces a minimum 32-character master secret.
	MinMasterKeyLength = 32
	// GCMNonceSize is the standard 96-bit AES-GCM nonce size.
	GCMNonceSize = 12
	// SubkeySize is 32 bytes (256 bits) for AES-256-GCM and HMAC-SHA256 subkeys.
	SubkeySize = 32

	// PurposeProjectSecrets isolates project secret values.
	PurposeProjectSecrets = "project-secrets"
	// PurposeAuthTOTP isolates encrypted RFC 6238 TOTP seeds.
	PurposeAuthTOTP = "auth-totp"
	// PurposeAuthCSRF isolates session-bound CSRF HMAC keys.
	PurposeAuthCSRF = "auth-csrf"
	// PurposeAuthRecovery isolates single-use recovery-code HMAC keys.
	PurposeAuthRecovery = "auth-recovery"
)

// KnownDefaultMasterKeys lists all historical default/placeholder keys rejected since P1b.
var KnownDefaultMasterKeys = []string{
	"synapse-production-aes-256-gcm-master-key",
	"synapse-local-aes-256-gcm-master-key",
	"synapse-default-aes-256-gcm-master-secret-key-2026",
	"change-me-in-production-aes-256-gcm-master-key",
}

var (
	// ErrInvalidMasterKey indicates a missing, short, or known-default master key.
	ErrInvalidMasterKey = errors.New("vault: invalid or insecure master key")
	// ErrInvalidPurpose indicates an empty HKDF purpose string.
	ErrInvalidPurpose = errors.New("vault: purpose must not be empty")
	// ErrDecryptFailed indicates AEAD authentication failure, key mismatch, or tampered AAD/ciphertext.
	ErrDecryptFailed = errors.New("vault: decryption failed (key/purpose mismatch or corrupted ciphertext)")
	// ErrStoreNotConfigured indicates persistence methods were called on an in-memory-only Vault.
	ErrStoreNotConfigured = errors.New("vault: SQLite store is not configured")
)

var hkdfDomainSalt = []byte("synapse-vault-hkdf-v2")

// Vault provides AES-256-GCM encryption with HKDF-SHA256 per-purpose subkeys backed by SQLite.
type Vault struct {
	masterKey []byte
	store     *store.Store
}

// IsKnownDefaultMasterKey reports whether candidate matches any rejected placeholder key.
func IsKnownDefaultMasterKey(candidate string) bool {
	trimmed := strings.TrimSpace(candidate)
	for _, known := range KnownDefaultMasterKeys {
		if trimmed == known {
			return true
		}
	}
	return false
}

// ValidateMasterSecret validates a master secret without echoing its value in error messages.
func ValidateMasterSecret(rawCandidate, sourceLabel string) (string, error) {
	trimmed := strings.TrimSpace(rawCandidate)
	if IsKnownDefaultMasterKey(trimmed) {
		return "", fmt.Errorf("%w: refusing known default master key from %s", ErrInvalidMasterKey, sourceLabel)
	}
	if len(trimmed) < MinMasterKeyLength {
		return "", fmt.Errorf(
			"%w: master key from %s must be at least %d characters (received %d)",
			ErrInvalidMasterKey,
			sourceLabel,
			MinMasterKeyLength,
			len(trimmed),
		)
	}
	return trimmed, nil
}

// ResolveMasterKey resolves SYNAPSE_MASTER_KEY or loads/generates <dataDir>/.synapse-master.key (0600).
func ResolveMasterKey(dataDir string) (string, error) {
	if rawEnv := strings.TrimSpace(os.Getenv(MasterKeyEnvVar)); rawEnv != "" {
		return ValidateMasterSecret(rawEnv, MasterKeyEnvVar)
	}
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return "", fmt.Errorf("%w: dataDir is required when %s is unset", ErrInvalidMasterKey, MasterKeyEnvVar)
	}
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return "", fmt.Errorf("create vault dataDir %s: %w", cleanDir, err)
	}
	keyPath := filepath.Join(cleanDir, MasterKeyFilename)
	if existingBytes, err := os.ReadFile(keyPath); err == nil {
		validated, valErr := ValidateMasterSecret(string(existingBytes), "master key file")
		if valErr != nil {
			return "", valErr
		}
		_ = os.Chmod(keyPath, 0o600)
		return validated, nil
	}

	raw := make([]byte, 48)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate random master key: %w", err)
	}
	generated := base64.RawURLEncoding.EncodeToString(raw)

	f, err := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			racedBytes, readErr := os.ReadFile(keyPath)
			if readErr != nil {
				return "", fmt.Errorf("read raced master key file: %w", readErr)
			}
			return ValidateMasterSecret(string(racedBytes), "master key file")
		}
		return "", fmt.Errorf("create master key file %s: %w", keyPath, err)
	}
	_, writeErr := f.WriteString(generated + "\n")
	closeErr := f.Close()
	if writeErr != nil {
		return "", fmt.Errorf("write master key file: %w", writeErr)
	}
	if closeErr != nil {
		return "", fmt.Errorf("close master key file: %w", closeErr)
	}
	_ = os.Chmod(keyPath, 0o600)
	return generated, nil
}

// New constructs a Vault using an explicit validated master secret and optional SQLite Store.
func New(masterSecret string, st *store.Store) (*Vault, error) {
	validated, err := ValidateMasterSecret(masterSecret, "vault.New")
	if err != nil {
		return nil, err
	}
	keyCopy := make([]byte, len(validated))
	copy(keyCopy, validated)
	return &Vault{
		masterKey: keyCopy,
		store:     st,
	}, nil
}

// NewFromDataDir resolves the master key from env or <dataDir>/.synapse-master.key and binds Store.
func NewFromDataDir(dataDir string, st *store.Store) (*Vault, error) {
	secret, err := ResolveMasterKey(dataDir)
	if err != nil {
		return nil, err
	}
	return New(secret, st)
}

// DeriveSubkey derives a domain-separated 32-byte subkey for purpose using HKDF-SHA256.
func (v *Vault) DeriveSubkey(purpose string) ([]byte, error) {
	cleanPurpose := strings.TrimSpace(purpose)
	if cleanPurpose == "" {
		return nil, ErrInvalidPurpose
	}
	info := []byte("synapse.vault.v2:" + cleanPurpose)
	reader := hkdf.New(sha256.New, v.masterKey, hkdfDomainSalt, info)
	subkey := make([]byte, SubkeySize)
	if _, err := io.ReadFull(reader, subkey); err != nil {
		return nil, fmt.Errorf("derive hkdf subkey: %w", err)
	}
	return subkey, nil
}

// Encrypt encrypts plaintext under the HKDF-SHA256 subkey for purpose with AEAD AAD binding.
func (v *Vault) Encrypt(purpose, aad string, plaintext []byte) (nonce, ciphertext []byte, err error) {
	subkey, err := v.DeriveSubkey(purpose)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(subkey)
	if err != nil {
		return nil, nil, fmt.Errorf("init aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, fmt.Errorf("init gcm: %w", err)
	}
	nonce = make([]byte, GCMNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("generate gcm nonce: %w", err)
	}
	boundAAD := []byte(strings.TrimSpace(purpose) + "\x00" + aad)
	ciphertext = gcm.Seal(nil, nonce, plaintext, boundAAD)
	return nonce, ciphertext, nil
}

// Decrypt authenticates and decrypts ciphertext under the HKDF-SHA256 subkey for purpose and aad.
func (v *Vault) Decrypt(purpose, aad string, nonce, ciphertext []byte) ([]byte, error) {
	subkey, err := v.DeriveSubkey(purpose)
	if err != nil {
		return nil, err
	}
	if len(nonce) != GCMNonceSize {
		return nil, ErrDecryptFailed
	}
	block, err := aes.NewCipher(subkey)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	boundAAD := []byte(strings.TrimSpace(purpose) + "\x00" + aad)
	pt, openErr := gcm.Open(nil, nonce, ciphertext, boundAAD)
	if openErr != nil {
		return nil, ErrDecryptFailed
	}
	return pt, nil
}

// Set encrypts and persists a secret value in SQLite under (scope, key) with purpose isolation.
func (v *Vault) Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error {
	if v.store == nil {
		return ErrStoreNotConfigured
	}
	cleanScope := strings.TrimSpace(scope)
	cleanKey := strings.TrimSpace(key)
	if cleanScope == "" || cleanKey == "" {
		return errors.New("vault: scope and key must not be empty")
	}
	aad := cleanScope + "\x00" + cleanKey
	nonce, ct, err := v.Encrypt(purpose, aad, plaintext)
	if err != nil {
		return err
	}
	return v.store.PutVaultEntry(ctx, store.VaultRecord{
		Scope:      cleanScope,
		SecretKey:  cleanKey,
		Purpose:    strings.TrimSpace(purpose),
		Nonce:      nonce,
		Ciphertext: ct,
	})
}

// Get fetches and decrypts a secret value from SQLite verifying its purpose and (scope, key) AAD.
func (v *Vault) Get(ctx context.Context, purpose, scope, key string) ([]byte, error) {
	if v.store == nil {
		return nil, ErrStoreNotConfigured
	}
	cleanScope := strings.TrimSpace(scope)
	cleanKey := strings.TrimSpace(key)
	rec, err := v.store.GetVaultEntry(ctx, cleanScope, cleanKey)
	if err != nil {
		return nil, err
	}
	if rec.Purpose != strings.TrimSpace(purpose) {
		return nil, ErrDecryptFailed
	}
	aad := cleanScope + "\x00" + cleanKey
	return v.Decrypt(purpose, aad, rec.Nonce, rec.Ciphertext)
}

// Delete removes an encrypted entry from SQLite.
func (v *Vault) Delete(ctx context.Context, scope, key string) error {
	if v.store == nil {
		return ErrStoreNotConfigured
	}
	return v.store.DeleteVaultEntry(ctx, strings.TrimSpace(scope), strings.TrimSpace(key))
}

// ListKeys returns all secret keys stored under scope in ascending order.
func (v *Vault) ListKeys(ctx context.Context, scope string) ([]string, error) {
	if v.store == nil {
		return nil, ErrStoreNotConfigured
	}
	return v.store.ListVaultEntryKeys(ctx, strings.TrimSpace(scope))
}
