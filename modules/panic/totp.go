package panicmod

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 / RFC 4226 TOTP interoperability mandates HMAC-SHA1.
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// TOTPStepSeconds is the RFC 6238 time-step duration in seconds.
	TOTPStepSeconds int64 = 30
	// TOTPDigits is the number of decimal digits in accepted TOTP codes.
	TOTPDigits = 6
	// MinTOTPSecretBytes enforces a minimum 80-bit decoded TOTP seed size.
	MinTOTPSecretBytes = 10
	// MaxTOTPSecretBytes caps decoded TOTP seed size.
	MaxTOTPSecretBytes = 128

	maxActorBytes  = 128
	maxSourceBytes = 64

	// Fixed error_class values returned by POST /v1/verify-totp.
	TOTPErrNone             = ""
	TOTPErrInvalidInput     = "invalid_input"
	TOTPErrAIActorForbidden = "ai_actor_forbidden"
	TOTPErrInvalidCode      = "invalid_code"
	TOTPErrReplayedCode     = "replayed_code"
)

var base32NoPadding = base32.StdEncoding.WithPadding(base32.NoPadding)

// TOTPVerifyRequest is the JSON body accepted by POST /v1/verify-totp.
type TOTPVerifyRequest struct {
	SecretBase32     string `json:"secret_base32"`
	Code             string `json:"code"`
	Now              string `json:"now,omitempty"`
	LastAcceptedStep int64  `json:"last_accepted_step,omitempty"`
	Actor            string `json:"actor,omitempty"`
	Source           string `json:"source,omitempty"`
}

// TOTPVerifyResponse is returned by POST /v1/verify-totp without echoing secrets or codes.
type TOTPVerifyResponse struct {
	OK          bool   `json:"ok"`
	Verified    bool   `json:"verified"`
	MatchedStep int64  `json:"matched_step"`
	CheckedAt   string `json:"checked_at"`
	ErrorClass  string `json:"error_class"`
}

func (e *Engine) handleVerifyTOTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, TOTPErrInvalidInput, "method not allowed")
		return
	}
	var req TOTPVerifyRequest
	if msg, ok := decodeStrictJSON(w, r, MaxRequestBytes, &req); !ok {
		writeError(w, http.StatusBadRequest, TOTPErrInvalidInput, msg)
		return
	}
	writeJSON(w, http.StatusOK, e.VerifyTOTP(req))
}

// VerifyTOTP validates a human RFC 6238 TOTP code using the current UTC wall clock.
func VerifyTOTP(req TOTPVerifyRequest) TOTPVerifyResponse {
	return verifyTOTPWithClock(req, nil)
}

// VerifyTOTP validates a human RFC 6238 TOTP code using the engine clock.
func (e *Engine) VerifyTOTP(req TOTPVerifyRequest) TOTPVerifyResponse {
	return verifyTOTPWithClock(req, e.clock)
}

func verifyTOTPWithClock(req TOTPVerifyRequest, clock func() time.Time) TOTPVerifyResponse {
	if len(req.Actor) > maxActorBytes || hasControlOrInvalidUTF8(req.Actor) {
		return totpError(time.Time{}, TOTPErrInvalidInput)
	}
	if len(req.Source) > maxSourceBytes || hasControlOrInvalidUTF8(req.Source) {
		return totpError(time.Time{}, TOTPErrInvalidInput)
	}

	nowUTC, err := resolveNowWithClock(req.Now, clock)
	if err != nil || nowUTC.Unix() < TOTPStepSeconds || req.LastAcceptedStep < -1 {
		return totpError(nowUTC, TOTPErrInvalidInput)
	}

	// Deterministic R3 AI/MCP block executes before secret or code checks.
	if isAIOrMCPActor(req.Actor, req.Source) {
		return totpError(nowUTC, TOTPErrAIActorForbidden)
	}

	secretBytes, err := decodeTOTPSecret(req.SecretBase32)
	if err != nil {
		return totpError(nowUTC, TOTPErrInvalidInput)
	}
	defer clear(secretBytes)

	if !isSixASCIIDigits(req.Code) {
		return totpError(nowUTC, TOTPErrInvalidInput)
	}

	baseStep := nowUTC.Unix() / TOTPStepSeconds
	// Evaluate current step first, then -1 and +1 without early exit.
	candidates := [3]int64{baseStep, baseStep - 1, baseStep + 1}
	codeBytes := []byte(req.Code)

	anyMatch := false
	freshMatch := false
	var matchedStep int64
	for _, step := range candidates {
		cand := computeTOTPCode(secretBytes, step)
		if subtle.ConstantTimeCompare([]byte(cand), codeBytes) == 1 {
			anyMatch = true
			if step > req.LastAcceptedStep && !freshMatch {
				freshMatch = true
				matchedStep = step
			}
		}
	}

	checkedAt := nowUTC.UTC().Format(time.RFC3339Nano)
	if !anyMatch {
		return TOTPVerifyResponse{
			OK:         true,
			Verified:   false,
			CheckedAt:  checkedAt,
			ErrorClass: TOTPErrInvalidCode,
		}
	}
	if !freshMatch {
		return TOTPVerifyResponse{
			OK:         true,
			Verified:   false,
			CheckedAt:  checkedAt,
			ErrorClass: TOTPErrReplayedCode,
		}
	}
	return TOTPVerifyResponse{
		OK:          true,
		Verified:    true,
		MatchedStep: matchedStep,
		CheckedAt:   checkedAt,
		ErrorClass:  TOTPErrNone,
	}
}

func isAIOrMCPActor(actor, source string) bool {
	src := strings.ToLower(strings.TrimSpace(source))
	switch src {
	case "ai", "mcp", "ai_orchestrator":
		return true
	}
	act := strings.ToLower(strings.TrimSpace(actor))
	return strings.HasPrefix(act, "ai:") || strings.HasPrefix(act, "mcp:")
}

func decodeTOTPSecret(raw string) ([]byte, error) {
	if raw == "" || !utf8.ValidString(raw) {
		return nil, errors.New("empty or invalid utf8 totp secret")
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		if r == ' ' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f {
			return nil, errors.New("control character in totp secret")
		}
		b.WriteRune(r)
	}
	normalized := strings.TrimRight(strings.ToUpper(b.String()), "=")
	if normalized == "" {
		return nil, errors.New("empty normalized totp secret")
	}
	decoded, err := base32NoPadding.DecodeString(normalized)
	if err != nil {
		return nil, errors.New("invalid base32 totp secret")
	}
	if len(decoded) < MinTOTPSecretBytes || len(decoded) > MaxTOTPSecretBytes {
		clear(decoded)
		return nil, errors.New("totp secret length out of bounds")
	}
	return decoded, nil
}

func isSixASCIIDigits(code string) bool {
	if len(code) != TOTPDigits {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func computeTOTPCode(secret []byte, step int64) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step)) //nolint:gosec // callers validate step >= 0.
	mac := hmac.New(sha1.New, secret)                //nolint:gosec // RFC 6238 HMAC-SHA1.
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	defer clear(sum)

	offset := sum[len(sum)-1] & 0x0f
	truncated := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])
	return fmt.Sprintf("%06d", truncated%1_000_000)
}

func totpError(checked time.Time, errClass string) TOTPVerifyResponse {
	checkedAt := ""
	if !checked.IsZero() {
		checkedAt = checked.UTC().Format(time.RFC3339Nano)
	}
	return TOTPVerifyResponse{
		OK:         true,
		Verified:   false,
		CheckedAt:  checkedAt,
		ErrorClass: errClass,
	}
}
