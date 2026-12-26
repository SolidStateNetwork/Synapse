package archive

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"time"
)

// AuditEntry carries all 10 hash-chained fields matching internal/audit.ComputeEntryHash.
// "details" is intentionally absent so unknown-field decoding rejects it with HTTP 400.
type AuditEntry struct {
	Seq         int64  `json:"seq"`
	Timestamp   string `json:"timestamp"`
	Actor       string `json:"actor"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Status      string `json:"status"`
	Summary     string `json:"summary"`
	DetailsJSON string `json:"details_json"`
	PrevHash    string `json:"prev_hash"`
	EntryHash   string `json:"entry_hash"`
}

type auditHashPayload struct {
	Seq         int64  `json:"seq"`
	Timestamp   string `json:"timestamp"`
	Actor       string `json:"actor"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Status      string `json:"status"`
	Summary     string `json:"summary"`
	DetailsJSON string `json:"details_json"`
	PrevHash    string `json:"prev_hash"`
}

type canonicalSnapshotPayload struct {
	SchemaVersion      string       `json:"schema_version"`
	SnapshotID         string       `json:"snapshot_id"`
	TenantID           string       `json:"tenant_id"`
	ProjectID          string       `json:"project_id"`
	SealedAt           string       `json:"sealed_at"`
	FirstSeq           int64        `json:"first_seq"`
	LastSeq            int64        `json:"last_seq"`
	EntryCount         int          `json:"entry_count"`
	HeadHash           string       `json:"head_hash"`
	TipHash            string       `json:"tip_hash"`
	PrevSnapshotSHA256 string       `json:"prev_snapshot_sha256"`
	Entries            []AuditEntry `json:"entries"`
}

// SealedAuditSnapshot represents a canonical, HMAC-SHA256-signed audit-chain snapshot.
type SealedAuditSnapshot struct {
	SchemaVersion       string       `json:"schema_version"`
	SnapshotID          string       `json:"snapshot_id"`
	TenantID            string       `json:"tenant_id"`
	ProjectID           string       `json:"project_id"`
	SealedAt            string       `json:"sealed_at"`
	FirstSeq            int64        `json:"first_seq"`
	LastSeq             int64        `json:"last_seq"`
	EntryCount          int          `json:"entry_count"`
	HeadHash            string       `json:"head_hash"`
	TipHash             string       `json:"tip_hash"`
	PrevSnapshotSHA256  string       `json:"prev_snapshot_sha256"`
	Entries             []AuditEntry `json:"entries"`
	SnapshotSHA256      string       `json:"snapshot_sha256"`
	SignerFingerprint   string       `json:"signer_fingerprint"`
	SignatureHMACSHA256 string       `json:"signature_hmac_sha256"`
}

// SealAuditSnapshotRequest is the wire payload for POST /v1/seal-audit-snapshot.
type SealAuditSnapshotRequest struct {
	SigningKeyB64      string       `json:"signing_key_b64"`
	SnapshotID         string       `json:"snapshot_id"`
	TenantID           string       `json:"tenant_id,omitempty"`
	ProjectID          string       `json:"project_id,omitempty"`
	SealedAt           string       `json:"sealed_at,omitempty"`
	PrevSnapshotSHA256 string       `json:"prev_snapshot_sha256,omitempty"`
	Entries            []AuditEntry `json:"entries"`
	KnownSecrets       []string     `json:"known_secrets,omitempty"`
}

// VerifyAuditSnapshotRequest is the wire payload for POST /v1/verify-audit-snapshot.
type VerifyAuditSnapshotRequest struct {
	SigningKeyB64              string              `json:"signing_key_b64"`
	ExpectedSnapshotSHA256     *string             `json:"expected_snapshot_sha256,omitempty"`
	ExpectedPrevSnapshotSHA256 *string             `json:"expected_prev_snapshot_sha256,omitempty"`
	Snapshot                   SealedAuditSnapshot `json:"snapshot"`
}

// VerifyAuditSnapshotResponse omits signer_fingerprint so key identifiers are never echoed.
type VerifyAuditSnapshotResponse struct {
	OK             bool   `json:"ok"`
	Valid          bool   `json:"valid"`
	SignatureValid bool   `json:"signature_valid"`
	ChainValid     bool   `json:"chain_valid"`
	SnapshotID     string `json:"snapshot_id"`
	ErrorClass     string `json:"error_class,omitempty"`
	BrokenAtSeq    int64  `json:"broken_at_seq,omitempty"`
}

