package alertsvc

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

const testMasterKey = "test-only-random-master-secret-key-with-at-least-32-chars-998877"

type testHarness struct {
	svc    *Service
	store  *store.Store
	audit  *audit.Logger
	outbox *events.Outbox
	vault  *vault.Vault
	caller *stubCaller
	now    time.Time
}

type stubCaller struct {
	status       string
	circuitState string
	getErr       error
	callFn       func(ctx context.Context, name, method, path string, in, out any, timeout time.Duration) error
}

func (c *stubCaller) GetModule(_ context.Context, _ string) (store.ModuleStateRecord, error) {
	if c.getErr != nil {
		return store.ModuleStateRecord{}, c.getErr
	}
	return store.ModuleStateRecord{
		Name:         ModuleName,
		Status:       c.status,
		CircuitState: c.circuitState,
	}, nil
}

func (c *stubCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, timeout time.Duration) error {
	if c.callFn == nil {
		return errors.New("unexpected CallJSONWithTimeout")
	}
	return c.callFn(ctx, name, method, path, in, out, timeout)
}

func newTestHarness(t *testing.T) *testHarness {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("new audit: %v", err)
	}
	ob, err := events.New(st, events.Config{})
	if err != nil {
		t.Fatalf("new outbox: %v", err)
	}
	v, err := vault.New(testMasterKey, st)
	if err != nil {
		t.Fatalf("new vault: %v", err)
	}
	caller := &stubCaller{status: "healthy", circuitState: "closed"}
	h := &testHarness{
		store:  st,
		audit:  aud,
		outbox: ob,
		vault:  v,
		caller: caller,
		now:    time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC),
	}
	svc, err := New(Config{
		Store:        st,
		Audit:        aud,
		Outbox:       ob,
		ModuleCaller: caller,
		Secrets:      v,
		Clock:        func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatalf("new alertsvc: %v", err)
	}
	h.svc = svc
	return h
}

func TestNewValidationAndModuleAvailability(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	if _, err := New(Config{Audit: h.audit, Outbox: h.outbox}); err == nil {
		t.Fatal("expected nil Store rejection")
	}
	if _, err := New(Config{Store: h.store, Outbox: h.outbox}); err == nil {
		t.Fatal("expected nil Audit rejection")
	}
	if _, err := New(Config{Store: h.store, Audit: h.audit}); err == nil {
		t.Fatal("expected nil Outbox rejection")
	}

	// Nil ModuleCaller and nil Clock are valid for offline reads.
	offline, err := New(Config{Store: h.store, Audit: h.audit, Outbox: h.outbox})
	if err != nil {
		t.Fatalf("offline New failed: %v", err)
	}
	if offline.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false when caller is nil")
	}

	if !h.svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=true when healthy and closed")
	}
	h.caller.status = "degraded"
	if !h.svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=true when degraded and closed")
	}
	h.caller.circuitState = "open"
	if h.svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false when circuit breaker is open")
	}
	h.caller.circuitState = "closed"
	h.caller.status = "stopped"
	if h.svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false when module is stopped")
	}
	h.caller.getErr = errors.New("not registered")
	if h.svc.ModuleAvailable(ctx) {
		t.Fatal("expected ModuleAvailable=false on GetModule error")
	}
}

