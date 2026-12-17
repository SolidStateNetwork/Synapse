package alertsvc

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/alerts"
)

type realAlertsCaller struct {
	baseURL string
	token   string
	client  *http.Client
}

func (r realAlertsCaller) GetModule(context.Context, string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: ModuleName, Status: "healthy", CircuitState: "closed"}, nil
}

func (r realAlertsCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error {
	if name != ModuleName {
		return fmt.Errorf("unexpected module %q", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(callCtx, method, r.baseURL+path, bytes.NewReader(raw))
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

func TestRealAlertsEngineEndToEndLifecycleBriefingAndZeroSecretLeak(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	st, err := store.OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("new audit: %v", err)
	}
	now := time.Date(2026, 12, 17, 14, 0, 0, 0, time.UTC)
	ob, err := events.New(st, events.Config{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatalf("new outbox: %v", err)
	}
	v, err := vault.New(testMasterKey, st)
	if err != nil {
		t.Fatalf("new vault: %v", err)
	}

	const (
		moduleTok   = "mod_tok_real_alerts_engine_123"
		ntfyBearer  = "tk_ntfy_real_integration_secret_445566"
		webhookHMAC = "whsec_real_integration_hmac_778899"
	)

	// Spin up loopback fake ntfy and signed webhook receivers.
	var (
		rxMu         sync.Mutex
		ntfyCalls    int
		ntfyLastAuth string
		ntfyLastBody string
		hookCalls    int
		hookSigValid bool
	)
	ntfySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		rxMu.Lock()
		ntfyCalls++
		ntfyLastAuth = r.Header.Get("Authorization")
		ntfyLastBody = string(b)
		rxMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer ntfySrv.Close()

	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		sig := r.Header.Get("X-Synapse-Signature-256")
		mac := hmac.New(sha256.New, []byte(webhookHMAC))
		mac.Write(b)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		rxMu.Lock()
		hookCalls++
		hookSigValid = sig == wantSig
		rxMu.Unlock()
		w.WriteHeader(http.StatusAccepted)
	}))
	defer webhookSrv.Close()

	// Spin up the REAL stateless modules/alerts Engine over httptest.NewServer.
	eng, err := alerts.New(alerts.Config{
		ModuleToken: moduleTok,
		Clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("alerts.New: %v", err)
	}
	alertsSrv := httptest.NewServer(eng.Handler())
	defer alertsSrv.Close()

	svc, err := New(Config{
		Store:  st,
		Audit:  aud,
		Outbox: ob,
		ModuleCaller: realAlertsCaller{
			baseURL: alertsSrv.URL,
			token:   moduleTok,
			client:  alertsSrv.Client(),
		},
		Secrets: v,
		Clock:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("alertsvc.New: %v", err)
	}

	// 1. Configure encrypted ntfy & webhook channels in Vault + create escalation rule.
	if _, err := svc.SetChannelConfig(ctx, "admin", ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: ntfySrv.URL, Topic: "synapse-fleet", BearerToken: ntfyBearer, TimeoutMS: 3000},
	}); err != nil {
		t.Fatalf("SetChannelConfig ntfy: %v", err)
	}
	if _, err := svc.SetChannelConfig(ctx, "admin", ChannelWebhook, ChannelConfigInput{
		Webhook: &WebhookConfig{URL: webhookSrv.URL + "/hooks/alerts", SigningSecret: webhookHMAC, TimeoutMS: 3000},
	}); err != nil {
		t.Fatalf("SetChannelConfig webhook: %v", err)
	}

	if _, err := svc.CreateRule(ctx, "admin", RuleInput{
		ID:           "prod-health-down",
		Name:         "Production Health Down",
		Enabled:      true,
		EventTypes:   []string{EventHealthCheckDown},
		Severities:   []string{SeverityCritical},
		EntityFilter: "mon-api-gateway",
		Channels:     []string{ChannelNtfy},
		Escalation: []EscalationStep{
			{Step: 0, EscalateAfterS: 0, Channels: []string{ChannelNtfy}},
			{Step: 1, EscalateAfterS: 300, Channels: []string{ChannelWebhook}},
		},
	}); err != nil {
		t.Fatalf("CreateRule: %v", err)
	}

	// Seed node + TLS monitor + backup failure event so GenerateBriefing aggregates real SQLite state.
	if err := st.UpsertNode(ctx, store.NodeRecord{NodeID: "edge-node-01", Tier: "TIER_2_WORKSPACE_JAIL", Hostname: "edge-01", Online: true}); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertHealthMonitor(ctx, store.HealthMonitorRecord{
		ID: "mon-api-gateway", Name: "API Gateway", Kind: "tls", Target: "127.0.0.1:8443",
		ExpectedStatus: 200, TimeoutMS: 3000, IntervalS: 60, FailureThreshold: 1, RecoveryThreshold: 1,
		CertWarnDays: []int{14, 7}, Enabled: true, CreatedAt: "2026-12-17T00:00:00Z", UpdatedAt: "2026-12-17T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	monRec, _ := st.GetHealthMonitor(ctx, "mon-api-gateway")
	monObs, _ := st.GetHealthObservation(ctx, "mon-api-gateway")
	days := 6
	expiry := "2026-12-23T14:00:00Z"
	if err := st.CommitHealthResult(ctx, store.HealthResultMutation{
		Monitor:     monRec,
		Previous:    monObs,
		Observation: store.HealthObservation{State: "up", ConsecutiveSuccesses: 1, CheckedAt: "2026-12-17T13:55:00Z", LastChangeAt: "2026-12-17T13:55:00Z"},
		Sample:      store.HealthSample{MonitorID: "mon-api-gateway", TS: "2026-12-17T13:55:00Z", State: "up", CertDaysLeft: &days, NotAfter: &expiry},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ob.Publish(ctx, events.PublishInput{
		Topic: EventBackupRunFailed, IdempotencyKey: "backup:nightly:1", Payload: map[string]any{"job": "nightly"},
	}); err != nil {
		t.Fatal(err)
	}

	// 2. Drive health.check.down -> fire -> ntfy delivered + alerts.incident.opened & alerts.notification.queued in outbox.
	fireRes, err := svc.HandleEvent(ctx, EventInput{
		Type:      EventHealthCheckDown,
		Severity:  SeverityCritical,
		MonitorID: "mon-api-gateway",
		Summary:   "Monitor mon-api-gateway reached failure threshold",
	})
	if err != nil {
		t.Fatalf("HandleEvent fire: %v", err)
	}
	if len(fireRes.Decisions) != 1 || fireRes.Decisions[0].Action != ActionFire || len(fireRes.Decisions[0].Deliveries) != 1 ||
		fireRes.Decisions[0].Deliveries[0].Status != "delivered" {
		t.Fatalf("unexpected fire decision outcome: %+v", fireRes)
	}
	rxMu.Lock()
	if ntfyCalls != 1 || ntfyLastAuth != "Bearer "+ntfyBearer || !strings.Contains(ntfyLastBody, "mon-api-gateway") {
		rxMu.Unlock()
		t.Fatalf("unexpected ntfy capture: calls=%d auth=%q body=%q", ntfyCalls, ntfyLastAuth, ntfyLastBody)
	}
	rxMu.Unlock()

	// 3. Advance clock 6 minutes -> unacknowledged incident escalates to step 1 -> signed webhook delivered!
	now = now.Add(6 * time.Minute)
	escRes, err := svc.HandleEvent(ctx, EventInput{
		Type:      EventHealthCheckDown,
		Severity:  SeverityCritical,
		MonitorID: "mon-api-gateway",
		Summary:   "Monitor mon-api-gateway still down",
	})
	if err != nil || len(escRes.Decisions) != 1 || escRes.Decisions[0].Action != ActionEscalate || escRes.Decisions[0].Step != 1 ||
		escRes.Decisions[0].Deliveries[0].Status != "delivered" {
		t.Fatalf("unexpected escalate decision outcome: %+v (%v)", escRes, err)
	}
	rxMu.Lock()
	if hookCalls != 1 || !hookSigValid {
		rxMu.Unlock()
		t.Fatalf("expected valid HMAC-SHA256 webhook delivery: calls=%d sigValid=%v", hookCalls, hookSigValid)
	}
	rxMu.Unlock()

	// 4. GenerateBriefing formats clean-room morning briefing with open incident + expiring cert + backup failure and delivers it.
	now = now.Add(time.Minute)
	briefing, err := svc.GenerateBriefing(ctx, 24)
	if err != nil {
		t.Fatalf("GenerateBriefing: %v", err)
	}
	if !briefing.Delivered || briefing.Severity != BriefingSeverityCritical || !strings.Contains(briefing.TextBody, "mon-api-gateway") {
		t.Fatalf("unexpected briefing: %+v", briefing)
	}

	// 5. Drive health.check.recovered -> resolve + alerts.incident.resolved in outbox!
	now = now.Add(time.Minute)
	recRes, err := svc.HandleEvent(ctx, EventInput{
		Type:      EventHealthCheckRecovered,
		Severity:  SeverityInfo,
		MonitorID: "mon-api-gateway",
		Summary:   "Monitor mon-api-gateway recovered",
	})
	if err != nil || len(recRes.Decisions) != 1 || recRes.Decisions[0].Action != ActionResolve ||
		recRes.Decisions[0].Incident == nil || recRes.Decisions[0].Incident.State != "resolved" {
		t.Fatalf("unexpected resolve decision outcome: %+v (%v)", recRes, err)
	}

	// Verify outbox topics & deterministic idempotency keys.
	const wantDedup = "prod-health-down:health.check.down:mon-api-gateway"
	for _, want := range []struct {
		topic  string
		prefix string
	}{
		{topic: TopicIncidentOpened, prefix: "alerts:" + wantDedup + ":opened:"},
		{topic: TopicNotificationQueued, prefix: "alerts:" + wantDedup + ":queued:"},
		{topic: TopicIncidentResolved, prefix: "alerts:" + wantDedup + ":resolved:"},
	} {
		var idemKey, payload string
		if err := st.ReaderDB().QueryRowContext(
			ctx,
			`SELECT idempotency_key, payload_json FROM events WHERE topic=? ORDER BY id ASC LIMIT 1`,
			want.topic,
		).Scan(&idemKey, &payload); err != nil {
			t.Fatalf("missing outbox event for topic %s: %v", want.topic, err)
		}
		if !strings.HasPrefix(idemKey, want.prefix) {
			t.Fatalf("topic %s idempotency_key = %q, want prefix %q", want.topic, idemKey, want.prefix)
		}
	}

	// 6. Scan EVERY non-vault SQLite table & audit chain to prove ZERO secret/URL leakage!
	secrets := []string{ntfyBearer, webhookHMAC, ntfySrv.URL, webhookSrv.URL, moduleTok}
	for _, query := range []string{
		`SELECT name || ' ' || entity_filter || ' ' || channels_json FROM alert_rules`,
		`SELECT dedup_key || ' ' || summary FROM alert_incidents`,
		`SELECT dedup_key || ' ' || channel || ' ' || status || ' ' || error_class FROM alert_deliveries`,
		`SELECT subject || ' ' || text_body || ' ' || content_hash FROM alert_briefings`,
		`SELECT topic || ' ' || idempotency_key || ' ' || payload_json FROM events`,
		`SELECT action || ' ' || target || ' ' || summary || ' ' || details_json FROM audit_logs`,
	} {
		rows, err := st.ReaderDB().QueryContext(ctx, query)
		if err != nil {
			t.Fatalf("query %q: %v", query, err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			for _, sec := range secrets {
				if strings.Contains(line, sec) {
					_ = rows.Close()
					t.Fatalf("SQLite leaked secret %q in query %q: %s", sec, query, line)
				}
			}
		}
		_ = rows.Close()
	}

	verifyRep, err := aud.Verify(ctx)
	if err != nil || !verifyRep.Valid {
		t.Fatalf("audit hash chain invalid: %+v (%v)", verifyRep, err)
	}
}
