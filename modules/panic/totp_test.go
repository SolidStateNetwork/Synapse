package panicmod

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B SHA-1 test secret ("12345678901234567890").
const rfc6238SecretBase32 = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

func TestVerifyTOTPRFC6238Vectors(t *testing.T) {
	t.Parallel()

	// Official RFC 6238 Appendix B SHA-1 8-digit values truncated to last 6 digits.
	vectors := []struct {
		name string
		unix int64
		want string
	}{
		{name: "T=59", unix: 59, want: "287082"},
		{name: "T=1111111109", unix: 1111111109, want: "081804"},
		{name: "T=1111111111", unix: 1111111111, want: "050471"},
		{name: "T=1234567890", unix: 1234567890, want: "005924"},
		{name: "T=2000000000", unix: 2000000000, want: "279037"},
	}

	eng, err := New(Config{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	for _, tc := range vectors {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			nowStr := time.Unix(tc.unix, 0).UTC().Format(time.RFC3339)
			resp := eng.VerifyTOTP(TOTPVerifyRequest{
				SecretBase32:     rfc6238SecretBase32,
				Code:             tc.want,
				Now:              nowStr,
				LastAcceptedStep: 0,
				Actor:            "admin-human",
				Source:           "cli",
			})
			if !resp.OK || !resp.Verified || resp.ErrorClass != TOTPErrNone {
				t.Fatalf("unexpected response: %+v", resp)
			}
			wantStep := tc.unix / TOTPStepSeconds
			if resp.MatchedStep != wantStep {
				t.Fatalf("MatchedStep = %d, want %d", resp.MatchedStep, wantStep)
			}
		})
	}
}

