// Package stacks implements the stateless, shell-free, fail-isolated module.v1
// Docker Compose stacks validation, .env rendering, revision planning, and
// health evaluation engine (ADR-034).
//
// Production code imports only the Go standard library and internal/modulecontract.
package stacks

import (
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
	// ModuleName is the canonical module.v1 identifier for the stacks engine.
	ModuleName = "stacks"
	// ModuleVersion is the semantic version of the stateless stacks engine.
	ModuleVersion = "0.1.0"
	// MaxRequestBytes caps JSON request bodies accepted by all stacks endpoints (1 MiB).
	MaxRequestBytes = 1 << 20
	// MaxComposeBytes caps raw Compose YAML/JSON payloads (256 KiB).
	MaxComposeBytes = 256 << 10
	// MaxServicesPerStack caps the number of services allowed in a single Compose spec.
	MaxServicesPerStack = 32
	// MaxEnvVars caps the number of environment variables allowed in render-env.
	MaxEnvVars = 128
	// RedactedPlaceholder replaces secret values in scrubbed previews and logs.
	RedactedPlaceholder = "[REDACTED_SECRET]"

	// AutonomyTier2WorkspaceJail is the default tier for low-risk Compose mutations.
	AutonomyTier2WorkspaceJail = "TIER_2_WORKSPACE_JAIL"
	// AutonomyTier3Supervised is required for removals, bind mounts, host ports, or service deletions.
	AutonomyTier3Supervised = "TIER_3_SUPERVISED"
)

var (
	slugIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

	secretKeyMarkers = []string{
		"PASSWORD", "PASSWD", "SECRET", "TOKEN",
		"API_KEY", "PRIVATE_KEY", "ACCESS_KEY", "SIGNING_KEY", "WEBHOOK_KEY",
	}

	pemHeaderPattern  = regexp.MustCompile(`(?i)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	ghpTokenPattern   = regexp.MustCompile(`\b[g]hp_[A-Za-z0-9_]{12,}\b`)
	ghPatTokenPattern = regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{12,}\b`)
	skTokenPattern    = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{12,}\b`)
	akiaTokenPattern  = regexp.MustCompile(`\b[A]KIA[0-9A-Z]{16}\b`)
	xoxTokenPattern   = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	synTokenPattern   = regexp.MustCompile(`\bsyn_(?:mcp|setup|join|sess|git)_[A-Za-z0-9._~+/=-]{6,}\b`)

	highConfidenceSecretPatterns = []*regexp.Regexp{
		pemHeaderPattern,
		ghpTokenPattern,
		ghPatTokenPattern,
		skTokenPattern,
		akiaTokenPattern,
		xoxTokenPattern,
		synTokenPattern,
	}
)

// Config configures a stateless stacks Engine instance.
type Config struct {
	Version     string
	ModuleToken string
	Clock       func() time.Time
}

// Engine serves the stateless module.v1 Compose stacks endpoints.
type Engine struct {
	version string
	token   string
	clock   func() time.Time
}

// DefaultRights returns the Section 8 rights declared by modules/stacks: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless stacks Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlOrInvalidUTF8(version) {
		return nil, errors.New("stacks: invalid version string")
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

// Manifest returns the static module.v1 manifest for modules/stacks.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       ModuleName,
				Title:    "Stacks",
				Route:    "/modules/stacks",
				Category: "operations",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 stacks endpoints.
// Every response carries Cache-Control: no-store.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/validate-compose", e.handleValidateCompose)
	mux.HandleFunc("/v1/render-env", e.handleRenderEnv)
	mux.HandleFunc("/v1/plan-revision", e.handlePlanRevision)
	mux.HandleFunc("/v1/evaluate-status", e.handleEvaluateStatus)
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
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, e.Manifest())
}

func (e *Engine) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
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
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isSecretLikeEnvKey(key string) bool {
	upper := strings.ToUpper(strings.TrimSpace(key))
	for _, marker := range secretKeyMarkers {
		if strings.Contains(upper, marker) {
			return true
		}
	}
	return false
}

func containsHighConfidenceSecret(value string) bool {
	for _, re := range highConfidenceSecretPatterns {
		if re.MatchString(value) {
			return true
		}
	}
	return false
}

func scrubHighConfidenceSecrets(value string) string {
	out := value
	for _, re := range highConfidenceSecretPatterns {
		out = re.ReplaceAllString(out, RedactedPlaceholder)
	}
	return out
}
