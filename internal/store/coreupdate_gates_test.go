package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func sampleCoreUpdateEvent(id, action, outcome, createdAt string) *CoreUpdateEvent {
	return &CoreUpdateEvent{
		ID:             id,
		Action:         action,
		Channel:        "stable",
		Outcome:        outcome,
		ActiveSlot:     "a",
		TargetSlot:     "b",
		FromVersion:    "v2.5.1",
		ToVersion:      "v2.5.2",
		ArtifactSHA256: strings.Repeat("a", 64),
		SignerID:       strings.Repeat("B", 16),
		CheckpointID:   "chk-core-20261226-abcdef012345",
		Actor:          "admin",
		ReasonClass:    "",
		CreatedAt:      createdAt,
	}
}

func sampleGateEvaluation(id, verdict, evaluatedAt string) *ReplacementGateEvaluation {
	ready, blocked := 0, 8
	if verdict == "ready_for_owner_review" {
		ready, blocked = 8, 0
	}
	return &ReplacementGateEvaluation{
		ID:                    id,
		OverallVerdict:        verdict,
		ReadyTracks:           ready,
		BlockedTracks:         blocked,
		ShadowDaysTarget:      14,
		PanicShadowDaysTarget: 28,
		StandbyDaysTarget:     30,
		AdvisoryEstimateE16:   true,
		OwnerSignoffRequired:  true,
		AuditChainValid:       true,
		AuditEntryCount:       5,
		TracksJSON:            `[{"id":"health_status"}]`,
		ReportSHA256:          strings.Repeat("c", 64),
		Actor:                 "admin",
		EvaluatedAt:           evaluatedAt,
	}
}

func TestCoreUpdateEventsCRUDFilterAndFIFOCap(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Empty list returns non-nil empty slice.
	empty, err := st.ListCoreUpdateEvents(ctx, "", "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v (%v)", empty, err)
	}
	if _, err := st.GetCoreUpdateEvent(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := st.AppendCoreUpdateEvent(ctx, nil); err == nil {
		t.Fatal("expected error on nil CoreUpdateEvent")
	}

	base := time.Date(2026, 12, 26, 10, 0, 0, 0, time.UTC)
	first := sampleCoreUpdateEvent("ev-001", "stage", "ok", base.Format(time.RFC3339))
	if err := st.AppendCoreUpdateEvent(ctx, first); err != nil {
		t.Fatalf("AppendCoreUpdateEvent: %v", err)
	}
	if err := st.AppendCoreUpdateEvent(ctx, first); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate id, got %v", err)
	}
	got, err := st.GetCoreUpdateEvent(ctx, "ev-001")
	if err != nil {
		t.Fatalf("GetCoreUpdateEvent: %v", err)
	}
	if got.ID != first.ID || got.Action != "stage" || got.SignerID != first.SignerID || got.ArtifactSHA256 != first.ArtifactSHA256 {
		t.Fatalf("unexpected fetched event: %+v", got)
	}

	// Same-second insertion checks rowid ASC FIFO cap across 201 rows.
	sameTS := base.Add(time.Minute).Format(time.RFC3339)
	for i := 2; i <= MaxCoreUpdateEvents+1; i++ {
		id := fmt.Sprintf("ev-%03d", i)
		action := "check"
		outcome := "ok"
		if i%2 == 0 {
			action = "apply"
			outcome = "rejected"
		}
		if err := st.AppendCoreUpdateEvent(ctx, sampleCoreUpdateEvent(id, action, outcome, sameTS)); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}

	all, err := st.ListCoreUpdateEvents(ctx, "", "", 999)
	if err != nil {
		t.Fatalf("ListCoreUpdateEvents: %v", err)
	}
	if len(all) != MaxCoreUpdateEvents {
		t.Fatalf("expected FIFO cap %d, got %d", MaxCoreUpdateEvents, len(all))
	}
	if _, err := st.GetCoreUpdateEvent(ctx, "ev-001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest event ev-001 evicted, got %v", err)
	}

	filtered, err := st.ListCoreUpdateEvents(ctx, "apply", "rejected", 5)
	if err != nil {
		t.Fatalf("filtered ListCoreUpdateEvents: %v", err)
	}
	if len(filtered) != 5 {
		t.Fatalf("expected 5 filtered rows, got %d", len(filtered))
	}
	for _, ev := range filtered {
		if ev.Action != "apply" || ev.Outcome != "rejected" {
			t.Fatalf("filter leak: %+v", ev)
		}
	}

	// Empty timestamp gets defaulted automatically.
	autoTS := sampleCoreUpdateEvent("ev-auto-ts", "confirm", "ok", "")
	if err := st.AppendCoreUpdateEvent(ctx, autoTS); err != nil {
		t.Fatalf("append with blank timestamp: %v", err)
	}
	gotAuto, err := st.GetCoreUpdateEvent(ctx, "ev-auto-ts")
	if err != nil || gotAuto.CreatedAt == "" {
		t.Fatalf("expected auto-populated created_at, got %+v (%v)", gotAuto, err)
	}
	if _, err := st.GetCoreUpdateEvent(ctx, "ev-002"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ev-002 evicted at row 202, got %v", err)
	}
}

