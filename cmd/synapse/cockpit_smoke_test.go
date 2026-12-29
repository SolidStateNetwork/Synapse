package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func smokeRequest(t *testing.T, client *http.Client, method, url string, body any, cookie *http.Cookie, csrf string) (int, http.Header, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set(auth.CSRFHeaderName, csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, resp.Header, data
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestCockpitCompiledBinarySmoke(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping compiled binary smoke test in -short mode")
	}
	tmp := t.TempDir()
	binPath := filepath.Join(tmp, "synapse-cockpit-smoke")
	buildSynapseBinary(t, binPath, "v2.5.1")

	dataDir := t.TempDir()
	// Pre-seed deterministic telemetry in SQLite before starting the daemon.
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	pStart := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Minute)
	pEnd := time.Now().UTC().Add(-1 * time.Minute).Truncate(time.Minute)
	sampleTS := pStart.Add(30 * time.Minute).Format(time.RFC3339)
	if _, err := st.WriterDB().ExecContext(context.Background(),
		`INSERT INTO ai_provider_usage(scope,provider_id,provider_kind,model,total_tokens,estimated_cost_usd,recorded_at)
		 VALUES (?,?,?,?,?,?,?)`,
		"chat", "prov-smoke", "openai_compat", "gpt-smoke", 100, 0.75, sampleTS,
	); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	if _, err := st.WriterDB().ExecContext(context.Background(),
		`INSERT INTO health_host_metrics(node_id,ts,online,cpu_percent,ram_percent,disk_percent,containers_total,containers_healthy)
		 VALUES (?,?,1,?,?,?,?,?)`,
		"node-1", sampleTS, 42.5, 58.0, 31.2, 3, 3,
	); err != nil {
		_ = st.Close()
		t.Fatal(err)
	}
	_ = st.Close()

	// Loopback fake cockpit runtime & fake LiteLLM server.
	fakeRuntime := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/approval/verify":
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["approval_id"] == "appr-smoke" {
				_, _ = w.Write([]byte(`{"approved":true}`))
				return
			}
			_, _ = w.Write([]byte(`{"approved":false}`))
		case "/services/apply", "/upgrades/apply":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fakeRuntime.Close()

	gwSecret := "sk-smoke-secret-never-leak-77"
	fakeLiteLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+gwSecret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/health" {
			_, _ = w.Write([]byte(`{"status":"healthy"}`))
			return
		}
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[{"id":"smoke-model-a"},{"id":"smoke-model-b"}]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer fakeLiteLLM.Close()

	addr := freeSmokeLoopbackAddr(t)
	baseURL := "http://" + addr
	srvCtx, srvCancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(srvCtx, binPath, "--listen", addr, "--data-dir", dataDir, "--modules", "none")
	cmd.Env = append(os.Environ(),
		CockpitFakeRuntimeURLEnvVar+"="+fakeRuntime.URL,
		CockpitAllowLoopbackHTTPEnvVar+"=1",
	)
	var srvOut, srvErr safeBuffer
	cmd.Stdout = &srvOut
	cmd.Stderr = &srvErr
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		srvCancel()
		t.Fatal(err)
	}
	stopped := false
	stopServer := func() {
		if stopped {
			return
		}
		stopped = true
		srvCancel()
		_ = cmd.Wait()
	}
	t.Cleanup(stopServer)

	client := &http.Client{Timeout: 5 * time.Second}
	healthy := false
	for range 150 {
		if resp, err := client.Get(baseURL + "/healthz"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				healthy = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !healthy {
		stopServer()
		t.Fatalf("daemon did not become healthy; stderr=%s", srvErr.String())
	}

	setupTokenRaw, err := os.ReadFile(filepath.Join(dataDir, ".synapse-setup.token"))
	if err != nil {
		t.Fatalf("read setup token: %v", err)
	}
	code, _, body := smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/auth/setup", map[string]string{
		"setup_token": strings.TrimSpace(string(setupTokenRaw)),
		"username":    "admin",
		"password":    "StrongSmokeAdmin!2026",
	}, nil, "")
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("setup admin failed: %d %s", code, string(body))
	}
	reqLogin, _ := http.NewRequest(http.MethodPost, baseURL+"/api/v2/auth/login", bytes.NewBufferString(`{"username":"admin","password":"StrongSmokeAdmin!2026"}`))
	reqLogin.Header.Set("Content-Type", "application/json")
	loginResp, err := client.Do(reqLogin)
	if err != nil {
		t.Fatal(err)
	}
	loginBody, _ := io.ReadAll(loginResp.Body)
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginResp.StatusCode, string(loginBody))
	}
	var loginMap map[string]any
	_ = json.Unmarshal(loginBody, &loginMap)
	admCookie := loginResp.Cookies()[0]
	admCSRF := loginMap["csrf_token"].(string)

	var allHTTP strings.Builder
	// 1. Charts 200.
	code, _, body = smokeRequest(t, client, http.MethodGet, baseURL+"/api/v2/cockpit/charts?metric=cpu_percent&window=6h", nil, admCookie, "")
	allHTTP.Write(body)
	if code != http.StatusOK {
		t.Fatalf("charts failed: %d %s", code, string(body))
	}
	// 2. sshd.service anti-lockout -> 422 even with approval_id.
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/services", map[string]any{
		"id": "svc-ssh", "project_id": "proj-1", "node_id": "node-1", "unit_name": "sshd.service", "display_name": "SSH",
	}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusCreated {
		t.Fatalf("register sshd: %d %s", code, string(body))
	}
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/services/svc-ssh/action", map[string]any{
		"action": "restart", "approval_id": "appr-smoke",
	}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("sshd anti-lockout: expected 422, got %d %s", code, string(body))
	}
	// 3. nginx.service reload 200, restart 409 -> 200.
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/services", map[string]any{
		"id": "svc-web", "project_id": "proj-1", "node_id": "node-1", "unit_name": "nginx.service", "display_name": "Web",
	}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusCreated {
		t.Fatalf("register nginx: %d %s", code, string(body))
	}
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/services/svc-web/action", map[string]any{"action": "reload"}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusOK || !strings.Contains(string(body), "chk-") {
		t.Fatalf("nginx reload: %d %s", code, string(body))
	}
	if code, _, _ = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/services/svc-web/action", map[string]any{"action": "restart"}, admCookie, admCSRF); code != http.StatusConflict {
		t.Fatalf("nginx restart unapproved: expected 409, got %d", code)
	}
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/services/svc-web/action", map[string]any{"action": "restart", "approval_id": "appr-smoke"}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusOK || !strings.Contains(string(body), "chk-") {
		t.Fatalf("nginx restart approved: %d %s", code, string(body))
	}
	// 4. Upgrade plan 409 -> 200 -> 409 re-apply & delete.
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/upgrades", map[string]any{
		"id": "upg-smoke", "project_id": "proj-1", "node_id": "node-1", "mode": "security_only", "reboot_policy": "never", "packages": []string{"nginx"},
	}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusCreated {
		t.Fatalf("create upgrade: %d %s", code, string(body))
	}
	if code, _, _ = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/upgrades/upg-smoke/apply", map[string]any{}, admCookie, admCSRF); code != http.StatusConflict {
		t.Fatalf("apply unapproved: expected 409, got %d", code)
	}
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/upgrades/upg-smoke/apply", map[string]any{"approval_id": "appr-smoke"}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusOK || !strings.Contains(string(body), "chk-") {
		t.Fatalf("apply approved: %d %s", code, string(body))
	}
	if code, _, _ = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/upgrades/upg-smoke/apply", map[string]any{"approval_id": "appr-smoke"}, admCookie, admCSRF); code != http.StatusConflict {
		t.Fatalf("re-apply applied: expected 409, got %d", code)
	}
	if code, _, _ = smokeRequest(t, client, http.MethodDelete, baseURL+"/api/v2/cockpit/upgrades/upg-smoke", nil, admCookie, admCSRF); code != http.StatusConflict {
		t.Fatalf("delete applied: expected 409, got %d", code)
	}
	// 5. Write-only LiteLLM gateway probe -> 200 with zero leak.
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/gateways", map[string]any{
		"id": "gw-smoke", "kind": "litellm", "display_name": "Smoke GW", "base_url": fakeLiteLLM.URL, "api_key": gwSecret, "allow_loopback_http": true,
	}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusCreated {
		t.Fatalf("create gw: %d %s", code, string(body))
	}
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/cockpit/gateways/gw-smoke/probe", nil, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusOK || !strings.Contains(string(body), "smoke-model-a") {
		t.Fatalf("probe gw: %d %s", code, string(body))
	}
	// 6. HTTP + CLI JSON/CSV content_hash parity.
	fromStr, toStr := pStart.Format(time.RFC3339), pEnd.Format(time.RFC3339)
	code, _, body = smokeRequest(t, client, http.MethodPost, baseURL+"/api/v2/usage-export", map[string]any{
		"tenant_id": "acme", "period_start": fromStr, "period_end": toStr, "format": "json",
	}, admCookie, admCSRF)
	allHTTP.Write(body)
	if code != http.StatusCreated {
		t.Fatalf("post usage export: %d %s", code, string(body))
	}
	_, hdrJSON, rawJSON := smokeRequest(t, client, http.MethodGet, baseURL+"/api/v2/usage-export/download?format=json&tenant_id=acme&period_start="+fromStr+"&period_end="+toStr, nil, admCookie, "")
	_, hdrCSV, rawCSV := smokeRequest(t, client, http.MethodGet, baseURL+"/api/v2/usage-export/download?format=csv&tenant_id=acme&period_start="+fromStr+"&period_end="+toStr, nil, admCookie, "")
	stopServer()

	cliJSON, cliErr, err := runBin(t, binPath, nil, "usage", "export", "--data-dir", dataDir, "--tenant-id", "acme", "--from", fromStr, "--to", toStr, "--format", "json")
	if err != nil {
		t.Fatalf("cli json export failed: %v stderr=%s", err, cliErr)
	}
	cliCSV, cliErr, err := runBin(t, binPath, nil, "usage", "export", "--data-dir", dataDir, "--tenant-id", "acme", "--from", fromStr, "--to", toStr, "--format", "csv")
	if err != nil {
		t.Fatalf("cli csv export failed: %v stderr=%s", err, cliErr)
	}
	if sha256Hex(rawJSON) != hdrJSON.Get("X-Synapse-Content-SHA256") || sha256Hex([]byte(cliJSON)) != sha256Hex(rawJSON) {
		t.Fatalf("JSON content_hash parity mismatch between HTTP and CLI")
	}
	if sha256Hex(rawCSV) != hdrCSV.Get("X-Synapse-Content-SHA256") || sha256Hex([]byte(cliCSV)) != sha256Hex(rawCSV) {
		t.Fatalf("CSV content_hash parity mismatch between HTTP and CLI")
	}

	// 7. Audit verification + leak scan across HTTP, stdout, stderr, and cockpit SQLite tables.
	audOut, audErr, err := runBin(t, binPath, nil, "--data-dir", dataDir, "--verify-audit")
	if err != nil || !strings.Contains(audOut, `"valid":true`) {
		t.Fatalf("--verify-audit failed: err=%v out=%s stderr=%s", err, audOut, audErr)
	}
	for _, needle := range []string{gwSecret, fakeLiteLLM.URL} {
		if strings.Contains(allHTTP.String(), needle) || strings.Contains(srvOut.String(), needle) || strings.Contains(srvErr.String(), needle) {
			t.Fatalf("secret/URL sentinel leaked in HTTP/stdout/stderr: %s", needle)
		}
	}
	stCheck, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer stCheck.Close()
	for _, tbl := range []string{"cockpit_service_units", "cockpit_upgrade_plans", "cockpit_gateway_checks", "erp_usage_exports", "audit_logs", "events"} {
		rows, qErr := stCheck.ReaderDB().QueryContext(context.Background(), "SELECT * FROM "+tbl)
		if qErr != nil {
			t.Fatal(qErr)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			_ = rows.Scan(ptrs...)
			rowStr := string(mustMarshal(vals))
			if strings.Contains(rowStr, gwSecret) || strings.Contains(rowStr, fakeLiteLLM.URL) {
				_ = rows.Close()
				t.Fatalf("secret/URL sentinel leaked in table %s", tbl)
			}
		}
		_ = rows.Close()
	}
}

func mustMarshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
