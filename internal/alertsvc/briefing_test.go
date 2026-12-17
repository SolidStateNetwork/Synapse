package alertsvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestBriefingAggregationSeveritiesDeliveryModesAndErrorBranches(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	if got := briefingToDeliverSeverity(BriefingSeverityCritical); got != SeverityCritical {
		t.Fatalf("briefingToDeliverSeverity(critical) = %q", got)
	}
	if got := briefingToDeliverSeverity(BriefingSeverityWarning); got != SeverityWarning {
		t.Fatalf("briefingToDeliverSeverity(warning) = %q", got)
	}
	if got := briefingToDeliverSeverity(BriefingSeverityOK); got != SeverityInfo {
		t.Fatalf("briefingToDeliverSeverity(ok) = %q", got)
	}

	// Seed nodes via both nodes table and health_host_metrics fallback, plus down/degraded/disabled monitors.
	if err := h.store.UpsertNode(ctx, store.NodeRecord{NodeID: "node-a", Online: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.InsertHostMetric(ctx, store.HostMetric{
		NodeID: "node-a", TS: "2026-12-17T11:59:00Z", Online: false, // ignored because node-a exists in nodes
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.InsertHostMetric(ctx, store.HostMetric{
		NodeID: "node-b-metric-only", TS: "2026-12-17T11:59:00Z", Online: false,
	}); err != nil {
		t.Fatal(err)
	}

	for _, m := range []struct {
		id      string
		kind    string
		enabled bool
		state   string
		days    *int
	}{
		{id: "mon-down", kind: "http", enabled: true, state: "down"},
		{id: "mon-deg", kind: "tcp", enabled: true, state: "degraded"},
		{id: "mon-disabled", kind: "http", enabled: false, state: "up"},
		{id: "mon-tls-clean", kind: "tls", enabled: true, state: "up", days: func() *int { v := 10; return &v }()},
	} {
		if err := h.store.InsertHealthMonitor(ctx, store.HealthMonitorRecord{
			ID: m.id, Name: "Clean " + m.id, Kind: m.kind, Target: "127.0.0.1:443",
			ExpectedStatus: 200, TimeoutMS: 3000, IntervalS: 60, FailureThreshold: 1, RecoveryThreshold: 1,
			CertWarnDays: []int{21, 7}, Enabled: m.enabled,
			CreatedAt: "2026-12-17T00:00:00Z", UpdatedAt: "2026-12-17T00:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
		if m.enabled {
			rec, _ := h.store.GetHealthMonitor(ctx, m.id)
			obs, _ := h.store.GetHealthObservation(ctx, m.id)
			if err := h.store.CommitHealthResult(ctx, store.HealthResultMutation{
				Monitor:     rec,
				Previous:    obs,
				Observation: store.HealthObservation{State: m.state, CheckedAt: "2026-12-17T11:58:00Z", LastChangeAt: "2026-12-17T11:58:00Z"},
				Sample:      store.HealthSample{MonitorID: m.id, TS: "2026-12-17T11:58:00Z", State: m.state, CertDaysLeft: m.days},
			}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Module RPC failure and invalid response handling on /v1/briefing.
	h.caller.callFn = func(context.Context, string, string, string, any, any, time.Duration) error {
		return errors.New("ipc broken")
	}
	if _, err := h.svc.GenerateBriefing(ctx, 24); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("RPC error GenerateBriefing = %v, want ErrModuleUnavailable", err)
	}
	h.caller.callFn = func(_ context.Context, _, _, _ string, _, out any, _ time.Duration) error {
		*(out.(*wireBriefingResponse)) = wireBriefingResponse{OK: true, Severity: "unknown"}
		return nil
	}
	if _, err := h.svc.GenerateBriefing(ctx, 24); !errors.Is(err, ErrInvalidResult) {
		t.Fatalf("invalid severity GenerateBriefing = %v, want ErrInvalidResult", err)
	}

	// Nil-secrets service generates and persists briefing without delivery attempts.
	noSecretsSvc, err := New(Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       h.outbox,
		ModuleCaller: h.caller,
		Secrets:      nil,
		Clock:        func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	var gotSummary wireBriefingSummaryInput
	h.caller.callFn = func(_ context.Context, _, _, path string, in, out any, _ time.Duration) error {
		if path == "/v1/briefing" {
			gotSummary = in.(wireBriefingRequest).Summary
			*(out.(*wireBriefingResponse)) = wireBriefingResponse{
				OK: true, GeneratedAt: "2026-12-17T12:00:00Z", WindowHours: 24,
				Severity: BriefingSeverityWarning, Subject: "Subj", TextBody: "Body", ContentHash: "short-hash",
			}
		}
		return nil
	}
	brNilSec, err := noSecretsSvc.GenerateBriefing(ctx, 24)
	if err != nil || brNilSec.Delivered {
		t.Fatalf("nil-secrets GenerateBriefing = %+v (%v)", brNilSec, err)
	}
	if gotSummary.NodesTotal != 2 || gotSummary.NodesOnline != 1 || gotSummary.MonitorsTotal != 3 ||
		gotSummary.MonitorsDown != 1 || gotSummary.MonitorsDegraded != 1 || len(gotSummary.ExpiringCerts) != 1 {
		t.Fatalf("unexpected aggregated briefing summary: %+v", gotSummary)
	}

	// Corrupt secrets during briefing delivery records secret_error deliveries without failing briefing persistence.
	corruptBrSvc, err := New(Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       h.outbox,
		ModuleCaller: h.caller,
		Secrets:      corruptSecretStore{},
		Clock:        func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	brCorrupt, err := corruptBrSvc.GenerateBriefing(ctx, 24)
	if err != nil || brCorrupt.Delivered {
		t.Fatalf("corrupt-secrets GenerateBriefing = %+v (%v)", brCorrupt, err)
	}
	dels, err := h.svc.ListDeliveries(ctx, 10)
	if err != nil || len(dels) != 3 || dels[0].ErrorClass != "secret_error" {
		t.Fatalf("expected 3 secret_error deliveries for briefing, got %+v (%v)", dels, err)
	}
}

func TestGenerateBriefingValidationModuleFailureDirtyNameScrubbingAndClosedStore(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	if _, err := h.svc.GenerateBriefing(ctx, -1); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("negative windowHours = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.GenerateBriefing(ctx, 200); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("excessive windowHours = %v, want ErrInvalidInput", err)
	}

	h.caller.status = "stopped"
	if _, err := h.svc.GenerateBriefing(ctx, 0); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("stopped module GenerateBriefing = %v, want ErrModuleUnavailable", err)
	}
	h.caller.status = "healthy"

	// Seed a monitor whose Name contains an IP literal to verify GenerateBriefing scrubs Name before /v1/briefing.
	if err := h.store.InsertHealthMonitor(ctx, store.HealthMonitorRecord{
		ID:                "tls-dirty-name",
		Name:              "TLS https://192.0.2.10:443",
		Kind:              "tls",
		Target:            "192.0.2.10:443",
		ExpectedStatus:    200,
		TimeoutMS:         3000,
		IntervalS:         60,
		FailureThreshold:  3,
		RecoveryThreshold: 1,
		CertWarnDays:      []int{14, 7},
		Enabled:           true,
		CreatedAt:         "2026-12-17T00:00:00Z",
		UpdatedAt:         "2026-12-17T00:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	mon, _ := h.store.GetHealthMonitor(ctx, "tls-dirty-name")
	obs, _ := h.store.GetHealthObservation(ctx, "tls-dirty-name")
	daysLeft := 5
	notAfter := "2026-12-22T12:00:00Z"
	if err := h.store.CommitHealthResult(ctx, store.HealthResultMutation{
		Monitor:     mon,
		Previous:    obs,
		Observation: store.HealthObservation{State: "up", ConsecutiveSuccesses: 1, CheckedAt: "2026-12-17T11:55:00Z", LastChangeAt: "2026-12-17T11:55:00Z"},
		Sample:      store.HealthSample{MonitorID: "tls-dirty-name", TS: "2026-12-17T11:55:00Z", State: "up", CertDaysLeft: &daysLeft, NotAfter: &notAfter},
	}, nil); err != nil {
		t.Fatal(err)
	}

	var capturedReq wireBriefingRequest
	h.caller.callFn = func(_ context.Context, _, _, path string, in, out any, _ time.Duration) error {
		if path == "/v1/briefing" {
			capturedReq = in.(wireBriefingRequest)
			resp := out.(*wireBriefingResponse)
			*resp = wireBriefingResponse{
				OK:          true,
				GeneratedAt: "2026-12-17T12:00:00Z",
				WindowHours: 24,
				Severity:    BriefingSeverityCritical,
				Subject:     "[Synapse Briefing][CRITICAL] 2026-12-17 (24h)",
				TextBody:    "1 expiring cert",
				ContentHash: "deadbeef0123456789abcdef0123456789abcdef0123456789abcdef01234567",
			}
		}
		return nil
	}

	br, err := h.svc.GenerateBriefing(ctx, 0)
	if err != nil {
		t.Fatalf("GenerateBriefing: %v", err)
	}
	if len(capturedReq.Summary.ExpiringCerts) != 1 || capturedReq.Summary.ExpiringCerts[0].Name != "" {
		t.Fatalf("expected dirty monitor Name scrubbed to empty string, got %+v", capturedReq.Summary.ExpiringCerts)
	}
	if br.WindowHours != 24 || br.Delivered {
		t.Fatalf("unexpected briefing record: %+v", br)
	}
	storedBriefings, err := h.svc.ListBriefings(ctx, 10)
	if err != nil || len(storedBriefings) != 1 || storedBriefings[0].ContentHash != br.ContentHash {
		t.Fatalf("ListBriefings = %+v (%v)", storedBriefings, err)
	}

	// Closed store propagates clean database errors across HandleEvent and GenerateBriefing.
	_ = h.store.Close()
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-1"}); err == nil {
		t.Fatal("expected error on HandleEvent with closed store")
	}
	if _, err := h.svc.GenerateBriefing(ctx, 24); err == nil {
		t.Fatal("expected error on GenerateBriefing with closed store")
	}
}
