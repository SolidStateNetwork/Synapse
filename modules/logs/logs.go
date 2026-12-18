// Package logs implements the stateless, strictly read-only module.v1 live log
// query, two-layer secret-scrubbing, and error-burst detection engine (ADR-029).
package logs

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

const (
	// ModuleName is the canonical module.v1 identifier for the logs module.
	ModuleName = "logs"
	// ModuleVersion is the semantic version of the stateless logs module engine.
	ModuleVersion = "0.1.0"

	// DefaultMaxLines is the hard per-query line ceiling enforced by ADR-029.
	DefaultMaxLines = 500
	// DefaultQueryLimit is the default line limit when omitted by callers.
	DefaultQueryLimit = 100
	// DefaultMaxBytes is the hard per-query JSON response byte ceiling (512 KiB).
	DefaultMaxBytes = 512 << 10

	maxRequestBody = 1 << 20
)

// Fixed error_class values returned on validation or source failures.
const (
	ErrClassNone           = ""
	ErrClassInvalidRequest = "invalid_request"
	ErrClassInvalidSource  = "invalid_source"
	ErrClassInvalidTarget  = "invalid_target"
	ErrClassNotFound       = "not_found"
	ErrClassUnavailable    = "unavailable"
	ErrClassTimeout        = "timeout"
	ErrClassReadError      = "read_error"
)

// Config configures a stateless, read-only logs Engine instance.
type Config struct {
	Version       string
	ModuleToken   string
	Clock         func() time.Time
	Sources       map[SourceKind]LogSource
	WorkspaceRoot string
	MaxLines      int
	MaxBytes      int
}

// Engine serves the stateless module.v1 logs endpoints.
type Engine struct {
	version  string
	token    string
	clock    func() time.Time
	sources  map[SourceKind]LogSource
	maxLines int
	maxBytes int
}

// DefaultRights returns the Section 8 rights declared by modules/logs: none ([]).
func DefaultRights() []string {
	return []string{}
}

// New validates cfg and constructs a stateless logs Engine.
func New(cfg Config) (*Engine, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = ModuleVersion
	}
	if hasControlChars(version) {
		return nil, errors.New("logs: invalid version string")
	}
	if cfg.MaxLines < 0 {
		return nil, errors.New("logs: MaxLines must not be negative")
	}
	if cfg.MaxBytes < 0 {
		return nil, errors.New("logs: MaxBytes must not be negative")
	}

	maxLines := cfg.MaxLines
	if maxLines == 0 || maxLines > DefaultMaxLines {
		maxLines = DefaultMaxLines
	}
	maxBytes := cfg.MaxBytes
	if maxBytes == 0 || maxBytes > DefaultMaxBytes {
		maxBytes = DefaultMaxBytes
	}

	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}

	sources := make(map[SourceKind]LogSource, 3)
	if cfg.Sources != nil {
		for k, src := range cfg.Sources {
			if src != nil {
				sources[k] = src
			}
		}
	} else {
		sources[SourceJournald] = NewExecJournaldSource(nil)
		sources[SourceDocker] = NewExecDockerSource(nil)
		if root := strings.TrimSpace(cfg.WorkspaceRoot); root != "" {
			sources[SourceWorkspace] = NewWorkspaceFileSource(root)
		}
	}

	return &Engine{
		version:  version,
		token:    strings.TrimSpace(cfg.ModuleToken),
		clock:    clock,
		sources:  sources,
		maxLines: maxLines,
		maxBytes: maxBytes,
	}, nil
}

// Manifest returns the static module.v1 manifest for modules/logs.
func (e *Engine) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       ModuleName,
				Title:    "Logs",
				Route:    "/modules/logs",
				Category: "operations",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving all module.v1 logs endpoints.
func (e *Engine) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", e.handleManifest)
	mux.HandleFunc("/healthz", e.handleHealthz)
	mux.HandleFunc("/v1/query", e.handleQuery)
	mux.HandleFunc("/v1/detect-burst", e.handleDetectBurst)
	return modulecontract.RequireModuleToken(e.token, mux)
}

func (e *Engine) handleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, ErrClassInvalidRequest, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, e.Manifest())
}

func (e *Engine) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, ErrClassInvalidRequest, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         e.version,
		ContractVersion: modulecontract.ContractV1,
	})
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) (string, bool) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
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

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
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
