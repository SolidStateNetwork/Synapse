package widgets

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

const (
	// ModuleName is the canonical module.v1 identifier for the widgets launchpad module.
	ModuleName = "widgets"
	// DefaultVersion matches the active Synapse baseline when none is injected.
	DefaultVersion = "v2.5.1"

	// maxRequestBody caps the POST /v1/probe request body at 1 MiB.
	maxRequestBody = 1 << 20
	// MaxTargets is the maximum number of targets accepted by a single POST /v1/probe request.
	MaxTargets = 50
	// MaxTargetIDLength is the maximum length of a target id.
	MaxTargetIDLength = 64
)

// Config configures a standalone or embedded widgets module server instance.
type Config struct {
	Version     string
	ModuleToken string
	// Now overrides the clock used for checked_at timestamps (tests only; defaults to time.Now).
	Now func() time.Time
	// Lookup overrides hostname resolution (tests only; defaults to net.DefaultResolver.LookupIP).
	Lookup func(ctx context.Context, host string) ([]net.IP, error)
}

// Module implements the widgets module.v1 service (manifest, healthz, server-side status probes).
type Module struct {
	version     string
	moduleToken string
	now         func() time.Time
	client      *http.Client
}

// New constructs a widgets Module with zero cross-module imports (N4).
func New(cfg Config) *Module {
	ver := strings.TrimSpace(cfg.Version)
	if ver == "" {
		ver = DefaultVersion
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Module{
		version:     ver,
		moduleToken: strings.TrimSpace(cfg.ModuleToken),
		now:         now,
		client:      newProbeClient(newDialGuard(cfg.Lookup)),
	}
}

// DefaultRights returns the Section 8 rights declared by modules/widgets: none (always a non-nil empty slice).
func DefaultRights() []string {
	return []string{}
}

// Manifest returns the static module.v1 manifest for widgets.
func (m *Module) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         m.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       "widgets",
				Title:    "Widgets",
				Route:    "/modules/widgets",
				Category: "operations",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving /manifest, /healthz, and /v1/probe.
func (m *Module) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", m.handleManifest)
	mux.HandleFunc("/healthz", m.handleHealthz)
	mux.HandleFunc("/v1/probe", m.handleProbe)
	return modulecontract.RequireModuleToken(m.moduleToken, mux)
}

func (m *Module) handleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, m.Manifest())
}

func (m *Module) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         m.version,
		ContractVersion: modulecontract.ContractV1,
	})
}

// ProbeRequest is the JSON body accepted by POST /v1/probe.
type ProbeRequest struct {
	Targets []Target `json:"targets"`
}

// ProbeResponse is the JSON body returned by POST /v1/probe on success (always HTTP 200).
type ProbeResponse struct {
	OK      bool     `json:"ok"`
	Results []Result `json:"results"`
}

func (m *Module) handleProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req ProbeRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusBadRequest, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid probe request")
		return
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid probe request")
		return
	}
	if msg := validateTargets(req.Targets); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	writeJSON(w, http.StatusOK, ProbeResponse{OK: true, Results: m.probeAll(r.Context(), req.Targets)})
}

// validateTargets returns a fixed, input-free error message for a malformed batch, or "" when valid.
func validateTargets(targets []Target) string {
	if len(targets) > MaxTargets {
		return fmt.Sprintf("too many targets (max %d)", MaxTargets)
	}
	seen := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		if t.ID == "" || len(t.ID) > MaxTargetIDLength {
			return fmt.Sprintf("target id must be 1..%d characters", MaxTargetIDLength)
		}
		if _, dup := seen[t.ID]; dup {
			return "duplicate target id"
		}
		seen[t.ID] = struct{}{}
		if t.Kind != KindHTTP && t.Kind != KindAPI {
			return "target kind must be http or api"
		}
		if t.ExpectedStatus != 0 && (t.ExpectedStatus < 100 || t.ExpectedStatus > 599) {
			return "expected_status must be 0 or 100..599"
		}
	}
	return ""
}

// RunProcess runs modules/widgets as an isolated child process bound to --socket (with --listen loopback fallback).
func RunProcess(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-widgets", flag.ContinueOnError)
	fs.SetOutput(stderr)
	socketPath := fs.String("socket", "", "Unix domain socket path")
	listenAddr := fs.String("listen", "", "Loopback HTTP fallback address (127.0.0.1:port)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ln, transport, endpoint, cleanup, err := modulecontract.ListenEndpoint(*socketPath, *listenAddr)
	if err != nil {
		return err
	}
	defer cleanup()

	mod := New(Config{
		Version:     version,
		ModuleToken: os.Getenv(modulecontract.ModuleTokenEnvVar),
	})

	srv := &http.Server{
		Handler:           mod.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	readyMsg, _ := json.Marshal(map[string]any{
		"module":    ModuleName,
		"transport": transport,
		"endpoint":  endpoint,
		"status":    "listening",
	})
	_, _ = fmt.Fprintf(stdout, "%s\n", string(readyMsg))

	errCh := make(chan error, 1)
	go func() {
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
			return
		}
		errCh <- nil
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return <-errCh
	case serveErr := <-errCh:
		return serveErr
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