func TestReplacementGateEvaluationsCRUDFilterAndFIFOCap(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	empty, err := st.ListReplacementGateEvaluations(ctx, "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v (%v)", empty, err)
	}
	if _, err := st.GetReplacementGateEvaluation(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := st.AppendReplacementGateEvaluation(ctx, nil); err == nil {
		t.Fatal("expected error on nil ReplacementGateEvaluation")
	}

	base := time.Date(2026, 12, 26, 11, 0, 0, 0, time.UTC)
	first := sampleGateEvaluation("ge-001", "blocked", base.Format(time.RFC3339))
	if err := st.AppendReplacementGateEvaluation(ctx, first); err != nil {
		t.Fatalf("AppendReplacementGateEvaluation: %v", err)
	}
	if err := st.AppendReplacementGateEvaluation(ctx, first); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate id, got %v", err)
	}
	got, err := st.GetReplacementGateEvaluation(ctx, "ge-001")
	if err != nil {
		t.Fatalf("GetReplacementGateEvaluation: %v", err)
	}
	if !got.AdvisoryEstimateE16 || !got.OwnerSignoffRequired || !got.AuditChainValid || got.BlockedTracks != 8 {
		t.Fatalf("unexpected fetched evaluation: %+v", got)
	}

	sameTS := base.Add(time.Minute).Format(time.RFC3339)
	for i := 2; i <= MaxReplacementGateEvaluations+1; i++ {
		id := fmt.Sprintf("ge-%03d", i)
		verdict := "blocked"
		if i%3 == 0 {
			verdict = "ready_for_owner_review"
		}
		if err := st.AppendReplacementGateEvaluation(ctx, sampleGateEvaluation(id, verdict, sameTS)); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}

	all, err := st.ListReplacementGateEvaluations(ctx, "", 999)
	if err != nil {
		t.Fatalf("ListReplacementGateEvaluations: %v", err)
	}
	if len(all) != MaxReplacementGateEvaluations {
		t.Fatalf("expected FIFO cap %d, got %d", MaxReplacementGateEvaluations, len(all))
	}
	if _, err := st.GetReplacementGateEvaluation(ctx, "ge-001"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest evaluation ge-001 evicted, got %v", err)
	}

	readyList, err := st.ListReplacementGateEvaluations(ctx, "ready_for_owner_review", 4)
	if err != nil {
		t.Fatalf("filtered ListReplacementGateEvaluations: %v", err)
	}
	if len(readyList) != 4 {
		t.Fatalf("expected 4 ready rows, got %d", len(readyList))
	}
	for _, ev := range readyList {
		if ev.OverallVerdict != "ready_for_owner_review" {
			t.Fatalf("filter leak: %+v", ev)
		}
	}

	autoTS := sampleGateEvaluation("ge-auto-ts", "blocked", "")
	if err := st.AppendReplacementGateEvaluation(ctx, autoTS); err != nil {
		t.Fatalf("append with blank timestamp: %v", err)
	}
	gotAuto, err := st.GetReplacementGateEvaluation(ctx, "ge-auto-ts")
	if err != nil || gotAuto.EvaluatedAt == "" {
		t.Fatalf("expected auto-populated evaluated_at, got %+v (%v)", gotAuto, err)
	}
}

