// Package security implements the stateless, shell-free, fail-isolated module.v1
// host security posture, FIM drift evaluation, intrusion burst analysis,
// anti-lockout-guarded blocklist planning, and SSRF-guarded CrowdSec LAPI
// status inspection engine (ADR-037).
//
// Production code imports only the Go standard library,
// internal/modulecontract, and internal/probeguard.
package security

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	// ModuleName is the canonical module.v1 identifier for the security engine.
	ModuleName = "security"
	// ModuleVersion is the semantic version of the stateless security engine.
	ModuleVersion = "0.1.0"
	// DefaultNodeID is used when node_id is omitted from evaluator requests.
	DefaultNodeID = "local-node"

	// MaxRequestBytes caps JSON request bodies accepted by all security endpoints (1 MiB).
	MaxRequestBytes = 1 << 20
	// MaxLAPIBodyBytes caps HTTP response bodies read from CrowdSec LAPI (1 MiB).
	MaxLAPIBodyBytes = 1 << 20
	// MaxFIMEntries caps baseline and observed entry counts per FIM evaluation.
	MaxFIMEntries = 500
	// MaxIntrusionEvents caps events evaluated in a single intrusion request.
	MaxIntrusionEvents = 500
	// MaxKnownSecrets caps caller-supplied secrets accepted for redaction.
	MaxKnownSecrets = 64
	// MinRedactionSecretLen prevents redacting overly short coincidental substrings.
	MinRedactionSecretLen = 6
	// MaxProtectedCIDRs caps caller-supplied protected CIDRs in blocklist planning.
	MaxProtectedCIDRs = 64

	// AutonomyTier3Supervised gates all state-changing blocklist operations.
	AutonomyTier3Supervised = "TIER_3_SUPERVISED"
	// RedactedPlaceholder replaces detected or caller-known secrets in text outputs.
	RedactedPlaceholder = "[REDACTED_SECRET]"
)

var (
	slugIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	pemBlockPattern   = regexp.MustCompile("(?s)-----BEGIN [A-Z0-9 ]*PRIVATE " + "KEY-----.*?-----END [A-Z0-9 ]*PRIVATE " + "KEY-----")
	pemLinePattern    = regexp.MustCompile("(?s)-----BEGIN [A-Z0-9 ]*PRIVATE " + "KEY-----.*$")
	authHeaderPattern = regexp.MustCompile(`(?i)\b(Bearer|Basic|Token|Digest|ApiKey)\s+([^\s"';,]+)`)
	synTokenPattern   = regexp.MustCompile(`\bsyn_[A-Za-z0-9_-]{8,}\b`)
	ghTokenPattern    = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,})\b`)
	glPatPattern      = regexp.MustCompile(`\bglpat-[A-Za-z0-9_-]{12,}\b`)
	xoxPattern        = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	skTokenPattern    = regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{12,}\b`)
	akiaPattern       = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	aizaPattern       = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}\b`)
	urlCredsPattern   = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]*:)([^/\s]+)(@)`)
	kvSecretPattern   = regexp.MustCompile(`(?i)(^|[\s;,&({"'])(password|passwd|passphrase|secret|client[_-]secret|token|access[_-]token|refresh[_-]token|api[_-]?key|x[_-]api[_-]key)("?\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s"';,&)}]+)`)
)

// LookupFunc resolves a hostname to IP addresses for SSRF-guarded LAPI inspection.
type LookupFunc = func(ctx context.Context, host string) ([]net.IP, error)

// Config configures a stateless security Engine instance.
type Config struct {
	Version     string
	ModuleToken string
	Lookup      LookupFunc
	Clock       func() time.Time
}

// Engine serves the stateless module.v1 security endpoints.
type Engine struct {
	version string
	token   string
	lookup  LookupFunc
	clock   func() time.Time
}

// DefaultRights returns the Section 8 rights declared by modules/security: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless security Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlOrInvalidUTF8(version) {
		return nil, errors.New("security: invalid version string")
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	lookup := cfg.Lookup
	if lookup == nil {
		lookup = probeguard.DefaultLookup
	}
	return &Engine{
		version: version,
		token:   strings.TrimSpace(cfg.ModuleToken),
		lookup:  lookup,
		clock:   clock,
	}, nil
}

// Manifest returns the static module.v1 manifest for modules/security.
// UI entry ID "secops" avoids colliding with the embedded "security" (2FA/TOTP) tab.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       "secops",
				Title:    "SecOps",
				Route:    "/modules/security",
				Category: "security",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 security endpoints.
// Every response (including 401, 404, 405, and 413) carries Cache-Control: no-store.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/lapi-status", e.handleLAPIStatus)
	mux.HandleFunc("/v1/evaluate-fim", e.handleEvaluateFIM)
	mux.HandleFunc("/v1/evaluate-intrusion", e.handleEvaluateIntrusion)
	mux.HandleFunc("/v1/plan-blocklist", e.handlePlanBlocklist)
	mux.HandleFunc("/v1/evaluate-score", e.handleEvaluateScore)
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
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}

func isValidSlugID(s string) bool {
	if !slugIDPattern.MatchString(s) {
		return false
	}
	return !strings.Contains(s, "..")
}

func hasControlOrInvalidUTF8(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
	}
	return false
}

func hasControlOrInvalidUTF8Bytes(b []byte) bool {
	if !utf8.Valid(b) {
		return true
	}
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return true
		}
		b = b[size:]
	}
	return false
}

func parseRFC3339Timestamp(raw string) (time.Time, error) {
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

func canonicalSHA256(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func sortUniqueStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	return string([]rune(s)[:maxRunes])
}

func normalizeKnownSecrets(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		trimmed := strings.TrimSpace(s)
		if utf8.RuneCountInString(trimmed) < MinRedactionSecretLen || trimmed == RedactedPlaceholder {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func scrubSecurityText(raw string, knownSecrets []string) string {
	return scrubSecurityTextNormalized(raw, normalizeKnownSecrets(knownSecrets))
}

func scrubSecurityTextNormalized(raw string, normalizedSecrets []string) string {
	cleaned := strings.ToValidUTF8(raw, "")
	cleaned = pemBlockPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = stripControlChars(cleaned)
	// Run structural regex redactors before known-secret replacement so generic
	// words (for example "password" or "Bearer") cannot break pattern matching.
	cleaned = pemLinePattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = authHeaderPattern.ReplaceAllString(cleaned, "${1} "+RedactedPlaceholder)
	cleaned = synTokenPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = ghTokenPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = glPatPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = xoxPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = skTokenPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = akiaPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = aizaPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = urlCredsPattern.ReplaceAllString(cleaned, "${1}"+RedactedPlaceholder+"${3}")
	cleaned = kvSecretPattern.ReplaceAllString(cleaned, "${1}${2}${3}"+RedactedPlaceholder)
	for _, secret := range normalizedSecrets {
		if strings.Contains(cleaned, secret) {
			cleaned = strings.ReplaceAll(cleaned, secret, RedactedPlaceholder)
		}
	}
	return cleaned
}

func stripControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\t' || r == '\n' || r == '\r' {
			b.WriteRune(' ')
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
