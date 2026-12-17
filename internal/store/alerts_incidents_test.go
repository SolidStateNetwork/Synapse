package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestCommitAlertTransitionOpenEscalateAckResolveAndRollback(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	const dedup = "rule-main:health.check.down:mon-api"

	// 1. Transactional rollback when Outbox.PublishTx fails: zero incident or delivery rows persisted.
	boom := errors.New("outbox publish failure")
	_, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:      AlertTransitionOpen,
		DedupKey:  dedup,
		RuleID:    "rule-main",
		EventType: "health.check.down",
		EntityID:  "mon-api",
		Severity:  "critical",
		Step:      0,
		Summary:   "health.check.down (mon-api)",
		Channels:  []string{"ntfy", "webhook"},
		NowUTC:    "2026-12-17T12:00:00Z",
	}, func(context.Context, *sql.Tx, AlertTransitionOutcome) error {
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("expected rollback error %v, got %v", boom, err)
	}
	if list, err := st.ListAlertIncidents(ctx, "", 50); err != nil || len(list) != 0 {
		t.Fatalf("expected 0 incidents after rollback, got %+v (%v)", list, err)
	}
	if dels, err := st.ListAlertDeliveries(ctx, 50); err != nil || len(dels) != 0 {
		t.Fatalf("expected 0 deliveries after rollback, got %+v (%v)", dels, err)
	}

	// 2. Open incident + queued deliveries committed atomically.
	published := 0
	openOut, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:      AlertTransitionOpen,
		DedupKey:  dedup,
		RuleID:    "rule-main",
		EventType: "health.check.down",
		EntityID:  "mon-api",
		Severity:  "warning",
		Step:      0,
		Summary:   "Monitor mon-api is down",
		Channels:  []string{"ntfy", "webhook"},
		NowUTC:    "2026-12-17T12:00:00Z",
	}, func(_ context.Context, tx *sql.Tx, out AlertTransitionOutcome) error {
		if tx == nil || !out.Changed || out.Incident.ID <= 0 || len(out.Deliveries) != 2 {
			t.Fatalf("unexpected open outcome in tx callback: %+v", out)
		}
		published++
		return nil
	})
	if err != nil || published != 1 || openOut.Incident.State != "open" || len(openOut.Deliveries) != 2 {
		t.Fatalf("open CommitAlertTransition = %+v, err=%v", openOut, err)
	}
	if fetched, err := st.GetAlertIncident(ctx, openOut.Incident.ID); err != nil || fetched.DedupKey != dedup {
		t.Fatalf("GetAlertIncident = %+v (%v)", fetched, err)
	}
	if _, err := st.GetAlertIncident(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAlertIncident missing = %v, want ErrNotFound", err)
	}
	// Duplicate open on active dedup_key is an idempotent no-op.
	if dupOpen, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind: AlertTransitionOpen, DedupKey: dedup, NowUTC: "2026-12-17T12:00:30Z",
	}, nil); err != nil || dupOpen.Changed || dupOpen.Incident.ID != openOut.Incident.ID {
		t.Fatalf("duplicate open = %+v (%v)", dupOpen, err)
	}
	if _, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind: AlertTransitionEscalate, DedupKey: "missing:dedup:key", Step: 1, NowUTC: "2026-12-17T12:00:30Z",
	}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("escalate missing = %v, want ErrNotFound", err)
	}
	if _, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind: "unsupported", DedupKey: dedup, NowUTC: "2026-12-17T12:00:30Z",
	}, nil); err == nil {
		t.Fatal("expected error for unsupported AlertTransitionKind")
	}

	// Partial unique index forbids a second raw active row with the same dedup_key.
	if _, err := st.WriterDB().ExecContext(
		ctx,
		`INSERT INTO alert_incidents(dedup_key,rule_id,event_type,entity_id,severity,state,step,summary,opened_at,updated_at)
		 VALUES (?,?,?,?,?,'open',0,'dup','2026-12-17T12:01:00Z','2026-12-17T12:01:00Z')`,
		dedup, "rule-main", "health.check.down", "mon-api", "warning",
	); err == nil {
		t.Fatal("expected partial unique index to reject duplicate active dedup_key")
	}

	// Complete deliveries: one delivered, one failed with sanitized error_class.
	if err := st.CompleteAlertDelivery(ctx, openOut.Deliveries[0].ID, "delivered", 200, "", "2026-12-17T12:00:01Z"); err != nil {
		t.Fatalf("CompleteAlertDelivery delivered: %v", err)
	}
	if err := st.CompleteAlertDelivery(ctx, openOut.Deliveries[1].ID, "failed", 502, "http_error", "2026-12-17T12:00:02Z"); err != nil {
		t.Fatalf("CompleteAlertDelivery failed: %v", err)
	}
	if err := st.CompleteAlertDelivery(ctx, 999999, "delivered", 200, "", "2026-12-17T12:00:02Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CompleteAlertDelivery missing = %v, want ErrNotFound", err)
	}

	// 3. Escalate active incident to step 1 + queue escalation channel.
	escOut, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:     AlertTransitionEscalate,
		DedupKey: dedup,
		Severity: "critical",
		Step:     1,
		Summary:  "Monitor mon-api still down (step 1)",
		Channels: []string{"smtp"},
		NowUTC:   "2026-12-17T12:05:00Z",
	}, nil)
	if err != nil || !escOut.Changed || escOut.Incident.Step != 1 || escOut.Incident.Severity != "critical" || len(escOut.Deliveries) != 1 {
		t.Fatalf("escalate CommitAlertTransition = %+v, err=%v", escOut, err)
	}

	// 4. Suppress on existing active incident keeps current step without adding deliveries.
	supExisting, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:      AlertTransitionSuppress,
		DedupKey:  dedup,
		RuleID:    "rule-main",
		EventType: "health.check.down",
		EntityID:  "mon-api",
		Severity:  "critical",
		Summary:   "Suppressed while active",
		NowUTC:    "2026-12-17T12:06:00Z",
	}, nil)
	if err != nil || supExisting.Changed || supExisting.Incident.Step != 1 || len(supExisting.Deliveries) != 0 {
		t.Fatalf("suppress existing CommitAlertTransition = %+v, err=%v", supExisting, err)
	}

	// 5. Acknowledge incident (and verify idempotency + missing/resolved errors).
	if _, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:       AlertTransitionAcknowledge,
		IncidentID: 999999,
		NowUTC:     "2026-12-17T12:07:00Z",
	}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ack missing = %v, want ErrNotFound", err)
	}
	ackOut, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:       AlertTransitionAcknowledge,
		IncidentID: openOut.Incident.ID,
		NowUTC:     "2026-12-17T12:07:00Z",
	}, nil)
	if err != nil || ackOut.Incident.State != "acknowledged" || ackOut.Incident.AcknowledgedAt == nil || *ackOut.Incident.AcknowledgedAt != "2026-12-17T12:07:00Z" {
		t.Fatalf("ack CommitAlertTransition = %+v, err=%v", ackOut, err)
	}
	// Re-acknowledging preserves original acknowledged_at.
	ackAgain, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:       AlertTransitionAcknowledge,
		IncidentID: openOut.Incident.ID,
		NowUTC:     "2026-12-17T12:08:00Z",
	}, nil)
	if err != nil || ackAgain.Incident.AcknowledgedAt == nil || *ackAgain.Incident.AcknowledgedAt != "2026-12-17T12:07:00Z" {
		t.Fatalf("re-ack changed acknowledged_at: %+v (%v)", ackAgain, err)
	}

	// 6. Escalate on acknowledged incident is a no-op; resolve incident; acknowledging after resolution returns ErrConflict; re-opening same dedup_key works.
	if escAcked, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind: AlertTransitionEscalate, DedupKey: dedup, Step: 2, NowUTC: "2026-12-17T12:09:00Z",
	}, nil); err != nil || escAcked.Changed || escAcked.Incident.Step != 1 {
		t.Fatalf("escalate on acknowledged incident = %+v (%v)", escAcked, err)
	}
	resOut, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:     AlertTransitionResolve,
		DedupKey: dedup,
		NowUTC:   "2026-12-17T12:10:00Z",
	}, nil)
	if err != nil || !resOut.Changed || resOut.Incident.State != "resolved" || resOut.Incident.ResolvedAt == nil || *resOut.Incident.ResolvedAt != "2026-12-17T12:10:00Z" {
		t.Fatalf("resolve CommitAlertTransition = %+v, err=%v", resOut, err)
	}
	// Resolve when no active incident exists is an idempotent no-op.
	if resNoop, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind: AlertTransitionResolve, DedupKey: dedup, NowUTC: "2026-12-17T12:10:30Z",
	}, nil); err != nil || resNoop.Changed {
		t.Fatalf("resolve noop = %+v (%v)", resNoop, err)
	}
	if _, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:       AlertTransitionAcknowledge,
		IncidentID: openOut.Incident.ID,
		NowUTC:     "2026-12-17T12:11:00Z",
	}, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("ack resolved incident = %v, want ErrConflict", err)
	}

	// Suppress on a fresh dedup_key opens an incident with 0 queued deliveries; subsequent reopen of resolved dedup_key also succeeds.
	supFresh, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:      AlertTransitionSuppress,
		DedupKey:  dedup,
		RuleID:    "rule-main",
		EventType: "health.check.down",
		EntityID:  "mon-api",
		Severity:  "warning",
		Summary:   "Opened during quiet hours",
		NowUTC:    "2026-12-17T23:00:00Z",
	}, nil)
	if err != nil || !supFresh.Changed || supFresh.Incident.ID == openOut.Incident.ID || supFresh.Incident.State != "open" || len(supFresh.Deliveries) != 0 {
		t.Fatalf("suppress fresh after resolve = %+v, err=%v", supFresh, err)
	}
}

