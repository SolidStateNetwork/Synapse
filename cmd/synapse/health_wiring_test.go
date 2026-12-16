package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestHealthDispatchAndDomainLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runModuleSubcommand(ctx, []string{"health", "--listen", "127.0.0.1:0"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	ctx = context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	aud, _ := audit.New(st)
	ob, _ := events.New(st, events.Config{})
	for _, enabled := range []string{"echo", "echo,health"} {
		domain, err := initDomainServices(ctx, enabled, nil, st, aud, ob)
		if err != nil {
			t.Fatal(err)
		}
		if domain.health == nil {
			t.Fatal("health reads require service even when disabled")
		}
		domain.stop()
		domain.stop()
	}
	v, err := vault.NewFromDataDir(t.TempDir(), st)
	if err != nil {
		t.Fatal(err)
	}
	sup, err := initSupervisorAndModules(ctx, t.TempDir(), "echo,health", st, v, aud, ob)
	if err != nil {
		t.Fatal(err)
	}
	defer sup.Shutdown(ctx)
	m, err := sup.GetModule(ctx, "health")
	if err != nil || m.Status != "healthy" {
		t.Fatalf("health: %+v %v", m, err)
	}
}

func TestGatewayHostSourceAttachmentConditions(t *testing.T) {
	t.Setenv(projects.InternalTokenEnvVar, "")
	dataDir := t.TempDir()
	tokPath := filepath.Join(dataDir, projects.InternalTokenFilename)
	validTok := strings.Repeat("a", 32)

	// 1. Default --modules echo never attaches GatewayHostSource even when URL and token exist.
	if err := os.WriteFile(tokPath, []byte(validTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if src := resolveGatewayHostSource(parseEnabledModules("echo"), "http://127.0.0.1:8082", dataDir); src != nil {
		t.Fatal("expected nil HostSource when health module is not enabled")
	}

	// 2. Empty or disabled GatewayControlURL returns nil without error.
	for _, rawURL := range []string{"", "   ", "off", "none"} {
		if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), rawURL, dataDir); src != nil {
			t.Fatalf("expected nil HostSource for GatewayControlURL=%q", rawURL)
		}
	}

	// 3. Missing, empty dataDir, or too-short internal token (file or env) returns nil without error.
	_ = os.Remove(tokPath)
	if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), "http://127.0.0.1:8082", ""); src != nil {
		t.Fatal("expected nil HostSource when dataDir is empty")
	}
	if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), "http://127.0.0.1:8082", dataDir); src != nil {
		t.Fatal("expected nil HostSource when internal token is absent")
	}
	if err := os.WriteFile(tokPath, []byte("short-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), "http://127.0.0.1:8082", dataDir); src != nil {
		t.Fatal("expected nil HostSource when internal token file is < 32 chars")
	}
	t.Setenv(projects.InternalTokenEnvVar, "short-env-token")
	if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), "http://127.0.0.1:8082", dataDir); src != nil {
		t.Fatal("expected nil HostSource when SYNAPSE_INTERNAL_TOKEN env is < 32 chars")
	}
	t.Setenv(projects.InternalTokenEnvVar, "")

	// 4. Valid file token or env token with health enabled attaches GatewayHostSource; invalid URL scheme returns nil cleanly.
	if err := os.WriteFile(tokPath, []byte(validTok), 0o600); err != nil {
		t.Fatal(err)
	}
	if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), "ftp://127.0.0.1:8082", dataDir); src != nil {
		t.Fatal("expected nil HostSource for unsupported gateway URL scheme")
	}
	if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), "http://127.0.0.1:8082", dataDir); src == nil {
		t.Fatal("expected non-nil GatewayHostSource with valid file token and health enabled")
	}
	_ = os.Remove(tokPath)
	t.Setenv(projects.InternalTokenEnvVar, validTok)
	if src := resolveGatewayHostSource(parseEnabledModules("echo,health"), "http://127.0.0.1:8082", dataDir); src == nil {
		t.Fatal("expected non-nil GatewayHostSource with valid SYNAPSE_INTERNAL_TOKEN env and health enabled")
	}

	// 5. initDomainServices guard branches (nil dependencies and closed store consumer registration).
	if _, err := initDomainServices(context.Background(), "echo", nil, nil, nil, nil); err == nil {
		t.Fatal("expected error when store/audit/outbox are nil")
	}
	closedSt, err := store.OpenDataDir(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	aud, _ := audit.New(closedSt)
	ob, _ := events.New(closedSt, events.Config{})
	_ = closedSt.Close()
	if _, err := initDomainServices(context.Background(), "widgets,health,status", nil, closedSt, aud, ob); err == nil {
		t.Fatal("expected error registering status consumer on closed store")
	}
}

