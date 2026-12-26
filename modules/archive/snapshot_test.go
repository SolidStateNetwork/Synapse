package archive

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// independentAuditHash replicates internal/audit.ComputeEntryHash without importing internal/audit.
func independentAuditHash(seq int64, ts, actor, action, target, status, summary, detailsJSON, prevHash string) string {
	type p struct {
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
	raw, _ := json.Marshal(p{
		Seq:         seq,
		Timestamp:   ts,
		Actor:       actor,
		Action:      action,
		Target:      target,
		Status:      status,
		Summary:     summary,
		DetailsJSON: detailsJSON,
		PrevHash:    prevHash,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func makeTestKeyB64(seed byte, n int) string {
	buf := bytes.Repeat([]byte{seed}, n)
	return base64.StdEncoding.EncodeToString(buf)
}

func makeValidChain(startSeq int64, startPrev string, count int) []AuditEntry {
	entries := make([]AuditEntry, 0, count)
	prev := startPrev
	for i := range count {
		seq := startSeq + int64(i)
		ts := "2026-12-26T08:00:00.123456789Z"
		details := `{"ok":true}`
		if i == 0 {
			details = "{}"
		}
		h := independentAuditHash(seq, ts, "system", "backup.verify", "proj-1", "ok", "verified <ok>", details, prev)
		entries = append(entries, AuditEntry{
			Seq:         seq,
			Timestamp:   ts,
			Actor:       "system",
			Action:      "backup.verify",
			Target:      "proj-1",
			Status:      "ok",
			Summary:     "verified <ok>",
			DetailsJSON: details,
			PrevHash:    prev,
			EntryHash:   h,
		})
		prev = h
	}
	return entries
}

func resignSnapshot(keyB64 string, snap *SealedAuditSnapshot) {
	rawKey, _ := base64.StdEncoding.Strict().DecodeString(keyB64)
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
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	snap.SnapshotSHA256 = hex.EncodeToString(sum[:])
	ks := sha256.Sum256(rawKey)
	snap.SignerFingerprint = "sha256:" + hex.EncodeToString(ks[:8])
	mac := hmac.New(sha256.New, rawKey)
	mac.Write(raw)
	snap.SignatureHMACSHA256 = hex.EncodeToString(mac.Sum(nil))
}

func TestSealAndVerifySnapshotGoldenVectorAndDefaults(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()
	keyB64 := makeTestKeyB64(0x42, 32)
	otherKeyB64 := makeTestKeyB64(0x99, 32)

	// Golden vector parity with independentAuditHash (HTML escaping included via '<ok>').
	entries := makeValidChain(1, GenesisHash, 2)
	// Leave details_json empty on first entry to verify seal defaults it to "{}".
	entries[0].DetailsJSON = ""

	rr := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64,
		"snapshot_id":     "snap-001",
		"project_id":      "proj-1",
		"entries":         entries,
	})
	assertNoStore(t, rr)
	if rr.Code != http.StatusOK {
		t.Fatalf("seal status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var sealResp struct {
		OK       bool                `json:"ok"`
		Snapshot SealedAuditSnapshot `json:"snapshot"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &sealResp); err != nil {
		t.Fatalf("unmarshal seal: %v", err)
	}
	snap := sealResp.Snapshot
	if !sealResp.OK || snap.SchemaVersion != SchemaVersionAuditSnapshot || snap.TenantID != DefaultTenantID {
		t.Fatalf("unexpected snap header: %+v", snap)
	}
	if snap.SealedAt != "2026-12-26T08:00:00Z" || snap.FirstSeq != 1 || snap.LastSeq != 2 || snap.EntryCount != 2 {
		t.Fatalf("unexpected snap metadata: %+v", snap)
	}
	if snap.Entries[0].DetailsJSON != "{}" || snap.Entries[0].Timestamp != entries[0].Timestamp {
		t.Fatalf("seal normalization mismatch: %+v", snap.Entries[0])
	}
	if snap.HeadHash != entries[0].EntryHash || snap.TipHash != entries[1].EntryHash {
		t.Fatalf("head/tip mismatch: %+v", snap)
	}

	// Verify with exact expected_snapshot_sha256 and expected_prev_snapshot_sha256="".
	emptyPrev := ""
	rrV := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64":               keyB64,
		"expected_snapshot_sha256":      snap.SnapshotSHA256,
		"expected_prev_snapshot_sha256": emptyPrev,
		"snapshot":                      snap,
	})
	if rrV.Code != http.StatusOK {
		t.Fatalf("verify status = %d body = %s", rrV.Code, rrV.Body.String())
	}
	if strings.Contains(rrV.Body.String(), "signer_fingerprint") || strings.Contains(rrV.Body.String(), snap.SignerFingerprint) {
		t.Fatalf("verify response must omit signer_fingerprint: %s", rrV.Body.String())
	}
	var vr VerifyAuditSnapshotResponse
	if err := json.Unmarshal(rrV.Body.Bytes(), &vr); err != nil {
		t.Fatalf("unmarshal verify: %v", err)
	}
	if !vr.OK || !vr.Valid || !vr.SignatureValid || !vr.ChainValid || vr.ErrorClass != "" || vr.BrokenAtSeq != 0 {
		t.Fatalf("unexpected verify response: %+v", vr)
	}

	// Wrong signing key -> HTTP 200 signature_mismatch, no key/fingerprint echo.
	rrWrong := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": otherKeyB64,
		"snapshot":        snap,
	})
	if rrWrong.Code != http.StatusOK {
		t.Fatalf("wrong key status = %d, want 200", rrWrong.Code)
	}
	if strings.Contains(rrWrong.Body.String(), snap.SignerFingerprint) || strings.Contains(rrWrong.Body.String(), otherKeyB64) {
		t.Fatalf("wrong key leaked material: %s", rrWrong.Body.String())
	}
	var vrWrong VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrWrong.Body.Bytes(), &vrWrong)
	if vrWrong.Valid || vrWrong.SignatureValid || vrWrong.ChainValid || vrWrong.ErrorClass != ErrClassSignatureMismatch {
		t.Fatalf("unexpected wrong key resp: %+v", vrWrong)
	}

	// Second snapshot with first_seq > 1 and prev_snapshot_sha256.
	entries2 := makeValidChain(3, snap.TipHash, 2)
	rr2 := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64":      keyB64,
		"snapshot_id":          "snap-002",
		"prev_snapshot_sha256": snap.SnapshotSHA256,
		"entries":              entries2,
	})
	if rr2.Code != http.StatusOK {
		t.Fatalf("snap2 seal status = %d body = %s", rr2.Code, rr2.Body.String())
	}
	var seal2 struct {
		Snapshot SealedAuditSnapshot `json:"snapshot"`
	}
	_ = json.Unmarshal(rr2.Body.Bytes(), &seal2)
	// expected_prev_snapshot_sha256 mismatch -> 200 digest_mismatch.
	wrongPrev := strings.Repeat("f", 64)
	rrPrev := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64":               keyB64,
		"expected_prev_snapshot_sha256": wrongPrev,
		"snapshot":                      seal2.Snapshot,
	})
	var vrPrev VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrPrev.Body.Bytes(), &vrPrev)
	if vrPrev.ErrorClass != ErrClassDigestMismatch || vrPrev.Valid || vrPrev.SignatureValid || vrPrev.ChainValid {
		t.Fatalf("expected digest_mismatch for prev mismatch, got %+v", vrPrev)
	}
}

func TestVerifySnapshotTampersAndNonNormalization(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()
	keyB64 := makeTestKeyB64(0x11, 32)
	entries := makeValidChain(1, GenesisHash, 2)
	rr := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64,
		"snapshot_id":     "snap-tamper",
		"entries":         entries,
	})
	var sealResp struct {
		Snapshot SealedAuditSnapshot `json:"snapshot"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &sealResp)
	base := sealResp.Snapshot

	// 1. Tampered digest only -> digest_mismatch.
	dTamper := base
	dTamper.SnapshotSHA256 = strings.Repeat("0", 64)
	rrD := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot": dTamper,
	})
	var vrD VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrD.Body.Bytes(), &vrD)
	if vrD.ErrorClass != ErrClassDigestMismatch || vrD.SignatureValid {
		t.Fatalf("expected digest_mismatch, got %+v", vrD)
	}

	// 2. Expected snapshot digest mismatch -> digest_mismatch.
	rrE := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64":          keyB64,
		"expected_snapshot_sha256": strings.Repeat("1", 64),
		"snapshot":                 base,
	})
	var vrE VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrE.Body.Bytes(), &vrE)
	if vrE.ErrorClass != ErrClassDigestMismatch {
		t.Fatalf("expected digest_mismatch, got %+v", vrE)
	}

	// 3. Re-signed with bad header metadata -> metadata_mismatch.
	meta := base
	meta.EntryCount = 99
	resignSnapshot(keyB64, &meta)
	rrM := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot": meta,
	})
	var vrM VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrM.Body.Bytes(), &vrM)
	if vrM.ErrorClass != ErrClassMetadataMismatch || !vrM.SignatureValid || vrM.ChainValid {
		t.Fatalf("expected metadata_mismatch, got %+v", vrM)
	}

	// 4. Re-signed with empty details_json (verify MUST NOT normalize to "{}") -> chain_broken.
	noNorm := base
	noNorm.Entries = append([]AuditEntry(nil), base.Entries...)
	noNorm.Entries[0].DetailsJSON = ""
	resignSnapshot(keyB64, &noNorm)
	rrNN := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot": noNorm,
	})
	var vrNN VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrNN.Body.Bytes(), &vrNN)
	if vrNN.ErrorClass != ErrClassChainBroken || vrNN.BrokenAtSeq != 1 || !vrNN.SignatureValid || vrNN.ChainValid {
		t.Fatalf("expected chain_broken at seq 1 for empty details_json, got %+v", vrNN)
	}

	// 5. Re-signed with seq gap at entry 2 -> chain_broken with broken_at_seq=5.
	gap := base
	gap.Entries = append([]AuditEntry(nil), base.Entries...)
	gap.Entries[1].Seq = 5
	gap.LastSeq = 5
	resignSnapshot(keyB64, &gap)
	rrG := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot": gap,
	})
	var vrG VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrG.Body.Bytes(), &vrG)
	if vrG.ErrorClass != ErrClassChainBroken || vrG.BrokenAtSeq != 5 {
		t.Fatalf("expected chain_broken at seq 5, got %+v", vrG)
	}

	// 6. Re-signed with prev_hash mismatch at entry 2 -> chain_broken with broken_at_seq=2.
	pm := base
	pm.Entries = append([]AuditEntry(nil), base.Entries...)
	pm.Entries[1].PrevHash = strings.Repeat("2", 64)
	resignSnapshot(keyB64, &pm)
	rrP := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot": pm,
	})
	var vrP VerifyAuditSnapshotResponse
	_ = json.Unmarshal(rrP.Body.Bytes(), &vrP)
	if vrP.ErrorClass != ErrClassChainBroken || vrP.BrokenAtSeq != 2 {
		t.Fatalf("expected chain_broken at seq 2, got %+v", vrP)
	}
}

