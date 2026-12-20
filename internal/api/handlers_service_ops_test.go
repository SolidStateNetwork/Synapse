package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
)

func TestServiceOpsAuthRBACMethodGuardAndProjectIDValidation(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)
	dataDir := h.store.DataDir()
	h.server.deps.Config.DataDir = dataDir

	// 1. Unauthenticated requests return 401 across GET and mutating methods.
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := h.doJSON(t, method, "/api/v2/service-ops", nil, nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s /api/v2/service-ops = %d %s, want 401", method, rec.Code, rec.Body.String())
		}
	}

	// 2. Non-GET methods return 405 (Allow: GET) for both admin and operator with P6/P7 + /api/v2/logs/* + /api/v2/health/hosts* guidance.
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, actor := range []struct {
			name    string
			cookie  *http.Cookie
			headers map[string]string
		}{
			{name: "admin_csrf", cookie: adminCookie, headers: map[string]string{auth.CSRFHeaderName: adminCSRF}},
			{name: "admin_no_csrf", cookie: adminCookie},
			{name: "operator_csrf", cookie: opCookie, headers: map[string]string{auth.CSRFHeaderName: opCSRF}},
		} {
			t.Run(method+"_"+actor.name, func(t *testing.T) {
				rec := h.doJSON(t, method, "/api/v2/service-ops", map[string]any{"action": "deploy_git_stack"}, actor.cookie, actor.headers)
				if rec.Code != http.StatusMethodNotAllowed {
					t.Fatalf("%s /api/v2/service-ops (%s) = %d %s, want 405", method, actor.name, rec.Code, rec.Body.String())
				}
				if allow := rec.Header().Get("Allow"); allow != http.MethodGet {
					t.Fatalf("Allow = %q, want GET", allow)
				}
				body := decodeMap(t, rec)
				errMsg, _ := body["error"].(string)
				for _, expected := range []string{"P7", "/api/v2/firewall", "/api/v2/checkpoints", "/api/v2/logs/", "/api/v2/health/hosts"} {
					if !strings.Contains(errMsg, expected) {
						t.Fatalf("405 message %q missing %q", errMsg, expected)
					}
				}
			})
		}
	}

	// 3. Invalid project_id values return 400.
	for _, bad := range []string{"..", "../secret", "proj/sub", `proj\sub`, "proj..bad", "a", "-bad", "UpperCase", "under_score", "   ", "a" + strings.Repeat("b", 64)} {
		rec := h.doJSON(t, http.MethodGet, "/api/v2/service-ops?project_id="+url.QueryEscape(bad), nil, opCookie, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid project_id %q = %d %s, want 400", bad, rec.Code, rec.Body.String())
		}
	}

	// 4. Default GET works for both admin and operator with clean empty defaults and zero directory creation on disk.
	for _, cookie := range []*http.Cookie{adminCookie, opCookie} {
		rec := h.doJSON(t, http.MethodGet, "/api/v2/service-ops", nil, cookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("default GET /api/v2/service-ops = %d %s, want 200", rec.Code, rec.Body.String())
		}
		var resp struct {
			OK              bool                      `json:"ok"`
			Mode            string                    `json:"mode"`
			ProjectID       string                    `json:"project_id"`
			Sources         ServiceOpsSources         `json:"sources"`
			Domains         map[string]any            `json:"domains"`
			SelfHealing     ServiceSelfHealingView    `json:"self_healing"`
			ServiceLinks    []ServiceLinkView         `json:"service_links"`
			CronJobs        []CronJobView             `json:"cron_jobs"`
			GitStacks       []GitStackView            `json:"git_stacks"`
			NativeEndpoints ServiceOpsNativeEndpoints `json:"native_endpoints"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode default service-ops: %v", err)
		}
		if !resp.OK || resp.Mode != "read-only" || resp.ProjectID != "default-project" {
			t.Fatalf("unexpected header: %+v", resp)
		}
		if resp.Sources.Domains != "default" || resp.Sources.SelfHealing != "default" ||
			resp.Sources.ServiceLinks != "default" || resp.Sources.CronJobs != "default" || resp.Sources.GitStacks != "default" {
			t.Fatalf("unexpected default sources: %+v", resp.Sources)
		}
		if !resp.SelfHealing.Policy.Enabled || resp.SelfHealing.Policy.MaxLatencyMS != 1500 ||
			resp.SelfHealing.Policy.FailureThreshold != 2 || resp.SelfHealing.Policy.CooldownSeconds != 10 ||
			len(resp.Domains) != 0 || len(resp.SelfHealing.Events) != 0 ||
			len(resp.ServiceLinks) != 0 || len(resp.CronJobs) != 0 || len(resp.GitStacks) != 0 {
			t.Fatalf("unexpected default views: %+v", resp)
		}
		if resp.NativeEndpoints.LogsQuery != "/api/v2/logs/query" ||
			resp.NativeEndpoints.HostMetrics != "/api/v2/health/hosts" ||
			resp.NativeEndpoints.HealthMonitors != "/api/v2/health" {
			t.Fatalf("unexpected native_endpoints: %+v", resp.NativeEndpoints)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "projects", "default-project")); !os.IsNotExist(err) {
		t.Fatalf("GET /api/v2/service-ops must not create directories on disk")
	}
}

func TestServiceOpsSanitizationSecretScrubbingCapsBackupAndSymlinkJail(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, _, opCookie, _ := bootstrapAdminAndOperator(t, h)
	dataDir := h.store.DataDir()
	h.server.deps.Config.DataDir = dataDir

	const (
		leakedPAT        = "gh" + "p_DoNotLeakGitHubPersonalToken12345"
		leakedFinePAT    = "github_" + "pat_DoNotLeakFineGrainedToken123456"
		leakedOpenAI     = "s" + "k-proj-DoNotLeakOpenAISecretKey987654"
		leakedBearer     = "SuperSecretBearerJWT998877"
		leakedSynSetup   = "syn_setup_DoNotLeakSetupToken123"
		leakedPassword   = "UltraSecretDBPass2026"
		leakedCronCmd    = "PGPASSWORD=InlineCronSecret999 pg_dump -U admin prod"
		leakedStartCmd   = "APP_SECRET=InlineStackStartSecret888 node server.js"
		leakedWebhookSHA = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
		leakedWebhookPre = "syn_git_preview_secret"
	)
	pemMarker := "-----BEGIN " + "RSA PRIVATE" + " KEY-----"

	projDir := filepath.Join(dataDir, "projects", "prod-ops")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Domains.json (normalizes uppercase domain, validates port 1..65535 & tls_status).
	domainsRaw, _ := json.Marshal(map[string]any{
		"api-svc": map[string]any{
			"service_id": "api-svc",
			"port":       4050,
			"domain":     "  API.Example.COM  ",
			"auto_tls":   true,
			"tls_status": "ISSUED_AUTO_TLS",
			"updated_at": "2026-12-18T12:00:00Z",
		},
		"bad-port": map[string]any{
			"service_id": "bad-port",
			"port":       70000,
			"domain":     "bad.example.com",
		},
	})
	if err := os.WriteFile(filepath.Join(projDir, "Domains.json"), domainsRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. SelfHealing.json (55 events -> capped at 50; log_snapshot & runbook_steps scrubbed).
	shEvents := make([]map[string]any, 0, 55)
	for i := range 55 {
		shEvents = append(shEvents, map[string]any{
			"id":           fmt.Sprintf("sh-%02d", i),
			"project_id":   "prod-ops",
			"node_id":      "node-1",
			"service_id":   "api-svc",
			"service_name": "API Service",
			"port":         4050,
			"trigger":      "auto_watchdog",
			"status":       "RECOVERED",
			"mttr_ms":      210,
			"http_status":  200,
			"latency_ms":   15,
			"log_snapshot": []string{
				"Authorization: Bearer " + leakedBearer,
				"Tokens " + leakedSynSetup + " " + leakedFinePAT + " " + leakedOpenAI,
				"Config password=" + leakedPassword + " api_key=" + leakedPAT,
				pemMarker,
			},
			"runbook_steps": []map[string]any{
				{"step": "1. Restart", "detail": "Restarted with secret=" + leakedPassword + " token=" + leakedBearer, "elapsed_ms": 120},
			},
			"timestamp": "2026-12-18T12:01:00Z",
		})
	}
	shRaw, _ := json.Marshal(map[string]any{
		"policy": map[string]any{
			"enabled":               false,
			"max_latency_ms":        2200,
			"failure_threshold":     4,
			"cooldown_seconds":      30,
			"capture_forensic_logs": false,
			"notify_watchdog":       true,
		},
		"events": shEvents,
	})
	if err := os.WriteFile(filepath.Join(projDir, "SelfHealing.json"), shRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. ServiceLinks.json (105 links -> capped at 100, supporting snake_case and legacy camelCase).
	links := make([]map[string]any, 0, 105)
	for i := range 105 {
		if i == 0 {
			links = append(links, map[string]any{
				"id":             "legacy-link-0",
				"fromServiceId":  "web-ui",
				"toServiceId":    "api-svc",
				"from_port":      3000,
				"to_port":        4050,
				"protocol":       "HTTP REST",
				"healthy":        true,
				"latency_ms":     4,
				"last_probed_at": "2026-12-18T12:02:00Z",
			})
			continue
		}
		links = append(links, map[string]any{
			"id":              fmt.Sprintf("lnk-%03d", i),
			"from_service_id": "api-svc",
			"to_service_id":   "db-svc",
			"from_port":       4050,
			"to_port":         5432,
			"protocol":        "TCP",
			"status":          "healthy",
			"last_latency_ms": 2,
			"last_checked_at": "2026-12-18T12:02:00Z",
		})
	}
	linksRaw, _ := json.Marshal(links)
	if err := os.WriteFile(filepath.Join(projDir, "ServiceLinks.json"), linksRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. CronJobs.json (105 jobs -> capped at 100, raw command never serialized, last_output scrubbed & <= 240 chars).
	cronJobs := make([]map[string]any, 0, 105)
	for i := range 105 {
		cronJobs = append(cronJobs, map[string]any{
			"id":               fmt.Sprintf("cron-%03d", i),
			"name":             "DB Backup Runbook",
			"cron_expression":  "0 * * * *",
			"node_id":          "node-1",
			"command":          leakedCronCmd,
			"enabled":          true,
			"last_run_at":      "2026-12-18T12:03:00Z",
			"last_exit_code":   0,
			"last_duration_ms": 55,
			"last_output":      "Auth Bearer " + leakedBearer + " password=" + leakedPassword + " " + strings.Repeat("Z", 300),
		})
	}
	cronRaw, _ := json.Marshal(cronJobs)
	if err := os.WriteFile(filepath.Join(projDir, "CronJobs.json"), cronRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. GitStacks.json (105 stacks -> capped at 100, URL userinfo stripped, webhook hashes & start_command omitted).
	stacks := make([]map[string]any, 0, 105)
	for i := range 105 {
		stacks = append(stacks, map[string]any{
			"stack_id":              fmt.Sprintf("stack-%03d", i),
			"name":                  "Billing Stack",
			"repo_url":              "https://deploy:" + leakedPAT + "@git.example.com/org/billing.git",
			"branch":                "main",
			"node_id":               "node-1",
			"port":                  8085,
			"category":              "backend",
			"compose_path":          "docker-compose.yml",
			"start_command":         leakedStartCmd,
			"injected_secret_keys":  []string{"DB_URL", "STRIPE_KEY"},
			"webhook_token_sha256":  leakedWebhookSHA,
			"webhook_token_preview": leakedWebhookPre,
			"last_commit":           "abcdef1",
			"last_deployed_at":      "2026-12-18T12:04:00Z",
			"status":                "deployed",
			"last_output":           "secret=" + leakedPassword,
		})
	}
	stacksRaw, _ := json.Marshal(stacks)
	if err := os.WriteFile(filepath.Join(projDir, "GitStacks.json"), stacksRaw, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, cookie := range []*http.Cookie{adminCookie, opCookie} {
		rec := h.doJSON(t, http.MethodGet, "/api/v2/service-ops?project_id=prod-ops", nil, cookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v2/service-ops?project_id=prod-ops = %d %s", rec.Code, rec.Body.String())
		}
		bodyStr := rec.Body.String()
		for _, secret := range []string{
			leakedPAT, leakedFinePAT, leakedOpenAI, leakedBearer, leakedSynSetup,
			leakedPassword, leakedCronCmd, "InlineCronSecret999", leakedStartCmd, "InlineStackStartSecret888",
			leakedWebhookSHA, leakedWebhookPre, pemMarker,
			`"webhook_token_sha256"`, `"webhook_token_preview"`, `"start_command"`, `"command":`,
		} {
			if strings.Contains(bodyStr, secret) {
				t.Fatalf("CRITICAL SECRET LEAK in /api/v2/service-ops: found %q in %s", secret, bodyStr)
			}
		}

		var resp struct {
			Sources      ServiceOpsSources            `json:"sources"`
			Domains      map[string]ServiceDomainView `json:"domains"`
			SelfHealing  ServiceSelfHealingView       `json:"self_healing"`
			ServiceLinks []ServiceLinkView            `json:"service_links"`
			CronJobs     []CronJobView                `json:"cron_jobs"`
			GitStacks    []GitStackView               `json:"git_stacks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode sanitized service-ops: %v", err)
		}
		if resp.Sources.Domains != "file" || resp.Sources.SelfHealing != "file" ||
			resp.Sources.ServiceLinks != "file" || resp.Sources.CronJobs != "file" || resp.Sources.GitStacks != "file" {
			t.Fatalf("expected all sources=file, got %+v", resp.Sources)
		}
		if len(resp.Domains) != 1 || resp.Domains["api-svc"].Domain != "api.example.com" {
			t.Fatalf("unexpected sanitized domains: %+v", resp.Domains)
		}
		if resp.SelfHealing.Policy.Enabled || len(resp.SelfHealing.Events) != 50 {
			t.Fatalf("expected policy.enabled=false and 50 events, got %+v", resp.SelfHealing)
		}
		if len(resp.ServiceLinks) != 100 || resp.ServiceLinks[0].FromServiceID != "web-ui" || resp.ServiceLinks[0].Status != "healthy" {
			t.Fatalf("unexpected service_links: len=%d first=%+v", len(resp.ServiceLinks), resp.ServiceLinks[0])
		}
		if len(resp.CronJobs) != 100 || !resp.CronJobs[0].CommandConfigured || len([]rune(resp.CronJobs[0].LastOutput)) > 240 {
			t.Fatalf("unexpected cron_jobs: len=%d first=%+v", len(resp.CronJobs), resp.CronJobs[0])
		}
		if len(resp.GitStacks) != 100 || resp.GitStacks[0].RepoURL != "https://git.example.com/org/billing.git" ||
			!resp.GitStacks[0].WebhookTokenConfigured || len(resp.GitStacks[0].InjectedSecretKeys) != 2 {
			t.Fatalf("unexpected git_stacks: len=%d first=%+v", len(resp.GitStacks), resp.GitStacks[0])
		}
	}

	// 6. Backup (.bak) fallback on corrupt primary + >2 MiB oversized rejection + zero disk mutation.
	bakDir := filepath.Join(dataDir, "projects", "bak-ops")
	if err := os.MkdirAll(bakDir, 0o700); err != nil {
		t.Fatal(err)
	}
	corruptBytes := []byte("{corrupt-domains")
	corruptPrimary := filepath.Join(bakDir, "Domains.json")
	if err := os.WriteFile(corruptPrimary, corruptBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	// List-format Domains.json.bak to verify list input support too.
	if err := os.WriteFile(filepath.Join(bakDir, "Domains.json.bak"), []byte(`[{"service_id":"edge","port":443,"domain":"EDGE.EXAMPLE.COM","auto_tls":false}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	hugeCron := []byte(`[{"id":"huge","name":"` + strings.Repeat("A", (2<<20)+64) + `"}]`)
	if err := os.WriteFile(filepath.Join(bakDir, "CronJobs.json"), hugeCron, 0o600); err != nil {
		t.Fatal(err)
	}

	bakRec := h.doJSON(t, http.MethodGet, "/api/v2/service-ops?project_id=bak-ops", nil, opCookie, nil)
	if bakRec.Code != http.StatusOK {
		t.Fatalf("GET bak-ops = %d %s", bakRec.Code, bakRec.Body.String())
	}
	if !strings.Contains(bakRec.Body.String(), `"domains":"backup"`) ||
		!strings.Contains(bakRec.Body.String(), `"cron_jobs":"default"`) ||
		!strings.Contains(bakRec.Body.String(), `"tls_status":"LOCAL_PROXY"`) {
		t.Fatalf("unexpected backup/oversized fallback body: %s", bakRec.Body.String())
	}
	if diskAfter, err := os.ReadFile(corruptPrimary); err != nil || !bytes.Equal(diskAfter, corruptBytes) {
		t.Fatalf("corrupt primary file was mutated on disk")
	}

	// 7. Symlink escape rejection (both symlinked project dir and symlinked JSON file outside projects/).
	t.Run("symlink_escape_rejected", func(t *testing.T) {
		outsideDir := t.TempDir()
		outsideDomains := filepath.Join(outsideDir, "Domains.json")
		if err := os.WriteFile(outsideDomains, []byte(`{"escaped":{"service_id":"escaped","port":80,"domain":"escaped.example.invalid"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		symProj := filepath.Join(dataDir, "projects", "sym-proj")
		if err := os.Symlink(outsideDir, symProj); err != nil {
			t.Skipf("os.Symlink unsupported in current environment: %v", err)
		}
		recDir := h.doJSON(t, http.MethodGet, "/api/v2/service-ops?project_id=sym-proj", nil, adminCookie, nil)
		if recDir.Code != http.StatusOK || strings.Contains(recDir.Body.String(), "escaped.example.invalid") || !strings.Contains(recDir.Body.String(), `"domains":"default"`) {
			t.Fatalf("symlinked project dir escaped jail: %d %s", recDir.Code, recDir.Body.String())
		}

		fileJailDir := filepath.Join(dataDir, "projects", "sym-file")
		if err := os.MkdirAll(fileJailDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideDomains, filepath.Join(fileJailDir, "Domains.json")); err != nil {
			t.Fatal(err)
		}
		recFile := h.doJSON(t, http.MethodGet, "/api/v2/service-ops?project_id=sym-file", nil, adminCookie, nil)
		if recFile.Code != http.StatusOK || strings.Contains(recFile.Body.String(), "escaped.example.invalid") || !strings.Contains(recFile.Body.String(), `"domains":"default"`) {
			t.Fatalf("symlinked Domains.json escaped jail: %d %s", recFile.Code, recFile.Body.String())
		}
	})

	// 8. Direct unit coverage of sanitizeGitRepoURL & redactIPLiterals edge cases.
	if got := sanitizeGitRepoURL("deploy:secret123@git.example.com:org/repo.git"); got != "git.example.com:org/repo.git" {
		t.Fatalf("SCP user:pass strip = %q", got)
	}
	if got := sanitizeGitRepoURL("git@github.com:org/repo.git"); got != "git@github.com:org/repo.git" {
		t.Fatalf("SCP git@ preserved = %q", got)
	}
	if got := sanitizeGitRepoURL("https://user:secret@%zz/org/repo.git"); strings.Contains(got, "secret") {
		t.Fatalf("malformed URL userinfo leaked: %q", got)
	}
	if got := sanitizeGitRepoURL(""); got != "" {
		t.Fatalf("empty repo URL = %q", got)
	}
	if got := redactIPLiterals("cidr 192.0.2.0/24 host (203.0.113.5:8443) v2.5.1"); strings.Contains(got, "192.0.2.0") || strings.Contains(got, "203.0.113.5") || !strings.Contains(got, "v2.5.1") {
		t.Fatalf("unexpected redactIPLiterals output: %q", got)
	}
}
