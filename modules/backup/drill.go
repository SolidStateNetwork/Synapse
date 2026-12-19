package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
)

// Fixed error_class values returned by POST /v1/archive-verify.
const (
	DrillErrNone             = ""
	DrillErrInvalidInput     = "invalid_input"
	DrillErrChecksumMismatch = "checksum_mismatch"
	DrillErrDecryptFailed    = "decrypt_failed"
	DrillErrCorruptArchive   = "corrupt_archive"
	DrillErrBombLimit        = "bomb_limit"
	DrillErrUnsafeEntry      = "unsafe_entry"
	DrillErrMissingRequired  = "missing_required"
	DrillErrInvalidSQLite    = "invalid_sqlite"

	sqliteMagicHeader = "SQLite format 3\x00"
	minGCMTagBytes    = 16
)

// ArchiveVerifyRequest is the JSON body accepted by POST /v1/archive-verify.
type ArchiveVerifyRequest struct {
	PolicyID                 string   `json:"policy_id"`
	RunID                    string   `json:"run_id"`
	CreatedAt                string   `json:"created_at"`
	KeyBase64                string   `json:"key_base64"`
	NonceBase64              string   `json:"nonce_base64"`
	CiphertextBase64         string   `json:"ciphertext_base64"`
	ExpectedCiphertextSHA256 string   `json:"expected_ciphertext_sha256"`
	RequiredEntries          []string `json:"required_entries,omitempty"`
}

// RestoredEntry reports sanitized integrity metadata for one verified archive entry.
type RestoredEntry struct {
	Name           string `json:"name"`
	Bytes          int64  `json:"bytes"`
	SHA256         string `json:"sha256"`
	SQLiteHeaderOK bool   `json:"sqlite_header_ok"`
}

// ArchiveVerifyResponse is returned by POST /v1/archive-verify without echoing keys or plaintext.
type ArchiveVerifyResponse struct {
	OK              bool            `json:"ok"`
	Verified        bool            `json:"verified"`
	RestoredEntries []RestoredEntry `json:"restored_entries"`
	MissingRequired []string        `json:"missing_required"`
	ErrorClass      string          `json:"error_class"`
}

type bombGuardReader struct {
	r    io.Reader
	left int64
	over bool
}

func (b *bombGuardReader) Read(p []byte) (int, error) {
	if b.left <= 0 {
		var probe [1]byte
		pn, perr := b.r.Read(probe[:])
		if pn > 0 {
			b.over = true
			return 0, errors.New("backup: decompressed archive exceeds limit")
		}
		if perr != nil {
			return 0, perr
		}
		return 0, io.EOF
	}
	if int64(len(p)) > b.left {
		p = p[:b.left]
	}
	n, err := b.r.Read(p)
	b.left -= int64(n)
	return n, err
}

func (e *Engine) handleArchiveVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, DrillErrInvalidInput, "method not allowed")
		return
	}
	var req ArchiveVerifyRequest
	if msg, ok := decodeStrictJSON(w, r, MaxArchiveRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, msg)
		return
	}
	writeJSON(w, http.StatusOK, e.VerifyArchive(req))
}

// VerifyArchive performs constant-time ciphertext verification, AES-256-GCM decryption,
// bounded in-memory tar.gz extraction, required-entry checking, and SQLite header verification.
func (e *Engine) VerifyArchive(req ArchiveVerifyRequest) ArchiveVerifyResponse {
	if !isValidSlugID(req.PolicyID) || !isValidSlugID(req.RunID) {
		return failedVerify(DrillErrInvalidInput)
	}
	if _, err := parseStrictUTCRFC3339(req.CreatedAt); err != nil {
		return failedVerify(DrillErrInvalidInput)
	}
	key, err := decodeStrictBase64Exact(req.KeyBase64, AES256KeyBytes)
	if err != nil {
		return failedVerify(DrillErrInvalidInput)
	}
	defer clear(key)

	nonce, err := decodeStrictBase64Exact(req.NonceBase64, GCMNonceBytes)
	if err != nil {
		return failedVerify(DrillErrInvalidInput)
	}
	if req.CiphertextBase64 == "" || strings.TrimSpace(req.CiphertextBase64) != req.CiphertextBase64 {
		return failedVerify(DrillErrInvalidInput)
	}
	ciphertext, err := base64.StdEncoding.Strict().DecodeString(req.CiphertextBase64)
	if err != nil || len(ciphertext) < minGCMTagBytes {
		return failedVerify(DrillErrInvalidInput)
	}
	expectedSum, err := decodeSHA256Hex(req.ExpectedCiphertextSHA256)
	if err != nil {
		return failedVerify(DrillErrInvalidInput)
	}
	if len(req.RequiredEntries) > MaxArchiveEntries {
		return failedVerify(DrillErrInvalidInput)
	}
	seenReq := make(map[string]bool, len(req.RequiredEntries))
	for _, name := range req.RequiredEntries {
		if !validateArchiveEntryName(name) || seenReq[name] {
			return failedVerify(DrillErrInvalidInput)
		}
		seenReq[name] = true
	}

	// Verify ciphertext digest in constant time before attempting decryption.
	actualSum := sha256.Sum256(ciphertext)
	if subtle.ConstantTimeCompare(actualSum[:], expectedSum) != 1 {
		return failedVerify(DrillErrChecksumMismatch)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return failedVerify(DrillErrDecryptFailed)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return failedVerify(DrillErrDecryptFailed)
	}
	aad := formatArchiveAAD(req.PolicyID, req.RunID, req.CreatedAt)
	compressed, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return failedVerify(DrillErrDecryptFailed)
	}

	restored, seenEntries, hasInvalidSQLite, errClass := inspectTarGzInMemory(compressed)
	if errClass != DrillErrNone {
		return failedVerify(errClass)
	}

	missing := []string{}
	for _, reqName := range req.RequiredEntries {
		if !seenEntries[reqName] {
			missing = append(missing, reqName)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		return ArchiveVerifyResponse{
			OK:              true,
			Verified:        false,
			RestoredEntries: restored,
			MissingRequired: missing,
			ErrorClass:      DrillErrMissingRequired,
		}
	}
	if hasInvalidSQLite {
		return ArchiveVerifyResponse{
			OK:              true,
			Verified:        false,
			RestoredEntries: restored,
			MissingRequired: []string{},
			ErrorClass:      DrillErrInvalidSQLite,
		}
	}

	return ArchiveVerifyResponse{
		OK:              true,
		Verified:        true,
		RestoredEntries: restored,
		MissingRequired: []string{},
		ErrorClass:      DrillErrNone,
	}
}

