// Package deploy implements the stateless, shell-free, fail-isolated module.v1
// canary rollout planning, SSRF-guarded canary probing, signed topology bundle
// drift verification, and deterministic rollback evaluation engine (ADR-035).
//
// Production code imports only the Go standard library,
// internal/modulecontract, and internal/probeguard.
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/probeguard"
)

const (
	// ModuleName is the canonical module.v1 identifier for the deploy engine.
	ModuleName = "deploy"
	// ModuleVersion is the semantic version of the stateless deploy engine.
	ModuleVersion = "0.1.0"
	// MaxRequestBytes caps JSON request bodies accepted by all deploy endpoints (1 MiB).
	MaxRequestBytes = 1 << 20
	// MaxProbeBodyBytes caps HTTP response bytes inspected during canary probes (64 KiB).
	MaxProbeBodyBytes = 64 << 10
	// MaxPipelineNodes caps target nodes allowed in a single rollout plan.
	MaxPipelineNodes = 32
	// MaxTopologyServices caps services, cartridges, or routes in a topology bundle.
	MaxTopologyServices = 128
	// RedactedPlaceholder replaces secret values in sanitized diagnostics.
	RedactedPlaceholder = "[REDACTED_SECRET]"

	// AutonomyTier2WorkspaceJail applies to single-node dev/staging canary or rolling rollouts.
	AutonomyTier2WorkspaceJail = "TIER_2_WORKSPACE_JAIL"
	// AutonomyTier3Supervised applies to prod, multi-node, or all_at_once rollouts.
	AutonomyTier3Supervised = "TIER_3_SUPERVISED"

	maxArtifactRefLen = 512
)

var (
	slugIDPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	shellMetaChars   = ";&|`$<>\\"

	secretKeyMarkers = []string{
		"PASSWORD", "PASSWD", "SECRET", "TOKEN",
		"API_KEY", "PRIVATE_KEY", "ACCESS_KEY", "SIGNING_KEY", "WEBHOOK_KEY", "CREDENTIAL",
	}

	pemHeaderPattern  = regexp.MustCompile(`(?i)-----[B]EGIN (?:[A-Z0-9]+ )*PRIVATE [K]EY-----`)
	ghpTokenPattern   = regexp.MustCompile(`\b[g]hp_[A-Za-z0-9_]{12,}\b`)
	ghPatTokenPattern = regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{12,}\b`)
	skTokenPattern    = regexp.MustCompile(`\b[s]k-(?:proj-|ant-|live-|test-)?[A-Za-z0-9_-]{12,}\b`)
	akiaTokenPattern  = regexp.MustCompile(`\b[A]KIA[0-9A-Z]{16}\b`)
	xoxTokenPattern   = regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9-]{10,}\b`)
	synTokenPattern   = regexp.MustCompile(`\bsyn_(?:mcp|setup|join|sess|git|whk)_[A-Za-z0-9._~+/=-]{6,}\b`)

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

// LookupFunc resolves a hostname to IP addresses for SSRF-guarded probing.
type LookupFunc = func(ctx context.Context, host string) ([]net.IP, error)

// Config configures a stateless deploy Engine instance.
type Config struct {
	Version     string
	ModuleToken string
	Clock       func() time.Time
	Lookup      LookupFunc
}

// Engine serves the stateless module.v1 deploy endpoints.
type Engine struct {
	version string
	token   string
	clock   func() time.Time
	lookup  LookupFunc
}

// ValidationIssue describes a single validation error or warning.
type ValidationIssue struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
}

// ReleaseBaseline describes a pinned previous release used for rollback safety.
type ReleaseBaseline struct {
	ReleaseID      string `json:"release_id"`
	ArtifactRef    string `json:"artifact_ref"`
	ArtifactSHA256 string `json:"artifact_sha256"`
}

// DefaultRights returns the Section 8 rights declared by modules/deploy: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless deploy Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlOrInvalidUTF8(version) {
		return nil, errors.New("deploy: invalid version string")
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
		clock:   clock,
		lookup:  lookup,
	}, nil
}

// Manifest returns the static module.v1 manifest for modules/deploy.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       ModuleName,
				Title:    "Deploy",
				Route:    "/modules/deploy",
				Category: "operations",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 deploy endpoints.
// Every response carries Cache-Control: no-store.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/plan-rollout", e.handlePlanRollout)
	mux.HandleFunc("/v1/probe-canary", e.handleProbeCanary)
	mux.HandleFunc("/v1/verify-topology-drift", e.handleVerifyTopologyDrift)
	mux.HandleFunc("/v1/evaluate-rollback", e.handleEvaluateRollback)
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

func isSecretLikeKey(key string) bool {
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

func validateArtifactRef(raw string) (string, string) {
	if hasControlOrInvalidUTF8(raw) {
		return "", "invalid_artifact_ref"
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > maxArtifactRefLen {
		return "", "invalid_artifact_ref"
	}
	if strings.ContainsAny(trimmed, " \t") || strings.ContainsAny(trimmed, shellMetaChars) {
		return "", "invalid_artifact_ref"
	}
	if containsHighConfidenceSecret(trimmed) {
		return "", "invalid_artifact_ref"
	}

	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil || !u.IsAbs() || u.Opaque != "" || u.User != nil || u.Hostname() == "" {
			return "", "invalid_artifact_ref"
		}
		if strings.Contains(u.Host, "@") || strings.Contains(trimmed, "@") {
			return "", "invalid_artifact_ref"
		}
		if u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "oci" {
			return "", "invalid_artifact_ref"
		}
	} else if idx := strings.IndexByte(trimmed, '@'); idx >= 0 {
		if idx == 0 || !strings.HasPrefix(trimmed[idx:], "@sha256:") || strings.Contains(trimmed[idx+1:], "@") {
			return "", "invalid_artifact_ref"
		}
		digest := trimmed[idx+len("@sha256:"):]
		if !sha256HexPattern.MatchString(digest) {
			return "", "invalid_artifact_ref"
		}
	}

	noDigest := trimmed
	if idx := strings.IndexByte(noDigest, '@'); idx >= 0 {
		noDigest = noDigest[:idx]
	}
	lastSeg := noDigest
	if slash := strings.LastIndexByte(noDigest, '/'); slash >= 0 {
		lastSeg = noDigest[slash+1:]
	}
	if strings.EqualFold(noDigest, "latest") {
		return "", "floating_latest_tag"
	}
	if colon := strings.LastIndexByte(lastSeg, ':'); colon >= 0 && strings.EqualFold(lastSeg[colon+1:], "latest") {
		return "", "floating_latest_tag"
	}
	return trimmed, ""
}