func TestEndToEndFakeGatewayHostTelemetryIngestionAndFallbackBoot(t *testing.T) {
	t.Setenv(vault.MasterKeyEnvVar, "")
	t.Setenv(ListenAddrEnvVar, "")
	t.Setenv(EnabledModulesEnvVar, "")
	t.Setenv(projects.CoreGatewayURLEnvVar, "")
	t.Setenv(projects.InternalTokenEnvVar, "")

	const internalToken = "synapse-test-internal-token-0123456789abcdef"
	beatUnix := time.Now().UTC().Truncate(time.Second).Unix()
	fakeGW := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/nodes" || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get(projects.InternalTokenHeader) != internalToken {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{
			"nodes": [
				{
					"node_id": "fleet-node-01",
					"remote_addr": "198.51.100.10:41234",
					"online": true,
					"last_heartbeat": {
						"hostname": "fleet-01",
						"os_arch": "linux/amd64",
						"cpu_percent": 27.5,
						"ram_percent": 61.25,
						"ram_used_bytes": 4294967296,
						"ram_total_bytes": 8589934592,
						"disk_percent": 38.0,
						"disk_used_bytes": 38000000000,
						"disk_total_bytes": 100000000000,
						"timestamp_unix": %d,
						"services": [
							{"service_id": "svc-1", "name": "proxy", "port": 443, "healthy": true, "latency_ms": 3, "container_name": "traefik"},
							{"service_id": "svc-2", "name": "worker", "port": 9000, "healthy": false, "latency_ms": 0, "container_name": "worker-1"},
							{"service_id": "svc-3", "name": "axon", "port": 0, "healthy": true, "latency_ms": 1, "process_name": "axon"}
						]
					}
				},
				{
					"node_id": "pending-node",
					"online": true,
					"last_heartbeat": null
				}
			]
		}`, beatUnix)
	}))
	defer fakeGW.Close()

	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, projects.InternalTokenFilename), []byte(internalToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Phase 1: Boot with --modules echo,health and live fake core-gateway; verify automatic poll -> SQLite -> /api/v2/health/hosts*.
	lc := startLiveCore(t, []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", dataDir,
		"--modules", "echo,health",
		"--gateway-control-url", fakeGW.URL,
	})
	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		lc.stop()
		t.Fatal(err)
	}
	lc.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})

	var hostsResp struct {
		OK              bool                   `json:"ok"`
		Mode            string                 `json:"mode"`
		ModuleAvailable bool                   `json:"module_available"`
		Hosts           []healthsvc.HostMetric `json:"hosts"`
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		code, body := lc.call(http.MethodGet, "/api/v2/health/hosts", nil)
		if code == http.StatusOK {
			_ = json.Unmarshal([]byte(body), &hostsResp)
			if len(hostsResp.Hosts) == 1 {
				if strings.Contains(body, "198.51.100.10") {
					lc.stop()
					t.Fatalf("remote_addr leaked in /api/v2/health/hosts: %s", body)
				}
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !hostsResp.OK || hostsResp.Mode != "shadow" || len(hostsResp.Hosts) != 1 {
		lc.stop()
		t.Fatalf("expected 1 ingested host from fake gateway, got %+v", hostsResp)
	}
	host := hostsResp.Hosts[0]
	if host.NodeID != "fleet-node-01" || host.Hostname != "fleet-01" || host.ServicesTotal != 3 || host.ServicesHealthy != 2 || host.ContainersTotal != 2 || host.ContainersHealthy != 1 {
		lc.stop()
		t.Fatalf("unexpected ingested host metric: %+v", host)
	}

	code, mBody := lc.call(http.MethodGet, "/api/v2/health/hosts/fleet-node-01/metrics?limit=10", nil)
	if code != http.StatusOK || !strings.Contains(mBody, `"mode":"shadow"`) || !strings.Contains(mBody, `"node_id":"fleet-node-01"`) || !strings.Contains(mBody, `"containers_total":2`) {
		lc.stop()
		t.Fatalf("GET /metrics failed: %d %s", code, mBody)
	}
	lc.stop()

	// Phase 2: Close fake gateway (unreachable) AND test empty --gateway-control-url "" as well as default --modules echo.
	closedGWURL := fakeGW.URL
	fakeGW.Close()

	lcUnreachable := startLiveCore(t, []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", dataDir,
		"--modules", "echo,health",
		"--gateway-control-url", closedGWURL,
	})
	lcUnreachable.authenticate("/api/v2/auth/login", map[string]string{
		"username": "admin",
		"password": "StrongAdminPassword!2026",
	})
	code, body := lcUnreachable.call(http.MethodGet, "/api/v2/health/hosts", nil)
	if code != http.StatusOK || !strings.Contains(body, `"fleet-node-01"`) {
		lcUnreachable.stop()
		t.Fatalf("expected clean boot and persisted SQLite host reads when gateway is unreachable: %d %s", code, body)
	}
	lcUnreachable.stop()

	lcEmptyURL := startLiveCore(t, []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", dataDir,
		"--modules", "echo",
		"--gateway-control-url", "",
	})
	defer lcEmptyURL.stop()
	lcEmptyURL.authenticate("/api/v2/auth/login", map[string]string{
		"username": "admin",
		"password": "StrongAdminPassword!2026",
	})
	code, modBody := lcEmptyURL.call(http.MethodGet, "/api/v2/modules", nil)
	if code != http.StatusOK || strings.Contains(modBody, `"name":"health"`) || !strings.Contains(modBody, `"name":"echo"`) {
		t.Fatalf("default --modules echo must stay untouched: %d %s", code, modBody)
	}
	code, body = lcEmptyURL.call(http.MethodGet, "/api/v2/health/hosts", nil)
	if code != http.StatusOK || !strings.Contains(body, `"module_available":false`) || !strings.Contains(body, `"fleet-node-01"`) {
		t.Fatalf("SQLite host reads must stay 200 with module_available:false when health is disabled: %d %s", code, body)
	}
}