func TestVerifyTOTPSkewReplayNormalizationAndAIBlock(t *testing.T) {
	t.Parallel()

	baseTime := time.Unix(1700000100, 0).UTC()
	baseStep := baseTime.Unix() / TOTPStepSeconds
	eng, err := New(Config{Clock: func() time.Time { return baseTime }})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rawSecret, err := decodeTOTPSecret(rfc6238SecretBase32)
	if err != nil {
		t.Fatalf("decodeTOTPSecret: %v", err)
	}
	codeMinus2 := computeTOTPCode(rawSecret, baseStep-2)
	codeMinus1 := computeTOTPCode(rawSecret, baseStep-1)
	code0 := computeTOTPCode(rawSecret, baseStep)
	codePlus1 := computeTOTPCode(rawSecret, baseStep+1)
	codePlus2 := computeTOTPCode(rawSecret, baseStep+2)

	cases := []struct {
		name         string
		req          TOTPVerifyRequest
		wantVerified bool
		wantStep     int64
		wantErrClass string
	}{
		{
			name: "exact step with lowercase whitespace padded secret",
			req: TOTPVerifyRequest{
				SecretBase32: "  gezdgnbv gy3tqojq\tgezdgnbvgy3tqojq== ",
				Code:         code0,
				Actor:        "ops-user",
				Source:       "breakglass",
			},
			wantVerified: true,
			wantStep:     baseStep,
		},
		{
			name: "skew minus one accepted",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         codeMinus1,
				Actor:        "ops-user",
			},
			wantVerified: true,
			wantStep:     baseStep - 1,
		},
		{
			name: "skew plus one accepted",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         codePlus1,
				Actor:        "ops-user",
			},
			wantVerified: true,
			wantStep:     baseStep + 1,
		},
		{
			name: "skew minus two rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         codeMinus2,
				Actor:        "ops-user",
			},
			wantErrClass: TOTPErrInvalidCode,
		},
		{
			name: "skew plus two rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         codePlus2,
				Actor:        "ops-user",
			},
			wantErrClass: TOTPErrInvalidCode,
		},
		{
			name: "replay at exact last accepted step rejected",
			req: TOTPVerifyRequest{
				SecretBase32:     rfc6238SecretBase32,
				Code:             code0,
				LastAcceptedStep: baseStep,
				Actor:            "ops-user",
			},
			wantErrClass: TOTPErrReplayedCode,
		},
		{
			name: "replay below last accepted step rejected",
			req: TOTPVerifyRequest{
				SecretBase32:     rfc6238SecretBase32,
				Code:             codeMinus1,
				LastAcceptedStep: baseStep,
				Actor:            "ops-user",
			},
			wantErrClass: TOTPErrReplayedCode,
		},
		{
			name: "AI source blocked case-insensitive before secret check",
			req: TOTPVerifyRequest{
				SecretBase32: "not-base32!!!",
				Code:         "bad",
				Source:       " AI ",
				Actor:        "human",
			},
			wantErrClass: TOTPErrAIActorForbidden,
		},
		{
			name: "MCP source blocked",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Source:       "mcp",
				Actor:        "human",
			},
			wantErrClass: TOTPErrAIActorForbidden,
		},
		{
			name: "ai_orchestrator source blocked",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Source:       "AI_ORCHESTRATOR",
				Actor:        "human",
			},
			wantErrClass: TOTPErrAIActorForbidden,
		},
		{
			name: "ai prefix actor blocked",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Actor:        "AI:sentinel",
			},
			wantErrClass: TOTPErrAIActorForbidden,
		},
		{
			name: "mcp prefix actor blocked",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Actor:        "mcp:client-1",
			},
			wantErrClass: TOTPErrAIActorForbidden,
		},
		{
			name: "short secret rejected",
			req: TOTPVerifyRequest{
				SecretBase32: "JBSWY3DP",
				Code:         code0,
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "invalid base32 rejected",
			req: TOTPVerifyRequest{
				SecretBase32: "INVALID!SECRET!",
				Code:         code0,
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "secret newline rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32 + "\n",
				Code:         code0,
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "non-6-digit code rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         "12345a",
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "5-digit code rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         "12345",
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "bad timestamp rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Now:          "2026-12-20 12:00:00",
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "pre-step-1 timestamp rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Now:          "1970-01-01T00:00:10Z",
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "negative last accepted step rejected",
			req: TOTPVerifyRequest{
				SecretBase32:     rfc6238SecretBase32,
				Code:             code0,
				LastAcceptedStep: -2,
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "actor control char rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Actor:        "ops\x07bad",
			},
			wantErrClass: TOTPErrInvalidInput,
		},
		{
			name: "oversized source rejected",
			req: TOTPVerifyRequest{
				SecretBase32: rfc6238SecretBase32,
				Code:         code0,
				Source:       strings.Repeat("s", 65),
			},
			wantErrClass: TOTPErrInvalidInput,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			resp := eng.VerifyTOTP(tc.req)
			if !resp.OK {
				t.Fatalf("expected OK=true, got %+v", resp)
			}
			if resp.Verified != tc.wantVerified {
				t.Fatalf("Verified = %v, want %v (resp=%+v)", resp.Verified, tc.wantVerified, resp)
			}
			if resp.MatchedStep != tc.wantStep {
				t.Fatalf("MatchedStep = %d, want %d", resp.MatchedStep, tc.wantStep)
			}
			if resp.ErrorClass != tc.wantErrClass {
				t.Fatalf("ErrorClass = %q, want %q", resp.ErrorClass, tc.wantErrClass)
			}
		})
	}
}

func TestVerifyTOTPHTTPEndpointNoSecretEcho(t *testing.T) {
	t.Parallel()

	fixedNow := time.Unix(1700000100, 0).UTC()
	eng, err := New(Config{
		ModuleToken: "tok",
		Clock:       func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rawSecret, _ := decodeTOTPSecret(rfc6238SecretBase32)
	validCode := computeTOTPCode(rawSecret, fixedNow.Unix()/TOTPStepSeconds)

	payload, _ := json.Marshal(TOTPVerifyRequest{
		SecretBase32: rfc6238SecretBase32,
		Code:         "999999",
		Actor:        "ops",
		Source:       "cli",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/verify-totp", bytes.NewReader(payload))
	req.Header.Set("X-Synapse-Module-Token", "tok")
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, rfc6238SecretBase32) || strings.Contains(body, "999999") || strings.Contains(body, validCode) {
		t.Fatalf("HTTP response leaked secret or code: %s", body)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("missing Cache-Control: no-store")
	}

	// Smoke package-level VerifyTOTP helper.
	pkgResp := VerifyTOTP(TOTPVerifyRequest{
		SecretBase32: rfc6238SecretBase32,
		Code:         "000000",
		Now:          fixedNow.Format(time.RFC3339),
	})
	if !pkgResp.OK {
		t.Fatalf("VerifyTOTP package helper failed: %+v", pkgResp)
	}
}
