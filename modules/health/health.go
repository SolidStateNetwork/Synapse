// Package health implements the stateless module.v1 health probe engine.
package health

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

const (
	ModuleName     = "health"
	DefaultVersion = "v2.5.1"
	MaxTargets     = 50
	maxRequestBody = 1 << 20
)

// Config supplies process identity, a clock and optional private CA trust roots.
// Now and Lookup must support concurrent calls. Nil values use system defaults.
type Config struct {
	Version     string
	ModuleToken string
	Now         func() time.Time
	Lookup      func(context.Context, string) ([]net.IP, error)
	RootCAs     *x509.CertPool
}

// Module owns immutable probe configuration; persistence belongs to Core.
type Module struct {
	version string
	token   string
	now     func() time.Time
	lookup  func(context.Context, string) ([]net.IP, error)
	roots   *x509.CertPool
	slots   chan struct{}
}

func New(cfg Config) *Module {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = DefaultVersion
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	var roots *x509.CertPool
	if cfg.RootCAs != nil {
		roots = cfg.RootCAs.Clone()
	}
	return &Module{version: version, token: strings.TrimSpace(cfg.ModuleToken), now: now, lookup: cfg.Lookup, roots: roots, slots: make(chan struct{}, 8)}
}

func DefaultRights() []string { return []string{} }

func (m *Module) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{Name: ModuleName, Version: m.version, ContractVersion: modulecontract.ContractV1, Rights: DefaultRights(), UIEntries: []modulecontract.UIEntry{{ID: ModuleName, Title: "Health", Route: "/modules/health", Category: "operations"}}}
}

func (m *Module) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, m.Manifest())
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeError(w, 405, "method not allowed")
			return
		}
		writeJSON(w, 200, modulecontract.HealthResponse{Status: "ok", Name: ModuleName, Version: m.version, ContractVersion: modulecontract.ContractV1})
	})
	mux.HandleFunc("/v1/probe", m.handleProbe)
	return modulecontract.RequireModuleToken(m.token, mux)
}

type ProbeRequest struct {
	Targets []Target `json:"targets"`
}
type ProbeResponse struct {
	OK      bool     `json:"ok"`
	Results []Result `json:"results"`
}

func (m *Module) handleProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, 405, "method not allowed")
		return
	}
	var req ProbeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, 400, "invalid probe request")
		return
	}
	if _, err := dec.Token(); err != io.EOF {
		writeError(w, 400, "invalid probe request")
		return
	}
	if !validBatch(req.Targets) {
		writeError(w, 400, "invalid probe batch")
		return
	}
	writeJSON(w, 200, ProbeResponse{OK: true, Results: m.probeAll(r.Context(), req.Targets)})
}

func validBatch(targets []Target) bool {
	if len(targets) > MaxTargets {
		return false
	}
	seen := make(map[string]bool, len(targets))
	for _, t := range targets {
		if t.ID == "" || len(t.ID) > 64 || seen[t.ID] {
			return false
		}
		seen[t.ID] = true
		if t.Kind != KindHTTP && t.Kind != KindTCP && t.Kind != KindTLS {
			return false
		}
		if t.ExpectedStatus != 0 && (t.ExpectedStatus < 100 || t.ExpectedStatus > 599) {
			return false
		}
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}
