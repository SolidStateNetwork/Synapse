package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/echo"
)

const testChildModeEnv = "SYNAPSE_TEST_CHILD_MODE"

// TestHelperModuleProcess runs inside an isolated child OS process spawned by Supervisor tests.
func TestHelperModuleProcess(t *testing.T) {
	mode := strings.TrimSpace(os.Getenv(testChildModeEnv))
	if mode == "" {
		return
	}

	var modArgs []string
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			modArgs = os.Args[i+1:]
			break
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if mode == "echo" {
		if err := echo.RunProcess(ctx, modArgs, "v2.5.1", io.Discard, io.Discard); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	fs := flag.NewFlagSet("child", flag.ContinueOnError)
	sock := fs.String("socket", "", "")
	listen := fs.String("listen", "", "")
	if err := fs.Parse(modArgs); err != nil {
		os.Exit(2)
	}

	if mode == "exit_immediately" {
		os.Exit(3)
	}

	ln, _, _, cleanup, err := modulecontract.ListenEndpoint(*sock, *listen)
	if err != nil {
		os.Exit(4)
	}
	defer cleanup()

	var hangActive atomic.Bool
	if mode == "hang_startup" {
		hangActive.Store(true)
	}
	modName := strings.TrimSpace(os.Getenv("SYNAPSE_TEST_CHILD_NAME"))
	if modName == "" {
		modName = "faulty"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", func(w http.ResponseWriter, _ *http.Request) {
		switch mode {
		case "bad_contract":
			_ = json.NewEncoder(w).Encode(modulecontract.Manifest{
				Name: modName, Version: "1.0.0", ContractVersion: "module.v99",
			})
		case "bad_rights":
			_ = json.NewEncoder(w).Encode(modulecontract.Manifest{
				Name: modName, Version: "1.0.0", ContractVersion: modulecontract.ContractV1,
				Rights: []string{"vault:subkey:panic"},
			})
		case "n_minus_1":
			_ = json.NewEncoder(w).Encode(modulecontract.Manifest{
				Name: modName, Version: "1.0.0", ContractVersion: modulecontract.ContractV1,
				Rights: []string{},
			})
		case "env_inspector":
			_ = json.NewEncoder(w).Encode(modulecontract.Manifest{
				Name: modName, Version: "1.0.0", ContractVersion: modulecontract.ContractV1,
				Rights: []string{"vault:subkey:" + modName},
			})
		default:
			_ = json.NewEncoder(w).Encode(modulecontract.Manifest{
				Name: modName, Version: "1.0.0", ContractVersion: modulecontract.ContractV1,
				Rights: []string{modulecontract.RightEventsConsume},
			})
		}
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if hangActive.Load() {
			<-r.Context().Done()
			return
		}
		st := "ok"
		if mode == "degraded_health" {
			st = "degraded"
		}
		_ = json.NewEncoder(w).Encode(modulecontract.HealthResponse{
			Status: st, Name: modName, Version: "1.0.0", ContractVersion: modulecontract.ContractV1,
		})
	})
	mux.HandleFunc("/v1/arm-hang", func(w http.ResponseWriter, _ *http.Request) {
		hangActive.Store(true)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/v1/disarm-hang", func(w http.ResponseWriter, _ *http.Request) {
		hangActive.Store(false)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/v1/slow", func(w http.ResponseWriter, r *http.Request) {
		delay, _ := time.ParseDuration(r.URL.Query().Get("d"))
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "slept": delay.String()})
	})
	mux.HandleFunc("/v1/crash-now", func(_ http.ResponseWriter, _ *http.Request) {
		os.Exit(9)
	})
	mux.HandleFunc("/v1/env-check", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"master_key_leaked": os.Getenv("SYNAPSE_MASTER_KEY") != "",
			"internal_leaked":   os.Getenv("SYNAPSE_INTERNAL_TOKEN") != "",
			"has_own_subkey":    len(os.Getenv(modulecontract.ModuleVaultSubkeyEnvVar)) == 64,
		})
	})

	srv := &http.Server{
		Handler:           modulecontract.RequireModuleToken(os.Getenv(modulecontract.ModuleTokenEnvVar), mux),
		ReadHeaderTimeout: 2 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()

	<-ctx.Done()
	_ = srv.Shutdown(context.Background())
	os.Exit(0)
}

