package backup

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testKeyBase64(t *testing.T) string {
	t.Helper()
	key := make([]byte, AES256KeyBytes)
	if _, err := rand.Read(key); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return base64.StdEncoding.EncodeToString(key)
}

func TestSealArchiveDeterminismAndZeroEcho(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	keyB64 := testKeyBase64(t)
	plaintext := []byte("SQLite format 3\x00test-payload-secret-value")

	reqA := ArchiveSealRequest{
		PolicyID:  "core-nightly",
		RunID:     "run-001",
		CreatedAt: "2026-12-19T12:00:00Z",
		KeyBase64: keyB64,
		Entries: []ArchiveEntryInput{
			{Name: "meta/info.json", ContentBase64: base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`))},
			{Name: "db/synapse.sqlite", ContentBase64: base64.StdEncoding.EncodeToString(plaintext)},
		},
	}
	reqB := reqA
	reqB.Entries = []ArchiveEntryInput{reqA.Entries[1], reqA.Entries[0]}

	respA, err := eng.SealArchive(reqA)
	if err != nil {
		t.Fatalf("SealArchive A: %v", err)
	}
	respB, err := eng.SealArchive(reqB)
	if err != nil {
		t.Fatalf("SealArchive B: %v", err)
	}

	if !respA.OK || respA.EntryCount != 2 || respA.PlaintextBytes != int64(len(plaintext)+len(`{"ok":true}`)) {
		t.Fatalf("unexpected seal response: %+v", respA)
	}
	if respA.NonceBase64 == respB.NonceBase64 {
		t.Fatal("expected distinct CSPRNG nonces on repeated seals")
	}
	ctBytes, err := base64.StdEncoding.Strict().DecodeString(respA.CiphertextBase64)
	if err != nil {
		t.Fatalf("decode ciphertext: %v", err)
	}
	sum := sha256.Sum256(ctBytes)
	if respA.CiphertextSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("ciphertext_sha256 mismatch")
	}
	if respA.CiphertextBytes != int64(len(ctBytes)) {
		t.Fatalf("ciphertext_bytes = %d, want %d", respA.CiphertextBytes, len(ctBytes))
	}

	// Ensure neither key nor plaintext leaks in JSON response.
	raw, _ := json.Marshal(respA)
	for _, needle := range []string{keyB64, "test-payload-secret-value", "SQLite format 3"} {
		if strings.Contains(string(raw), needle) {
			t.Fatalf("seal response leaked %q", needle)
		}
	}

	// Verify deterministic entry ordering by decrypting with the same nonce check via archive-verify.
	verA := eng.VerifyArchive(ArchiveVerifyRequest{
		PolicyID:                 reqA.PolicyID,
		RunID:                    reqA.RunID,
		CreatedAt:                reqA.CreatedAt,
		KeyBase64:                keyB64,
		NonceBase64:              respA.NonceBase64,
		CiphertextBase64:         respA.CiphertextBase64,
		ExpectedCiphertextSHA256: respA.CiphertextSHA256,
	})
	verB := eng.VerifyArchive(ArchiveVerifyRequest{
		PolicyID:                 reqB.PolicyID,
		RunID:                    reqB.RunID,
		CreatedAt:                reqB.CreatedAt,
		KeyBase64:                keyB64,
		NonceBase64:              respB.NonceBase64,
		CiphertextBase64:         respB.CiphertextBase64,
		ExpectedCiphertextSHA256: respB.CiphertextSHA256,
	})
	if !verA.Verified || !verB.Verified {
		t.Fatalf("expected both archives verified: A=%+v B=%+v", verA, verB)
	}
	if verA.RestoredEntries[0].Name != "db/synapse.sqlite" || verB.RestoredEntries[0].Name != "db/synapse.sqlite" {
		t.Fatalf("expected deterministic sorted entry order: A=%+v B=%+v", verA.RestoredEntries, verB.RestoredEntries)
	}
}

func TestSealArchiveValidationAndHTTP(t *testing.T) {
	t.Parallel()

	eng, _ := New(Config{MaxArchiveBytes: 64})
	keyB64 := testKeyBase64(t)
	validData := base64.StdEncoding.EncodeToString([]byte("hello"))

	badCases := []struct {
		name string
		req  ArchiveSealRequest
	}{
		{name: "invalid policy_id", req: ArchiveSealRequest{PolicyID: "../bad", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: validData}}}},
		{name: "invalid run_id", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r/1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: validData}}}},
		{name: "invalid created_at", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "bad", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: validData}}}},
		{name: "short key", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: base64.StdEncoding.EncodeToString([]byte("short")), Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: validData}}}},
		{name: "invalid base64 key", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: "!!!bad!!!", Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: validData}}}},
		{name: "whitespace around key", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: " " + keyB64 + " ", Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: validData}}}},
		{name: "empty entries", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64}},
		{name: "duplicate entry name", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: validData}, {Name: "a", ContentBase64: validData}}}},
		{name: "dot entry name", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: ".", ContentBase64: validData}}}},
		{name: "trailing slash entry", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "dir/", ContentBase64: validData}}}},
		{name: "leading slash entry", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "/etc/passwd", ContentBase64: validData}}}},
		{name: "traversal entry", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a/../b", ContentBase64: validData}}}},
		{name: "backslash entry", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: `a\b`, ContentBase64: validData}}}},
		{name: "control char entry", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a\x00b", ContentBase64: validData}}}},
		{name: "invalid entry base64", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: "not*base64"}}}},
		{name: "exceeds max archive bytes", req: ArchiveSealRequest{PolicyID: "p1", RunID: "r1", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, Entries: []ArchiveEntryInput{{Name: "a", ContentBase64: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("x"), 65))}}}},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, _ := json.Marshal(tc.req)
			rec := httptest.NewRecorder()
			eng.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/archive-seal", bytes.NewReader(raw)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), keyB64) {
				t.Fatalf("error echoed key_base64")
			}
		})
	}

	okRaw, _ := json.Marshal(ArchiveSealRequest{
		PolicyID:  "p1",
		RunID:     "r1",
		CreatedAt: "2026-12-19T12:00:00Z",
		KeyBase64: keyB64,
		Entries:   []ArchiveEntryInput{{Name: "ok.txt", ContentBase64: validData}},
	})
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/archive-seal", bytes.NewReader(okRaw)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}
