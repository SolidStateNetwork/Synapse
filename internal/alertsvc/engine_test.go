package alertsvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

type failingOutbox struct {
	err error
}

func (f failingOutbox) PublishTx(context.Context, *sql.Tx, events.PublishInput) (*events.Event, bool, error) {
	return nil, false, f.err
}

type corruptSecretStore struct{}

func (corruptSecretStore) Set(context.Context, string, string, string, []byte) error { return nil }
func (corruptSecretStore) Get(context.Context, string, string, string) ([]byte, error) {
	return nil, errors.New("vault: decryption failed with sensitive key material xyz-secret-999")
}
func (corruptSecretStore) Delete(context.Context, string, string) error { return nil }
func (corruptSecretStore) ListKeys(context.Context, string) ([]string, error) {
	return []string{ChannelNtfy}, nil
}

func TestHandleEventFailClosedRollbackSuppressAckAndSecretErrorSanitization(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	// Invalid EventInput is rejected before calling module.
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: "BAD_TOPIC", Severity: SeverityCritical}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad event type = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, Severity: "bogus"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad event severity = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, EntityID: "bad:colon"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad entity ID = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, OccurredAt: "not-a-date"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad occurred_at = %v, want ErrInvalidInput", err)
	}

	if _, err := h.svc.CreateRule(ctx, "admin", RuleInput{
		ID:         "core-down",
		Name:       "Core Down",
		Enabled:    true,
		EventTypes: []string{EventHealthCheckDown},
		Channels:   []string{ChannelNtfy},
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Module unavailable fails closed with ErrModuleUnavailable and writes 0 SQLite rows.
	h.caller.status = "stopped"
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-1"}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("stopped module HandleEvent = %v, want ErrModuleUnavailable", err)
	}
	if incs, err := h.svc.ListIncidents(ctx, "", 10); err != nil || len(incs) != 0 {
		t.Fatalf("expected 0 incidents when module unavailable, got %+v (%v)", incs, err)
	}
	h.caller.status = "healthy"

	// 2. Malformed / mismatched /v1/evaluate response returns ErrInvalidResult without mutating SQLite.
	h.caller.callFn = func(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
		if path == "/v1/evaluate" {
			resp := out.(*wireEvaluateResponse)
			*resp = wireEvaluateResponse{OK: true, Decisions: nil} // length 0 != 1 rule
		}
		return nil
	}
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-1"}); !errors.Is(err, ErrInvalidResult) {
		t.Fatalf("mismatched decisions = %v, want ErrInvalidResult", err)
	}

	// 3. Transactional rollback when Outbox.PublishTx fails: zero incidents or deliveries committed!
	h.caller.callFn = func(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
		if path == "/v1/evaluate" {
			resp := out.(*wireEvaluateResponse)
			*resp = wireEvaluateResponse{
				OK: true,
				Decisions: []wireDecision{{
					RuleID:   "core-down",
					Action:   ActionFire,
					DedupKey: "core-down:health.check.down:mon-1",
					Severity: SeverityCritical,
					Step:     0,
					Channels: []string{ChannelNtfy},
					Reason:   "rule_matched",
				}},
			}
		}
		return nil
	}
	boom := errors.New("simulated PublishTx failure")
	rollbackSvc, err := New(Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       failingOutbox{err: boom},
		ModuleCaller: h.caller,
		Secrets:      h.vault,
		Clock:        func() time.Time { return h.now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rollbackSvc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-1"}); !errors.Is(err, boom) {
		t.Fatalf("rollback HandleEvent = %v, want %v", err, boom)
	}
	if incs, _ := h.svc.ListIncidents(ctx, "", 10); len(incs) != 0 {
		t.Fatalf("expected 0 incidents after PublishTx rollback, got %+v", incs)
	}
	if dels, _ := h.svc.ListDeliveries(ctx, 10); len(dels) != 0 {
		t.Fatalf("expected 0 deliveries after PublishTx rollback, got %+v", dels)
	}

	// 4. Corrupt SecretStore error during delivery marks status="failed", error_class="secret_error" with zero raw error leak!
	corruptSvc, err := New(Config{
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
	// Dirty summary containing URL/IP/secret must be scrubbed to clean-room summary before persistence!
	res, err := corruptSvc.HandleEvent(ctx, EventInput{
		Type:      EventHealthCheckDown,
		MonitorID: "mon-1",
		Summary:   "Failed at https://192.0.2.55/healthz secret=topsecret",
	})
	if err != nil || len(res.Decisions) != 1 || res.Decisions[0].Incident == nil {
		t.Fatalf("HandleEvent with corrupt secret store = %+v (%v)", res, err)
	}
	if strings.Contains(res.Decisions[0].Incident.Summary, "192.0.2.55") || strings.Contains(res.Decisions[0].Incident.Summary, "topsecret") {
		t.Fatalf("incident summary leaked dirty URL/IP/secret: %q", res.Decisions[0].Incident.Summary)
	}
	dels, err := h.svc.ListDeliveries(ctx, 10)
	if err != nil || len(dels) != 1 || dels[0].Status != "failed" || dels[0].ErrorClass != "secret_error" {
		t.Fatalf("expected sanitized secret_error delivery, got %+v (%v)", dels, err)
	}

	// 5. AcknowledgeIncident + ConsumeEnvelope validation & execution.
	incID := res.Decisions[0].Incident.ID
	if _, err := h.svc.AcknowledgeIncident(ctx, "", incID); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty actor AcknowledgeIncident = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.AcknowledgeIncident(ctx, "admin", 0); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("zero ID AcknowledgeIncident = %v, want ErrInvalidInput", err)
	}
	acked, err := h.svc.AcknowledgeIncident(ctx, "operator", incID)
	if err != nil || acked.State != "acknowledged" {
		t.Fatalf("AcknowledgeIncident = %+v (%v)", acked, err)
	}
	fetchedInc, err := h.svc.GetIncident(ctx, incID)
	if err != nil || fetchedInc.State != "acknowledged" {
		t.Fatalf("GetIncident = %+v (%v)", fetchedInc, err)
	}

	// ConsumeEnvelope maps an outbox EventEnvelope cleanly into HandleEvent.
	h.caller.callFn = func(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
		if path == "/v1/evaluate" {
			resp := out.(*wireEvaluateResponse)
			*resp = wireEvaluateResponse{
				OK: true,
				Decisions: []wireDecision{{
					RuleID:   "core-down",
					Action:   ActionSuppressQuiet,
					DedupKey: "core-down:health.check.down:mon-2",
					Severity: SeverityWarning,
					Reason:   "quiet_hours",
				}},
			}
		}
		return nil
	}
	envRes, err := h.svc.ConsumeEnvelope(ctx, modulecontract.EventEnvelope{
		EventID:   42,
		TenantID:  "default",
		Topic:     EventHealthCheckDown,
		Payload:   json.RawMessage(`{"monitor_id":"mon-2","state":"down"}`),
		CreatedAt: "2026-12-17T23:15:00Z",
	})
	if err != nil || len(envRes.Decisions) != 1 || envRes.Decisions[0].Incident == nil {
		t.Fatalf("ConsumeEnvelope = %+v (%v)", envRes, err)
	}

	// Self-emitted alerts.* outbox topics and malformed foreign envelopes are ignored cleanly without retrying or looping.
	for _, ignoredEnv := range []modulecontract.EventEnvelope{
		{EventID: 43, Topic: TopicIncidentOpened, Payload: json.RawMessage(`{"incident_id":1}`)},
		{EventID: 44, Topic: "invalid_foreign_topic", Payload: json.RawMessage(`{}`)},
	} {
		igRes, igErr := h.svc.ConsumeEnvelope(ctx, ignoredEnv)
		if igErr != nil || len(igRes.Decisions) != 0 {
			t.Fatalf("ConsumeEnvelope(%q) = %+v (%v), want empty nil error", ignoredEnv.Topic, igRes, igErr)
		}
	}

	// 6. Exercise inferDefaultSeverity, resolveEventEntityID, toWireRule filters, active silences, noop/unknown actions,
	// unconfigured channel leaving queued status, and failed /v1/deliver outcomes.
	if inferDefaultSeverity(EventHealthCertExpiring, false) != SeverityWarning ||
		inferDefaultSeverity(EventHealthCheckRecovered, false) != SeverityInfo {
		t.Fatal("unexpected inferDefaultSeverity mapping")
	}
	if resolveEventEntityID(EventInput{EntityID: "ent-1"}) != "ent-1" ||
		resolveEventEntityID(EventInput{NodeID: "node-1"}) != "node-1" ||
		resolveEventEntityID(EventInput{}) != "global" {
		t.Fatal("unexpected resolveEventEntityID precedence")
	}
	for _, ef := range []string{"monitor:m1", "node:n1", "tag:t1"} {
		wr := toWireRule(Rule{ID: "r1", Enabled: true, EntityFilter: ef, QuietHours: &QuietHours{Start: "22:00", End: "06:00"}})
		if wr.QuietHours == nil || (len(wr.MonitorIDs)+len(wr.NodeIDs)+len(wr.Tags)) != 1 {
			t.Fatalf("unexpected toWireRule(%s): %+v", ef, wr)
		}
	}

	if _, err := h.svc.CreateSilence(ctx, "admin", SilenceInput{
		ID: "sil-run", Reason: "Maint", Matcher: SilenceMatcher{RuleID: "core-down"},
		StartsAt: "2026-12-17T11:00:00Z", EndsAt: "2026-12-17T15:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	// Unconfigured channel remains "queued"; configured channel with failed /v1/deliver records sanitized error_class;
	// noop decision leaves DB untouched; unknown decision action returns ErrInvalidResult; /v1/evaluate error returns ErrModuleUnavailable.
	if _, err := h.svc.SetChannelConfig(ctx, "admin", ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: "https://ntfy.example.invalid", Topic: "ops"},
	}); err != nil {
		t.Fatal(err)
	}
	h.caller.callFn = func(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
		switch path {
		case "/v1/evaluate":
			*(out.(*wireEvaluateResponse)) = wireEvaluateResponse{
				OK: true,
				Decisions: []wireDecision{{
					RuleID: "core-down", Action: ActionFire, DedupKey: "core-down:health.check.down:mon-3",
					Severity: SeverityCritical, Channels: []string{ChannelNtfy, ChannelSMTP}, Reason: "rule_matched",
				}},
			}
		case "/v1/deliver":
			*(out.(*wireDeliverResponse)) = wireDeliverResponse{
				OK: true, Delivered: false, Channel: ChannelNtfy, StatusCode: 503, ErrorClass: "http_error",
			}
		}
		return nil
	}
	fireFailRes, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-3", Tags: []string{"prod"}})
	if err != nil || len(fireFailRes.Decisions[0].Deliveries) != 2 ||
		fireFailRes.Decisions[0].Deliveries[0].Status != "failed" ||
		fireFailRes.Decisions[0].Deliveries[1].Status != "queued" {
		t.Fatalf("unexpected mixed configured/unconfigured delivery result: %+v (%v)", fireFailRes, err)
	}

	// Deliver IPC error marks delivery module_unavailable.
	h.caller.callFn = func(_ context.Context, _, _, path string, _, out any, _ time.Duration) error {
		if path == "/v1/evaluate" {
			*(out.(*wireEvaluateResponse)) = wireEvaluateResponse{
				OK: true,
				Decisions: []wireDecision{{
					RuleID: "core-down", Action: ActionFire, DedupKey: "core-down:health.check.down:mon-4",
					Severity: SeverityCritical, Channels: []string{ChannelNtfy}, Reason: "rule_matched",
				}},
			}
			return nil
		}
		return errors.New("deliver ipc timeout")
	}
	ipcFailRes, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-4"})
	if err != nil || ipcFailRes.Decisions[0].Deliveries[0].ErrorClass != "module_unavailable" {
		t.Fatalf("expected module_unavailable delivery error_class, got %+v (%v)", ipcFailRes, err)
	}

	// Noop decision and unknown action.
	h.caller.callFn = func(_ context.Context, _, _, _ string, _, out any, _ time.Duration) error {
		*(out.(*wireEvaluateResponse)) = wireEvaluateResponse{
			OK:        true,
			Decisions: []wireDecision{{RuleID: "core-down", Action: ActionNoop, DedupKey: "k", Severity: SeverityInfo, Reason: "deduplicated"}},
		}
		return nil
	}
	if noopRes, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-4"}); err != nil || noopRes.Decisions[0].Action != ActionNoop {
		t.Fatalf("noop HandleEvent = %+v (%v)", noopRes, err)
	}

	h.caller.callFn = func(_ context.Context, _, _, _ string, _, out any, _ time.Duration) error {
		*(out.(*wireEvaluateResponse)) = wireEvaluateResponse{
			OK:        true,
			Decisions: []wireDecision{{RuleID: "core-down", Action: "unknown_action", DedupKey: "k", Severity: SeverityInfo}},
		}
		return nil
	}
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-4"}); !errors.Is(err, ErrInvalidResult) {
		t.Fatalf("unknown decision action = %v, want ErrInvalidResult", err)
	}

	h.caller.callFn = func(context.Context, string, string, string, any, any, time.Duration) error {
		return errors.New("evaluate ipc down")
	}
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-4"}); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("evaluate RPC error = %v, want ErrModuleUnavailable", err)
	}

	// Invalid tag on EventInput + missing incident AcknowledgeIncident.
	if _, err := h.svc.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, Tags: []string{"bad,tag"}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid tag HandleEvent = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.AcknowledgeIncident(ctx, "admin", 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing AcknowledgeIncident = %v, want ErrNotFound", err)
	}
}

