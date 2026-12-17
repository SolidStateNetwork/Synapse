package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/api"
	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func TestLiveCLIMetricsTokenAndReadOnlyAlertsWiring(t *testing.T) {
	t.Setenv(vault.MasterKeyEnvVar, "")
	t.Setenv(ListenAddrEnvVar, "")
	t.Setenv(EnabledModulesEnvVar, "none")
	t.Setenv(projects.CoreGatewayURLEnvVar, "")
	t.Setenv(projects.InternalTokenEnvVar, "")

	dataDir := t.TempDir()
	projDir := filepath.Join(dataDir, "projects", "default-project")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	const leakedWebhook = "https://hooks.example.invalid/live-cli-secret-webhook"
	alertsRaw, err := json.Marshal(map[string]any{
		"enabled":         true,
		"webhook_enabled": true,
		"webhook_url":     leakedWebhook,
		"cpu_threshold":   89,
		"events": []map[string]any{
			{
				"id":            "alt-cli-1",
				"timestamp":     "2026-12-17T12:00:00Z",
				"severity":      "INFO",
				"title":         "CLI Wiring Test",
				"message":       "Read-only alert check",
				"dispatched_to": []string{"Watchdog Log"},
			},
		},
		"updated_at": "2026-12-17T12:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Alerts.json"), alertsRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// Phase 1: SYNAPSE_METRICS_TOKEN unset -> /api/v2/metrics is 404 even for authenticated admin;
	// /api/v2/alerts serves 200 read-only from wired DataDir with secrets strictly redacted.
	t.Setenv(api.MetricsTokenEnvVar, "")
	lcClosed := startLiveCore(t, []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", dataDir,
		"--modules", "none",
		"--gateway-control-url", "",
	})
	setupTok, err := os.ReadFile(filepath.Join(dataDir, auth.SetupTokenFilename))
	if err != nil {
		lcClosed.stop()
		t.Fatal(err)
	}
	lcClosed.authenticate("/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTok)),
		"username":    "admin",
		"password":    "StrongAdminPassword!2026",
	})

	if code, body := lcClosed.call(http.MethodGet, "/api/v2/metrics", nil); code != http.StatusNotFound {
		lcClosed.stop()
		t.Fatalf("expected 404 on /api/v2/metrics when SYNAPSE_METRICS_TOKEN is unset, got %d (%s)", code, body)
	}

	aCode, aBody := lcClosed.call(http.MethodGet, "/api/v2/alerts", nil)
	if aCode != http.StatusOK {
		lcClosed.stop()
		t.Fatalf("expected 200 on /api/v2/alerts, got %d (%s)", aCode, aBody)
	}
	if strings.Contains(aBody, leakedWebhook) || !strings.Contains(aBody, `"webhook_url_configured":true`) || !strings.Contains(aBody, `"source":"file"`) {
		lcClosed.stop()
		t.Fatalf("unexpected /api/v2/alerts body: %s", aBody)
	}
	if pCode, _ := lcClosed.call(http.MethodPost, "/api/v2/alerts", map[string]string{"action": "configure"}); pCode != http.StatusMethodNotAllowed {
		lcClosed.stop()
		t.Fatalf("expected 405 on POST /api/v2/alerts, got %d", pCode)
	}
	lcClosed.stop()

	// Phase 2: SYNAPSE_METRICS_TOKEN set -> unauthenticated GET returns 401; Bearer token returns 200 OpenMetrics & JSON.
	const liveMetricsToken = "syn_live_cli_metrics_token_2026_abcdef"
	t.Setenv(api.MetricsTokenEnvVar, "  "+liveMetricsToken+"  ")
	lcOpen := startLiveCore(t, []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", dataDir,
		"--modules", "none",
		"--gateway-control-url", "",
	})
	defer lcOpen.stop()

	unauthResp, err := http.Get(lcOpen.baseURL + "/api/v2/metrics")
	if err != nil {
		t.Fatal(err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token when SYNAPSE_METRICS_TOKEN is set, got %d", unauthResp.StatusCode)
	}

	reqProm, _ := http.NewRequest(http.MethodGet, lcOpen.baseURL+"/api/v2/metrics", nil)
	reqProm.Header.Set("Authorization", "Bearer "+liveMetricsToken)
	promResp, err := http.DefaultClient.Do(reqProm)
	if err != nil {
		t.Fatal(err)
	}
	promBytes, _ := io.ReadAll(promResp.Body)
	_ = promResp.Body.Close()
	if promResp.StatusCode != http.StatusOK || !strings.Contains(string(promBytes), "synapse_audit_entries_total") {
		t.Fatalf("expected 200 Prometheus text on live CLI, got %d (%s)", promResp.StatusCode, string(promBytes))
	}

	reqJSON, _ := http.NewRequest(http.MethodGet, lcOpen.baseURL+"/api/v2/metrics?format=json", nil)
	reqJSON.Header.Set("X-Synapse-Metrics-Token", liveMetricsToken)
	jsonResp, err := http.DefaultClient.Do(reqJSON)
	if err != nil {
		t.Fatal(err)
	}
	jsonBytes, _ := io.ReadAll(jsonResp.Body)
	_ = jsonResp.Body.Close()
	if jsonResp.StatusCode != http.StatusOK || !strings.Contains(string(jsonBytes), `"counts":`) {
		t.Fatalf("expected 200 JSON metrics on live CLI, got %d (%s)", jsonResp.StatusCode, string(jsonBytes))
	}
}
