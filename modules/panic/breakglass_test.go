package panicmod

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func testKeyBase64(fill byte) string {
	key := bytes.Repeat([]byte{fill}, AES256KeyBytes)
	return base64.StdEncoding.EncodeToString(key)
}

func mustSealTestBundle(t *testing.T, keyB64 string, lastStep int64) SealedBreakGlassBundle {
	t.Helper()
	bundle, err := SealBreakGlassBundle(SealBreakGlassBundleRequest{
		NodeID:            "edge-node-1",
		KeyID:             "bg-key-2026",
		IssuedAt:          "2026-12-20T10:00:00Z",
		ExpiresAt:         "2026-12-21T10:00:00Z",
		KeyBase64:         keyB64,
		TOTPSecretBase32:  rfc6238SecretBase32,
		SSHPort:           22,
		WireGuardPort:     51820,
		CoreTunnelPort:    8443,
		CandidateAppPorts: []int{22, 51820, 8443, 9090, 9091},
		LastAcceptedStep:  lastStep,
	})
	if err != nil {
		t.Fatalf("SealBreakGlassBundle: %v", err)
	}
	return bundle
}

func TestSealOpenAndVerifyBreakGlassDrillEndToEnd(t *testing.T) {
	t.Parallel()

	keyB64 := testKeyBase64(0x42)
	bundle := mustSealTestBundle(t, keyB64, 0)

	if bundle.Format != BreakGlassBundleFormat {
		t.Fatalf("Format = %q, want %q", bundle.Format, BreakGlassBundleFormat)
	}
	if len(bundle.CiphertextSHA256) != 64 {
		t.Fatalf("CiphertextSHA256 length = %d, want 64", len(bundle.CiphertextSHA256))
	}

	drillTime := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	payload, err := OpenBreakGlassBundle(bundle, keyB64, bundle.CiphertextSHA256, drillTime)
	if err != nil {
		t.Fatalf("OpenBreakGlassBundle: %v", err)
	}
	if payload.NodeID != "edge-node-1" || !slices.Equal(payload.CandidateAppPorts, []int{9090, 9091}) {
		t.Fatalf("unexpected opened payload: %+v", payload)
	}

	resp := VerifyBreakGlassDrill(VerifyBreakGlassDrillRequest{
		Bundle:                   bundle,
		KeyBase64:                keyB64,
		ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
		DrillNow:                 drillTime.Format(time.RFC3339),
		Actor:                    "operator-bob",
		ExtraShieldPorts:         []int{9500},
	})
	if !resp.OK || !resp.Verified || resp.ErrorClass != DrillErrNone {
		t.Fatalf("drill failed: %+v", resp)
	}
	if !resp.DecryptOK || !resp.AIBlocked || !resp.LockdownVerified || !resp.ProtectedPortsPreserved ||
		!resp.ReplayBlocked || !resp.ReleaseVerified || !resp.ActionChainValid {
		t.Fatalf("expected all drill flags true: %+v", resp)
	}
	if resp.ActionCount != 4 || len(resp.FinalChainHash) != 64 {
		t.Fatalf("unexpected chain stats: count=%d hash=%q", resp.ActionCount, resp.FinalChainHash)
	}
	if !slices.Equal(resp.ProtectedPorts, []int{22, 8443, 51820}) {
		t.Fatalf("ProtectedPorts = %v, want [22 8443 51820]", resp.ProtectedPorts)
	}
}