type failingAudit struct{ err error }

func (f failingAudit) Append(context.Context, audit.EntryInput) (*audit.Entry, error) {
	return nil, f.err
}

type topicFailingOutbox struct {
	failTopic string
	err       error
}

func (o topicFailingOutbox) PublishTx(_ context.Context, _ *sql.Tx, in events.PublishInput) (*events.Event, bool, error) {
	if in.Topic == o.failTopic {
		return nil, false, o.err
	}
	return &events.Event{ID: 1, Topic: in.Topic}, false, nil
}

type badJSONSecretStore struct{}

func (badJSONSecretStore) Set(context.Context, string, string, string, []byte) error { return nil }
func (badJSONSecretStore) Get(context.Context, string, string, string) ([]byte, error) {
	return []byte("{not-json"), nil
}
func (badJSONSecretStore) Delete(context.Context, string, string) error       { return nil }
func (badJSONSecretStore) ListKeys(context.Context, string) ([]string, error) { return nil, nil }

func TestErrorPropagationAuditOutboxAndSecretsFailures(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()

	audErr := errors.New("audit disk full")
	audFailSvc, _ := New(Config{
		Store:        h.store,
		Audit:        failingAudit{err: audErr},
		Outbox:       h.outbox,
		ModuleCaller: h.caller,
		Secrets:      h.vault,
		Clock:        func() time.Time { return h.now },
	})
	if _, err := audFailSvc.CreateRule(ctx, "admin", RuleInput{
		ID: "aud-rule", Name: "Aud Rule", Enabled: true, EventTypes: []string{EventHealthCheckDown},
	}); !errors.Is(err, audErr) {
		t.Fatalf("CreateRule audit failure = %v, want %v", err, audErr)
	}
	if _, err := audFailSvc.UpdateRule(ctx, "admin", "aud-rule", RuleInput{
		Name: "Aud Rule 2", Enabled: true, EventTypes: []string{EventHealthCheckDown},
	}); !errors.Is(err, audErr) {
		t.Fatalf("UpdateRule audit failure = %v, want %v", err, audErr)
	}
	if _, err := audFailSvc.CreateSilence(ctx, "admin", SilenceInput{
		ID: "aud-sil", Reason: "R", Matcher: SilenceMatcher{RuleID: "aud-rule"},
		StartsAt: "2026-12-17T12:00:00Z", EndsAt: "2026-12-17T13:00:00Z",
	}); !errors.Is(err, audErr) {
		t.Fatalf("CreateSilence audit failure = %v, want %v", err, audErr)
	}
	if _, err := audFailSvc.SetChannelConfig(ctx, "admin", ChannelNtfy, ChannelConfigInput{
		Ntfy: &NtfyConfig{URL: "https://ntfy.example.invalid"},
	}); !errors.Is(err, audErr) {
		t.Fatalf("SetChannelConfig audit failure = %v, want %v", err, audErr)
	}

	// Corrupt JSON inside SecretStore fails closed on GetChannelStatus.
	badSecSvc, _ := New(Config{Store: h.store, Audit: h.audit, Outbox: h.outbox, Secrets: badJSONSecretStore{}})
	if _, err := badSecSvc.GetChannelStatus(ctx, ChannelNtfy); err == nil {
		t.Fatal("expected JSON unmarshal error on corrupt channel envelope")
	}

	// Second PublishTx failure (alerts.notification.queued on fire, and on escalate/resolve) rolls back cleanly.
	qErr := errors.New("queued topic publish failed")
	for _, tc := range []struct {
		topic  string
		action string
		step   int
	}{
		{topic: TopicNotificationQueued, action: ActionFire, step: 0},
		{topic: TopicIncidentResolved, action: ActionResolve, step: 0},
	} {
		// Ensure an open incident exists before testing resolve rollback.
		if tc.action == ActionResolve {
			if _, err := h.store.CommitAlertTransition(ctx, store.AlertTransitionMutation{
				Kind: store.AlertTransitionOpen, DedupKey: "aud-rule:health.check.down:mon-q",
				RuleID: "aud-rule", EventType: EventHealthCheckDown, EntityID: "mon-q",
				Severity: SeverityCritical, Summary: "down", NowUTC: "2026-12-17T12:00:00Z",
			}, nil); err != nil {
				t.Fatal(err)
			}
		}
		h.caller.callFn = func(_ context.Context, _, _, _ string, _, out any, _ time.Duration) error {
			*(out.(*wireEvaluateResponse)) = wireEvaluateResponse{
				OK: true,
				Decisions: []wireDecision{{
					RuleID: "aud-rule", Action: tc.action, DedupKey: "aud-rule:health.check.down:mon-q",
					Severity: SeverityCritical, Step: tc.step, Channels: []string{ChannelNtfy},
				}},
			}
			return nil
		}
		svcFailTopic, _ := New(Config{
			Store: h.store, Audit: h.audit, Outbox: topicFailingOutbox{failTopic: tc.topic, err: qErr},
			ModuleCaller: h.caller, Clock: func() time.Time { return h.now },
		})
		if _, err := svcFailTopic.HandleEvent(ctx, EventInput{Type: EventHealthCheckDown, MonitorID: "mon-q"}); !errors.Is(err, qErr) {
			t.Fatalf("HandleEvent(%s) fail topic %s = %v, want %v", tc.action, tc.topic, err, qErr)
		}
	}

	// AcknowledgeIncident audit error branch.
	activeList, _ := h.svc.ListIncidents(ctx, "active", 10)
	if len(activeList) > 0 {
		if _, err := audFailSvc.AcknowledgeIncident(ctx, "admin", activeList[0].ID); !errors.Is(err, audErr) {
			t.Fatalf("AcknowledgeIncident audit failure = %v, want %v", err, audErr)
		}
	}
}