func TestListAlertIncidentsDeliveriesBriefingsAndEventCounts(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	if incs, err := st.ListAlertIncidents(ctx, "", 10); err != nil || incs == nil || len(incs) != 0 {
		t.Fatalf("empty ListAlertIncidents = %#v, %v", incs, err)
	}
	if dels, err := st.ListAlertDeliveries(ctx, 10); err != nil || dels == nil || len(dels) != 0 {
		t.Fatalf("empty ListAlertDeliveries = %#v, %v", dels, err)
	}
	if brs, err := st.ListAlertBriefings(ctx, 10); err != nil || brs == nil || len(brs) != 0 {
		t.Fatalf("empty ListAlertBriefings = %#v, %v", brs, err)
	}

	// Seed two incidents: one resolved, one open, plus one standalone delivery.
	first, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:      AlertTransitionOpen,
		DedupKey:  "r1:health.check.down:mon-1",
		RuleID:    "r1",
		EventType: "health.check.down",
		EntityID:  "mon-1",
		Severity:  "warning",
		Summary:   "mon-1 down",
		Channels:  []string{"ntfy"},
		NowUTC:    "2026-12-17T08:00:00Z",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:     AlertTransitionResolve,
		DedupKey: "r1:health.check.down:mon-1",
		NowUTC:   "2026-12-17T08:10:00Z",
	}, nil); err != nil {
		t.Fatal(err)
	}

	second, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{
		Kind:      AlertTransitionOpen,
		DedupKey:  "r1:health.check.down:mon-2",
		RuleID:    "r1",
		EventType: "health.check.down",
		EntityID:  "mon-2",
		Severity:  "critical",
		Summary:   "mon-2 down",
		Channels:  []string{"webhook"},
		NowUTC:    "2026-12-17T09:00:00Z",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}

	allIncs, err := st.ListAlertIncidents(ctx, "", 0)
	if err != nil || len(allIncs) != 2 || allIncs[0].ID != second.Incident.ID || allIncs[1].ID != first.Incident.ID {
		t.Fatalf("ListAlertIncidents all = %+v (%v)", allIncs, err)
	}
	activeIncs, err := st.ListAlertIncidents(ctx, "active", 10)
	if err != nil || len(activeIncs) != 1 || activeIncs[0].ID != second.Incident.ID {
		t.Fatalf("ListAlertIncidents active = %+v (%v)", activeIncs, err)
	}
	resolvedIncs, err := st.ListAlertIncidents(ctx, "resolved", 10)
	if err != nil || len(resolvedIncs) != 1 || resolvedIncs[0].ID != first.Incident.ID {
		t.Fatalf("ListAlertIncidents resolved = %+v (%v)", resolvedIncs, err)
	}

	standalone, err := st.InsertAlertDelivery(ctx, AlertDeliveryRecord{
		DedupKey:    "briefing:hash123",
		Channel:     "smtp",
		Status:      "delivered",
		StatusCode:  250,
		ErrorClass:  "",
		AttemptedAt: "2026-12-17T09:30:00Z",
	})
	if err != nil || standalone.ID <= 0 {
		t.Fatalf("InsertAlertDelivery = %+v (%v)", standalone, err)
	}

	dels, err := st.ListAlertDeliveries(ctx, 0)
	if err != nil || len(dels) != 3 || dels[0].ID != standalone.ID {
		t.Fatalf("ListAlertDeliveries = %+v (%v)", dels, err)
	}

	b1, err := st.InsertAlertBriefing(ctx, AlertBriefingRecord{
		GeneratedAt: "2026-12-17T07:00:00Z",
		WindowHours: 24,
		Severity:    "ok",
		Subject:     "Morning Briefing 1",
		TextBody:    "All healthy",
		ContentHash: "hash-1",
		Delivered:   false,
	})
	if err != nil || b1.ID <= 0 {
		t.Fatalf("InsertAlertBriefing b1 = %+v (%v)", b1, err)
	}
	b2, err := st.InsertAlertBriefing(ctx, AlertBriefingRecord{
		GeneratedAt: "2026-12-17T08:00:00Z",
		WindowHours: 24,
		Severity:    "critical",
		Subject:     "Morning Briefing 2",
		TextBody:    "1 monitor down",
		ContentHash: "hash-2",
		Delivered:   false,
	})
	if err != nil || b2.ID <= 0 {
		t.Fatalf("InsertAlertBriefing b2 = %+v (%v)", b2, err)
	}
	if err := st.MarkAlertBriefingDelivered(ctx, b2.ID); err != nil {
		t.Fatalf("MarkAlertBriefingDelivered: %v", err)
	}
	if err := st.MarkAlertBriefingDelivered(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("MarkAlertBriefingDelivered missing = %v, want ErrNotFound", err)
	}

	briefings, err := st.ListAlertBriefings(ctx, 1000)
	if err != nil || len(briefings) != 2 || briefings[0].ID != b2.ID || !briefings[0].Delivered || briefings[1].Delivered {
		t.Fatalf("ListAlertBriefings = %+v (%v)", briefings, err)
	}
	b3, err := st.InsertAlertBriefing(ctx, AlertBriefingRecord{
		GeneratedAt: "2026-12-17T08:30:00Z",
		WindowHours: 24,
		Severity:    "warning",
		Subject:     "Morning Briefing 3",
		TextBody:    "Pre-delivered",
		ContentHash: "hash-3",
		Delivered:   true,
	})
	if err != nil || !b3.Delivered {
		t.Fatalf("InsertAlertBriefing delivered=true = %+v (%v)", b3, err)
	}

	// CountEventsSince queries outbox events by topic and UTC cutoff.
	if _, err := st.WriterDB().ExecContext(
		ctx,
		`INSERT INTO events(tenant_id,topic,idempotency_key,payload_json,created_at) VALUES
		 ('default','backup.run.failed','bf-old','{}','2026-12-15T00:00:00Z'),
		 ('default','backup.run.failed','bf-new','{}','2026-12-17T06:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	cnt, err := st.CountEventsSince(ctx, "backup.run.failed", "2026-12-16T09:00:00Z")
	if err != nil || cnt != 1 {
		t.Fatalf("CountEventsSince = %d, %v; want 1", cnt, err)
	}
}

func TestAlertsIncidentsClosedDatabaseErrors(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitAlertTransition(ctx, AlertTransitionMutation{Kind: AlertTransitionOpen, DedupKey: "k", RuleID: "r", EventType: "health.check.down", EntityID: "e", Severity: "warning", Summary: "s", NowUTC: "2026-12-17T00:00:00Z"}, nil); err == nil {
		t.Fatal("expected closed DB error on CommitAlertTransition")
	}
	if _, err := st.GetAlertIncident(ctx, 1); err == nil {
		t.Fatal("expected closed DB error on GetAlertIncident")
	}
	if _, err := st.ListAlertIncidents(ctx, "", 10); err == nil {
		t.Fatal("expected closed DB error on ListAlertIncidents")
	}
	if _, err := st.InsertAlertDelivery(ctx, AlertDeliveryRecord{DedupKey: "k", Channel: "ntfy", Status: "queued", AttemptedAt: "2026-12-17T00:00:00Z"}); err == nil {
		t.Fatal("expected closed DB error on InsertAlertDelivery")
	}
	if err := st.CompleteAlertDelivery(ctx, 1, "delivered", 200, "", "2026-12-17T00:00:00Z"); err == nil {
		t.Fatal("expected closed DB error on CompleteAlertDelivery")
	}
	if _, err := st.ListAlertDeliveries(ctx, 10); err == nil {
		t.Fatal("expected closed DB error on ListAlertDeliveries")
	}
	if _, err := st.InsertAlertBriefing(ctx, AlertBriefingRecord{GeneratedAt: "2026-12-17T00:00:00Z", WindowHours: 24, Severity: "ok", Subject: "s", TextBody: "b", ContentHash: "h"}); err == nil {
		t.Fatal("expected closed DB error on InsertAlertBriefing")
	}
	if err := st.MarkAlertBriefingDelivered(ctx, 1); err == nil {
		t.Fatal("expected closed DB error on MarkAlertBriefingDelivered")
	}
	if _, err := st.ListAlertBriefings(ctx, 10); err == nil {
		t.Fatal("expected closed DB error on ListAlertBriefings")
	}
	if _, err := st.CountEventsSince(ctx, "backup.run.failed", "2026-12-17T00:00:00Z"); err == nil {
		t.Fatal("expected closed DB error on CountEventsSince")
	}
}