func TestRulesCRUDMonotonicUpdateCapacityAndAudit(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	in := RuleInput{
		ID:           "ops-down",
		Name:         "  Core Monitor Down  ",
		Enabled:      true,
		EventTypes:   []string{EventHealthCheckDown, EventHealthCheckDown},
		Severities:   []string{SeverityCritical, SeverityWarning},
		EntityFilter: "monitor:mon-core",
		Channels:     []string{ChannelNtfy, ChannelWebhook},
		QuietHours: &QuietHours{
			Start:            "22:00",
			End:              "07:00",
			BypassSeverities: []string{SeverityCritical},
		},
		Escalation: []EscalationStep{
			{Step: 1, EscalateAfterS: 300, Channels: []string{ChannelSMTP}},
		},
	}

	created, err := h.svc.CreateRule(ctx, "admin", in)
	if err != nil {
		t.Fatalf("CreateRule: %v", err)
	}
	if created.Name != "Core Monitor Down" || len(created.EventTypes) != 1 || !created.Enabled {
		t.Fatalf("unexpected created rule: %+v", created)
	}
	if _, err := h.svc.CreateRule(ctx, "admin", in); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate CreateRule = %v, want ErrExists", err)
	}

	// Frozen clock UpdateRule must advance UpdatedAt monotonically and preserve CreatedAt.
	in.Name = "Core Monitor Down v2"
	in.Enabled = false
	updated, err := h.svc.UpdateRule(ctx, "admin", "ops-down", in)
	if err != nil {
		t.Fatalf("UpdateRule: %v", err)
	}
	createdTS, _ := time.Parse(time.RFC3339Nano, created.UpdatedAt)
	updatedTS, _ := time.Parse(time.RFC3339Nano, updated.UpdatedAt)
	if updated.CreatedAt != created.CreatedAt || !updatedTS.After(createdTS) || updated.Enabled {
		t.Fatalf("unexpected monotonic update timestamps: created=%+v updated=%+v", created, updated)
	}

	// Mismatched ID in body vs path parameter is rejected.
	mismatch := in
	mismatch.ID = "different-id"
	if _, err := h.svc.UpdateRule(ctx, "admin", "ops-down", mismatch); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mismatched UpdateRule ID = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.UpdateRule(ctx, "admin", "missing-rule", RuleInput{Name: "X", EventTypes: []string{EventHealthCheckDown}}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing UpdateRule = %v, want ErrNotFound", err)
	}
	if _, err := h.svc.GetRule(ctx, "bad_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid ID GetRule = %v, want ErrInvalidInput", err)
	}
	if err := h.svc.DeleteRule(ctx, "admin", "bad_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid ID DeleteRule = %v, want ErrInvalidInput", err)
	}
	if err := h.svc.DeleteRule(ctx, "admin", "missing-rule"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing DeleteRule = %v, want ErrNotFound", err)
	}

	list, err := h.svc.ListRules(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "ops-down" {
		t.Fatalf("ListRules = %+v (%v)", list, err)
	}
	if gotRule, err := h.svc.GetRule(ctx, "ops-down"); err != nil || gotRule.ID != "ops-down" {
		t.Fatalf("GetRule = %+v (%v)", gotRule, err)
	}
	if err := h.svc.DeleteRule(ctx, "admin", "ops-down"); err != nil {
		t.Fatalf("DeleteRule: %v", err)
	}

	// Capacity cap check (200 rules).
	for i := 0; i < MaxRules; i++ {
		_, err := h.svc.CreateRule(ctx, "admin", RuleInput{
			ID:         fmt.Sprintf("rule-%03d", i),
			Name:       fmt.Sprintf("Rule %03d", i),
			Enabled:    true,
			EventTypes: []string{EventHealthCheckDown},
			Channels:   []string{ChannelNtfy},
		})
		if err != nil {
			t.Fatalf("CreateRule %d: %v", i, err)
		}
	}
	if _, err := h.svc.CreateRule(ctx, "admin", RuleInput{
		ID:         "rule-overflow",
		Name:       "Overflow",
		Enabled:    true,
		EventTypes: []string{EventHealthCheckDown},
		Channels:   []string{ChannelNtfy},
	}); !errors.Is(err, ErrCapacity) {
		t.Fatalf("expected ErrCapacity at %d rules, got %v", MaxRules, err)
	}

	rep, err := h.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: %+v (%v)", rep, err)
	}
}

func TestSilencesCRUDActiveWindowAndCapacity(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	sil, err := h.svc.CreateSilence(ctx, "admin", SilenceInput{
		ID:       "maint-edge",
		Reason:   "  Scheduled kernel reboot  ",
		Matcher:  SilenceMatcher{NodeID: "edge-node-01", Tags: []string{"prod"}},
		StartsAt: "2026-12-17T11:30:00Z",
		EndsAt:   "2026-12-17T13:00:00Z",
	})
	if err != nil {
		t.Fatalf("CreateSilence: %v", err)
	}
	if sil.Reason != "Scheduled kernel reboot" || sil.CreatedBy != "admin" {
		t.Fatalf("unexpected silence: %+v", sil)
	}
	if _, err := h.svc.CreateSilence(ctx, "admin", SilenceInput{
		ID:       "maint-edge",
		Reason:   "Duplicate",
		Matcher:  SilenceMatcher{NodeID: "edge-node-01"},
		StartsAt: "2026-12-17T11:30:00Z",
		EndsAt:   "2026-12-17T13:00:00Z",
	}); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate CreateSilence = %v, want ErrExists", err)
	}

	got, err := h.svc.GetSilence(ctx, "maint-edge")
	if err != nil || got.ID != "maint-edge" {
		t.Fatalf("GetSilence = %+v (%v)", got, err)
	}
	if _, err := h.svc.GetSilence(ctx, "INVALID_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid ID GetSilence = %v, want ErrInvalidInput", err)
	}

	active, err := h.svc.ListActiveSilences(ctx)
	if err != nil || len(active) != 1 {
		t.Fatalf("ListActiveSilences = %+v (%v)", active, err)
	}
	all, err := h.svc.ListSilences(ctx)
	if err != nil || len(all) != 1 {
		t.Fatalf("ListSilences = %+v (%v)", all, err)
	}

	if err := h.svc.DeleteSilence(ctx, "admin", "INVALID_ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid ID DeleteSilence = %v, want ErrInvalidInput", err)
	}
	if err := h.svc.DeleteSilence(ctx, "admin", "maint-edge"); err != nil {
		t.Fatalf("DeleteSilence: %v", err)
	}
	if err := h.svc.DeleteSilence(ctx, "admin", "maint-edge"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing DeleteSilence = %v, want ErrNotFound", err)
	}

	// Exercise remaining actor, ID, and filter guardrails on Service CRUD/read methods.
	if _, err := h.svc.CreateRule(ctx, "", RuleInput{ID: "valid-01", Name: "N", EventTypes: []string{EventHealthCheckDown}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor CreateRule = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.UpdateRule(ctx, "", "valid-01", RuleInput{Name: "N", EventTypes: []string{EventHealthCheckDown}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor UpdateRule = %v, want ErrInvalidInput", err)
	}
	if err := h.svc.DeleteRule(ctx, "", "valid-01"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor DeleteRule = %v, want ErrInvalidInput", err)
	}
	if err := h.svc.DeleteSilence(ctx, "", "valid-01"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor DeleteSilence = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.GetIncident(ctx, 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("GetIncident(0) = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.ListIncidents(ctx, "invalid-filter", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ListIncidents invalid filter = %v, want ErrInvalidInput", err)
	}
}