func TestSealBreakGlassBundleValidationErrors(t *testing.T) {
	t.Parallel()

	keyB64 := testKeyBase64(0x11)
	validReq := SealBreakGlassBundleRequest{
		NodeID:           "edge-node-1",
		KeyID:            "bg-key-1",
		IssuedAt:         "2026-12-20T10:00:00Z",
		ExpiresAt:        "2026-12-21T10:00:00Z",
		KeyBase64:        keyB64,
		TOTPSecretBase32: rfc6238SecretBase32,
	}

	cases := []struct {
		name   string
		mutate func(*SealBreakGlassBundleRequest)
	}{
		{name: "bad node_id", mutate: func(r *SealBreakGlassBundleRequest) { r.NodeID = "../bad" }},
		{name: "bad key_id", mutate: func(r *SealBreakGlassBundleRequest) { r.KeyID = "" }},
		{name: "bad issued_at", mutate: func(r *SealBreakGlassBundleRequest) { r.IssuedAt = "invalid" }},
		{name: "bad expires_at", mutate: func(r *SealBreakGlassBundleRequest) { r.ExpiresAt = "invalid" }},
		{name: "expires_at equal issued_at", mutate: func(r *SealBreakGlassBundleRequest) { r.ExpiresAt = r.IssuedAt }},
		{name: "bad key length", mutate: func(r *SealBreakGlassBundleRequest) { r.KeyBase64 = "YWJj" }},
		{name: "bad totp secret", mutate: func(r *SealBreakGlassBundleRequest) { r.TOTPSecretBase32 = "BAD!" }},
		{name: "bad ssh port", mutate: func(r *SealBreakGlassBundleRequest) { r.SSHPort = 70000 }},
		{name: "bad candidate port", mutate: func(r *SealBreakGlassBundleRequest) { r.CandidateAppPorts = []int{0} }},
		{name: "negative last_accepted_step", mutate: func(r *SealBreakGlassBundleRequest) { r.LastAcceptedStep = -1 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := validReq
			tc.mutate(&req)
			if _, err := SealBreakGlassBundle(req); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestVerifyBreakGlassDrillErrorClasses(t *testing.T) {
	t.Parallel()

	keyB64 := testKeyBase64(0x55)
	wrongKeyB64 := testKeyBase64(0x99)
	drillNow := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	drillNowStr := drillNow.Format(time.RFC3339)

	bundle := mustSealTestBundle(t, keyB64, 0)
	staleBundle := mustSealTestBundle(t, keyB64, drillNow.Unix()/TOTPStepSeconds+10)

	tamperedCT := bundle
	ctBytes, _ := base64.StdEncoding.DecodeString(tamperedCT.CiphertextBase64)
	ctBytes[0] ^= 0xff
	tamperedCT.CiphertextBase64 = base64.StdEncoding.EncodeToString(ctBytes)

	tamperedAAD := bundle
	tamperedAAD.KeyID = "bg-key-tampered"

	tamperedFormat := bundle
	tamperedFormat.Format = "other-format-v9"

	cases := []struct {
		name         string
		req          VerifyBreakGlassDrillRequest
		wantErrClass string
	}{
		{
			name: "invalid format rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   tamperedFormat,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrInvalidInput,
		},
		{
			name: "AI drill actor rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
				Actor:                    "ai:drill",
			},
			wantErrClass: DrillErrInvalidInput,
		},
		{
			name: "checksum mismatch caught before decrypt",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   tamperedCT,
				KeyBase64:                wrongKeyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrChecksumMismatch,
		},
		{
			name: "expected digest mismatch caught",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: strings.Repeat("0", 64),
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrChecksumMismatch,
		},
		{
			name: "expired bundle rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 "2026-12-22T00:00:00Z",
			},
			wantErrClass: DrillErrBundleExpired,
		},
		{
			name: "wrong key fails decrypt",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                wrongKeyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrDecryptFailed,
		},
		{
			name: "tampered AAD fails decrypt",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   tamperedAAD,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrDecryptFailed,
		},
		{
			name: "stale last accepted step causes totp_failed",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   staleBundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: staleBundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrTOTPFailed,
		},
		{
			name: "protected port in extra_shield_ports fails drill",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
				ExtraShieldPorts:         []int{51820},
			},
			wantErrClass: DrillErrProtectedPortViolation,
		},
		{
			name: "bad drill_now rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 "not-a-timestamp",
			},
			wantErrClass: DrillErrInvalidInput,
		},
		{
			name: "invalid extra_shield_ports rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
				ExtraShieldPorts:         []int{70000},
			},
			wantErrClass: DrillErrInvalidInput,
		},
		{
			name: "malformed bundle digest rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: "bad-hex",
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrInvalidInput,
		},
		{
			name: "malformed bundle nonce rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   SealedBreakGlassBundle{Format: BreakGlassBundleFormat, NodeID: bundle.NodeID, KeyID: bundle.KeyID, IssuedAt: bundle.IssuedAt, ExpiresAt: bundle.ExpiresAt, NonceBase64: "short", CiphertextBase64: bundle.CiphertextBase64, CiphertextSHA256: bundle.CiphertextSHA256},
				KeyBase64:                keyB64,
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrInvalidInput,
		},
		{
			name: "bad key in drill rejected",
			req: VerifyBreakGlassDrillRequest{
				Bundle:                   bundle,
				KeyBase64:                "short",
				ExpectedCiphertextSHA256: bundle.CiphertextSHA256,
				DrillNow:                 drillNowStr,
			},
			wantErrClass: DrillErrInvalidInput,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := VerifyBreakGlassDrill(tc.req)
			if !resp.OK || resp.Verified {
				t.Fatalf("expected OK=true Verified=false, got %+v", resp)
			}
			if resp.ErrorClass != tc.wantErrClass {
				t.Fatalf("ErrorClass = %q, want %q", resp.ErrorClass, tc.wantErrClass)
			}
		})
	}

	if _, err := OpenBreakGlassBundle(bundle, wrongKeyB64, bundle.CiphertextSHA256, drillNow); err == nil {
		t.Fatal("expected OpenBreakGlassBundle error with wrong key")
	}
}

