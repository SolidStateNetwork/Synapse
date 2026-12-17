package alerts

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

func boolPtr(v bool) *bool { return &v }

func postEvaluate(t *testing.T, eng *Engine, req EvaluateRequest) (*httptest.ResponseRecorder, EvaluateResponse) {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal EvaluateRequest: %v", err)
	}
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/evaluate", bytes.NewReader(raw))
	httpReq.Header.Set(modulecontract.ModuleTokenHeader, "eval-token")
	rec := httptest.NewRecorder()
	eng.Handler().ServeHTTP(rec, httpReq)
	var resp EvaluateResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal EvaluateResponse: %v", err)
		}
	}
	return rec, resp
}

func TestEvaluateRuleOrderFiltersAndDedupDeterminism(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{ModuleToken: "eval-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	req := EvaluateRequest{
		Now: "2026-12-17T10:00:00Z",
		Event: EvalEvent{
			Type:      EventHealthCheckDown,
			Severity:  SeverityWarning,
			MonitorID: "mon-api",
			NodeID:    "node-edge-01",
			Tags:      []string{"prod", "api"},
		},
		Rules: []EvalRule{
			{
				ID:         "rule-disabled",
				Enabled:    boolPtr(false),
				EventTypes: []string{EventHealthCheckDown},
				Channels:   []string{ChannelNtfy},
			},
			{
				ID:          "rule-min-crit",
				EventTypes:  []string{EventHealthCheckDown},
				MinSeverity: SeverityCritical,
				Channels:    []string{ChannelSMTP},
			},
			{
				ID:         "rule-tag-mismatch",
				EventTypes: []string{EventHealthCheckDown},
				Tags:       []string{"prod", "db"},
				Channels:   []string{ChannelWebhook},
			},
			{
				ID:         "rule-match",
				EventTypes: []string{EventHealthCheckDown, EventBackupRunFailed},
				Severities: []string{SeverityWarning, SeverityCritical},
				MonitorIDs: []string{"mon-api"},
				NodeIDs:    []string{"node-edge-01"},
				Tags:       []string{"prod"},
				Channels:   []string{ChannelNtfy, ChannelWebhook},
			},
		},
	}

	rec1, resp1 := postEvaluate(t, eng, req)
	if rec1.Code != http.StatusOK || !resp1.OK {
		t.Fatalf("status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	rec2, resp2 := postEvaluate(t, eng, req)
	if rec2.Code != http.StatusOK || !reflect.DeepEqual(resp1, resp2) {
		t.Fatalf("non-deterministic evaluation: %+v vs %+v", resp1, resp2)
	}

	if len(resp1.Decisions) != 4 {
		t.Fatalf("decisions len = %d, want 4", len(resp1.Decisions))
	}

	const wantDedup = "rule-match:health.check.down:mon-api"
	gotActions := []string{
		resp1.Decisions[0].Action,
		resp1.Decisions[1].Action,
		resp1.Decisions[2].Action,
		resp1.Decisions[3].Action,
	}
	wantActions := []string{ActionNoop, ActionNoop, ActionNoop, ActionFire}
	if !reflect.DeepEqual(gotActions, wantActions) {
		t.Fatalf("actions = %v, want %v", gotActions, wantActions)
	}
	matchDec := resp1.Decisions[3]
	if matchDec.RuleID != "rule-match" || matchDec.DedupKey != wantDedup || matchDec.Severity != SeverityWarning || matchDec.Step != 0 {
		t.Fatalf("unexpected match decision: %+v", matchDec)
	}
	if !reflect.DeepEqual(matchDec.Channels, []string{ChannelNtfy, ChannelWebhook}) {
		t.Fatalf("channels = %v, want [ntfy webhook]", matchDec.Channels)
	}
}

func TestEvaluateQuietHoursOvernightWrapAndCriticalBypass(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{ModuleToken: "eval-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	rule := EvalRule{
		ID:         "ops-overnight",
		EventTypes: []string{EventHealthNodeAnomaly, EventPanicLockdownTriggered},
		Channels:   []string{ChannelNtfy},
		QuietHours: &QuietHours{
			Start:            "22:00",
			End:              "07:00",
			BypassSeverities: []string{SeverityCritical},
		},
	}

	cases := []struct {
		name       string
		now        string
		eventType  string
		severity   string
		wantAction string
		wantChans  []string
	}{
		{
			name:       "before quiet hours fires warning",
			now:        "2026-12-17T21:59:59Z",
			eventType:  EventHealthNodeAnomaly,
			severity:   SeverityWarning,
			wantAction: ActionFire,
			wantChans:  []string{ChannelNtfy},
		},
		{
			name:       "exact start 22:00 suppresses warning",
			now:        "2026-12-17T22:00:00Z",
			eventType:  EventHealthNodeAnomaly,
			severity:   SeverityWarning,
			wantAction: ActionSuppressQuiet,
			wantChans:  []string{},
		},
		{
			name:       "after midnight 02:30 suppresses warning",
			now:        "2026-12-18T02:30:00Z",
			eventType:  EventHealthNodeAnomaly,
			severity:   SeverityWarning,
			wantAction: ActionSuppressQuiet,
			wantChans:  []string{},
		},
		{
			name:       "06:59 still in overnight quiet hours",
			now:        "2026-12-18T06:59:45Z",
			eventType:  EventHealthNodeAnomaly,
			severity:   SeverityWarning,
			wantAction: ActionSuppressQuiet,
			wantChans:  []string{},
		},
		{
			name:       "exact end 07:00 resumes firing",
			now:        "2026-12-18T07:00:00Z",
			eventType:  EventHealthNodeAnomaly,
			severity:   SeverityWarning,
			wantAction: ActionFire,
			wantChans:  []string{ChannelNtfy},
		},
		{
			name:       "critical panic alert bypasses overnight quiet hours",
			now:        "2026-12-18T03:15:00Z",
			eventType:  EventPanicLockdownTriggered,
			severity:   SeverityCritical,
			wantAction: ActionFire,
			wantChans:  []string{ChannelNtfy},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, resp := postEvaluate(t, eng, EvaluateRequest{
				Now: tc.now,
				Event: EvalEvent{
					Type:     tc.eventType,
					Severity: tc.severity,
					EntityID: "node-01",
				},
				Rules: []EvalRule{rule},
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
			}
			dec := resp.Decisions[0]
			if dec.Action != tc.wantAction || !reflect.DeepEqual(dec.Channels, tc.wantChans) {
				t.Fatalf("got decision %+v, want action=%s channels=%v", dec, tc.wantAction, tc.wantChans)
			}
		})
	}
}

func TestEvaluateSilenceWindowsEscalationAndResolve(t *testing.T) {
	t.Parallel()

	fixedClock := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	eng, err := New(Config{
		ModuleToken: "eval-token",
		Clock:       func() time.Time { return fixedClock },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	escRule := EvalRule{
		ID:         "cert-and-down",
		EventTypes: []string{EventHealthCheckDown, EventHealthCertExpiring},
		Escalation: []EscalationStep{
			{Step: 0, EscalateAfterS: 0, Channels: []string{ChannelNtfy}},
			{Step: 1, EscalateAfterS: 300, Channels: []string{ChannelNtfy, ChannelSMTP}},
			{Step: 2, EscalateAfterS: 900, Channels: []string{ChannelNtfy, ChannelSMTP, ChannelWebhook}},
		},
	}

	t.Run("active silence half-open boundary starts_at <= now < ends_at", func(t *testing.T) {
		t.Parallel()
		sil := Silence{
			ID:       "maint-1",
			StartsAt: "2026-12-17T12:00:00Z",
			EndsAt:   "2026-12-17T13:00:00Z",
			Matcher:  SilenceMatcher{MonitorID: "mon-tls"},
		}
		// At exact starts_at -> silenced.
		_, respStart := postEvaluate(t, eng, EvaluateRequest{
			Now:      "2026-12-17T12:00:00Z",
			Event:    EvalEvent{Type: EventHealthCertExpiring, Severity: SeverityWarning, MonitorID: "mon-tls"},
			Rules:    []EvalRule{escRule},
			Silences: []Silence{sil},
		})
		if respStart.Decisions[0].Action != ActionSuppressSilenced {
			t.Fatalf("at starts_at got %+v, want %s", respStart.Decisions[0], ActionSuppressSilenced)
		}

		// At exact ends_at -> no longer silenced -> fire.
		_, respEnd := postEvaluate(t, eng, EvaluateRequest{
			Now:      "2026-12-17T13:00:00Z",
			Event:    EvalEvent{Type: EventHealthCertExpiring, Severity: SeverityWarning, MonitorID: "mon-tls"},
			Rules:    []EvalRule{escRule},
			Silences: []Silence{sil},
		})
		if respEnd.Decisions[0].Action != ActionFire {
			t.Fatalf("at ends_at got %+v, want %s", respEnd.Decisions[0], ActionFire)
		}
	})

	t.Run("dedup before threshold then escalate step 1 and step 2 unless acknowledged", func(t *testing.T) {
		t.Parallel()
		const dedupKey = "cert-and-down:health.check.down:mon-web"

		// 120s elapsed (< 300s) -> deduplicated noop.
		_, respDedup := postEvaluate(t, eng, EvaluateRequest{
			Now:   "2026-12-17T12:02:00Z",
			Event: EvalEvent{Type: EventHealthCheckDown, Severity: SeverityCritical, MonitorID: "mon-web"},
			Rules: []EvalRule{escRule},
			ActiveIncidents: []ActiveIncident{
				{RuleID: "cert-and-down", DedupKey: dedupKey, OpenedAt: "2026-12-17T12:00:00Z", CurrentStep: 0},
			},
		})
		if respDedup.Decisions[0].Action != ActionNoop {
			t.Fatalf("before escalate_after_s got %+v, want noop", respDedup.Decisions[0])
		}

		// 300s elapsed -> escalate to step 1.
		_, respEsc1 := postEvaluate(t, eng, EvaluateRequest{
			Now:   "2026-12-17T12:05:00Z",
			Event: EvalEvent{Type: EventHealthCheckDown, Severity: SeverityCritical, MonitorID: "mon-web"},
			Rules: []EvalRule{escRule},
			ActiveIncidents: []ActiveIncident{
				{RuleID: "cert-and-down", DedupKey: dedupKey, OpenedAt: "2026-12-17T12:00:00Z", CurrentStep: 0},
			},
		})
		if respEsc1.Decisions[0].Action != ActionEscalate || respEsc1.Decisions[0].Step != 1 ||
			!reflect.DeepEqual(respEsc1.Decisions[0].Channels, []string{ChannelNtfy, ChannelSMTP}) {
			t.Fatalf("step 1 escalate got %+v", respEsc1.Decisions[0])
		}

		// Acknowledged incident after 1000s -> noop.
		_, respAck := postEvaluate(t, eng, EvaluateRequest{
			Now:   "2026-12-17T12:20:00Z",
			Event: EvalEvent{Type: EventHealthCheckDown, Severity: SeverityCritical, MonitorID: "mon-web"},
			Rules: []EvalRule{escRule},
			ActiveIncidents: []ActiveIncident{
				{RuleID: "cert-and-down", DedupKey: dedupKey, OpenedAt: "2026-12-17T12:00:00Z", CurrentStep: 1, Acknowledged: true},
			},
		})
		if respAck.Decisions[0].Action != ActionNoop {
			t.Fatalf("acknowledged incident got %+v, want noop", respAck.Decisions[0])
		}

		// Recovery event resolves the open incident using its dedup_key.
		_, respResolve := postEvaluate(t, eng, EvaluateRequest{
			Event: EvalEvent{Type: EventHealthCheckRecovered, Severity: SeverityInfo, MonitorID: "mon-web"},
			Rules: []EvalRule{escRule},
			ActiveIncidents: []ActiveIncident{
				{RuleID: "cert-and-down", DedupKey: dedupKey, OpenedAt: "2026-12-17T12:00:00Z", CurrentStep: 1},
			},
		})
		if respResolve.Decisions[0].Action != ActionResolve || respResolve.Decisions[0].DedupKey != dedupKey {
			t.Fatalf("resolve got %+v, want resolve with %s", respResolve.Decisions[0], dedupKey)
		}

		// Recovery without open incident -> noop.
		_, respNoInc := postEvaluate(t, eng, EvaluateRequest{
			Event: EvalEvent{Type: EventHealthCheckRecovered, Severity: SeverityInfo, MonitorID: "mon-web"},
			Rules: []EvalRule{escRule},
		})
		if respNoInc.Decisions[0].Action != ActionNoop {
			t.Fatalf("recovery without active incident got %+v, want noop", respNoInc.Decisions[0])
		}
	})
}

func TestEvaluateRejectsInvalidPayloads(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{ModuleToken: "eval-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	baseEvent := EvalEvent{Type: EventSecurityIntrusionDetected, Severity: SeverityCritical, EntityID: "host-1"}
	badRequests := []struct {
		name string
		req  EvaluateRequest
	}{
		{
			name: "invalid now timestamp",
			req:  EvaluateRequest{Now: "not-a-timestamp", Event: baseEvent},
		},
		{
			name: "invalid event severity",
			req:  EvaluateRequest{Event: EvalEvent{Type: EventBackupRunFailed, Severity: "urgent"}},
		},
		{
			name: "invalid event type",
			req:  EvaluateRequest{Event: EvalEvent{Type: "BAD TYPE", Severity: SeverityWarning}},
		},
		{
			name: "duplicate rule id",
			req: EvaluateRequest{
				Event: baseEvent,
				Rules: []EvalRule{
					{ID: "dup", EventTypes: []string{EventSecurityIntrusionDetected}},
					{ID: "dup", EventTypes: []string{EventSecurityIntrusionDetected}},
				},
			},
		},
		{
			name: "invalid quiet hours format",
			req: EvaluateRequest{
				Event: baseEvent,
				Rules: []EvalRule{{
					ID:         "r1",
					EventTypes: []string{EventSecurityIntrusionDetected},
					QuietHours: &QuietHours{Start: "25:00", End: "07:00"},
				}},
			},
		},
		{
			name: "empty silence matcher rejected",
			req: EvaluateRequest{
				Event: baseEvent,
				Silences: []Silence{{
					ID:       "s1",
					StartsAt: "2026-12-17T10:00:00Z",
					EndsAt:   "2026-12-17T11:00:00Z",
				}},
			},
		},
		{
			name: "silence ends_at not after starts_at",
			req: EvaluateRequest{
				Event: baseEvent,
				Silences: []Silence{{
					ID:       "s1",
					StartsAt: "2026-12-17T11:00:00Z",
					EndsAt:   "2026-12-17T11:00:00Z",
					Matcher:  SilenceMatcher{RuleID: "r1"},
				}},
			},
		},
	}

	for _, tc := range badRequests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec, _ := postEvaluate(t, eng, tc.req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
