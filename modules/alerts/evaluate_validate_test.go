package alerts

import (
	"net/http"
	"testing"
)

func TestEvaluateSameDayQuietHoursSilenceMatchersAndEntityFallbacks(t *testing.T) {
	t.Parallel()

	eng, err := New(Config{ModuleToken: "eval-token"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Same-day quiet hours (01:00-05:00) via request-level global QuietHours,
	// plus NodeID and "global" entity fallbacks and rule.Severity override.
	globalQH := &QuietHours{Start: "01:00", End: "05:00", BypassSeverities: []string{SeverityCritical}}
	rules := []EvalRule{
		{
			ID:         "node-rule",
			EventTypes: []string{EventHealthNodeAnomaly},
			Severity:   SeverityWarning,
			Channels:   []string{ChannelNtfy},
		},
		{
			ID:         "crit-override",
			EventTypes: []string{EventHealthNodeAnomaly},
			Severity:   SeverityCritical,
			Channels:   []string{ChannelSMTP},
		},
	}

	// At 02:00 UTC with NodeID fallback: warning suppressed, critical override fires.
	_, respNode := postEvaluate(t, eng, EvaluateRequest{
		Now:        "2026-12-17T02:00:00Z",
		QuietHours: globalQH,
		Event:      EvalEvent{Type: EventHealthNodeAnomaly, Severity: SeverityInfo, NodeID: "node-a"},
		Rules:      rules,
	})
	if respNode.Decisions[0].Action != ActionSuppressQuiet || respNode.Decisions[0].DedupKey != "node-rule:health.node.anomaly:node-a" {
		t.Fatalf("expected suppress_quiet with node entity fallback, got %+v", respNode.Decisions[0])
	}
	if respNode.Decisions[1].Action != ActionFire || respNode.Decisions[1].Severity != SeverityCritical {
		t.Fatalf("expected critical override to bypass quiet hours, got %+v", respNode.Decisions[1])
	}

	// Global entity fallback + Resolved=true recovery + custom *.recovered event.
	_, respGlobal := postEvaluate(t, eng, EvaluateRequest{
		Now:   "2026-12-17T06:00:00Z",
		Event: EvalEvent{Type: EventBackupRunFailed, Severity: SeverityWarning, Resolved: true},
		Rules: []EvalRule{
			{ID: "bkp-rule", EventTypes: []string{EventBackupRunFailed}, MonitorIDs: []string{"other"}},
			{ID: "bkp-match", EventTypes: []string{EventBackupRunFailed}, Channels: []string{ChannelWebhook}},
		},
		ActiveIncidents: []ActiveIncident{
			{RuleID: "bkp-match", DedupKey: "bkp-match:backup.run.failed:global", OpenedAt: "2026-12-17T05:00:00Z", CurrentStep: 0},
		},
	})
	if respGlobal.Decisions[0].Action != ActionNoop || respGlobal.Decisions[1].Action != ActionResolve {
		t.Fatalf("unexpected resolved global decisions: %+v", respGlobal.Decisions)
	}

	_, respCustomRec := postEvaluate(t, eng, EvaluateRequest{
		Now:   "2026-12-17T06:00:00Z",
		Event: EvalEvent{Type: "service.probe.recovered", Severity: SeverityInfo, EntityID: "svc-1"},
		Rules: []EvalRule{{ID: "svc-rule", EventTypes: []string{"service.probe.down"}, Channels: []string{ChannelNtfy}}},
		ActiveIncidents: []ActiveIncident{
			{RuleID: "svc-rule", DedupKey: "svc-rule:service.probe.down:svc-1", OpenedAt: "2026-12-17T05:00:00Z", CurrentStep: 2},
		},
	})
	if respCustomRec.Decisions[0].Action != ActionResolve {
		t.Fatalf("expected custom .recovered resolve, got %+v", respCustomRec.Decisions[0])
	}

	// Comprehensive SilenceMatcher non-matching and matching branches + rule without escalation steps.
	_, respSil := postEvaluate(t, eng, EvaluateRequest{
		Now: "2026-12-17T10:00:00Z",
		Event: EvalEvent{
			Type:      EventSecurityIntrusionDetected,
			Severity:  SeverityWarning,
			EntityID:  "ent-1",
			MonitorID: "mon-1",
			NodeID:    "node-1",
			Tags:      []string{"edge", "dmz"},
		},
		Rules: []EvalRule{
			{ID: "sec-1", EventTypes: []string{EventSecurityIntrusionDetected}},
			{ID: "sec-2", EventTypes: []string{EventSecurityIntrusionDetected}, NodeIDs: []string{"node-other"}},
			{ID: "sec-3", EventTypes: []string{EventSecurityIntrusionDetected}, Severities: []string{SeverityCritical}},
			{ID: "sec-5", EventTypes: []string{EventBackupRunFailed}},
		},
		Silences: []Silence{
			{ID: "s-expired", StartsAt: "2026-12-17T07:00:00Z", EndsAt: "2026-12-17T08:00:00Z", Matcher: SilenceMatcher{RuleID: "sec-1"}},
			{ID: "s-rule", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{RuleID: "other"}},
			{ID: "s-ev", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{EventType: EventBackupRunFailed}},
			{ID: "s-ent", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{EntityID: "ent-other"}},
			{ID: "s-mon", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{MonitorID: "mon-other"}},
			{ID: "s-node", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{NodeID: "node-other"}},
			{ID: "s-sev", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{Severity: SeverityCritical}},
			{ID: "s-tag-miss", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{Tags: []string{"edge", "missing"}}},
			{ID: "s-hit", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z", Matcher: SilenceMatcher{
				RuleID: "sec-4", EventType: EventSecurityIntrusionDetected, EntityID: "ent-1", NodeID: "node-1", Severity: SeverityWarning, Tags: []string{"edge"},
			}},
		},
	})
	if respSil.Decisions[0].Action != ActionFire || respSil.Decisions[1].Action != ActionNoop || respSil.Decisions[2].Action != ActionNoop || respSil.Decisions[3].Action != ActionNoop {
		t.Fatalf("unexpected silence/filter decisions: %+v", respSil.Decisions)
	}

	_, respHit := postEvaluate(t, eng, EvaluateRequest{
		Now:   "2026-12-17T10:00:00Z",
		Event: EvalEvent{Type: EventSecurityIntrusionDetected, Severity: SeverityWarning, EntityID: "ent-1", NodeID: "node-1", Tags: []string{"edge"}},
		Rules: []EvalRule{{ID: "sec-4", EventTypes: []string{EventSecurityIntrusionDetected}, Channels: []string{ChannelNtfy}}},
		Silences: []Silence{{
			ID: "s-hit", StartsAt: "2026-12-17T09:00:00Z", EndsAt: "2026-12-17T11:00:00Z",
			Matcher: SilenceMatcher{RuleID: "sec-4", EventType: EventSecurityIntrusionDetected, EntityID: "ent-1", NodeID: "node-1", Severity: SeverityWarning, Tags: []string{"edge"}},
		}},
	})
	if respHit.Decisions[0].Action != ActionSuppressSilenced {
		t.Fatalf("expected full matcher silence hit, got %+v", respHit.Decisions[0])
	}
}

func TestEvaluateValidationEdgeCases(t *testing.T) {
	t.Parallel()
	eng, _ := New(Config{ModuleToken: "eval-token"})
	ev := EvalEvent{Type: EventHealthCheckDown, Severity: SeverityWarning, EntityID: "mon-1"}

	invalid := []EvaluateRequest{
		{Event: EvalEvent{Type: EventHealthCheckDown, Severity: SeverityWarning, EntityID: "bad:id"}},
		{Event: ev, QuietHours: &QuietHours{Start: "07:00", End: "07:00"}},
		{Event: ev, QuietHours: &QuietHours{Start: "01:00", End: "02:00", BypassSeverities: []string{"bad"}}},
		{Event: ev, Rules: []EvalRule{{ID: "r1"}}},
		{Event: ev, Rules: []EvalRule{{ID: "r1", EventTypes: []string{"INVALID"}}}},
		{Event: ev, Rules: []EvalRule{{ID: "r1", EventTypes: []string{EventHealthCheckDown}, Severities: []string{"bad"}}}},
		{Event: ev, Rules: []EvalRule{{ID: "r1", EventTypes: []string{EventHealthCheckDown}, MinSeverity: "bad"}}},
		{Event: ev, Rules: []EvalRule{{ID: "r1", EventTypes: []string{EventHealthCheckDown}, Severity: "bad"}}},
		{Event: ev, Rules: []EvalRule{{ID: "r1", EventTypes: []string{EventHealthCheckDown}, Escalation: []EscalationStep{{Step: -1}}}}},
		{Event: ev, Silences: []Silence{{ID: "bad id", StartsAt: "2026-12-17T01:00:00Z", EndsAt: "2026-12-17T02:00:00Z", Matcher: SilenceMatcher{RuleID: "r1"}}}},
		{Event: ev, ActiveIncidents: []ActiveIncident{{RuleID: "r1", DedupKey: "", OpenedAt: "2026-12-17T01:00:00Z"}}},
		{Event: ev, ActiveIncidents: []ActiveIncident{{RuleID: "r1", DedupKey: "r1:a:b", OpenedAt: "invalid"}}},
	}
	for i, req := range invalid {
		rec, _ := postEvaluate(t, eng, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("case %d: got %d, want 400", i, rec.Code)
		}
	}
}
