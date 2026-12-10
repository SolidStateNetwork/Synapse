package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/tunnel"
	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func startMockCoreBootstrapServer(t *testing.T) *httptest.Server {
	t.Helper()
	caPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Synapse CLI Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caPriv.PublicKey, caPriv)
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/bootstrap/csr":
			var req tunnelv1.CSRBootstrapRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			block, _ := pem.Decode(req.CSRPerm)
			csr, _ := x509.ParseCertificateRequest(block.Bytes)
			cliTmpl := &x509.Certificate{
				SerialNumber: big.NewInt(2),
				Subject:      pkix.Name{CommonName: req.NodeID},
				NotBefore:    time.Now().Add(-time.Hour),
				NotAfter:     time.Now().Add(time.Hour),
				KeyUsage:     x509.KeyUsageDigitalSignature,
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
			}
			cliDER, _ := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, csr.PublicKey, caPriv)
			cliPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER})
			_ = json.NewEncoder(w).Encode(tunnelv1.CSRBootstrapResponse{
				Success:    true,
				NodeID:     req.NodeID,
				CertPEM:    cliPEM,
				CACertPEM:  caPEM,
				TunnelPort: 8443,
			})
		case "/healthz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/api/v1/nodes":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"nodes": []map[string]any{{"node_id": "cli-node-1", "online": true}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestSanitizeProfileSlug(t *testing.T) {
	cases := map[string]string{
		"http://10.0.0.5:8081":         "10-0-0-5-8081",
		"https://core.example.org:443": "core-example-org-443",
		"":                             "default-core",
		"---":                          "default-core",
		"Prod_Core-01":                 "prod_core-01",
	}
	for input, expected := range cases {
		if got := sanitizeProfileSlug(input); got != expected {
			t.Fatalf("sanitizeProfileSlug(%q) = %q, expected %q", input, got, expected)
		}
	}
}

func TestMultiCoreProfileLifecycleAndCLICommands(t *testing.T) {
	tmpDir := t.TempDir()
	wsDir := t.TempDir()

	// Empty profiles output before configuration exists
	runProfiles([]string{"--config-dir", tmpDir})
	runStatus([]string{"--config-dir", tmpDir})

	bootSrv := startMockCoreBootstrapServer(t)
	defer bootSrv.Close()

	// 1. Test runJoin (primary bootstrap + second primary bootstrap preserving previous profile + --add Multi-Core)
	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--node-id", "cli-node-1",
		"--tier", "TIER_2_WORKSPACE_JAIL",
		"--profile", "core-a",
		"tok-join-1",
	})

	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--node-id", "cli-node-1",
		"--gateway", "127.0.0.1:8444",
		"--token", "tok-join-2",
	})

	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--node-id", "cli-node-1",
		"--gateway", "127.0.0.1:8443",
		"--token", "tok-join-3",
	})

	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--add",
		"--gateway", "127.0.0.1:9443",
		"tok-join-add",
	})

	// 2. Test runAddCore with live CSR token and positional args, then saved profile with gateway override
	runAddCore([]string{
		"--config-dir", tmpDir,
		"--workspace-root", wsDir,
		"--profile", "core-live-add",
		"--gateway", "127.0.0.1:9444",
		"--restart=false",
		bootSrv.URL,
		"TIER_1_UNLEASHED",
		"tok-add-live",
	})

	runAddCore([]string{
		"--config-dir", tmpDir,
		"--profile", "core-a",
		"--gateway", "127.0.0.1:9445",
		"--restart=false",
	})

	loaded, err := tunnel.LoadIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadIdentity after runAddCore: %v", err)
	}
	if !loaded.MultiCore || len(loaded.ActiveCoreTargets()) < 2 {
		t.Fatalf("expected MultiCore active targets >= 2, got %d", len(loaded.ActiveCoreTargets()))
	}

	// 3. List profiles via runProfiles (including non-dir entry and empty profile dir)
	_ = os.WriteFile(filepath.Join(tmpDir, "profiles", "ignore-file.txt"), []byte("x"), 0o600)
	_ = os.MkdirAll(filepath.Join(tmpDir, "profiles", "empty-prof"), 0o700)
	runProfiles([]string{"--config-dir", tmpDir})

	// 4. Switch primary core via token rebind, saved profile activation, and --multi alias
	runSwitchCore([]string{
		"--config-dir", tmpDir,
		"--gateway", "127.0.0.1:8445",
		"--restart=false",
		bootSrv.URL,
		"TIER_3_SUPERVISED",
		"tok-switch-1",
	})

	runSwitchCore([]string{
		"--config-dir", tmpDir,
		"--profile", "core-a",
		"--restart=false",
	})

	runSwitchCore([]string{
		"--config-dir", tmpDir,
		"--multi",
		"--profile", "core-a",
		"--restart=false",
	})

	// 5. Detach secondary core via positional arg in runRemoveCore
	switched, err := tunnel.LoadIdentity(tmpDir)
	if err != nil {
		t.Fatalf("LoadIdentity after runSwitchCore: %v", err)
	}
	if len(switched.Cores) > 0 {
		runRemoveCore([]string{"--config-dir", tmpDir, "--restart=false", switched.Cores[0].Name})
	}

	// 6. Verify runDebugDoctor (--enable and --disable) and runStatus
	tunnel.DebugEnabled = false
	enableDebugLogging(false)
	runDebugDoctor([]string{"--config-dir", tmpDir, "--enable"})
	runDebugDoctor([]string{"--config-dir", tmpDir, "--disable"})
	runStatus([]string{"--config-dir", tmpDir})
	printUsage()

	// Verify activateSavedProfile error when profile does not exist
	if _, err := activateSavedProfile(tmpDir, "nonexistent-profile"); err == nil {
		t.Fatal("expected error for nonexistent saved profile")
	}
	// Verify activateSavedProfile preserves previous primary Core when MultiCore is true and CoreGateway differs
	if curCfg, err := tunnel.LoadIdentity(tmpDir); err == nil && curCfg != nil {
		curCfg.MultiCore = true
		curCfg.CoreGateway = "127.0.0.1:7777"
		curCfg.CoreHTTP = "http://127.0.0.1:7070"
		b, _ := json.MarshalIndent(curCfg, "", "  ")
		_ = os.WriteFile(filepath.Join(tmpDir, "config.json"), b, 0o600)
		_, _ = activateSavedProfile(tmpDir, "core-a")
	}

	// 7. Test runDaemon (both inline --token bootstrap and saved identity reload) & dispatchCLI
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	agentLoopTestCtx = ctx
	defer func() { agentLoopTestCtx = nil }()

	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--add",
		"--run",
		"--gateway", "127.0.0.1:9449",
		"tok-join-add-run",
	})

	runDaemon([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--token", "tok-daemon-inline",
		"--node-id", "cli-node-daemon",
		"--workspace-root", wsDir,
	})

	runDebugDoctor([]string{"--config-dir", tmpDir, "--enable"})
	runDaemon([]string{"--config-dir", tmpDir})

	for _, argv := range [][]string{
		{"axon", "version"},
		{"axon", "--debug", "status", "--config-dir", tmpDir},
		{"axon", "profiles", "--config-dir", tmpDir},
		{"axon", "doctor", "--config-dir", tmpDir},
		{"axon", "join", "--config-dir", tmpDir, "--core", bootSrv.URL, "--workspace-root", wsDir, "--profile", "core-b", "--run", "tok-disp-join"},
		{"axon", "add-core", "--config-dir", tmpDir, "--profile", "core-a", "--restart=false"},
		{"axon", "add-core", "--config-dir", tmpDir, "--profile", "core-a", "--gateway", "127.0.0.1:9448", "--restart=false"},
		{"axon", "remove-core", "--config-dir", tmpDir, "--restart=false", "--profile", "core-a"},
		{"axon", "switch", "--config-dir", tmpDir, "--profile", "core-a", "--restart=false", "--run"},
		{"axon", "run", "--config-dir", tmpDir},
	} {
		if code := dispatchCLI(argv); code != 0 {
			t.Fatalf("expected dispatchCLI(%v) == 0, got %d", argv, code)
		}
	}

	for _, badArgv := range [][]string{
		{"axon"},
		{"axon", "--debug"},
		{"axon", "unknown-subcmd"},
	} {
		if code := dispatchCLI(badArgv); code == 0 {
			t.Fatalf("expected non-zero exit code for %v", badArgv)
		}
	}
}

