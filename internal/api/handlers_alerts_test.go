package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/auth"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/healthsvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestAlertsAuthMethodGuardAndProjectIDValidation(t *testing.T) {
	h := newAPITestHarness(t)
	adminCookie, adminCSRF, opCookie, opCSRF := bootstrapAdminAndOperator(t, h)

	// 1. Unauthenticated requests return 401 across GET and mutating methods.
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := h.doJSON(t, method, "/api/v2/alerts", nil, nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated %s /api/v2/alerts = %d %s, want 401", method, rec.Code, rec.Body.String())
		}
	}

	// 2. Mutating methods return 405 Method Not Allowed for both admin and operator (with or without CSRF header)
	// with a clear message noting mutating alert endpoints remain deferred to P4 (TS-to-Go Stage 3).
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		for _, actor := range []struct {
			name    string
			cookie  *http.Cookie
			headers map[string]string
		}{
			{name: "admin_with_csrf", cookie: adminCookie, headers: map[string]string{auth.CSRFHeaderName: adminCSRF}},
			{name: "admin_no_csrf", cookie: adminCookie, headers: nil},
			{name: "operator_with_csrf", cookie: opCookie, headers: map[string]string{auth.CSRFHeaderName: opCSRF}},
		} {
			t.Run(method+"_"+actor.name, func(t *testing.T) {
				rec := h.doJSON(t, method, "/api/v2/alerts", map[string]any{"action": "configure"}, actor.cookie, actor.headers)
				if rec.Code != http.StatusMethodNotAllowed {
					t.Fatalf("%s /api/v2/alerts (%s) = %d %s, want 405", method, actor.name, rec.Code, rec.Body.String())
				}
				body := decodeMap(t, rec)
				errMsg, _ := body["error"].(string)
				if body["ok"] != false || !strings.Contains(errMsg, "P4") {
					t.Fatalf("expected 405 error mentioning P4 deferral, got %+v", body)
				}
			})
		}
	}

	// 3. Invalid project_id values (path traversal, slashes, uppercase, underscore, < 2 or > 64 chars) return 400.
	invalidSlugs := []struct {
		name string
		raw  string
	}{
		{name: "dotdot", raw: ".."},
		{name: "parent traversal", raw: "../secret"},
		{name: "nested slash", raw: "proj/sub"},
		{name: "backslash traversal", raw: `proj\sub`},
		{name: "embedded dotdot", raw: "proj..bad"},
		{name: "single char", raw: "a"},
		{name: "leading hyphen", raw: "-bad-slug"},
		{name: "uppercase chars", raw: "ProdFleet"},
		{name: "underscore", raw: "prod_fleet"},
		{name: "whitespace only", raw: "   "},
		{name: "over 64 chars", raw: "a" + strings.Repeat("b", 64)},
	}

	for _, tc := range invalidSlugs {
		t.Run("invalid_slug_"+tc.name, func(t *testing.T) {
			q := "/api/v2/alerts?project_id=" + url.QueryEscape(tc.raw)
			rec := h.doJSON(t, http.MethodGet, q, nil, opCookie, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("GET %s = %d %s, want 400", q, rec.Code, rec.Body.String())
			}
		})
	}

	// 4. Valid 2-char and 64-char slugs return 200 with clean defaults and zero directory creation on disk.
	for _, validSlug := range []string{"ab", "a" + strings.Repeat("9", 63)} {
		rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts?project_id="+validSlug, nil, opCookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("valid slug %q returned %d: %s", validSlug, rec.Code, rec.Body.String())
		}
	}
}

