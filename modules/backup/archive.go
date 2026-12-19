package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"
)

const (
	// ArchiveAADPrefix domain-separates AES-256-GCM archive AAD bindings.
	ArchiveAADPrefix = "synapse-backup-v1"
	// AES256KeyBytes is the required raw key size for archive sealing and drills.
	AES256KeyBytes = 32
	// GCMNonceBytes is the standard 96-bit AES-GCM nonce size.
	GCMNonceBytes = 12
	// maxArchiveEntryNameLen caps relative POSIX entry paths inside backup archives.
	maxArchiveEntryNameLen = 255
)

// ArchiveEntryInput supplies one relative POSIX file path and base64-encoded content.
type ArchiveEntryInput struct {
	Name          string `json:"name"`
	ContentBase64 string `json:"content_base64"`
}

// ArchiveSealRequest is the JSON body accepted by POST /v1/archive-seal.
type ArchiveSealRequest struct {
	PolicyID  string              `json:"policy_id"`
	RunID     string              `json:"run_id"`
	CreatedAt string              `json:"created_at"`
	KeyBase64 string              `json:"key_base64"`
	Entries   []ArchiveEntryInput `json:"entries"`
}

// ArchiveSealResponse returns encrypted archive material without echoing keys or plaintext.
type ArchiveSealResponse struct {
	OK               bool   `json:"ok"`
	NonceBase64      string `json:"nonce_base64"`
	CiphertextBase64 string `json:"ciphertext_base64"`
	CiphertextSHA256 string `json:"ciphertext_sha256"`
	PlaintextBytes   int64  `json:"plaintext_bytes"`
	CiphertextBytes  int64  `json:"ciphertext_bytes"`
	EntryCount       int    `json:"entry_count"`
}

type decodedArchiveEntry struct {
	name string
	data []byte
}

func (e *Engine) handleArchiveSeal(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, DrillErrInvalidInput, "method not allowed")
		return
	}
	var req ArchiveSealRequest
	if msg, ok := decodeStrictJSON(w, r, MaxArchiveRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, msg)
		return
	}
	resp, err := e.SealArchive(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, DrillErrInvalidInput, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

// SealArchive packages req.Entries into a deterministic tar.gz archive and encrypts
// it with AES-256-GCM using a CSPRNG nonce and bound metadata AAD.
func (e *Engine) SealArchive(req ArchiveSealRequest) (ArchiveSealResponse, error) {
	if !isValidSlugID(req.PolicyID) || !isValidSlugID(req.RunID) {
		return ArchiveSealResponse{}, errors.New("invalid policy_id or run_id")
	}
	createdAt, err := parseStrictUTCRFC3339(req.CreatedAt)
	if err != nil {
		return ArchiveSealResponse{}, errors.New("invalid created_at timestamp")
	}
	key, err := decodeStrictBase64Exact(req.KeyBase64, AES256KeyBytes)
	if err != nil {
		return ArchiveSealResponse{}, errors.New("invalid archive key")
	}
	defer clear(key)

	if len(req.Entries) == 0 || len(req.Entries) > MaxArchiveEntries {
		return ArchiveSealResponse{}, errors.New("invalid entry count")
	}

	seen := make(map[string]bool, len(req.Entries))
	entries := make([]decodedArchiveEntry, 0, len(req.Entries))
	var totalPlaintext int64
	for _, in := range req.Entries {
		if !validateArchiveEntryName(in.Name) || seen[in.Name] {
			return ArchiveSealResponse{}, errors.New("invalid or duplicate entry name")
		}
		seen[in.Name] = true
		data, decErr := base64.StdEncoding.Strict().DecodeString(in.ContentBase64)
		if decErr != nil {
			return ArchiveSealResponse{}, errors.New("invalid entry content encoding")
		}
		totalPlaintext += int64(len(data))
		if totalPlaintext > e.maxArchiveBytes {
			return ArchiveSealResponse{}, errors.New("archive exceeds size limit")
		}
		entries = append(entries, decodedArchiveEntry{name: in.Name, data: data})
	}

	sort.Slice(entries, func(i, j int) bool { return entries[i].name < entries[j].name })

	modTime := createdAt.UTC().Truncate(time.Second)
	var compressed bytes.Buffer
	gw, err := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	if err != nil {
		return ArchiveSealResponse{}, errors.New("failed to initialize archive compressor")
	}
	gw.ModTime = modTime
	gw.Name = ""
	gw.Comment = ""
	gw.OS = 255

	tw := tar.NewWriter(gw)
	for _, entry := range entries {
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     entry.name,
			Size:     int64(len(entry.data)),
			Mode:     0o600,
			Uid:      0,
			Gid:      0,
			Uname:    "",
			Gname:    "",
			ModTime:  modTime,
			Format:   tar.FormatPAX,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return ArchiveSealResponse{}, errors.New("failed to write archive header")
		}
		if _, err := tw.Write(entry.data); err != nil {
			return ArchiveSealResponse{}, errors.New("failed to write archive entry")
		}
	}
	if err := tw.Close(); err != nil {
		return ArchiveSealResponse{}, errors.New("failed to finalize archive")
	}
	if err := gw.Close(); err != nil {
		return ArchiveSealResponse{}, errors.New("failed to finalize compression")
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return ArchiveSealResponse{}, errors.New("failed to initialize cipher")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return ArchiveSealResponse{}, errors.New("failed to initialize AEAD")
	}
	nonce := make([]byte, GCMNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return ArchiveSealResponse{}, errors.New("failed to generate nonce")
	}
	aad := formatArchiveAAD(req.PolicyID, req.RunID, req.CreatedAt)
	ciphertext := gcm.Seal(nil, nonce, compressed.Bytes(), aad)
	digest := sha256.Sum256(ciphertext)

	return ArchiveSealResponse{
		OK:               true,
		NonceBase64:      base64.StdEncoding.EncodeToString(nonce),
		CiphertextBase64: base64.StdEncoding.EncodeToString(ciphertext),
		CiphertextSHA256: hex.EncodeToString(digest[:]),
		PlaintextBytes:   totalPlaintext,
		CiphertextBytes:  int64(len(ciphertext)),
		EntryCount:       len(entries),
	}, nil
}

func formatArchiveAAD(policyID, runID, createdAt string) []byte {
	return []byte(ArchiveAADPrefix + "|" + policyID + "|" + runID + "|" + createdAt)
}

func decodeStrictBase64Exact(raw string, wantLen int) ([]byte, error) {
	if raw == "" || strings.TrimSpace(raw) != raw {
		return nil, errors.New("invalid base64 value")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(raw)
	if err != nil || len(decoded) != wantLen {
		clear(decoded)
		return nil, errors.New("invalid base64 length")
	}
	return decoded, nil
}

func validateArchiveEntryName(name string) bool {
	if name == "" || len(name) > maxArchiveEntryNameLen || hasControlChars(name) {
		return false
	}
	if strings.Contains(name, `\`) || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	if path.Clean(name) != name {
		return false
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}