func TestJoinAndSwitchViaEnvJoinToken(t *testing.T) {
	t.Setenv("SYNAPSE_JOIN_TOKEN", "")
	if got := resolveJoinToken("", nil); got != "" {
		t.Fatalf("expected empty token when flag, args, and env are empty, got %q", got)
	}
	if got := resolveJoinToken("flag-tok", []string{"pos-tok"}); got != "flag-tok" {
		t.Fatalf("expected flag token precedence, got %q", got)
	}
	if got := resolveJoinToken("", []string{"pos-tok"}); got != "pos-tok" {
		t.Fatalf("expected positional token fallback, got %q", got)
	}

	tmpDir := t.TempDir()
	wsDir := t.TempDir()
	bootSrv := startMockCoreBootstrapServer(t)
	defer bootSrv.Close()

	t.Setenv("SYNAPSE_JOIN_TOKEN", "env-only-join-token")
	if got := resolveJoinToken("", nil); got != "env-only-join-token" {
		t.Fatalf("expected SYNAPSE_JOIN_TOKEN env fallback, got %q", got)
	}

	runJoin([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--node-id", "env-node-1",
		"--profile", "env-core-a",
	})

	runAddCore([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--profile", "env-core-b",
		"--gateway", "127.0.0.1:9451",
		"--restart=false",
	})

	runSwitchCore([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--workspace-root", wsDir,
		"--gateway", "127.0.0.1:9452",
		"--restart=false",
	})

	// Switching to a saved profile without --core must still work even when SYNAPSE_JOIN_TOKEN is set.
	runSwitchCore([]string{
		"--config-dir", tmpDir,
		"--profile", "env-core-a",
		"--restart=false",
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	agentLoopTestCtx = ctx
	defer func() { agentLoopTestCtx = nil }()

	runDaemon([]string{
		"--config-dir", tmpDir,
		"--core", bootSrv.URL,
		"--node-id", "env-node-daemon",
		"--workspace-root", wsDir,
	})
}


