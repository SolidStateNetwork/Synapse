package securitysvc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/alerts"
	"github.com/SolidStateNetwork/Synapse/modules/security"
)

type realAlertsModuleCaller struct {
	baseURL string
	token   string
	client  *http.Client
}

func (r realAlertsModuleCaller) GetModule(context.Context, string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: alertsvc.ModuleName, Status: "healthy", CircuitState: "closed"}, nil
}

func (r realAlertsModuleCaller) CallJSONWithTimeout(ctx context.Context, _, method, path string, in, out any, budget time.Duration) error {
	cctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(cctx, method, r.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, r.token)
	resp, err := r.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("status %d: %s", resp.StatusCode, string(b))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func TestRealSecurityEngineAlertsvcIntegrationAndZeroLeak(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 14, 0, 0, 0, time.UTC)
	ob, err := events.New(st, events.Config{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	vlt, err := vault.New(hex.EncodeToString(key), st)
	if err != nil {
		t.Fatal(err)
	}

	const (
		secModTok   = "mod_tok_real_sec_engine_001"
		alertModTok = "mod_tok_real_alert_engine_001"
		lapiSecret  = "crowdsec_super_secret_api_key_5566"
		lapiURL     = "https://crowdsec.example.test:8443"
		projSecret  = "project_runtime_secret_value_7788"
		blockedIP   = "198.51.100.42"
	)

	if err := vlt.Set(ctx, VaultPurposeProjectSecrets, "proj-int", "API_TOKEN", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}

	secEng, err := security.New(security.Config{
		ModuleToken: secModTok,
		Clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	secCaller := newRealSecurityCaller(t, secEng, secModTok)
	applier := &fakeApplier{available: true}
	loopLAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[]`))
	}))
	defer loopLAPI.Close()

	svc, err := New(Config{
		Store:                 st,
		Audit:                 aud,
		Outbox:                ob,
		ModuleCaller:          secCaller,
		Secrets:               vlt,
		Checkpoints:           &fakeCheckpoints{retID: "chk-int-1"},
		Applier:               applier,
		AllowLoopbackLAPIHTTP: true,
		Now:                   func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	alertEng, err := alerts.New(alerts.Config{
		ModuleToken: alertModTok,
		Clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	alertSrv := httptest.NewServer(alertEng.Handler())
	defer alertSrv.Close()
	alertSvc, err := alertsvc.New(alertsvc.Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: realAlertsModuleCaller{baseURL: alertSrv.URL, token: alertModTok, client: alertSrv.Client()},
		Secrets:      vlt,
		Clock:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := alertSvc.CreateRule(ctx, "admin", alertsvc.RuleInput{
		ID:      "rule-sec-all",
		Name:    "Security Events",
		Enabled: true,
		EventTypes: []string{
			TopicSecurityIntrusionDetected,
			TopicSecurityBlocklistUpdated,
			TopicSecurityScoreChanged,
		},
		Severities: []string{"info", "warning", "critical"},
		Channels:   []string{},
		Escalation: []alertsvc.EscalationStep{},
	}); err != nil {
		t.Fatalf("CreateRule: %v", err)
	}

	// 1. LAPI target + real ProbeLAPITarget against loopback (real engine blocks loopback with blocked_address).
	if _, err := svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lapi-int", Name: "Integration LAPI", NodeID: "node-int",
		EndpointMode: "both", AuthScheme: "api_key", BaseURL: lapiURL, AuthToken: lapiSecret, Enabled: true, Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateLAPITarget(ctx, LAPITargetInput{
		ID: "lapi-loop", Name: "Loopback LAPI", NodeID: "node-int",
		EndpointMode: "both", AuthScheme: "api_key", BaseURL: loopLAPI.URL, AuthToken: lapiSecret, Enabled: true, Actor: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	probedLoop, err := svc.ProbeLAPITarget(ctx, "lapi-loop", "admin")
	if err != nil || !probedLoop.LastReachable || probedLoop.LastErrorClass != "" || probedLoop.LastSummary == nil {
		t.Fatalf("expected real engine loopback LAPI probe to succeed, got %+v err=%v", probedLoop, err)
	}

	// 2. EvaluateIntrusion with embedded project secret and IP.
	intrResp, err := svc.EvaluateIntrusion(ctx, IntrusionEvalInput{
		ProjectID: "proj-int",
		NodeID:    "node-int",
		Events: []IntrusionEventInput{
			{Kind: "ssh_auth_failure", Username: "root", Message: "bad login " + projSecret + " from " + blockedIP, OccurredAt: now.Format(time.RFC3339)},
			{Kind: "ssh_auth_failure", Username: "root", Message: "bad login again", OccurredAt: now.Format(time.RFC3339)},
		},
		Actor: "admin",
	})
	if err != nil || !intrResp.IntrusionDetected || intrResp.Severity != "high" {
		t.Fatalf("EvaluateIntrusion: %+v err=%v", intrResp, err)
	}

	// 3. ConsumeEnvelope handles loop guard, unrelated, malformed, null, empty object, replay, delayed, a..b, and offline fallback.
	for _, noopEnv := range []modulecontract.EventEnvelope{
		{Topic: TopicSecurityIntrusionDetected, Payload: json.RawMessage(`{"severity":"critical"}`)},
		{Topic: "other.topic", Payload: json.RawMessage(`{}`)},
		{Topic: TopicCoreNodeAnomaly, Payload: json.RawMessage(`{bad-json`)},
		{Topic: TopicCoreNodeAnomaly, Payload: json.RawMessage(`null`)},
		{Topic: TopicCoreNodeAnomaly, Payload: json.RawMessage(`{}`)},
	} {
		if err := svc.ConsumeEnvelope(ctx, noopEnv); err != nil {
			t.Fatalf("expected no-op for %+v, got %v", noopEnv, err)
		}
	}
	delayedAt := now.Add(-20 * time.Minute).Format(time.RFC3339)
	replayEnv := modulecontract.EventEnvelope{
		EventID: 9001, TenantID: "default", Topic: TopicCoreNodeAnomaly, CreatedAt: delayedAt,
		Payload: json.RawMessage(`{"project_id":"proj-int","entity_id":"a..b","code":"mem_spike","severity":"critical","message":"delayed anomaly from ` + blockedIP + `"}`),
	}
	if err := svc.ConsumeEnvelope(ctx, replayEnv); err != nil {
		t.Fatalf("core.node.anomaly consume: %v", err)
	}
	// Replay of same EventID is idempotent (no duplicate outbox row).
	if err := svc.ConsumeEnvelope(ctx, replayEnv); err != nil {
		t.Fatalf("core.node.anomaly replay: %v", err)
	}
	// Offline fallback on health.node.anomaly when module unavailable.
	secCaller.status = "unhealthy"
	if err := svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		TenantID: "default", Topic: TopicHealthNodeAnomaly, CreatedAt: now.Format(time.RFC3339),
		Payload: json.RawMessage(`{"project_id":"proj-int","node_id":"node-int","code":"cpu_burn","severity":"critical","message":"offline anomaly"}`),
	}); err != nil {
		t.Fatalf("health.node.anomaly offline consume: %v", err)
	}
	secCaller.status = "healthy"

	// 4. PublishNodeAnomaly emits alertsvc-compatible severity.
	if err := svc.PublishNodeAnomaly(ctx, TopicCoreNodeAnomaly, "proj-int", "node-int", "disk_io", "warning", "io spike "+projSecret); err != nil {
		t.Fatalf("PublishNodeAnomaly: %v", err)
	}
	if err := svc.PublishNodeAnomaly(ctx, "bad.topic", "proj-int", "node-int", "c", "low", "m"); err == nil {
		t.Fatal("expected error for invalid anomaly topic")
	}
	var pubAnomPayload string
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT payload_json FROM events WHERE topic=? ORDER BY id DESC LIMIT 1`, TopicCoreNodeAnomaly).Scan(&pubAnomPayload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pubAnomPayload, `"severity":"warning"`) || !strings.Contains(pubAnomPayload, `"finding_severity":"medium"`) {
		t.Fatalf("expected alertsvc-compatible severity + finding_severity in PublishNodeAnomaly: %s", pubAnomPayload)
	}

	// 5. UpsertBlocklistEntry and EvaluateScore emit alertsvc-compatible events.
	if _, err := svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-int", ProjectID: "proj-int", NodeID: "node-int",
		CIDROrIP: blockedIP, Protocol: "tcp", Port: 443, Reason: "detected burst",
		ApprovalID: "apr-int-1", Actor: "admin",
	}); err != nil {
		t.Fatalf("UpsertBlocklistEntry: %v", err)
	}
	if _, err := svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "proj-int", NodeID: "node-int", Actor: "admin"}); err != nil {
		t.Fatalf("EvaluateScore: %v", err)
	}

	// 6. Feed all emitted security.* outbox events into real alertsvc.ConsumeEnvelope.
	rows, err := st.ReaderDB().QueryContext(ctx, `SELECT id, tenant_id, topic, payload_json, created_at FROM events WHERE topic LIKE 'security.%' ORDER BY id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	var envs []modulecontract.EventEnvelope
	for rows.Next() {
		var id int64
		var tenant, topic, payload, createdAt string
		if err := rows.Scan(&id, &tenant, &topic, &payload, &createdAt); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		if strings.Contains(payload, blockedIP) {
			_ = rows.Close()
			t.Fatalf("blocked IP leaked into %s event payload: %s", topic, payload)
		}
		envs = append(envs, modulecontract.EventEnvelope{
			EventID: id, TenantID: tenant, Topic: topic,
			Payload: json.RawMessage(payload), CreatedAt: createdAt,
		})
	}
	_ = rows.Close()
	if len(envs) < 5 {
		t.Fatalf("expected at least 5 security.* events, got %d", len(envs))
	}
	for _, e := range envs {
		res, err := alertSvc.ConsumeEnvelope(ctx, e)
		if err != nil {
			t.Fatalf("alertsvc.ConsumeEnvelope(%s) error: %v", e.Topic, err)
		}
		if len(res.Decisions) == 0 {
			t.Fatalf("expected alertsvc decision for %s (payload=%s)", e.Topic, string(e.Payload))
		}
	}

	// 7. Full SQLite secret & URL leak scan across all security, outbox, and audit tables.
	scanQueries := []string{
		`SELECT COALESCE(id,'') || ' ' || COALESCE(name,'') || ' ' || COALESCE(last_summary_json,'') FROM security_lapi_targets`,
		`SELECT COALESCE(id,'') || ' ' || COALESCE(name,'') || ' ' || COALESCE(files_json,'') FROM security_fim_baselines`,
		`SELECT COALESCE(id,'') || ' ' || COALESCE(code,'') || ' ' || COALESCE(summary,'') FROM security_findings`,
		`SELECT COALESCE(id,'') || ' ' || COALESCE(reason,'') || ' ' || COALESCE(status_reason,'') FROM security_blocklist_entries`,
		`SELECT COALESCE(id,'') || ' ' || COALESCE(penalties_json,'') FROM security_audit_scores`,
		`SELECT COALESCE(topic,'') || ' ' || COALESCE(payload_json,'') FROM events`,
		`SELECT COALESCE(action,'') || ' ' || COALESCE(summary,'') || ' ' || COALESCE(details_json,'') FROM audit_logs`,
	}
	leaks := []string{lapiSecret, lapiURL, projSecret}
	for _, q := range scanQueries {
		r, err := st.ReaderDB().QueryContext(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		for r.Next() {
			var line string
			if err := r.Scan(&line); err != nil {
				_ = r.Close()
				t.Fatal(err)
			}
			for _, secret := range leaks {
				if strings.Contains(line, secret) {
					_ = r.Close()
					t.Fatalf("SECRET LEAK %q in query %q row %q", secret, q, line)
				}
			}
		}
		_ = r.Close()
	}

	// ResolveFinding path.
	if err := svc.ResolveFinding(ctx, "intr-node-int-high", "admin"); err != nil {
		t.Fatalf("ResolveFinding: %v", err)
	}
}