func decodeSigningKey(b64 string) ([]byte, bool) {
	if b64 == "" || hasControlOrInvalidUTF8(b64) {
		return nil, false
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(b64)
	if err != nil {
		clear(raw)
		return nil, false
	}
	if len(raw) < MinSigningKeyBytes || len(raw) > MaxSigningKeyBytes {
		clear(raw)
		return nil, false
	}
	return raw, true
}

func computeAuditEntryHash(e AuditEntry) string {
	encoded, _ := json.Marshal(auditHashPayload{
		Seq:         e.Seq,
		Timestamp:   e.Timestamp,
		Actor:       e.Actor,
		Action:      e.Action,
		Target:      e.Target,
		Status:      e.Status,
		Summary:     e.Summary,
		DetailsJSON: e.DetailsJSON,
		PrevHash:    e.PrevHash,
	})
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func computeSignerFingerprint(rawKey []byte) string {
	sum := sha256.Sum256(rawKey)
	return "sha256:" + hex.EncodeToString(sum[:8])
}

func computeHMACSHA256(rawKey, payload []byte) []byte {
	mac := hmac.New(sha256.New, rawKey)
	mac.Write(payload)
	return mac.Sum(nil)
}

func (e *Engine) handleSealAuditSnapshot(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req SealAuditSnapshotRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}

	rawKey, ok := decodeSigningKey(req.SigningKeyB64)
	if !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidKey, "invalid signing key")
		return
	}
	defer clear(rawKey)

	if len(req.KnownSecrets) > MaxKnownSecrets {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidEntry, "too many known_secrets")
		return
	}
	secrets, cleanupSecrets := copyAndNormalizeKnownSecrets(req.KnownSecrets)
	defer cleanupSecrets()

	snapshotID := strings.TrimSpace(req.SnapshotID)
	if cls, ok := validateCleanSlug(snapshotID, secrets); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid snapshot_id")
		return
	}
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = DefaultTenantID
	}
	if cls, ok := validateCleanSlug(tenantID, secrets); !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid tenant_id")
		return
	}
	projectID := strings.TrimSpace(req.ProjectID)
	if projectID != "" {
		if cls, ok := validateCleanSlug(projectID, secrets); !ok {
			writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid project_id")
			return
		}
	}

	var sealedAtTime time.Time
	if strings.TrimSpace(req.SealedAt) == "" {
		sealedAtTime = e.clock().UTC()
	} else {
		var tsErr error
		sealedAtTime, tsErr = parseUTCTimestamp(req.SealedAt)
		if tsErr != nil {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid sealed_at")
			return
		}
	}
	sealedAt := sealedAtTime.UTC().Format(time.RFC3339)

	prevSnap := req.PrevSnapshotSHA256
	if prevSnap != "" && !isLowerHex64(prevSnap) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDigest, "invalid prev_snapshot_sha256")
		return
	}
	if len(req.Entries) < 1 || len(req.Entries) > MaxSnapshotEntries {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidEntry, "entries count out of bounds")
		return
	}

	entries := make([]AuditEntry, len(req.Entries))
	for i, entry := range req.Entries {
		if entry.DetailsJSON == "" {
			entry.DetailsJSON = "{}"
		}
		if entry.Seq < 1 {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidEntry, "entry seq must be >= 1")
			return
		}
		if _, tsErr := parseUTCTimestamp(entry.Timestamp); tsErr != nil {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidTimestamp, "invalid entry timestamp")
			return
		}
		if strings.TrimSpace(entry.Actor) == "" || strings.TrimSpace(entry.Action) == "" || strings.TrimSpace(entry.Status) == "" {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidEntry, "entry actor, action, and status are required")
			return
		}
		for _, field := range []string{entry.Timestamp, entry.Actor, entry.Action, entry.Target, entry.Status, entry.Summary, entry.DetailsJSON} {
			if cls, violated := detectSecretOrCleanRoomViolation(field, secrets); violated {
				writeErrorClass(w, http.StatusUnprocessableEntity, cls, "entry rejected by clean-room policy")
				return
			}
		}
		if i > 0 && (entries[i-1].Seq == math.MaxInt64 || entry.Seq != entries[i-1].Seq+1) {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassChainBroken, "entry sequence gap detected")
			return
		}
		if i == 0 {
			if (entry.Seq == 1 && entry.PrevHash != GenesisHash) || (entry.Seq > 1 && !isLowerHex64(entry.PrevHash)) {
				writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassChainBroken, "invalid head prev_hash")
				return
			}
		} else if entry.PrevHash != entries[i-1].EntryHash {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassChainBroken, "broken prev_hash link")
			return
		}
		recomputed := computeAuditEntryHash(entry)
		if !isLowerHex64(entry.EntryHash) || subtle.ConstantTimeCompare([]byte(recomputed), []byte(entry.EntryHash)) != 1 {
			writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassChainBroken, "entry_hash mismatch")
			return
		}
		entries[i] = entry
	}

	payload := canonicalSnapshotPayload{
		SchemaVersion:      SchemaVersionAuditSnapshot,
		SnapshotID:         snapshotID,
		TenantID:           tenantID,
		ProjectID:          projectID,
		SealedAt:           sealedAt,
		FirstSeq:           entries[0].Seq,
		LastSeq:            entries[len(entries)-1].Seq,
		EntryCount:         len(entries),
		HeadHash:           entries[0].EntryHash,
		TipHash:            entries[len(entries)-1].EntryHash,
		PrevSnapshotSHA256: prevSnap,
		Entries:            entries,
	}
	canonicalBytes, _ := json.Marshal(payload)
	sum := sha256.Sum256(canonicalBytes)
	macBytes := computeHMACSHA256(rawKey, canonicalBytes)
	defer clear(macBytes)

	snap := SealedAuditSnapshot{
		SchemaVersion:       payload.SchemaVersion,
		SnapshotID:          payload.SnapshotID,
		TenantID:            payload.TenantID,
		ProjectID:           payload.ProjectID,
		SealedAt:            payload.SealedAt,
		FirstSeq:            payload.FirstSeq,
		LastSeq:             payload.LastSeq,
		EntryCount:          payload.EntryCount,
		HeadHash:            payload.HeadHash,
		TipHash:             payload.TipHash,
		PrevSnapshotSHA256:  payload.PrevSnapshotSHA256,
		Entries:             payload.Entries,
		SnapshotSHA256:      hex.EncodeToString(sum[:]),
		SignerFingerprint:   computeSignerFingerprint(rawKey),
		SignatureHMACSHA256: hex.EncodeToString(macBytes),
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"snapshot": snap,
	})
}

