package logsvc

import (
	"bytes"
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

	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/alerts"
	"github.com/SolidStateNetwork/Synapse/modules/logs"
)

type httpModuleCaller struct {
	modName string
	baseURL string
	token   string
	client  *http.Client
}

func (h *httpModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: name, Status: "healthy", CircuitState: "closed"}, nil
}

func (h *httpModuleCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error {
	if name != h.modName {
		return fmt.Errorf("unexpected module %q", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(callCtx, method, h.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, h.token)
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func TestIntegrationRealLogsEngineVaultScrubbingAndOutboxAlertsConsumption(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	workspaceDir := filepath.Join(dataDir, "workspaces")
	if err := os.MkdirAll(filepath.Join(workspaceDir, "demo"), 0o700); err != nil {
		t.Fatal(err)
	}

	const (
		vaultSecretAlpha = "vlt-alpha-super-secret-2026"
		vaultSecretBeta  = "vlt-beta-db-password-998877"
		transientSecret  = "transient-ephemeral-key-4455"
		shortValue       = "abc" // < 6 chars must NOT be scrubbed
	)

	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	logLines := []string{
		"2026-12-18T11:58:00Z INFO Bootstrapped worker abc cleanly",
		"2026-12-18T11:58:10Z ERROR Upstream auth failed with key " + vaultSecretAlpha + " and transient " + transientSecret,
		"2026-12-18T11:58:20Z ERROR Database connect rejected password " + vaultSecretBeta,
		"2026-12-18T11:58:30Z ERROR Retry 1 failed for " + vaultSecretAlpha,
	}
	logFile := filepath.Join(workspaceDir, "demo", "app.log")
	if err := os.WriteFile(logFile, []byte(strings.Join(logLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v, err := vault.New("integration-master-secret-key-at-least-32-bytes!", st)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "project:alpha", "UPSTREAM_KEY", []byte("  "+vaultSecretAlpha+"  ")); err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "project:beta", "DB_PASS", []byte(vaultSecretBeta)); err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "project:alpha", "SHORT_FLAG", []byte(shortValue)); err != nil {
		t.Fatal(err)
	}

	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}

	const logsTok = "mod-logs-token-test-12345"
	logsEng, err := logs.New(logs.Config{
		Version:       "0.1.0",
		ModuleToken:   logsTok,
		WorkspaceRoot: workspaceDir,
		Clock:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	logsSrv := httptest.NewServer(logsEng.Handler())
	defer logsSrv.Close()

	svc, err := New(Config{
		Store:  st,
		Audit:  aud,
		Outbox: ob,
		ModuleCaller: &httpModuleCaller{
			modName: ModuleName,
			baseURL: logsSrv.URL,
			token:   logsTok,
			client:  logsSrv.Client(),
		},
		Secrets: v,
		Clock:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Live Query scrubs multi-scope Vault project-secrets + caller transient RedactSecrets without echoing any secret.
	qRes, err := svc.Query(ctx, QueryInput{
		Source:        SourceWorkspace,
		Target:        "demo/app.log",
		Limit:         50,
		RedactSecrets: []string{transientSecret},
	})
	if err != nil {
		t.Fatalf("svc.Query: %v", err)
	}
	if !qRes.OK || len(qRes.Entries) != 4 || qRes.RedactedTotal < 4 {
		t.Fatalf("unexpected QueryResult: %+v", qRes)
	}
	rawQueryJSON, _ := json.Marshal(qRes)
	for _, secret := range []string{vaultSecretAlpha, vaultSecretBeta, transientSecret} {
		if strings.Contains(string(rawQueryJSON), secret) {
			t.Fatalf("QueryResult leaked plaintext secret %q: %s", secret, string(rawQueryJSON))
		}
	}
	if !strings.Contains(qRes.Entries[0].Message, "worker abc cleanly") {
		t.Fatalf("short value (< 6 chars) should not be scrubbed: %q", qRes.Entries[0].Message)
	}

	// Missing workspace file returns OK=false with error_class="not_found" and zero panic/error.
	missingRes, err := svc.Query(ctx, QueryInput{
		Source: SourceWorkspace,
		Target: "demo/missing.log",
	})
	if err != nil || missingRes.OK || missingRes.ErrorClass != "not_found" {
		t.Fatalf("missing workspace file Query = %+v (%v)", missingRes, err)
	}

	// 2. Wire real alerts.Engine + alertsvc.Service as "module:alerts" outbox consumer, then run DetectBurst (with omitted Entries!).
	const alertsTok = "mod-alerts-token-test-67890"
	alertsEng, err := alerts.New(alerts.Config{
		Version:     "0.1.0",
		ModuleToken: alertsTok,
		Clock:       func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	alertsSrv := httptest.NewServer(alertsEng.Handler())
	defer alertsSrv.Close()

	asvc, err := alertsvc.New(alertsvc.Config{
		Store:  st,
		Audit:  aud,
		Outbox: ob,
		ModuleCaller: &httpModuleCaller{
			modName: alertsvc.ModuleName,
			baseURL: alertsSrv.URL,
			token:   alertsTok,
			client:  alertsSrv.Client(),
		},
		Secrets: v,
		Clock:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := asvc.CreateRule(ctx, "user:admin", alertsvc.RuleInput{
		ID:         "logs-burst-rule",
		Name:       "Workspace Error Burst",
		Enabled:    true,
		EventTypes: []string{TopicErrorBurstDetected},
		Severities: []string{"critical"},
		Channels:   []string{},
	}); err != nil {
		t.Fatalf("CreateRule(logs.error_burst.detected): %v", err)
	}
	if err := ob.RegisterConsumer(ctx, "module:alerts", func(c context.Context, env modulecontract.EventEnvelope) error {
		_, cErr := asvc.ConsumeEnvelope(c, env)
		return cErr
	}); err != nil {
		t.Fatal(err)
	}

	burstRes, err := svc.DetectBurst(ctx, "user:admin", DetectBurstInput{
		Source:        SourceWorkspace,
		Target:        "demo/app.log",
		WindowSeconds: 300,
		Threshold:     3,
	})
	if err != nil {
		t.Fatalf("DetectBurst: %v", err)
	}
	if !burstRes.OK || !burstRes.BurstDetected || burstRes.Event == nil || burstRes.ErrorCount != 3 || burstRes.OutboxEventID <= 0 || burstRes.OutboxDeduplicated {
		t.Fatalf("unexpected DetectBurstResult: %+v", burstRes)
	}
	rawBurstJSON, _ := json.Marshal(burstRes)
	for _, secret := range []string{vaultSecretAlpha, vaultSecretBeta} {
		if strings.Contains(string(rawBurstJSON), secret) {
			t.Fatalf("DetectBurstResult leaked secret %q: %s", secret, string(rawBurstJSON))
		}
	}

	// Repeat DetectBurst at identical timestamp deduplicates in Outbox via deterministic IdempotencyKey.
	dupRes, err := svc.DetectBurst(ctx, "user:admin", DetectBurstInput{
		Source:        SourceWorkspace,
		Target:        "demo/app.log",
		WindowSeconds: 300,
		Threshold:     3,
	})
	if err != nil || !dupRes.OutboxDeduplicated || dupRes.OutboxEventID != burstRes.OutboxEventID {
		t.Fatalf("expected OutboxDeduplicated=true on repeat DetectBurst, got %+v (%v)", dupRes, err)
	}

	// Start outbox worker briefly so "module:alerts" consumes logs.error_burst.detected and opens an alert incident.
	obCtx, obCancel := context.WithCancel(ctx)
	ob.Start(obCtx)
	defer func() {
		obCancel()
		ob.Stop()
	}()

	deadline := time.Now().Add(4 * time.Second)
	var incidents []alertsvc.Incident
	for time.Now().Before(deadline) {
		incidents, _ = asvc.ListIncidents(ctx, "open", 10)
		if len(incidents) == 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if len(incidents) != 1 || incidents[0].RuleID != "logs-burst-rule" || incidents[0].EventType != TopicErrorBurstDetected {
		t.Fatalf("expected open alert incident from logs.error_burst.detected, got %+v", incidents)
	}

	// Audit chain must stay 100% valid and secret-free.
	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit Verify failed: %+v (%v)", rep, err)
	}
	audEntries, err := aud.List(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	rawAuditJSON, _ := json.Marshal(audEntries)
	for _, secret := range []string{vaultSecretAlpha, vaultSecretBeta} {
		if strings.Contains(string(rawAuditJSON), secret) {
			t.Fatalf("audit entries leaked secret %q", secret)
		}
	}
}
