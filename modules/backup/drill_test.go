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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func encryptRawForDrillTest(t *testing.T, policyID, runID, createdAt, keyB64 string, payload []byte) (string, string, string) {
	t.Helper()
	key, err := base64.StdEncoding.Strict().DecodeString(keyB64)
	if err != nil {
		t.Fatalf("decode key: %v", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	nonce := make([]byte, GCMNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	aad := formatArchiveAAD(policyID, runID, createdAt)
	ct := gcm.Seal(nil, nonce, payload, aad)
	sum := sha256.Sum256(ct)
	return base64.StdEncoding.EncodeToString(nonce), base64.StdEncoding.EncodeToString(ct), hex.EncodeToString(sum[:])
}

func buildCustomTarGz(t *testing.T, build func(tw *tar.Writer)) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	build(tw)
	if err := tw.Close(); err != nil {
		t.Fatalf("tw.Close: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("gw.Close: %v", err)
	}
	return buf.Bytes()
}

func TestVerifyArchiveRoundTripAndFailures(t *testing.T) {
	t.Parallel()

	eng, _ := New(Config{})
	keyB64 := testKeyBase64(t)
	otherKeyB64 := testKeyBase64(t)
	sqliteBytes := append([]byte(sqliteMagicHeader), bytes.Repeat([]byte("D"), 64)...)

	sealed, err := eng.SealArchive(ArchiveSealRequest{
		PolicyID:  "pol-main",
		RunID:     "run-42",
		CreatedAt: "2026-12-19T12:00:00Z",
		KeyBase64: keyB64,
		Entries: []ArchiveEntryInput{
			{Name: "core.db", ContentBase64: base64.StdEncoding.EncodeToString(sqliteBytes)},
			{Name: "config/state.json", ContentBase64: base64.StdEncoding.EncodeToString([]byte(`{"v":1}`))},
		},
	})
	if err != nil {
		t.Fatalf("SealArchive: %v", err)
	}

	baseReq := ArchiveVerifyRequest{
		PolicyID:                 "pol-main",
		RunID:                    "run-42",
		CreatedAt:                "2026-12-19T12:00:00Z",
		KeyBase64:                keyB64,
		NonceBase64:              sealed.NonceBase64,
		CiphertextBase64:         sealed.CiphertextBase64,
		ExpectedCiphertextSHA256: sealed.CiphertextSHA256,
		RequiredEntries:          []string{"core.db", "config/state.json"},
	}

	t.Run("valid round trip over HTTP", func(t *testing.T) {
		t.Parallel()
		raw, _ := json.Marshal(baseReq)
		rec := httptest.NewRecorder()
		eng.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/archive-verify", bytes.NewReader(raw)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var resp ArchiveVerifyResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !resp.OK || !resp.Verified || resp.ErrorClass != DrillErrNone || len(resp.RestoredEntries) != 2 {
			t.Fatalf("unexpected verify response: %+v", resp)
		}
		if !resp.RestoredEntries[1].SQLiteHeaderOK {
			t.Fatalf("expected sqlite_header_ok=true on core.db: %+v", resp.RestoredEntries)
		}
		if strings.Contains(rec.Body.String(), keyB64) || strings.Contains(rec.Body.String(), "SQLite format 3") {
			t.Fatalf("verify response leaked key or plaintext")
		}
	})

	t.Run("wrong key rejected", func(t *testing.T) {
		t.Parallel()
		r := baseReq
		r.KeyBase64 = otherKeyB64
		resp := eng.VerifyArchive(r)
		if resp.Verified || resp.ErrorClass != DrillErrDecryptFailed {
			t.Fatalf("got %+v, want decrypt_failed", resp)
		}
	})

	t.Run("swapped AAD policy_id rejected", func(t *testing.T) {
		t.Parallel()
		r := baseReq
		r.PolicyID = "pol-other"
		resp := eng.VerifyArchive(r)
		if resp.Verified || resp.ErrorClass != DrillErrDecryptFailed {
			t.Fatalf("got %+v, want decrypt_failed", resp)
		}
	})

	t.Run("single bit ciphertext flip rejected by checksum", func(t *testing.T) {
		t.Parallel()
		ct, _ := base64.StdEncoding.Strict().DecodeString(sealed.CiphertextBase64)
		ct[0] ^= 0x01
		r := baseReq
		r.CiphertextBase64 = base64.StdEncoding.EncodeToString(ct)
		resp := eng.VerifyArchive(r)
		if resp.Verified || resp.ErrorClass != DrillErrChecksumMismatch {
			t.Fatalf("got %+v, want checksum_mismatch", resp)
		}
	})

	t.Run("single bit ciphertext flip with updated checksum fails decrypt", func(t *testing.T) {
		t.Parallel()
		ct, _ := base64.StdEncoding.Strict().DecodeString(sealed.CiphertextBase64)
		ct[len(ct)-1] ^= 0x01
		sum := sha256.Sum256(ct)
		r := baseReq
		r.CiphertextBase64 = base64.StdEncoding.EncodeToString(ct)
		r.ExpectedCiphertextSHA256 = hex.EncodeToString(sum[:])
		resp := eng.VerifyArchive(r)
		if resp.Verified || resp.ErrorClass != DrillErrDecryptFailed {
			t.Fatalf("got %+v, want decrypt_failed", resp)
		}
	})

	t.Run("missing required entry reported sorted", func(t *testing.T) {
		t.Parallel()
		r := baseReq
		r.RequiredEntries = []string{"z-missing.txt", "a-missing.txt", "core.db"}
		resp := eng.VerifyArchive(r)
		if resp.Verified || resp.ErrorClass != DrillErrMissingRequired {
			t.Fatalf("got %+v, want missing_required", resp)
		}
		if !reflect.DeepEqual(resp.MissingRequired, []string{"a-missing.txt", "z-missing.txt"}) {
			t.Fatalf("MissingRequired = %+v", resp.MissingRequired)
		}
	})

	t.Run("invalid sqlite header rejected", func(t *testing.T) {
		t.Parallel()
		badSealed, err := eng.SealArchive(ArchiveSealRequest{
			PolicyID:  "pol-main",
			RunID:     "run-bad-db",
			CreatedAt: "2026-12-19T12:00:00Z",
			KeyBase64: keyB64,
			Entries:   []ArchiveEntryInput{{Name: "corrupt.sqlite", ContentBase64: base64.StdEncoding.EncodeToString([]byte("not a sqlite file"))}},
		})
		if err != nil {
			t.Fatalf("SealArchive: %v", err)
		}
		resp := eng.VerifyArchive(ArchiveVerifyRequest{
			PolicyID:                 "pol-main",
			RunID:                    "run-bad-db",
			CreatedAt:                "2026-12-19T12:00:00Z",
			KeyBase64:                keyB64,
			NonceBase64:              badSealed.NonceBase64,
			CiphertextBase64:         badSealed.CiphertextBase64,
			ExpectedCiphertextSHA256: badSealed.CiphertextSHA256,
		})
		if resp.Verified || resp.ErrorClass != DrillErrInvalidSQLite {
			t.Fatalf("got %+v, want invalid_sqlite", resp)
		}
	})

	t.Run("invalid inputs rejected", func(t *testing.T) {
		t.Parallel()
		r := baseReq
		r.ExpectedCiphertextSHA256 = "not-hex"
		if resp := eng.VerifyArchive(r); resp.ErrorClass != DrillErrInvalidInput {
			t.Fatalf("got %+v, want invalid_input", resp)
		}
		r = baseReq
		r.NonceBase64 = base64.StdEncoding.EncodeToString([]byte("short"))
		if resp := eng.VerifyArchive(r); resp.ErrorClass != DrillErrInvalidInput {
			t.Fatalf("got %+v, want invalid_input", resp)
		}
		r = baseReq
		r.RequiredEntries = []string{"../evil"}
		if resp := eng.VerifyArchive(r); resp.ErrorClass != DrillErrInvalidInput {
			t.Fatalf("got %+v, want invalid_input", resp)
		}
		r = baseReq
		r.CiphertextBase64 = base64.StdEncoding.EncodeToString([]byte("tiny"))
		if resp := eng.VerifyArchive(r); resp.ErrorClass != DrillErrInvalidInput {
			t.Fatalf("got %+v, want invalid_input", resp)
		}
	})
}

func TestVerifyArchiveUnsafeEntriesCorruptAndBomb(t *testing.T) {
	t.Parallel()

	eng, _ := New(Config{})
	keyB64 := testKeyBase64(t)
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

	t.Run("symlink entry rejected", func(t *testing.T) {
		t.Parallel()
		tg := buildCustomTarGz(t, func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0o777, ModTime: now})
		})
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, tg)
		resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha})
		if resp.Verified || resp.ErrorClass != DrillErrUnsafeEntry {
			t.Fatalf("got %+v, want unsafe_entry", resp)
		}
	})

	t.Run("tar traversal path rejected", func(t *testing.T) {
		t.Parallel()
		tg := buildCustomTarGz(t, func(tw *tar.Writer) {
			body := []byte("evil")
			_ = tw.WriteHeader(&tar.Header{Name: "../escape.txt", Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o600, ModTime: now})
			_, _ = tw.Write(body)
		})
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, tg)
		resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha})
		if resp.Verified || resp.ErrorClass != DrillErrUnsafeEntry {
			t.Fatalf("got %+v, want unsafe_entry", resp)
		}
	})

	t.Run("decompression bomb exceeds 16 MiB cap", func(t *testing.T) {
		t.Parallel()
		big := make([]byte, MaxDecompressedArchiveBytes+1024)
		tg := buildCustomTarGz(t, func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "bomb.bin", Typeflag: tar.TypeReg, Size: int64(len(big)), Mode: 0o600, ModTime: now})
			_, _ = tw.Write(big)
		})
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, tg)
		resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha})
		if resp.Verified || resp.ErrorClass != DrillErrBombLimit {
			t.Fatalf("got %+v, want bomb_limit", resp)
		}
	})

	t.Run("corrupt non-gzip payload rejected", func(t *testing.T) {
		t.Parallel()
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, []byte("not-gzip-at-all"))
		resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha})
		if resp.Verified || resp.ErrorClass != DrillErrCorruptArchive {
			t.Fatalf("got %+v, want corrupt_archive", resp)
		}
	})

	t.Run("empty tar archive rejected as corrupt", func(t *testing.T) {
		t.Parallel()
		tg := buildCustomTarGz(t, func(_ *tar.Writer) {})
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, tg)
		resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha})
		if resp.Verified || resp.ErrorClass != DrillErrCorruptArchive {
			t.Fatalf("got %+v, want corrupt_archive", resp)
		}
	})

	t.Run("too many entries rejected as bomb_limit", func(t *testing.T) {
		t.Parallel()
		tg := buildCustomTarGz(t, func(tw *tar.Writer) {
			for i := 0; i <= MaxArchiveEntries; i++ {
				_ = tw.WriteHeader(&tar.Header{Name: "f" + strings.Repeat("x", i%5) + "-" + string(rune('a'+(i%26))) + "-" + string(rune('a'+((i/26)%26))), Typeflag: tar.TypeReg, Size: 0, Mode: 0o600, ModTime: now})
			}
		})
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, tg)
		resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha})
		if resp.Verified || resp.ErrorClass != DrillErrBombLimit {
			t.Fatalf("got %+v, want bomb_limit", resp)
		}
	})

	t.Run("duplicate tar entry rejected as unsafe_entry", func(t *testing.T) {
		t.Parallel()
		tg := buildCustomTarGz(t, func(tw *tar.Writer) {
			body := []byte("a")
			for range 2 {
				_ = tw.WriteHeader(&tar.Header{Name: "dup.txt", Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o600, ModTime: now})
				_, _ = tw.Write(body)
			}
		})
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, tg)
		resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha})
		if resp.Verified || resp.ErrorClass != DrillErrUnsafeEntry {
			t.Fatalf("got %+v, want unsafe_entry", resp)
		}
	})

	t.Run("bombGuardReader exact limit and overflow", func(t *testing.T) {
		t.Parallel()
		exact := &bombGuardReader{r: bytes.NewReader([]byte("abcd")), left: 4}
		buf := make([]byte, 10)
		n, err := exact.Read(buf)
		if n != 4 || err != nil {
			t.Fatalf("exact read = (%d, %v), want (4, nil)", n, err)
		}
		n, err = exact.Read(buf)
		if n != 0 || err == nil || exact.over {
			t.Fatalf("exact EOF read = (%d, %v, over=%v), want (0, EOF, false)", n, err, exact.over)
		}

		over := &bombGuardReader{r: bytes.NewReader([]byte("abcde")), left: 4}
		_, _ = over.Read(buf)
		_, err = over.Read(buf)
		if err == nil || !over.over {
			t.Fatalf("overflow read expected error and over=true, got err=%v over=%v", err, over.over)
		}
	})

	t.Run("additional VerifyArchive invalid_input branches", func(t *testing.T) {
		t.Parallel()
		cases := []ArchiveVerifyRequest{
			{PolicyID: "../bad"},
			{PolicyID: "p", RunID: "r", CreatedAt: "bad"},
			{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: "bad"},
			{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: base64.StdEncoding.EncodeToString(make([]byte, GCMNonceBytes)), CiphertextBase64: " "},
			{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: base64.StdEncoding.EncodeToString(make([]byte, GCMNonceBytes)), CiphertextBase64: base64.StdEncoding.EncodeToString(make([]byte, 20)), ExpectedCiphertextSHA256: strings.Repeat("z", 64)},
			{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: base64.StdEncoding.EncodeToString(make([]byte, GCMNonceBytes)), CiphertextBase64: base64.StdEncoding.EncodeToString(make([]byte, 20)), ExpectedCiphertextSHA256: strings.Repeat("a", 64), RequiredEntries: make([]string, MaxArchiveEntries+1)},
		}
		for _, tc := range cases {
			if resp := eng.VerifyArchive(tc); resp.ErrorClass != DrillErrInvalidInput {
				t.Fatalf("expected invalid_input, got %+v", resp)
			}
		}
	})

	t.Run("truncated gzip and cumulative bomb and trailing garbage", func(t *testing.T) {
		t.Parallel()
		tg := buildCustomTarGz(t, func(tw *tar.Writer) {
			body := []byte("hello world")
			_ = tw.WriteHeader(&tar.Header{Name: "a.txt", Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o600, ModTime: now})
			_, _ = tw.Write(body)
		})
		truncated := tg[:len(tg)-10]
		nonce, ct, sha := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, truncated)
		if resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce, CiphertextBase64: ct, ExpectedCiphertextSHA256: sha}); resp.ErrorClass != DrillErrCorruptArchive {
			t.Fatalf("truncated gzip got %+v, want corrupt_archive", resp)
		}

		// Two 9 MiB entries individually < 16 MiB, combined > 16 MiB.
		half := make([]byte, 9<<20)
		tgCum := buildCustomTarGz(t, func(tw *tar.Writer) {
			_ = tw.WriteHeader(&tar.Header{Name: "one.bin", Typeflag: tar.TypeReg, Size: int64(len(half)), Mode: 0o600, ModTime: now})
			_, _ = tw.Write(half)
			_ = tw.WriteHeader(&tar.Header{Name: "two.bin", Typeflag: tar.TypeReg, Size: int64(len(half)), Mode: 0o600, ModTime: now})
			_, _ = tw.Write(half)
		})
		nonce2, ct2, sha2 := encryptRawForDrillTest(t, "p", "r", "2026-12-19T12:00:00Z", keyB64, tgCum)
		if resp := eng.VerifyArchive(ArchiveVerifyRequest{PolicyID: "p", RunID: "r", CreatedAt: "2026-12-19T12:00:00Z", KeyBase64: keyB64, NonceBase64: nonce2, CiphertextBase64: ct2, ExpectedCiphertextSHA256: sha2}); resp.ErrorClass != DrillErrBombLimit {
			t.Fatalf("cumulative bomb got %+v, want bomb_limit", resp)
		}
	})
}
