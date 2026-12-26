// Package archive implements the stateless, shell-free, zero-network module.v1
// telemetry rollup compaction, signed audit-chain snapshot sealing/verification,
// and clean-room compliance reporting engine (ADR-039).
//
// Production code imports only the Go standard library and
// internal/modulecontract.
package archive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

const (
	// ModuleName is the canonical module.v1 identifier for the archive engine.
	ModuleName = "archive"
	// ModuleVersion is the semantic version of the stateless archive engine.
	ModuleVersion = "0.1.0"
	// DefaultTenantID is used when tenant_id is omitted from requests.
	DefaultTenantID = "default"
	// DefaultNodeID is used when node_id is omitted from rollup requests.
	DefaultNodeID = "local-node"

	// MaxRequestBytes caps JSON request bodies accepted by all archive endpoints (1 MiB).
	MaxRequestBytes = 1 << 20
	// MaxRollupSamples caps sample count per rollup compaction request.
	MaxRollupSamples = 5000
	// MaxSnapshotEntries caps audit entry count per snapshot seal/verify request.
	MaxSnapshotEntries = 5000
	// MaxKnownSecrets caps caller-supplied secret hints accepted for redaction.
	MaxKnownSecrets = 128
	// MaxBackupDrills caps backup drill records per compliance report.
	MaxBackupDrills = 200
	// MaxPanicDrills caps panic drill records per compliance report.
	MaxPanicDrills = 200
	// MaxSLARollups caps SLA rollup records per compliance report.
	MaxSLARollups = 500
	// MaxPeriodLabelRunes caps compliance report period_label length.
	MaxPeriodLabelRunes = 64
	// MaxNotesRunes caps compliance report notes length.
	MaxNotesRunes = 1000
	// MaxMarkdownBytes caps rendered compliance report Markdown size (64 KiB).
	MaxMarkdownBytes = 65536
	// MinSigningKeyBytes enforces a minimum 256-bit HMAC signing key length.
	MinSigningKeyBytes = 32
	// MaxSigningKeyBytes caps HMAC signing key length.
	MaxSigningKeyBytes = 4096

	// SchemaVersionRollup identifies canonical rollup payloads.
	SchemaVersionRollup = "synapse.archive.rollup.v1"
	// SchemaVersionAuditSnapshot identifies canonical sealed audit snapshots.
	SchemaVersionAuditSnapshot = "synapse.archive.audit-snapshot.v1"
	// SchemaVersionComplianceReport identifies canonical compliance reports.
	SchemaVersionComplianceReport = "synapse.archive.compliance-report.v1"
	// GenesisHash anchors sequence 1 in the SHA-256 audit chain.
	GenesisHash = "GENESIS"
)

// Closed error_class values returned by archive domain validation and verification.
const (
	ErrClassInvalidSlug        = "invalid_slug"
	ErrClassInvalidMetric      = "invalid_metric"
	ErrClassInvalidWindow      = "invalid_window"
	ErrClassInvalidBounds      = "invalid_bounds"
	ErrClassInvalidSample      = "invalid_sample"
	ErrClassInvalidKey         = "invalid_key"
	ErrClassInvalidTimestamp   = "invalid_timestamp"
	ErrClassInvalidDigest      = "invalid_digest"
	ErrClassInvalidEntry       = "invalid_entry"
	ErrClassUnredactedSecret   = "unredacted_secret"
	ErrClassCleanRoomViolation = "clean_room_violation"
	ErrClassChainBroken        = "chain_broken"
	ErrClassMetadataMismatch   = "metadata_mismatch"
	ErrClassSignatureMismatch  = "signature_mismatch"
	ErrClassDigestMismatch     = "digest_mismatch"
	ErrClassInvalidLabel       = "invalid_label"
	ErrClassInvalidDrill       = "invalid_drill"
	ErrClassInvalidRollup      = "invalid_rollup"
	ErrClassReportTooLarge     = "report_too_large"
)

var slugIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Config configures a stateless archive Engine instance.
type Config struct {
	Version     string
	ModuleToken string
	Clock       func() time.Time
}

// Engine serves the stateless module.v1 archive endpoints.
type Engine struct {
	version string
	token   string
	clock   func() time.Time
}

// DefaultRights returns the Section 8 rights declared by modules/archive: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless archive Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlOrInvalidUTF8(version) {
		return nil, errors.New("archive: invalid version string")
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

// Manifest returns the static module.v1 manifest for modules/archive.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       "archive",
				Title:    "Archive",
				Route:    "/modules/archive",
				Category: "compliance",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 archive endpoints.
// Every response (including 401, 404, 405, and 413) carries Cache-Control: no-store.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/compact-rollup", e.handleCompactRollup)
	mux.HandleFunc("/v1/seal-audit-snapshot", e.handleSealAuditSnapshot)
	mux.HandleFunc("/v1/verify-audit-snapshot", e.handleVerifyAuditSnapshot)
	mux.HandleFunc("/v1/render-compliance-report", e.handleRenderComplianceReport)
	mux.HandleFunc("/", handleNotFound)
	return withNoStore(modulecontract.RequireModuleToken(e.token, mux))
}

func withNoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func handleNotFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not found")
}

func requireMethod(w http.ResponseWriter, r *http.Request, method string) bool {
	if r.Method == method {
		return true
	}
	w.Header().Set("Allow", method)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func (e *Engine) handleManifest(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, e.Manifest())
}

func (e *Engine) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if !requireMethod(w, r, http.MethodGet) {
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) (int, string, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, "request body too large", false
		}
		return http.StatusBadRequest, "invalid request payload", false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if err != nil && errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, "request body too large", false
		}
		return http.StatusBadRequest, "invalid request payload", false
	}
	return 0, "", true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"error":"internal serialization error"}` + "\n"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(append(encoded, '\n'))
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}

func writeErrorClass(w http.ResponseWriter, status int, errClass, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":          false,
		"error":       msg,
		"error_class": errClass,
	})
}

func isValidSlugID(s string) bool {
	if !slugIDPattern.MatchString(s) {
		return false
	}
	return !strings.Contains(s, "..")
}

func validateCleanSlug(id string, normalizedSecrets []string) (string, bool) {
	if !isValidSlugID(id) {
		return ErrClassInvalidSlug, false
	}
	if cls, violated := detectSecretOrCleanRoomViolation(id, normalizedSecrets); violated {
		return cls, false
	}
	return "", true
}

func parseUTCTimestamp(raw string) (time.Time, error) {
	if hasControlOrInvalidUTF8(raw) {
		return time.Time{}, errors.New("invalid timestamp")
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, errors.New("empty timestamp")
	}
	t, err := time.Parse(time.RFC3339Nano, trimmed)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func canonicalSHA256(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func hasControlOrInvalidUTF8(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.Is(unicode.Cf, r) {
			return true
		}
	}
	return false
}
