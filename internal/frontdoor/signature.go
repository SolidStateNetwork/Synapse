package frontdoor

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"golang.org/x/crypto/hkdf"
)

const (
	// HeaderFDUser carries the authenticated Go Core username forwarded to Next.js.
	HeaderFDUser = "X-Synapse-FD-User"
	// HeaderFDRole carries the authenticated Go Core RBAC role (admin or operator).
	HeaderFDRole = "X-Synapse-FD-Role"
	// HeaderFDTs carries the Unix timestamp (seconds) when Front-Door signed the request.
	HeaderFDTs = "X-Synapse-FD-Ts"
	// HeaderFDSig carries the hex-encoded HMAC-SHA256 signature over User|Role|Ts|Method|Path.
	HeaderFDSig = "X-Synapse-FD-Sig"

	// InternalTokenFilename is the shared 0600 internal token file inside SYNAPSE_DATA_DIR.
	InternalTokenFilename = ".synapse-internal.token"
	// MinInternalTokenLength matches the 32-character minimum enforced in P1c.
	MinInternalTokenLength = 32
	// SignatureWindow bounds clock skew and replay tolerance on Front-Door headers.
	SignatureWindow = 60 * time.Second

	hkdfSalt = "synapse-frontdoor-hkdf-v1"
	hkdfInfo = "synapse-frontdoor-hmac-sha256"
)

var (
	// ErrInternalTokenMissing indicates .synapse-internal.token does not exist in DataDir.
	ErrInternalTokenMissing = errors.New("frontdoor: .synapse-internal.token is missing in data directory")
	// ErrInternalTokenInvalid indicates .synapse-internal.token is shorter than 32 characters.
	ErrInternalTokenInvalid = errors.New("frontdoor: .synapse-internal.token must be at least 32 characters")
	// ErrInvalidSignature indicates missing, malformed, expired, or forged X-Synapse-FD-* headers.
	ErrInvalidSignature = errors.New("frontdoor: invalid or expired front-door signature")
)

// LoadInternalTokenKey reads <dataDir>/.synapse-internal.token strictly read-only
// (never modifying or chmodding the file) and derives the 32-byte HKDF-SHA256 signing key.
func LoadInternalTokenKey(dataDir string) ([]byte, error) {
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return nil, errors.New("frontdoor: data directory is required to load .synapse-internal.token")
	}
	tokenPath := filepath.Join(cleanDir, InternalTokenFilename)
	rawBytes, err := os.ReadFile(tokenPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w (%s): start core-web/core-gateway first or provision 0600 %s before enabling --legacy-web-url", ErrInternalTokenMissing, tokenPath, InternalTokenFilename)
		}
		return nil, fmt.Errorf("frontdoor: read %s: %w", tokenPath, err)
	}
	return DeriveSigningKey(string(rawBytes))
}

// DeriveSigningKey derives a 32-byte Front-Door HMAC key via HKDF-SHA256 from the internal token.
func DeriveSigningKey(rawInternalToken string) ([]byte, error) {
	trimmed := strings.TrimSpace(rawInternalToken)
	if len(trimmed) < MinInternalTokenLength {
		return nil, fmt.Errorf("%w (got %d characters)", ErrInternalTokenInvalid, len(trimmed))
	}
	reader := hkdf.New(sha256.New, []byte(trimmed), []byte(hkdfSalt), []byte(hkdfInfo))
	key := make([]byte, sha256.Size)
	if _, err := io.ReadFull(reader, key); err != nil {
		return nil, fmt.Errorf("frontdoor: derive HKDF key: %w", err)
	}
	return key, nil
}

// SignRequest computes hex(HMAC-SHA256(key, "User|Role|Ts|Method|Path")).
func SignRequest(key []byte, user, role, ts, method, reqPath string) string {
	canonical := strings.Join([]string{
		user,
		role,
		ts,
		strings.ToUpper(strings.TrimSpace(method)),
		reqPath,
	}, "|")
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyRequestHeaders validates X-Synapse-FD-{User,Role,Ts,Sig} in constant time within ±60s.
func VerifyRequestHeaders(key []byte, h http.Header, method, reqPath string, now time.Time) (string, string, error) {
	if len(key) != sha256.Size {
		return "", "", ErrInvalidSignature
	}
	user := strings.TrimSpace(h.Get(HeaderFDUser))
	role := strings.TrimSpace(h.Get(HeaderFDRole))
	tsRaw := strings.TrimSpace(h.Get(HeaderFDTs))
	sigHex := strings.TrimSpace(h.Get(HeaderFDSig))

	if user == "" || strings.Contains(user, "|") {
		return "", "", ErrInvalidSignature
	}
	if role != auth.RoleAdmin && role != auth.RoleOperator {
		return "", "", ErrInvalidSignature
	}
	tsSec, err := strconv.ParseInt(tsRaw, 10, 64)
	if err != nil {
		return "", "", ErrInvalidSignature
	}
	skew := now.Unix() - tsSec
	if skew < 0 {
		skew = -skew
	}
	if time.Duration(skew)*time.Second > SignatureWindow {
		return "", "", ErrInvalidSignature
	}

	candBytes, err := hex.DecodeString(sigHex)
	if err != nil || len(candBytes) != sha256.Size {
		return "", "", ErrInvalidSignature
	}
	expectedHex := SignRequest(key, user, role, tsRaw, method, reqPath)
	expectedBytes, _ := hex.DecodeString(expectedHex)
	if !hmac.Equal(expectedBytes, candBytes) {
		return "", "", ErrInvalidSignature
	}
	return user, role, nil
}

// StripClientFrontDoorHeaders removes every incoming X-Synapse-FD-* header regardless of casing.
func StripClientFrontDoorHeaders(h http.Header) {
	if h == nil {
		return
	}
	for k := range h {
		if strings.HasPrefix(strings.ToLower(k), "x-synapse-fd-") {
			delete(h, k)
		}
	}
}

// StripEnrollmentCallerHeaders removes sensitive caller credentials, session cookies, CSRF tokens,
// Front-Door signature headers, and internal/module tokens before forwarding to the enrollment listener.
func StripEnrollmentCallerHeaders(h http.Header) {
	if h == nil {
		return
	}
	for k := range h {
		lk := strings.ToLower(k)
		switch {
		case lk == "authorization",
			lk == "proxy-authorization",
			lk == "cookie",
			lk == "x-csrf-token",
			lk == "x-synapse-internal-token",
			lk == "x-synapse-metrics-token",
			lk == "x-synapse-module-token",
			strings.HasPrefix(lk, "x-synapse-fd-"):
			delete(h, k)
		}
	}
}

// StripSessionCookie removes __Host-synapse_session from r's Cookie header while preserving unrelated cookies.
func StripSessionCookie(r *http.Request) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name == auth.SessionCookieName {
			continue
		}
		r.AddCookie(c)
	}
}