func TestOfflineActionChainTamperDetection(t *testing.T) {
	t.Parallel()

	var chain []OfflineActionEntry
	chain = AppendOfflineAction(chain, OfflineActionEntry{
		Timestamp:   "2026-12-20T12:00:00Z",
		NodeID:      "edge-node-1",
		Actor:       "ai:drill",
		Source:      "ai_orchestrator",
		Action:      "evaluate_transition",
		TargetLevel: LevelDEFCON1,
		Allowed:     false,
		ErrorClass:  TransitionErrAIActorForbidden,
	})
	chain = AppendOfflineAction(chain, OfflineActionEntry{
		Timestamp:   "2026-12-20T12:00:00Z",
		NodeID:      "edge-node-1",
		Actor:       "ops",
		Source:      "breakglass_drill",
		Action:      "evaluate_transition",
		TargetLevel: LevelDEFCON1,
		Allowed:     true,
	})

	finalHash, ok := VerifyOfflineActionChain(chain)
	if !ok || len(finalHash) != 64 {
		t.Fatalf("expected valid chain, got ok=%v hash=%q", ok, finalHash)
	}
	if _, ok := VerifyOfflineActionChain(nil); ok {
		t.Fatal("expected empty chain to fail verification")
	}

	bad := slices.Clone(chain)
	bad[1].Allowed = false
	if _, ok := VerifyOfflineActionChain(bad); ok {
		t.Fatal("expected tampered chain entry to fail verification")
	}
	badPrev := slices.Clone(chain)
	badPrev[0].PrevHash = "WRONG"
	if _, ok := VerifyOfflineActionChain(badPrev); ok {
		t.Fatal("expected tampered genesis prev_hash to fail verification")
	}
	badSeq := slices.Clone(chain)
	badSeq[1].Seq = 99
	if _, ok := VerifyOfflineActionChain(badSeq); ok {
		t.Fatal("expected tampered seq to fail verification")
	}
}

func TestBreakGlassHTTPNoSecretEcho(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	eng, err := New(Config{
		ModuleToken: "tok",
		Clock:       func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	keyB64 := testKeyBase64(0x7a)
	sealBody, _ := json.Marshal(SealBreakGlassBundleRequest{
		NodeID:           "edge-node-1",
		KeyID:            "bg-http-1",
		IssuedAt:         "2026-12-20T10:00:00Z",
		ExpiresAt:        "2026-12-21T10:00:00Z",
		KeyBase64:        keyB64,
		TOTPSecretBase32: rfc6238SecretBase32,
	})
	sealReq := httptest.NewRequest(http.MethodPost, "/v1/seal-breakglass-bundle", bytes.NewReader(sealBody))
	sealReq.Header.Set("X-Synapse-Module-Token", "tok")
	sealRec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(sealRec, sealReq)

	if sealRec.Code != http.StatusOK {
		t.Fatalf("seal status = %d, want 200; body = %s", sealRec.Code, sealRec.Body.String())
	}
	if strings.Contains(sealRec.Body.String(), keyB64) || strings.Contains(sealRec.Body.String(), rfc6238SecretBase32) {
		t.Fatalf("seal response leaked key or secret: %s", sealRec.Body.String())
	}
	if sealRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing Cache-Control: no-store on seal response")
	}

	var sealResp SealBreakGlassBundleResponse
	if err := json.Unmarshal(sealRec.Body.Bytes(), &sealResp); err != nil {
		t.Fatalf("unmarshal seal response: %v", err)
	}

	drillBody, _ := json.Marshal(VerifyBreakGlassDrillRequest{
		Bundle:                   sealResp.SealedBreakGlassBundle,
		KeyBase64:                keyB64,
		ExpectedCiphertextSHA256: sealResp.CiphertextSHA256,
		Actor:                    "operator-http",
	})
	drillReq := httptest.NewRequest(http.MethodPost, "/v1/verify-breakglass-drill", bytes.NewReader(drillBody))
	drillReq.Header.Set("X-Synapse-Module-Token", "tok")
	drillRec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(drillRec, drillReq)

	if drillRec.Code != http.StatusOK {
		t.Fatalf("drill status = %d, want 200", drillRec.Code)
	}
	rawSecret, _ := decodeTOTPSecret(rfc6238SecretBase32)
	code1 := computeTOTPCode(rawSecret, fixedNow.Unix()/TOTPStepSeconds)
	code2 := computeTOTPCode(rawSecret, fixedNow.Add(30*time.Second).Unix()/TOTPStepSeconds)
	rawDrill := drillRec.Body.String()
	if strings.Contains(rawDrill, keyB64) || strings.Contains(rawDrill, rfc6238SecretBase32) ||
		strings.Contains(rawDrill, code1) || strings.Contains(rawDrill, code2) {
		t.Fatalf("drill response leaked key, secret, or TOTP code: %s", rawDrill)
	}
	if drillRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing Cache-Control: no-store on drill response")
	}

	// Bad seal request returns 400 without echoing secrets.
	badSealReq := httptest.NewRequest(http.MethodPost, "/v1/seal-breakglass-bundle", strings.NewReader(`{"node_id":"../bad","key_base64":"secret-key-echo-check"}`))
	badSealReq.Header.Set("X-Synapse-Module-Token", "tok")
	badSealRec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(badSealRec, badSealReq)
	if badSealRec.Code != http.StatusBadRequest || strings.Contains(badSealRec.Body.String(), "secret-key-echo-check") {
		t.Fatalf("bad seal unexpected response: code=%d body=%s", badSealRec.Code, badSealRec.Body.String())
	}
}
