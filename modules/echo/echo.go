package echo

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

const (
	// ModuleName is the canonical module.v1 identifier for the reference echo module.
	ModuleName = "echo"
	// DefaultVersion matches the active Synapse baseline when none is injected.
	DefaultVersion = "v2.5.1"
)

// Config configures a standalone or embedded echo module server instance.
type Config struct {
	Version        string
	ModuleToken    string
	HasVaultSubkey bool
}

// Module implements the reference module.v1 contract service (manifest, healthz, idempotent events, echo RPC).
type Module struct {
	version        string
	moduleToken    string
	hasVaultSubkey bool

	mu          sync.Mutex
	seenKeys    map[string]int64
	uniqueCount atomic.Int64
	lastTopic   string
}

// New constructs a reference echo Module with zero cross-module imports (N4).
func New(cfg Config) *Module {
	ver := strings.TrimSpace(cfg.Version)
	if ver == "" {
		ver = DefaultVersion
	}
	return &Module{
		version:        ver,
		moduleToken:    strings.TrimSpace(cfg.ModuleToken),
		hasVaultSubkey: cfg.HasVaultSubkey,
		seenKeys:       make(map[string]int64),
	}
}

// DefaultRights returns the canonical Section 8 rights declared by modules/echo.
func DefaultRights() []string {
	return []string{
		modulecontract.RightEventsConsume,
		modulecontract.VaultSubkeyRightPrefix + ModuleName,
	}
}

// Manifest returns the static module.v1 manifest for echo.
func (m *Module) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         m.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       "echo",
				Title:    "Echo Contract Probe",
				Route:    "/modules/echo",
				Category: "system",
			},
		},
	}
}

// Handler builds the token-guarded HTTP mux serving /manifest, /healthz, /v1/events, and /v1/echo.
func (m *Module) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", m.handleManifest)
	mux.HandleFunc("/healthz", m.handleHealthz)
	mux.HandleFunc("/v1/events", m.handleEvents)
	mux.HandleFunc("/v1/echo", m.handleEcho)
	return modulecontract.RequireModuleToken(m.moduleToken, mux)
}

func (m *Module) handleManifest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, m.Manifest())
}

func (m *Module) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, modulecontract.HealthResponse{
		Status:          "ok",
		Name:            ModuleName,
		Version:         m.version,
		ContractVersion: modulecontract.ContractV1,
		AckedEvents:     m.uniqueCount.Load(),
		HasVaultSubkey:  m.hasVaultSubkey,
	})
}

func (m *Module) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	var env modulecontract.EventEnvelope
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(&env); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid event envelope"})
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get(modulecontract.IdempotencyKeyHeader))
	if idemKey == "" {
		idemKey = strings.TrimSpace(env.IdempotencyKey)
	}
	if idemKey == "" || strings.TrimSpace(env.Topic) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "topic and idempotency_key are required"})
		return
	}

	m.mu.Lock()
	_, alreadySeen := m.seenKeys[idemKey]
	var total int64
	if !alreadySeen {
		m.seenKeys[idemKey] = env.EventID
		total = m.uniqueCount.Add(1)
		m.lastTopic = env.Topic
	} else {
		total = m.uniqueCount.Load()
	}
	m.mu.Unlock()

	writeJSON(w, http.StatusOK, modulecontract.EventAckResponse{
		OK:             true,
		Acked:          true,
		Deduplicated:   alreadySeen,
		EventID:        env.EventID,
		IdempotencyKey: idemKey,
		TotalUnique:    total,
	})
}

func (m *Module) handleEcho(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	var payload map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid JSON body"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"module": ModuleName,
		"echo":   payload,
	})
}

// RunProcess runs modules/echo as an isolated child process bound to --socket (with --listen loopback fallback).
func RunProcess(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-echo", flag.ContinueOnError)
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
		Version:        version,
		ModuleToken:    os.Getenv(modulecontract.ModuleTokenEnvVar),
		HasVaultSubkey: strings.TrimSpace(os.Getenv(modulecontract.ModuleVaultSubkeyEnvVar)) != "",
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

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
