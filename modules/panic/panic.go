// Package panicmod implements the stateless, fail-isolated module.v1
// break-glass panic engine (ADR-032).
//
// It intentionally uses package name panicmod so Go's predeclared panic
// built-in is never shadowed inside this package or by callers importing it.
package panicmod

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

const (
	// ModuleName is the canonical module.v1 identifier for the panic engine.
	ModuleName = "panic"
	// ModuleVersion is the semantic version of the stateless panic engine.
	ModuleVersion = "0.1.0"
	// MaxRequestBytes caps JSON request bodies accepted by all panic endpoints (1 MiB).
	MaxRequestBytes = 1 << 20
)

var slugIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Config configures a stateless break-glass panic Engine instance.
type Config struct {
	Version     string
	ModuleToken string
	Clock       func() time.Time
}

// Engine serves the stateless module.v1 break-glass panic endpoints.
type Engine struct {
	version string
	token   string
	clock   func() time.Time
}

// DefaultRights returns the Section 8 rights declared by modules/panic: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless panic Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlOrInvalidUTF8(version) {
		return nil, errors.New("panicmod: invalid version string")
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Engine{
		version: version,
		token:   strings.TrimSpace(cfg.ModuleToken),
		clock:   clock,
	}, nil
}

// Manifest returns the static module.v1 manifest for modules/panic.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       ModuleName,
				Title:    "Panic",
				Route:    "/modules/panic",
				Category: "security",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 panic endpoints.
// Every response carries Cache-Control: no-store.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/verify-totp", e.handleVerifyTOTP)
	mux.HandleFunc("/v1/evaluate-transition", e.handleEvaluateTransition)
	mux.HandleFunc("/v1/seal-breakglass-bundle", e.handleSealBreakGlassBundle)
	mux.HandleFunc("/v1/verify-breakglass-drill", e.handleVerifyBreakGlassDrill)
	return withNoStore(modulecontract.RequireModuleToken(e.token, mux))
}

func withNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (e *Engine) handleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, TOTPErrInvalidInput, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, e.Manifest())
}

func (e *Engine) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, TOTPErrInvalidInput, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) (string, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return "request body too large", false
		}
		return "invalid request payload", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return "invalid request payload", false
	}
	return "", true
}

func isValidSlugID(s string) bool {
	if !slugIDPattern.MatchString(s) {
		return false
	}
	return !strings.Contains(s, "..")
}

func parseStrictUTCRFC3339(raw string) (time.Time, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || hasControlOrInvalidUTF8(raw) || !strings.HasSuffix(raw, "Z") {
		return time.Time{}, errors.New("invalid UTC RFC3339 timestamp")
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, errors.New("invalid UTC RFC3339 timestamp")
	}
	return parsed.UTC(), nil
}

func resolveNowWithClock(raw string, clock func() time.Time) (time.Time, error) {
	if raw == "" {
		if clock == nil {
			return time.Now().UTC(), nil
		}
		return clock().UTC(), nil
	}
	return parseStrictUTCRFC3339(raw)
}

func hasControlOrInvalidUTF8(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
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

func decodeSHA256Hex(raw string) ([]byte, error) {
	if len(raw) != 64 || strings.TrimSpace(raw) != raw {
		return nil, errors.New("invalid sha256 hex length")
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		isDigit := c >= '0' && c <= '9'
		isLowerHex := c >= 'a' && c <= 'f'
		if !isDigit && !isLowerHex {
			return nil, errors.New("invalid lowercase sha256 hex")
		}
	}
	decoded, err := hex.DecodeString(raw)
	if err != nil || len(decoded) != sha256.Size {
		return nil, errors.New("invalid sha256 hex")
	}
	return decoded, nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, errClass, msg string) {
	resp := map[string]any{
		"ok":    false,
		"error": msg,
	}
	if errClass != "" {
		resp["error_class"] = errClass
	}
	writeJSON(w, status, resp)
}