func inspectTarGzInMemory(compressed []byte) ([]RestoredEntry, map[string]bool, bool, string) {
	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, nil, false, DrillErrCorruptArchive
	}
	defer gz.Close()

	limited := &bombGuardReader{r: gz, left: MaxDecompressedArchiveBytes}
	tr := tar.NewReader(limited)

	restored := []RestoredEntry{}
	seenEntries := make(map[string]bool)
	var totalExtracted int64
	hasInvalidSQLite := false

	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			if limited.over {
				return nil, nil, false, DrillErrBombLimit
			}
			return nil, nil, false, DrillErrCorruptArchive
		}
		if len(restored) >= MaxArchiveEntries {
			return nil, nil, false, DrillErrBombLimit
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return nil, nil, false, DrillErrUnsafeEntry
		}
		if !validateArchiveEntryName(hdr.Name) || seenEntries[hdr.Name] {
			return nil, nil, false, DrillErrUnsafeEntry
		}
		if hdr.Size < 0 {
			return nil, nil, false, DrillErrCorruptArchive
		}
		if hdr.Size > MaxDecompressedArchiveBytes || totalExtracted+hdr.Size > MaxDecompressedArchiveBytes {
			return nil, nil, false, DrillErrBombLimit
		}

		hasher := sha256.New()
		var magic [16]byte
		magicLen := 0
		buf := make([]byte, 32<<10)
		var entryBytes int64
		for {
			n, rerr := tr.Read(buf)
			if n > 0 {
				entryBytes += int64(n)
				if entryBytes > MaxDecompressedArchiveBytes || totalExtracted+entryBytes > MaxDecompressedArchiveBytes {
					return nil, nil, false, DrillErrBombLimit
				}
				if magicLen < len(magic) {
					copied := copy(magic[magicLen:], buf[:n])
					magicLen += copied
				}
				_, _ = hasher.Write(buf[:n])
			}
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				if limited.over {
					return nil, nil, false, DrillErrBombLimit
				}
				return nil, nil, false, DrillErrCorruptArchive
			}
		}

		totalExtracted += entryBytes
		seenEntries[hdr.Name] = true
		isSQLite := isSQLiteEntryName(hdr.Name)
		sqliteOK := isSQLite && magicLen == len(magic) && string(magic[:]) == sqliteMagicHeader
		if isSQLite && !sqliteOK {
			hasInvalidSQLite = true
		}

		restored = append(restored, RestoredEntry{
			Name:           hdr.Name,
			Bytes:          entryBytes,
			SHA256:         hex.EncodeToString(hasher.Sum(nil)),
			SQLiteHeaderOK: sqliteOK,
		})
	}

	if _, err := io.Copy(io.Discard, limited); err != nil {
		if limited.over {
			return nil, nil, false, DrillErrBombLimit
		}
		return nil, nil, false, DrillErrCorruptArchive
	}
	if limited.over {
		return nil, nil, false, DrillErrBombLimit
	}
	if err := gz.Close(); err != nil {
		return nil, nil, false, DrillErrCorruptArchive
	}
	if len(restored) == 0 {
		return nil, nil, false, DrillErrCorruptArchive
	}
	return restored, seenEntries, hasInvalidSQLite, DrillErrNone
}

func decodeSHA256Hex(raw string) ([]byte, error) {
	if len(raw) != 64 || strings.TrimSpace(raw) != raw {
		return nil, errors.New("invalid sha256 hex length")
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != sha256.Size {
		return nil, errors.New("invalid sha256 hex")
	}
	return decoded, nil
}

func isSQLiteEntryName(name string) bool {
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".db") || strings.HasSuffix(lower, ".sqlite") || strings.HasSuffix(lower, ".sqlite3")
}

func failedVerify(errClass string) ArchiveVerifyResponse {
	return ArchiveVerifyResponse{
		OK:              true,
		Verified:        false,
		RestoredEntries: []RestoredEntry{},
		MissingRequired: []string{},
		ErrorClass:      errClass,
	}
}
