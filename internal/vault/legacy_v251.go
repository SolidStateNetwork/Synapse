package vault

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/crypto/pbkdf2"
)

const (
	legacyPBKDF2DefaultIterations = 100_000
	legacyPBKDF2MinIterations     = 10_000
	legacyGCMTagSize              = 16
)

type v251Envelope struct {
	Alg        string `json:"alg"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	IV         string `json:"iv"`
	Tag        string `json:"tag"`
	Ciphertext string `json:"ciphertext"`
}

// LegacyImportReport summarizes a read-only import of v2.5.1 Secrets.enc / secrets.enc files.
type LegacyImportReport struct {
	ProjectsScanned int
	FilesImported   int
	SecretsImported int
	ProjectKeys     map[string][]string
}

// ReadMasterKeyFileReadOnly reads a .synapse-master.key file strictly read-only without chmod or writes.
func ReadMasterKeyFileReadOnly(keyFilePath string) (string, error) {
	raw, err := os.ReadFile(keyFilePath)
	if err != nil {
		return "", fmt.Errorf("read legacy master key file: %w", err)
	}
	return ValidateMasterSecret(string(raw), "legacy master key file")
}

// DecryptV251Envelope decrypts a v2.5.1 Secrets.enc / secrets.enc JSON payload in memory
// (supporting both PBKDF2-SHA256 and pre-v2.4 SHA-256 envelopes) without touching disk.
func DecryptV251Envelope(rawJSON []byte, masterSecret string) (map[string]string, error) {
	validatedSecret, err := ValidateMasterSecret(masterSecret, "v2.5.1 decrypt")
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(rawJSON))
	if trimmed == "" {
		return map[string]string{}, nil
	}

	var env v251Envelope
	if err := json.Unmarshal([]byte(trimmed), &env); err != nil {
		return nil, fmt.Errorf("%w: malformed v2.5.1 envelope JSON", ErrDecryptFailed)
	}
	if env.IV == "" || env.Tag == "" || env.Ciphertext == "" {
		return nil, fmt.Errorf("%w: missing iv, tag, or ciphertext", ErrDecryptFailed)
	}

	var key []byte
	if env.KDF == "PBKDF2-SHA256" && env.Salt != "" {
		saltBytes, saltErr := hex.DecodeString(env.Salt)
		if saltErr != nil || len(saltBytes) == 0 {
			return nil, fmt.Errorf("%w: invalid PBKDF2 salt hex", ErrDecryptFailed)
		}
		iters := env.Iterations
		if iters <= 0 {
			iters = legacyPBKDF2DefaultIterations
		}
		if iters < legacyPBKDF2MinIterations {
			iters = legacyPBKDF2MinIterations
		}
		key = pbkdf2.Key([]byte(validatedSecret), saltBytes, iters, SubkeySize, sha256.New)
	} else {
		sum := sha256.Sum256([]byte(validatedSecret))
		key = sum[:]
	}

	ivBytes, ivErr := hex.DecodeString(env.IV)
	tagBytes, tagErr := hex.DecodeString(env.Tag)
	if ivErr != nil || tagErr != nil || len(ivBytes) != GCMNonceSize || len(tagBytes) != legacyGCMTagSize {
		return nil, fmt.Errorf("%w: invalid AES-256-GCM IV or tag length", ErrDecryptFailed)
	}
	ctBytes, ctErr := base64.StdEncoding.DecodeString(env.Ciphertext)
	if ctErr != nil {
		return nil, fmt.Errorf("%w: invalid base64 ciphertext", ErrDecryptFailed)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrDecryptFailed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrDecryptFailed
	}

	combined := make([]byte, 0, len(ctBytes)+len(tagBytes))
	combined = append(combined, ctBytes...)
	combined = append(combined, tagBytes...)
	pt, openErr := gcm.Open(nil, ivBytes, combined, nil)
	if openErr != nil {
		return nil, ErrDecryptFailed
	}

	var rawMap map[string]any
	if err := json.Unmarshal(pt, &rawMap); err != nil || rawMap == nil {
		return nil, fmt.Errorf("%w: decrypted payload is not a JSON key-value object", ErrDecryptFailed)
	}
	out := make(map[string]string, len(rawMap))
	for k, v := range rawMap {
		if v == nil {
			out[k] = ""
			continue
		}
		if s, ok := v.(string); ok {
			out[k] = s
		} else {
			out[k] = fmt.Sprintf("%v", v)
		}
	}
	return out, nil
}

// ImportLegacyV251DataDir performs a strictly read-only import of existing v2.5.1 secrets
// (<dataDir>/.synapse-master.key and <dataDir>/projects/*/{Secrets.enc,secrets.enc} or <dataDir>/{Secrets.enc,secrets.enc})
// into the new HKDF-SHA256 SQLite Vault. Legacy files on disk are NEVER modified, renamed, or chmodded.
func (v *Vault) ImportLegacyV251DataDir(ctx context.Context, dataDir string) (*LegacyImportReport, error) {
	if v.store == nil {
		return nil, ErrStoreNotConfigured
	}
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return nil, errors.New("vault: dataDir is required for legacy import")
	}

	legacySecret := ""
	keyFilePath := filepath.Join(cleanDir, MasterKeyFilename)
	if _, statErr := os.Stat(keyFilePath); statErr == nil {
		s, err := ReadMasterKeyFileReadOnly(keyFilePath)
		if err != nil {
			return nil, err
		}
		legacySecret = s
	} else if envKey := strings.TrimSpace(os.Getenv(MasterKeyEnvVar)); envKey != "" {
		s, err := ValidateMasterSecret(envKey, MasterKeyEnvVar)
		if err != nil {
			return nil, err
		}
		legacySecret = s
	} else {
		legacySecret = string(v.masterKey)
	}

	report := &LegacyImportReport{
		ProjectKeys: make(map[string][]string),
	}

	if topPath := findLegacySecretsFileReadOnly(cleanDir); topPath != "" {
		n, keys, err := v.importSingleLegacyFile(ctx, "default", topPath, legacySecret)
		if err != nil {
			return nil, err
		}
		report.FilesImported++
		report.SecretsImported += n
		report.ProjectKeys["default"] = keys
	}

	projectsRoot := filepath.Join(cleanDir, "projects")
	entries, err := os.ReadDir(projectsRoot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return report, nil
		}
		return nil, fmt.Errorf("read legacy projects dir: %w", err)
	}

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		report.ProjectsScanned++
		projID := entry.Name()
		projDir := filepath.Join(projectsRoot, projID)
		secPath := findLegacySecretsFileReadOnly(projDir)
		if secPath == "" {
			continue
		}
		n, keys, impErr := v.importSingleLegacyFile(ctx, projID, secPath, legacySecret)
		if impErr != nil {
			return nil, fmt.Errorf("import legacy project %s: %w", projID, impErr)
		}
		report.FilesImported++
		report.SecretsImported += n
		report.ProjectKeys[projID] = keys
	}
	return report, nil
}

func findLegacySecretsFileReadOnly(dir string) string {
	for _, name := range []string{"Secrets.enc", "secrets.enc"} {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func (v *Vault) importSingleLegacyFile(ctx context.Context, projectID, filePath, legacySecret string) (int, []string, error) {
	rawBytes, err := os.ReadFile(filePath)
	if err != nil {
		return 0, nil, fmt.Errorf("read %s: %w", filePath, err)
	}
	secretsMap, err := DecryptV251Envelope(rawBytes, legacySecret)
	if err != nil {
		return 0, nil, err
	}
	keys := make([]string, 0, len(secretsMap))
	for k := range secretsMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	scope := "project:" + projectID
	for _, k := range keys {
		if err := v.Set(ctx, PurposeProjectSecrets, scope, k, []byte(secretsMap[k])); err != nil {
			return 0, nil, err
		}
	}
	return len(keys), keys, nil
}