func TestCoreUpdateGatesClosedDBErrors(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := "2026-12-26T12:00:00Z"
	badEv := sampleCoreUpdateEvent("bad-check", "invalid_action", "ok", ts)
	if err := st.AppendCoreUpdateEvent(ctx, badEv); err == nil {
		t.Error("expected CHECK constraint error on invalid CoreUpdateEvent action")
	}
	badEval := sampleGateEvaluation("bad-check", "blocked", ts)
	badEval.OwnerSignoffRequired = false
	if err := st.AppendReplacementGateEvaluation(ctx, badEval); err == nil {
		t.Error("expected CHECK constraint error on OwnerSignoffRequired=false")
	}

	_ = st.Close()

	errs := map[string]error{
		"AppendCoreUpdateEvent":           st.AppendCoreUpdateEvent(ctx, sampleCoreUpdateEvent("c1", "check", "ok", ts)),
		"AppendReplacementGateEvaluation": st.AppendReplacementGateEvaluation(ctx, sampleGateEvaluation("g1", "blocked", ts)),
	}
	_, errs["GetCoreUpdateEvent"] = st.GetCoreUpdateEvent(ctx, "c1")
	_, errs["ListCoreUpdateEvents"] = st.ListCoreUpdateEvents(ctx, "", "", 10)
	_, errs["GetReplacementGateEvaluation"] = st.GetReplacementGateEvaluation(ctx, "g1")
	_, errs["ListReplacementGateEvaluations"] = st.ListReplacementGateEvaluations(ctx, "", 10)
	for name, e := range errs {
		if e == nil {
			t.Errorf("expected error for %s on closed DB", name)
		}
	}
}

func TestCoreUpdateGatesTimestampValidationAndRowidOrder(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Invalid timestamps and control characters must fail cleanly.
	if err := st.AppendCoreUpdateEvent(ctx, sampleCoreUpdateEvent("bad-ts", "check", "ok", "not-a-timestamp")); err == nil {
		t.Error("expected error on invalid event CreatedAt")
	}
	badActorEv := sampleCoreUpdateEvent("bad-act", "check", "ok", "2026-12-26T12:00:00Z")
	badActorEv.Actor = "admin\nforged"
	if err := st.AppendCoreUpdateEvent(ctx, badActorEv); err == nil {
		t.Error("expected error on control char in event Actor")
	}
	badReasonEv := sampleCoreUpdateEvent("bad-rsn", "check", "ok", "2026-12-26T12:00:00Z")
	badReasonEv.ReasonClass = "err\x7f"
	if err := st.AppendCoreUpdateEvent(ctx, badReasonEv); err == nil {
		t.Error("expected error on control char in event ReasonClass")
	}
	if err := st.AppendReplacementGateEvaluation(ctx, sampleGateEvaluation("bad-ts", "blocked", "2026-99-99")); err == nil {
		t.Error("expected error on invalid evaluation EvaluatedAt")
	}
	badActorEval := sampleGateEvaluation("bad-act", "blocked", "2026-12-26T12:00:00Z")
	badActorEval.Actor = "op\tbad"
	if err := st.AppendReplacementGateEvaluation(ctx, badActorEval); err == nil {
		t.Error("expected error on control char in evaluation Actor")
	}

	// Mixed RFC3339, offset, and RFC3339Nano normalize to canonical UTC and list in pure rowid DESC order.
	e1 := sampleCoreUpdateEvent("ord-1", "check", "ok", "2026-12-26T12:00:00+02:00")
	e2 := sampleCoreUpdateEvent("ord-2", "check", "ok", "2026-12-26T10:00:00.5Z")
	e3 := sampleCoreUpdateEvent("ord-3", "check", "ok", "2026-12-26T09:00:00Z")
	for _, ev := range []*CoreUpdateEvent{e1, e2, e3} {
		if err := st.AppendCoreUpdateEvent(ctx, ev); err != nil {
			t.Fatalf("append %s: %v", ev.ID, err)
		}
	}
	if e1.CreatedAt != "2026-12-26T10:00:00.000000000Z" || e2.CreatedAt != "2026-12-26T10:00:00.500000000Z" {
		t.Fatalf("unexpected normalized timestamps: e1=%q e2=%q", e1.CreatedAt, e2.CreatedAt)
	}
	list, err := st.ListCoreUpdateEvents(ctx, "", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].ID != "ord-3" || list[1].ID != "ord-2" || list[2].ID != "ord-1" {
		t.Fatalf("expected rowid DESC order [ord-3, ord-2, ord-1], got %+v", list)
	}
}