func newSupervisorTestEnv(t *testing.T, cfg Config) (*Supervisor, *store.Store, *vault.Vault, *audit.Logger) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	v, err := vault.New("test-supervisor-master-key-minimum-32-chars!!", st)
	if err != nil {
		t.Fatalf("init vault: %v", err)
	}
	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("init audit: %v", err)
	}
	if cfg.DataDir == "" {
		cfg.DataDir = dataDir
	}
	sup, err := NewSupervisor(cfg, st, v, aud)
	if err != nil {
		t.Fatalf("init supervisor: %v", err)
	}
	t.Cleanup(func() { _ = sup.Shutdown(context.Background()) })
	return sup, st, v, aud
}

func helperChildSpec(name, mode string, allowedRights []string, autoStart, preferHTTP bool) ModuleSpec {
	exe, _ := os.Executable()
	return ModuleSpec{
		Name:          name,
		Command:       exe,
		Args:          []string{"-test.run=^TestHelperModuleProcess$", "--"},
		ExtraEnv:      []string{testChildModeEnv + "=" + mode, "SYNAPSE_TEST_CHILD_NAME=" + name},
		AllowedRights: allowedRights,
		AutoStart:     autoStart,
		PreferHTTP:    preferHTTP,
	}
}

func TestSupervisorEchoLifecycleUnixAndHTTPAndSection8VaultIsolation(t *testing.T) {
	ctx := context.Background()
	t.Setenv("SYNAPSE_MASTER_KEY", "super-sensitive-core-master-key-must-not-leak-to-child")
	t.Setenv("SYNAPSE_INTERNAL_TOKEN", "super-sensitive-internal-token-must-not-leak-to-child")

	sup, st, v, aud := newSupervisorTestEnv(t, Config{
		CoreContractMajor: 2, // Also verifies N/N-1: Core at v2 accepts module.v1 (N-1)!
		RequestTimeout:    time.Second,
		StartupTimeout:    3 * time.Second,
		HealthInterval:    60 * time.Millisecond,
	})

	if _, err := NewSupervisor(Config{}, nil, nil, nil); err == nil {
		t.Fatal("expected error when dependencies are nil")
	}
	if err := sup.Register(ctx, ModuleSpec{Name: "", Command: ""}); err == nil {
		t.Fatal("expected error for empty spec")
	}

	// 1. Register echo over Unix socket and env_inspector over Loopback-HTTP fallback.
	if err := sup.Register(ctx, helperChildSpec("echo", "echo", echo.DefaultRights(), true, false)); err != nil {
		t.Fatalf("register echo: %v", err)
	}
	if err := sup.Register(ctx, helperChildSpec("echo", "echo", nil, false, false)); err == nil {
		t.Fatal("expected duplicate registration to fail")
	}
	if err := sup.Register(ctx, helperChildSpec("envcheck", "env_inspector", []string{"vault:subkey:envcheck"}, true, true)); err != nil {
		t.Fatalf("register envcheck: %v", err)
	}

	if err := sup.StartAll(ctx); err != nil {
		t.Fatalf("StartAll failed: %v", err)
	}
	// Starting an already healthy module is idempotent.
	if err := sup.StartModule(ctx, "user:admin", "echo"); err != nil {
		t.Fatalf("idempotent StartModule failed: %v", err)
	}

	echoSnap, err := sup.GetModule(ctx, "echo")
	if err != nil {
		t.Fatalf("GetModule echo: %v", err)
	}
	if echoSnap.Status != StatusHealthy || echoSnap.Transport != modulecontract.TransportUnix || echoSnap.PID <= 0 {
		t.Fatalf("expected echo healthy over unix socket, got %+v", echoSnap)
	}

	envSnap, err := sup.GetModule(ctx, "envcheck")
	if err != nil {
		t.Fatalf("GetModule envcheck: %v", err)
	}
	if envSnap.Status != StatusHealthy || envSnap.Transport != modulecontract.TransportHTTP {
		t.Fatalf("expected envcheck healthy over loopback HTTP, got %+v", envSnap)
	}

	// Verify child process env scrubbing + isolated subkey injection (Section 8).
	var envReport struct {
		MasterKeyLeaked bool `json:"master_key_leaked"`
		InternalLeaked  bool `json:"internal_leaked"`
		HasOwnSubkey    bool `json:"has_own_subkey"`
	}
	if err := sup.CallJSON(ctx, "envcheck", http.MethodGet, "/v1/env-check", nil, &envReport); err != nil {
		t.Fatalf("CallJSON /v1/env-check: %v", err)
	}
	if envReport.MasterKeyLeaked || envReport.InternalLeaked || !envReport.HasOwnSubkey {
		t.Fatalf("Section 8 env isolation violated: %+v", envReport)
	}

	// Verify ScopedVault isolates echo from other Vault purposes/scopes.
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "proj1", "API_KEY", []byte("top-secret")); err != nil {
		t.Fatal(err)
	}
	svEcho, err := sup.ScopedVaultFor("echo")
	if err != nil {
		t.Fatalf("ScopedVaultFor echo: %v", err)
	}
	subDefault, err := svEcho.DeriveSubkey("")
	if err != nil || len(subDefault) != 32 {
		t.Fatalf("DeriveSubkey default failed: len=%d err=%v", len(subDefault), err)
	}
	if _, err := svEcho.DeriveSubkey("bad:slot"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected invalid slot delimiter rejection, got %v", err)
	}
	if err := svEcho.Set(ctx, "token", []byte("echo-secret")); err != nil {
		t.Fatalf("ScopedVault Set: %v", err)
	}
	gotSecret, err := svEcho.Get(ctx, "token")
	if err != nil || !bytes.Equal(gotSecret, []byte("echo-secret")) {
		t.Fatalf("ScopedVault Get mismatch: %q (%v)", string(gotSecret), err)
	}
	keys, err := svEcho.ListKeys(ctx)
	if err != nil || len(keys) != 1 || keys[0] != "token" {
		t.Fatalf("ScopedVault ListKeys: %+v (%v)", keys, err)
	}
	if err := svEcho.Delete(ctx, "token"); err != nil {
		t.Fatalf("ScopedVault Delete: %v", err)
	}

	// Module without vault:subkey:<name> right is denied all Vault operations.
	svDenied, err := NewScopedVault(v, "novault", []string{modulecontract.RightEventsConsume})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svDenied.DeriveSubkey("default"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on DeriveSubkey, got %v", err)
	}
	if err := svDenied.Set(ctx, "k", []byte("v")); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on Set, got %v", err)
	}
	if _, err := svDenied.Get(ctx, "k"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on Get, got %v", err)
	}
	if err := svDenied.Delete(ctx, "k"); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on Delete, got %v", err)
	}
	if _, err := svDenied.ListKeys(ctx); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied on ListKeys, got %v", err)
	}

	// Deliver an outbox event to echo and verify idempotent deduplication.
	env := modulecontract.EventEnvelope{
		EventID:        42,
		TenantID:       "default",
		Topic:          "node.heartbeat",
		IdempotencyKey: "sup-evt-42",
		Payload:        json.RawMessage(`{"node":"n1"}`),
		CreatedAt:      time.Now().UTC().Format(time.RFC3339Nano),
	}
	ack1, err := sup.DeliverEvent(ctx, "echo", env)
	if err != nil || !ack1.Acked || ack1.Deduplicated {
		t.Fatalf("first DeliverEvent failed: %+v (%v)", ack1, err)
	}
	ack2, err := sup.DeliverEvent(ctx, "echo", env)
	if err != nil || !ack2.Acked || !ack2.Deduplicated || ack2.TotalUnique != 1 {
		t.Fatalf("duplicate DeliverEvent idempotency failed: %+v (%v)", ack2, err)
	}
	// Module lacking events:consume cannot receive events.
	if _, err := sup.DeliverEvent(ctx, "envcheck", env); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied delivering event to envcheck, got %v", err)
	}

	// Restart and Stop lifecycle + SQLite & Audit chain verification.
	if err := sup.RestartModule(ctx, "user:admin", "echo"); err != nil {
		t.Fatalf("RestartModule echo: %v", err)
	}
	if err := sup.StopModule(ctx, "user:admin", "echo"); err != nil {
		t.Fatalf("StopModule echo: %v", err)
	}
	if _, err := sup.DeliverEvent(ctx, "echo", env); !errors.Is(err, ErrModuleNotRunning) {
		t.Fatalf("expected ErrModuleNotRunning after StopModule, got %v", err)
	}

	persisted, err := st.ListModuleStates(ctx)
	if err != nil || len(persisted) != 2 {
		t.Fatalf("expected 2 persisted module states in SQLite, got %d (%v)", len(persisted), err)
	}
	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid || rep.TotalEntries < 4 {
		t.Fatalf("audit chain invalid or missing module records: %+v (%v)", rep, err)
	}
}
