// Package status implements the module.v1 public status-page renderer (run as `synapse module status`).
// It acknowledges health events idempotently and renders sanitized, deterministic public snapshots;
// persistence stays in the Core.
package status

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
	// ModuleName is the canonical module.v1 identifier for the status module.
	ModuleName = "status"
	// DefaultVersion matches the active Synapse baseline when none is injected.
	DefaultVersion = "v2.5.1"

	// TopicHealthCheckDown is the recognized topic emitted when a health check goes down.
	TopicHealthCheckDown = "health.check.down"
	// TopicHealthCheckRecovered is the recognized topic emitted when a health check recovers.
	TopicHealthCheckRecovered = "health.check.recovered"

	maxBodyBytes = 1 << 20
)

// Config configures a standalone or embedded status module server instance.
type Config struct {
	Version     string
	ModuleToken string
	// Now is optional; it defaults to time.Now and only feeds generated_at when the request omits it.
	Now func() time.Time
}

// Module implements the status module.v1 service (manifest, healthz, idempotent events, snapshot RPC).
type Module struct {
	version     string
	moduleToken string
	now         func() time.Time

	mu               sync.Mutex
	seenKeys         map[string]int64
	uniqueCount      atomic.Int64
	recognizedHealth atomic.Int64
	lastTopic        string
}

// New constructs a status Module with zero cross-module imports.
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
		seenKeys:    make(map[string]int64),
	}
}

// DefaultRights returns the canonical Section 8 rights declared by modules/status.
func DefaultRights() []string {
	return []string{modulecontract.RightEventsConsume}
}

// Manifest returns the static module.v1 manifest for status.
func (m *Module) Manifest() modulecontract.Manifest {
	return modulecontract.Manifest{
		Name:            ModuleName,
		Version:         m.version,
		ContractVersion: modulecontract.ContractV1,
		Rights:          DefaultRights(),
		UIEntries: []modulecontract.UIEntry{
			{
				ID:       "status",
				Title:    "Status",
				Route:    "/modules/status",
				Category: "operations",
			},
		},
	}
}

// RecognizedHealthEvents returns the number of unique health.check.down/recovered events acknowledged.
func (m *Module) RecognizedHealthEvents() int64 {
	return m.recognizedHealth.Load()
}

// Handler builds the token-guarded HTTP mux serving /manifest, /healthz, /v1/events, and /v1/snapshot.
func (m *Module) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", m.handleManifest)
	mux.HandleFunc("/healthz", m.handleHealthz)
	mux.HandleFunc("/v1/events", m.handleEvents)
	mux.HandleFunc("/v1/snapshot", m.handleSnapshot)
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
		AckedEvents:     m.uniqueCount.Load(),
	})
}

func (m *Module) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var env modulecontract.EventEnvelope
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	if err := dec.Decode(&env); err != nil {
		writeError(w, http.StatusBadRequest, "invalid event envelope")
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get(modulecontract.IdempotencyKeyHeader))
	if idemKey == "" {
		idemKey = strings.TrimSpace(env.IdempotencyKey)
	}
	if idemKey == "" || strings.TrimSpace(env.Topic) == "" {
		writeError(w, http.StatusBadRequest, "topic and idempotency_key are required")
		return
	}

	m.mu.Lock()
	_, alreadySeen := m.seenKeys[idemKey]
	var total int64
	if !alreadySeen {
		m.seenKeys[idemKey] = env.EventID
		total = m.uniqueCount.Add(1)
		m.lastTopic = env.Topic
		switch strings.TrimSpace(env.Topic) {
		case TopicHealthCheckDown, TopicHealthCheckRecovered:
			m.recognizedHealth.Add(1)
		}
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

func (m *Module) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req SnapshotRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid snapshot request")
		return
	}
	snap, err := BuildSnapshot(req, m.now())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, SnapshotResponse{OK: true, Snapshot: snap})
}

// RunProcess runs modules/status as an isolated child process bound to --socket (with --listen loopback fallback).
func RunProcess(ctx context.Context, args []string, version string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("synapse-module-status", flag.ContinueOnError)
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