func TestSealAndVerifyValidationAndCleanRoom(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()
	keyB64 := makeTestKeyB64(0x55, 32)

	// Disallowed "details" field returns 400.
	rrDetails := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok",
		`{"signing_key_b64":"`+keyB64+`","snapshot_id":"s1","entries":[{"seq":1,"details":{}}]}`)
	if rrDetails.Code != http.StatusBadRequest {
		t.Fatalf("details field status = %d, want 400", rrDetails.Code)
	}

	// Secret and clean-room violation rejected without echoing offending value.
	secretVal := "syn_" + "leakysecret12345"
	secretEntries := makeValidChain(1, GenesisHash, 1)
	secretEntries[0].Summary = "leaked " + secretVal
	secretEntries[0].EntryHash = independentAuditHash(1, secretEntries[0].Timestamp, secretEntries[0].Actor, secretEntries[0].Action, secretEntries[0].Target, secretEntries[0].Status, secretEntries[0].Summary, secretEntries[0].DetailsJSON, GenesisHash)
	rrSec := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot_id": "s-sec", "entries": secretEntries,
	})
	assertErrorClass(t, rrSec, http.StatusUnprocessableEntity, ErrClassUnredactedSecret)
	if strings.Contains(rrSec.Body.String(), secretVal) {
		t.Fatalf("response echoed secret: %s", rrSec.Body.String())
	}

	homePath := "/home/" + "alice" + "/secret.key"
	crEntries := makeValidChain(1, GenesisHash, 1)
	crEntries[0].Summary = "opened " + homePath
	crEntries[0].EntryHash = independentAuditHash(1, crEntries[0].Timestamp, crEntries[0].Actor, crEntries[0].Action, crEntries[0].Target, crEntries[0].Status, crEntries[0].Summary, crEntries[0].DetailsJSON, GenesisHash)
	rrCR := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot_id": "s-cr", "entries": crEntries,
	})
	assertErrorClass(t, rrCR, http.StatusUnprocessableEntity, ErrClassCleanRoomViolation)
	if strings.Contains(rrCR.Body.String(), homePath) {
		t.Fatalf("response echoed home path: %s", rrCR.Body.String())
	}

	// Short key, oversized key, non-strict base64.
	for _, badKey := range []string{
		"",
		makeTestKeyB64(1, 31),
		makeTestKeyB64(1, MaxSigningKeyBytes+1),
		strings.TrimRight(keyB64, "="),
	} {
		rrK := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
			"signing_key_b64": badKey, "snapshot_id": "s1", "entries": makeValidChain(1, GenesisHash, 1),
		})
		assertErrorClass(t, rrK, http.StatusUnprocessableEntity, ErrClassInvalidKey)
	}

	// Verify malformed shapes -> 422.
	validSnap := SealedAuditSnapshot{
		SchemaVersion:       SchemaVersionAuditSnapshot,
		SnapshotID:          "s1",
		TenantID:            "default",
		SnapshotSHA256:      strings.Repeat("a", 64),
		SignatureHMACSHA256: strings.Repeat("b", 64),
		Entries:             makeValidChain(1, GenesisHash, 1),
	}
	badDigest := "NOTHEX"
	for _, tc := range []struct {
		name string
		req  map[string]any
		cls  string
	}{
		{"verify bad key", map[string]any{"signing_key_b64": "!!!", "snapshot": validSnap}, ErrClassInvalidKey},
		{"verify bad expected snapshot digest", map[string]any{"signing_key_b64": keyB64, "expected_snapshot_sha256": badDigest, "snapshot": validSnap}, ErrClassInvalidDigest},
		{"verify bad expected prev digest", map[string]any{"signing_key_b64": keyB64, "expected_prev_snapshot_sha256": badDigest, "snapshot": validSnap}, ErrClassInvalidDigest},
		{"verify empty entries", map[string]any{"signing_key_b64": keyB64, "snapshot": SealedAuditSnapshot{SnapshotID: "s1", TenantID: "default", SnapshotSHA256: strings.Repeat("a", 64), SignatureHMACSHA256: strings.Repeat("b", 64)}}, ErrClassInvalidEntry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rrV := doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", tc.req)
			assertErrorClass(t, rrV, http.StatusUnprocessableEntity, tc.cls)
		})
	}
}