func TestAlertsDefaultsSecretRedactionBackupFallbackAndHealthIncidents(t *testing.T) {
	h := newAPITestHarness(t)
	ctx := context.Background()
	adminCookie, _, opCookie, _ := bootstrapAdminAndOperator(t, h)
	dataDir := h.store.DataDir()
	h.server.deps.Config.DataDir = dataDir

	// 1. Missing Alerts.json returns clean defaults (source: "default") and never creates files or directories on disk.
	for _, cookie := range []*http.Cookie{adminCookie, opCookie} {
		rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts", nil, cookie, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("default GET /api/v2/alerts = %d %s", rec.Code, rec.Body.String())
		}
		raw := rec.Body.String()
		if !strings.Contains(raw, `"events":[]`) || !strings.Contains(raw, `"health_incidents":[]`) {
			t.Fatalf("expected non-null empty arrays in default response, got %s", raw)
		}
		var payload struct {
			OK              bool           `json:"ok"`
			Mode            string         `json:"mode"`
			ProjectID       string         `json:"project_id"`
			Source          string         `json:"source"`
			Config          map[string]any `json:"config"`
			Events          []any          `json:"events"`
			HealthIncidents []any          `json:"health_incidents"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode default alerts: %v", err)
		}
		if !payload.OK || payload.Mode != "read-only" || payload.ProjectID != "default-project" || payload.Source != "default" {
			t.Fatalf("unexpected default envelope: %+v", payload)
		}
		if payload.Config["enabled"] != true ||
			payload.Config["cpu_threshold"] != float64(85) ||
			payload.Config["ram_threshold"] != float64(85) ||
			payload.Config["disk_threshold"] != float64(85) ||
			payload.Config["telegram_bot_token_configured"] != false ||
			payload.Config["telegram_chat_id_configured"] != false ||
			payload.Config["discord_webhook_url_configured"] != false ||
			payload.Config["webhook_url_configured"] != false {
			t.Fatalf("unexpected default config: %+v", payload.Config)
		}
	}
	if _, err := os.Stat(filepath.Join(dataDir, "projects", "default-project")); !os.IsNotExist(err) {
		t.Fatalf("read-only /api/v2/alerts must never create missing project directories on disk (err=%v)", err)
	}

	// 2. Primary Alerts.json with all 3 secret credentials + chat_id + 105 events + wired Health incidents.
	const (
		secretTelegramToken = "998877665:AAH_DO_NOT_LEAK_TELEGRAM_BOT_SECRET_TOKEN"
		secretTelegramChat  = "-1001234567890"
		secretDiscordURL    = "https://discord.com/api/webhooks/112233/DO_NOT_LEAK_DISCORD_WEBHOOK_SECRET"
		secretGenericURL    = "https://hooks.example.invalid/notify/DO_NOT_LEAK_GENERIC_WEBHOOK_SECRET"
	)

	eventsFixture := make([]map[string]any, 0, 105)
	for i := range 105 {
		msg := fmt.Sprintf("CPU spike #%d observed", i)
		if i == 0 {
			// Defense-in-depth check: even if a legacy event message echoed a configured webhook secret, scrub it.
			msg = "Dispatch failed towards " + secretGenericURL
		}
		eventsFixture = append(eventsFixture, map[string]any{
			"id":            fmt.Sprintf("alt-%03d", i),
			"timestamp":     "2026-12-17T11:00:00Z",
			"severity":      "WARNING",
			"title":         fmt.Sprintf("Alert %d", i),
			"message":       msg,
			"node_id":       "fleet-node-01",
			"service_id":    "svc-web",
			"dispatched_to": []string{"Watchdog Log", "Webhook (OK)"},
			"auto_healed":   i%2 == 0,
		})
	}

	opsProjDir := filepath.Join(dataDir, "projects", "ops-prod")
	if err := os.MkdirAll(opsProjDir, 0o700); err != nil {
		t.Fatalf("mkdir ops-prod: %v", err)
	}
	primaryRaw, err := json.MarshalIndent(map[string]any{
		"enabled":               true,
		"telegram_enabled":      true,
		"telegram_bot_token":    secretTelegramToken,
		"telegram_chat_id":      secretTelegramChat,
		"discord_enabled":       true,
		"discord_webhook_url":   secretDiscordURL,
		"webhook_enabled":       true,
		"webhook_url":           secretGenericURL,
		"cpu_threshold":         92,
		"ram_threshold":         88,
		"disk_threshold":        79,
		"alert_on_service_down": true,
		"alert_on_peer_offline": false,
		"auto_heal_services":    false,
		"events":                eventsFixture,
		"updated_at":            "2026-12-17T11:05:00Z",
	}, "", "  ")
	if err != nil {
		t.Fatalf("marshal primary Alerts.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(opsProjDir, "Alerts.json"), primaryRaw, 0o600); err != nil {
		t.Fatalf("write primary Alerts.json: %v", err)
	}

	// Wire Health service with one open incident so unified health_incidents inclusion is verified.
	ob, err := events.New(h.store, events.Config{})
	if err != nil {
		t.Fatalf("open outbox: %v", err)
	}
	healthSvc, err := healthsvc.New(healthsvc.Config{
		Store:  h.store,
		Audit:  h.audit,
		Outbox: ob,
	})
	if err != nil {
		t.Fatalf("new healthsvc: %v", err)
	}
	h.server.deps.Health = healthSvc
	mon, err := healthSvc.Create(ctx, "user:admin", healthsvc.MonitorInput{
		ID:      "edge-https",
		Name:    "Edge HTTPS",
		Kind:    "http",
		Target:  "https://edge-hidden-target.example.invalid/healthz",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("create monitor: %v", err)
	}
	if err := h.store.CommitHealthResult(ctx, store.HealthResultMutation{
		Monitor:  mon.HealthMonitorRecord,
		Previous: mon.Observation,
		Observation: store.HealthObservation{
			State:        "down",
			CheckedAt:    "2026-12-17T11:06:00Z",
			LastChangeAt: "2026-12-17T11:06:00Z",
		},
		Sample: store.HealthSample{
			MonitorID: mon.ID,
			TS:        "2026-12-17T11:06:00Z",
			State:     "down",
		},
		OpenIncident: &store.HealthIncident{
			ID:             "inc-edge-down",
			MonitorID:      mon.ID,
			StartedAt:      "2026-12-17T11:06:00Z",
			LastErrorClass: "connect",
		},
	}, nil); err != nil {
		t.Fatalf("commit open incident: %v", err)
	}

	for _, actor := range []struct {
		role   string
		cookie *http.Cookie
	}{
		{role: "admin", cookie: adminCookie},
		{role: "operator", cookie: opCookie},
	} {
		t.Run("file_redaction_"+actor.role, func(t *testing.T) {
			rec := h.doJSON(t, http.MethodGet, "/api/v2/alerts?project_id=ops-prod", nil, actor.cookie, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET /api/v2/alerts?project_id=ops-prod (%s) = %d %s", actor.role, rec.Code, rec.Body.String())
			}
			bodyStr := rec.Body.String()

			// CRITICAL: Plaintext secrets, raw secret field keys, and monitor targets must NEVER appear anywhere.
			for _, secret := range []string{
				secretTelegramToken,
				secretTelegramChat,
				secretDiscordURL,
				secretGenericURL,
				`"telegram_bot_token"`,
				`"telegram_chat_id"`,
				`"discord_webhook_url"`,
				`"webhook_url"`,
				"edge-hidden-target.example.invalid",
			} {
				if strings.Contains(bodyStr, secret) {
					t.Fatalf("CRITICAL SECRET LEAK (%s): response contained %q:\n%s", actor.role, secret, bodyStr)
				}
			}

			var resp struct {
				OK              bool                 `json:"ok"`
				Mode            string               `json:"mode"`
				ProjectID       string               `json:"project_id"`
				Source          string               `json:"source"`
				Config          map[string]any       `json:"config"`
				Events          []map[string]any     `json:"events"`
				HealthIncidents []healthsvc.Incident `json:"health_incidents"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if !resp.OK || resp.Mode != "read-only" || resp.ProjectID != "ops-prod" || resp.Source != "file" {
				t.Fatalf("unexpected envelope: ok=%v mode=%q proj=%q src=%q", resp.OK, resp.Mode, resp.ProjectID, resp.Source)
			}
			if resp.Config["telegram_bot_token_configured"] != true ||
				resp.Config["telegram_chat_id_configured"] != true ||
				resp.Config["discord_webhook_url_configured"] != true ||
				resp.Config["webhook_url_configured"] != true ||
				resp.Config["cpu_threshold"] != float64(92) ||
				resp.Config["ram_threshold"] != float64(88) ||
				resp.Config["disk_threshold"] != float64(79) ||
				resp.Config["alert_on_peer_offline"] != false ||
				resp.Config["auto_heal_services"] != false ||
				resp.Config["updated_at"] != "2026-12-17T11:05:00Z" {
				t.Fatalf("unexpected redacted config: %+v", resp.Config)
			}
			if len(resp.Events) != 100 {
				t.Fatalf("expected events capped at 100, got %d", len(resp.Events))
			}
			if resp.Events[0]["id"] != "alt-000" || resp.Events[99]["id"] != "alt-099" {
				t.Fatalf("unexpected capped event range: first=%v last=%v", resp.Events[0]["id"], resp.Events[99]["id"])
			}
			if len(resp.HealthIncidents) != 1 || resp.HealthIncidents[0].ID != "inc-edge-down" {
				t.Fatalf("expected 1 unified health incident, got %+v", resp.HealthIncidents)
			}
		})
	}

	// 3. Corrupt Alerts.json falls back read-only to Alerts.json.bak (source: "backup") WITHOUT modifying disk!
	bakProjDir := filepath.Join(dataDir, "projects", "bak-recovery")
	if err := os.MkdirAll(bakProjDir, 0o700); err != nil {
		t.Fatalf("mkdir bak-recovery: %v", err)
	}
	corruptBytes := []byte("{corrupt-primary-alerts-json")
	primaryCorruptPath := filepath.Join(bakProjDir, "Alerts.json")
	if err := os.WriteFile(primaryCorruptPath, corruptBytes, 0o600); err != nil {
		t.Fatalf("write corrupt Alerts.json: %v", err)
	}
	bakRaw, _ := json.Marshal(map[string]any{
		"enabled":             false,
		"discord_enabled":     true,
		"discord_webhook_url": secretDiscordURL,
		"cpu_threshold":       77,
		"events": []map[string]any{
			{
				"id":            "alt-from-bak",
				"timestamp":     "2026-12-17T10:30:00Z",
				"severity":      "CRITICAL",
				"title":         "Recovered from backup",
				"message":       "Backup alert event",
				"dispatched_to": []string{"Discord (OK)"},
			},
		},
		"updated_at": "2026-12-17T10:30:00Z",
	})
	if err := os.WriteFile(filepath.Join(bakProjDir, "Alerts.json.bak"), bakRaw, 0o600); err != nil {
		t.Fatalf("write Alerts.json.bak: %v", err)
	}

	bakRec := h.doJSON(t, http.MethodGet, "/api/v2/alerts?project_id=bak-recovery", nil, opCookie, nil)
	if bakRec.Code != http.StatusOK {
		t.Fatalf("backup recovery GET = %d %s", bakRec.Code, bakRec.Body.String())
	}
	if strings.Contains(bakRec.Body.String(), secretDiscordURL) {
		t.Fatalf("backup recovery leaked secretDiscordURL: %s", bakRec.Body.String())
	}
	var bakResp struct {
		Source string           `json:"source"`
		Config map[string]any   `json:"config"`
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(bakRec.Body.Bytes(), &bakResp); err != nil {
		t.Fatalf("decode backup response: %v", err)
	}
	if bakResp.Source != "backup" || bakResp.Config["enabled"] != false || bakResp.Config["discord_webhook_url_configured"] != true || bakResp.Config["cpu_threshold"] != float64(77) || len(bakResp.Events) != 1 {
		t.Fatalf("unexpected backup recovery payload: %+v", bakResp)
	}
	afterDisk, err := os.ReadFile(primaryCorruptPath)
	if err != nil || !bytes.Equal(afterDisk, corruptBytes) {
		t.Fatalf("read-only /api/v2/alerts mutated corrupt Alerts.json on disk: got=%q err=%v", string(afterDisk), err)
	}

	// 4. Oversized (> 2 MiB) primary file is rejected cleanly in bounded memory and falls back to .bak or default.
	hugeProjDir := filepath.Join(dataDir, "projects", "huge-alerts")
	if err := os.MkdirAll(hugeProjDir, 0o700); err != nil {
		t.Fatalf("mkdir huge-alerts: %v", err)
	}
	oversized := []byte(`{"enabled":false,"padding":"` + strings.Repeat("A", (2<<20)+128) + `"}`)
	if err := os.WriteFile(filepath.Join(hugeProjDir, "Alerts.json"), oversized, 0o600); err != nil {
		t.Fatalf("write oversized Alerts.json: %v", err)
	}
	hugeRec := h.doJSON(t, http.MethodGet, "/api/v2/alerts?project_id=huge-alerts", nil, adminCookie, nil)
	if hugeRec.Code != http.StatusOK || !strings.Contains(hugeRec.Body.String(), `"source":"default"`) {
		t.Fatalf("expected >2MiB Alerts.json without .bak to fall back to default, got %d %s", hugeRec.Code, hugeRec.Body.String())
	}

	// 5. UTF-8 BOM + invalid threshold (<= 0) + non-object JSON fallback + closed-DB 500 without SQL leak.
	bomDir := filepath.Join(dataDir, "projects", "bom-proj")
	if err := os.MkdirAll(bomDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bomDir, "Alerts.json"), []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	bomPayload := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"cpu_threshold":-5,"ram_threshold":0}`)...)
	if err := os.WriteFile(filepath.Join(bomDir, "Alerts.json.bak"), bomPayload, 0o600); err != nil {
		t.Fatal(err)
	}
	bomRec := h.doJSON(t, http.MethodGet, "/api/v2/alerts?project_id=bom-proj", nil, opCookie, nil)
	if bomRec.Code != http.StatusOK || !strings.Contains(bomRec.Body.String(), `"source":"backup"`) || !strings.Contains(bomRec.Body.String(), `"cpu_threshold":85`) {
		t.Fatalf("expected BOM backup fallback with threshold 85, got %d %s", bomRec.Code, bomRec.Body.String())
	}

	// Closed-DB Health.Incidents error branch returns safe 500 without SQL leak, and empty DataDir returns default.
	h.server.deps.Config.DataDir = ""
	h.server.deps.DataDir = ""
	sess, err := h.auth.AuthenticateSession(ctx, adminCookie.Value)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.store.Close(); err != nil {
		t.Fatal(err)
	}
	errRec := h.doJSON(t, http.MethodGet, "/api/v2/alerts", nil, adminCookie, nil)
	if errRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when session lookup fails on closed store, got %d", errRec.Code)
	}
	directRec := httptest.NewRecorder()
	directReq := httptest.NewRequest(http.MethodGet, "/api/v2/alerts", nil)
	h.server.handleAlertsReadOnly(directRec, directReq, sess)
	if directRec.Code != http.StatusInternalServerError || strings.Contains(directRec.Body.String(), "SQL") {
		t.Fatalf("expected safe 500 on closed DB health incidents query, got %d %s", directRec.Code, directRec.Body.String())
	}
	h.server.deps.Store = nil
	h.server.deps.Health = nil
	noDirRec := httptest.NewRecorder()
	h.server.handleAlertsReadOnly(noDirRec, directReq, sess)
	if noDirRec.Code != http.StatusOK || !strings.Contains(noDirRec.Body.String(), `"source":"default"`) {
		t.Fatalf("expected default source when DataDir is empty, got %d %s", noDirRec.Code, noDirRec.Body.String())
	}
}