func (e *Engine) handleVerifyAuditSnapshot(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodPost) {
		return
	}
	var req VerifyAuditSnapshotRequest
	if status, msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, status, msg)
		return
	}

	rawKey, ok := decodeSigningKey(req.SigningKeyB64)
	if !ok {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidKey, "invalid signing key")
		return
	}
	defer clear(rawKey)

	if req.ExpectedSnapshotSHA256 != nil && !isLowerHex64(*req.ExpectedSnapshotSHA256) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDigest, "invalid expected_snapshot_sha256")
		return
	}
	if req.ExpectedPrevSnapshotSHA256 != nil && *req.ExpectedPrevSnapshotSHA256 != "" && !isLowerHex64(*req.ExpectedPrevSnapshotSHA256) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDigest, "invalid expected_prev_snapshot_sha256")
		return
	}

	snap := req.Snapshot
	for _, slug := range []string{snap.SnapshotID, snap.TenantID} {
		if cls, ok := validateCleanSlug(slug, nil); !ok {
			writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid snapshot slug identifier")
			return
		}
	}
	if snap.ProjectID != "" {
		if cls, ok := validateCleanSlug(snap.ProjectID, nil); !ok {
			writeErrorClass(w, http.StatusUnprocessableEntity, cls, "invalid snapshot slug identifier")
			return
		}
	}
	if (snap.PrevSnapshotSHA256 != "" && !isLowerHex64(snap.PrevSnapshotSHA256)) || !isLowerHex64(snap.SnapshotSHA256) || !isLowerHex64(snap.SignatureHMACSHA256) {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidDigest, "invalid snapshot digest syntax")
		return
	}
	if len(snap.Entries) < 1 || len(snap.Entries) > MaxSnapshotEntries {
		writeErrorClass(w, http.StatusUnprocessableEntity, ErrClassInvalidEntry, "entries count out of bounds")
		return
	}

	payload := canonicalSnapshotPayload{
		SchemaVersion:      snap.SchemaVersion,
		SnapshotID:         snap.SnapshotID,
		TenantID:           snap.TenantID,
		ProjectID:          snap.ProjectID,
		SealedAt:           snap.SealedAt,
		FirstSeq:           snap.FirstSeq,
		LastSeq:            snap.LastSeq,
		EntryCount:         snap.EntryCount,
		HeadHash:           snap.HeadHash,
		TipHash:            snap.TipHash,
		PrevSnapshotSHA256: snap.PrevSnapshotSHA256,
		Entries:            snap.Entries,
	}
	canonicalBytes, _ := json.Marshal(payload)
	sum := sha256.Sum256(canonicalBytes)
	recomputedSHA := hex.EncodeToString(sum[:])
	recomputedFP := computeSignerFingerprint(rawKey)

	expectedMAC := computeHMACSHA256(rawKey, canonicalBytes)
	defer clear(expectedMAC)
	providedMAC, _ := hex.DecodeString(snap.SignatureHMACSHA256)
	defer clear(providedMAC)

	sigOK := subtle.ConstantTimeCompare(expectedMAC, providedMAC) == 1
	fpOK := subtle.ConstantTimeCompare([]byte(recomputedFP), []byte(snap.SignerFingerprint)) == 1
	shaOK := subtle.ConstantTimeCompare([]byte(recomputedSHA), []byte(snap.SnapshotSHA256)) == 1

	resp := VerifyAuditSnapshotResponse{
		OK:         true,
		SnapshotID: snap.SnapshotID,
	}
	if !shaOK {
		resp.ErrorClass = ErrClassDigestMismatch
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if !sigOK || !fpOK {
		resp.ErrorClass = ErrClassSignatureMismatch
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if req.ExpectedSnapshotSHA256 != nil && subtle.ConstantTimeCompare([]byte(recomputedSHA), []byte(*req.ExpectedSnapshotSHA256)) != 1 {
		resp.ErrorClass = ErrClassDigestMismatch
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if req.ExpectedPrevSnapshotSHA256 != nil && subtle.ConstantTimeCompare([]byte(snap.PrevSnapshotSHA256), []byte(*req.ExpectedPrevSnapshotSHA256)) != 1 {
		resp.ErrorClass = ErrClassDigestMismatch
		writeJSON(w, http.StatusOK, resp)
		return
	}

	resp.SignatureValid = true
	entries := snap.Entries
	if snap.SchemaVersion != SchemaVersionAuditSnapshot ||
		snap.FirstSeq != entries[0].Seq ||
		snap.LastSeq != entries[len(entries)-1].Seq ||
		snap.EntryCount != len(entries) ||
		snap.HeadHash != entries[0].EntryHash ||
		snap.TipHash != entries[len(entries)-1].EntryHash {
		resp.ErrorClass = ErrClassMetadataMismatch
		writeJSON(w, http.StatusOK, resp)
		return
	}

	for i, entry := range entries {
		if entry.Seq < 1 || (i > 0 && (entries[i-1].Seq == math.MaxInt64 || entry.Seq != entries[i-1].Seq+1)) {
			resp.ErrorClass = ErrClassChainBroken
			resp.BrokenAtSeq = entry.Seq
			writeJSON(w, http.StatusOK, resp)
			return
		}
		if i == 0 {
			if (entry.Seq == 1 && entry.PrevHash != GenesisHash) || (entry.Seq > 1 && !isLowerHex64(entry.PrevHash)) {
				resp.ErrorClass = ErrClassChainBroken
				resp.BrokenAtSeq = entry.Seq
				writeJSON(w, http.StatusOK, resp)
				return
			}
		} else if entry.PrevHash != entries[i-1].EntryHash {
			resp.ErrorClass = ErrClassChainBroken
			resp.BrokenAtSeq = entry.Seq
			writeJSON(w, http.StatusOK, resp)
			return
		}
		recomputedEntry := computeAuditEntryHash(entry)
		if subtle.ConstantTimeCompare([]byte(recomputedEntry), []byte(entry.EntryHash)) != 1 {
			resp.ErrorClass = ErrClassChainBroken
			resp.BrokenAtSeq = entry.Seq
			writeJSON(w, http.StatusOK, resp)
			return
		}
	}

	resp.Valid = true
	resp.ChainValid = true
	writeJSON(w, http.StatusOK, resp)
}