func TestSealAndVerifyEdgeErrorBranches(t *testing.T) {
	t.Parallel()
	h := newTestEngine(t, "tok").Handler()
	keyB64 := makeTestKeyB64(0x77, 32)
	v1 := makeValidChain(1, GenesisHash, 1)
	v2 := makeValidChain(1, GenesisHash, 2)
	ts := "2026-12-26T08:00:00Z"

	for _, tc := range []struct {
		name string
		body map[string]any
		cls  string
	}{
		{"bad snapshot_id", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "-bad", "entries": v1}, ErrClassInvalidSlug},
		{"bad tenant_id", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "tenant_id": "bad..t", "entries": v1}, ErrClassInvalidSlug},
		{"bad project_id", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "project_id": "bad/p", "entries": v1}, ErrClassInvalidSlug},
		{"bad sealed_at", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "sealed_at": "nope", "entries": v1}, ErrClassInvalidTimestamp},
		{"bad prev_snap", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "prev_snapshot_sha256": "BAD", "entries": v1}, ErrClassInvalidDigest},
		{"too many secrets", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": v1, "known_secrets": make([]string, MaxKnownSecrets+1)}, ErrClassInvalidEntry},
		{"empty entries", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{}}, ErrClassInvalidEntry},
		{"seq zero", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{{Seq: 0, Timestamp: ts, Actor: "a", Action: "b", Status: "ok", PrevHash: GenesisHash}}}, ErrClassInvalidEntry},
		{"bad entry ts", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{{Seq: 1, Timestamp: "nope", Actor: "a", Action: "b", Status: "ok", PrevHash: GenesisHash}}}, ErrClassInvalidTimestamp},
		{"missing actor", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{{Seq: 1, Timestamp: ts, Action: "b", Status: "ok", PrevHash: GenesisHash}}}, ErrClassInvalidEntry},
		{"seq gap", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{v2[0], {Seq: 5, Timestamp: v2[1].Timestamp, Actor: "a", Action: "b", Status: "ok", PrevHash: v2[0].EntryHash, EntryHash: v2[1].EntryHash}}}, ErrClassChainBroken},
		{"bad head prev", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{{Seq: 1, Timestamp: ts, Actor: "a", Action: "b", Status: "ok", DetailsJSON: "{}", PrevHash: "BAD", EntryHash: v1[0].EntryHash}}}, ErrClassChainBroken},
		{"bad 2nd prev", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{v2[0], {Seq: 2, Timestamp: v2[1].Timestamp, Actor: "a", Action: "b", Status: "ok", DetailsJSON: "{}", PrevHash: strings.Repeat("0", 64), EntryHash: v2[1].EntryHash}}}, ErrClassChainBroken},
		{"hash mismatch", map[string]any{"signing_key_b64": keyB64, "snapshot_id": "s1", "entries": []AuditEntry{{Seq: 1, Timestamp: v1[0].Timestamp, Actor: v1[0].Actor, Action: v1[0].Action, Target: v1[0].Target, Status: v1[0].Status, Summary: v1[0].Summary, DetailsJSON: v1[0].DetailsJSON, PrevHash: GenesisHash, EntryHash: strings.Repeat("f", 64)}}}, ErrClassChainBroken},
	} {
		t.Run("seal/"+tc.name, func(t *testing.T) {
			assertErrorClass(t, doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", tc.body), http.StatusUnprocessableEntity, tc.cls)
		})
	}

	rrOK := doJSONReq(t, h, http.MethodPost, "/v1/seal-audit-snapshot", "tok", map[string]any{
		"signing_key_b64": keyB64, "snapshot_id": "s-exp", "sealed_at": "2026-12-26T09:00:00.5Z", "entries": v1,
	})
	var sr struct {
		Snapshot SealedAuditSnapshot `json:"snapshot"`
	}
	_ = json.Unmarshal(rrOK.Body.Bytes(), &sr)
	if sr.Snapshot.SealedAt != "2026-12-26T09:00:00Z" {
		t.Fatalf("sealed_at = %q", sr.Snapshot.SealedAt)
	}
	badSlug, badDig, badHead := sr.Snapshot, sr.Snapshot, sr.Snapshot
	badSlug.SnapshotID = "bad..id"
	badDig.SignatureHMACSHA256 = "nope"
	badHead.Entries = append([]AuditEntry(nil), sr.Snapshot.Entries...)
	badHead.Entries[0].PrevHash = "BAD"
	resignSnapshot(keyB64, &badHead)
	assertErrorClass(t, doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{"signing_key_b64": keyB64, "snapshot": badSlug}), http.StatusUnprocessableEntity, ErrClassInvalidSlug)
	assertErrorClass(t, doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{"signing_key_b64": keyB64, "snapshot": badDig}), http.StatusUnprocessableEntity, ErrClassInvalidDigest)
	var vrBH VerifyAuditSnapshotResponse
	_ = json.Unmarshal(doJSONReq(t, h, http.MethodPost, "/v1/verify-audit-snapshot", "tok", map[string]any{"signing_key_b64": keyB64, "snapshot": badHead}).Body.Bytes(), &vrBH)
	if vrBH.ErrorClass != ErrClassChainBroken || vrBH.BrokenAtSeq != 1 {
		t.Fatalf("bad head resp = %+v", vrBH)
	}
}
