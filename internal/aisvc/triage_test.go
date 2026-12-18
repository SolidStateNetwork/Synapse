package aisvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestConsumeEnvelopeLoopGuardAndTriageOutbox(t *testing.T) {
	ctx := context.Background()
	fx := newTestFixture(t)

	// Loop guard: self-emitted ai.* topics, unrelated topics, and malformed JSON are O(1) No-Ops.
	for _, env := range []modulecontract.EventEnvelope{
		{EventID: 1, Topic: TopicTriageCompleted, Payload: json.RawMessage(`{}`)},
		{EventID: 2, Topic: TopicToolInvoked, Payload: json.RawMessage(`{}`)},
		{EventID: 3, Topic: "ai.custom.future", Payload: json.RawMessage(`{}`)},
		{EventID: 4, Topic: "health.check.down", Payload: json.RawMessage(`{}`)},
		{EventID: 5, Topic: "", Payload: json.RawMessage(`{}`)},
		{EventID: 6, Topic: TopicAlertsIncidentOpened, Payload: json.RawMessage(`not-json`)},
		{EventID: 0, Topic: TopicAlertsIncidentOpened, Payload: json.RawMessage(`{}`)},
	} {
		res, err := fx.svc.ConsumeEnvelope(ctx, env)
		if err != nil || !res.Skipped {
			t.Fatalf("ConsumeEnvelope(%q) = %+v (%v), want Skipped=true nil err", env.Topic, res, err)
		}
	}
	if fx.caller.calls != 0 {
		t.Fatalf("loop guard should perform 0 IPC calls, got %d", fx.caller.calls)
	}

	// No providers configured returns ErrNoProvidersConfigured.
	incEnv := modulecontract.EventEnvelope{
		EventID:        42,
		Topic:          TopicAlertsIncidentOpened,
		IdempotencyKey: "alerts:k:opened:1",
		Payload:        json.RawMessage(`{"incident_id":7,"severity":"critical","summary":"High error rate"}`),
	}
	if _, err := fx.svc.ConsumeEnvelope(ctx, incEnv); !errors.Is(err, ErrNoProvidersConfigured) {
		t.Fatalf("expected ErrNoProvidersConfigured, got %v", err)
	}

	const apiKey = "vlt-triage-key-2026"
	if _, err := fx.svc.SetProvider(ctx, "user:admin", ProviderInput{
		ID: "triage-prov", Kind: ProviderAnthropic, BaseURL: "https://api.anthropic.com",
		Model: "claude-test", APIKey: apiKey, Priority: 1, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Module unavailable returns ErrModuleUnavailable.
	fx.caller.status = store.ModuleStateRecord{Name: ModuleName, Status: "stopped", CircuitState: "open"}
	if _, err := fx.svc.ConsumeEnvelope(ctx, incEnv); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}
	fx.caller.status = store.ModuleStateRecord{Name: ModuleName, Status: "healthy", CircuitState: "closed"}

	fx.caller.handler = func(_, path string, _ any, out any) error {
		if path != "/v1/triage" {
			t.Fatalf("unexpected path %q", path)
		}
		resp := out.(*wireTriageResponse)
		*resp = wireTriageResponse{
			OK:                      true,
			Topic:                   TopicAlertsIncidentOpened,
			ProviderID:              "triage-prov",
			ProviderKind:            ProviderAnthropic,
			Model:                   "claude-test",
			Summary:                 "Elevated 5xx errors leaked? " + apiKey,
			ProbableCauses:          []string{"upstream pool exhausted"},
			SuggestedReadOnlyChecks: []string{"systemctl status synapse.service"},
			Usage:                   wireUsage{PromptTokens: 60, CompletionTokens: 40, TotalTokens: 100, EstimatedCostUSD: 0.002},
			RedactedTotal:           1,
		}
		return nil
	}

	res, err := fx.svc.ConsumeEnvelope(ctx, incEnv)
	if err != nil {
		t.Fatalf("ConsumeEnvelope incident: %v", err)
	}
	if !res.OK || res.Skipped || res.OutboxEventID <= 0 || res.OutboxDeduplicated {
		t.Fatalf("unexpected TriageResult: %+v", res)
	}
	if strings.Contains(res.Summary, apiKey) {
		t.Fatalf("TriageResult leaked provider API key: %+v", res)
	}

	// Repeat delivery deduplicates on deterministic idempotency key ai:triage:<source_event_id>.
	dup, err := fx.svc.ConsumeEnvelope(ctx, incEnv)
	if err != nil || !dup.OutboxDeduplicated || dup.OutboxEventID != res.OutboxEventID {
		t.Fatalf("expected deduplicated triage outbox event, got %+v (%v)", dup, err)
	}

	// Also supports logs.error_burst.detected.
	burstEnv := modulecontract.EventEnvelope{
		EventID:        43,
		Topic:          TopicLogsErrorBurst,
		IdempotencyKey: "logs:burst:1",
		Payload:        json.RawMessage(`{"source":"docker","target":"core","error_count":12}`),
	}
	resBurst, err := fx.svc.ConsumeEnvelope(ctx, burstEnv)
	if err != nil || !resBurst.OK || resBurst.OutboxEventID <= 0 {
		t.Fatalf("ConsumeEnvelope logs burst = %+v (%v)", resBurst, err)
	}

	// EventID=0 falls back to IdempotencyKey for deterministic ai:triage:<key>.
	keyOnlyEnv := modulecontract.EventEnvelope{
		EventID:        0,
		Topic:          TopicLogsErrorBurst,
		IdempotencyKey: "logs-fallback-key",
		Payload:        json.RawMessage(`{"source":"docker","target":"core","error_count":5}`),
	}
	resKeyOnly, err := fx.svc.ConsumeEnvelope(ctx, keyOnlyEnv)
	if err != nil || !resKeyOnly.OK || resKeyOnly.OutboxEventID <= 0 {
		t.Fatalf("ConsumeEnvelope key-only fallback = %+v (%v)", resKeyOnly, err)
	}
	var fallbackKey string
	if err := fx.store.ReaderDB().QueryRowContext(ctx, `SELECT idempotency_key FROM events WHERE id=?`, resKeyOnly.OutboxEventID).Scan(&fallbackKey); err != nil || fallbackKey != "ai:triage:logs-fallback-key" {
		t.Fatalf("fallback idempotency_key = %q (%v), want ai:triage:logs-fallback-key", fallbackKey, err)
	}

	// Verify deterministic idempotency key in SQLite events table.
	var storedKey, storedPayload string
	if err := fx.store.ReaderDB().QueryRowContext(
		ctx,
		`SELECT idempotency_key, payload_json FROM events WHERE id=?`,
		res.OutboxEventID,
	).Scan(&storedKey, &storedPayload); err != nil {
		t.Fatal(err)
	}
	if storedKey != "ai:triage:42" {
		t.Fatalf("idempotency_key = %q, want ai:triage:42", storedKey)
	}
	if strings.Contains(storedPayload, apiKey) {
		t.Fatalf("outbox payload leaked api key: %s", storedPayload)
	}

	// Budget enforced on triage scope.
	if _, err := fx.svc.SetBudget(ctx, "user:admin", BudgetInput{
		Scope: ScopeTriage, MaxRequestsPerMin: 1, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := fx.svc.ConsumeEnvelope(ctx, burstEnv); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited on triage budget, got %v", err)
	}
	if err := fx.svc.DeleteBudget(ctx, "user:admin", ScopeTriage); err != nil {
		t.Fatal(err)
	}

	// IPC error records sanitized usage and returns ErrModuleUnavailable.
	fx.caller.callErr = errors.New("socket closed")
	if _, err := fx.svc.ConsumeEnvelope(ctx, burstEnv); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable on triage IPC error, got %v", err)
	}
	fx.caller.callErr = nil

	// Module OK=false returns OK=false with sanitized error_class.
	fx.caller.handler = func(_, _ string, _ any, out any) error {
		resp := out.(*wireTriageResponse)
		*resp = wireTriageResponse{OK: false, ErrorClass: "unknown_weird", Error: "fail"}
		return nil
	}
	failedTriage, err := fx.svc.ConsumeEnvelope(ctx, burstEnv)
	if err != nil || failedTriage.OK || failedTriage.ErrorClass != "upstream_error" {
		t.Fatalf("failed triage = %+v (%v)", failedTriage, err)
	}
}
