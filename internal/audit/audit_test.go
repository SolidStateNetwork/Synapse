package audit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestAuditAppendVerifyRedactionAndConcurrency(t *testing.T) {
	ctx := context.Background()
	if _, err := New(nil); err == nil {
		t.Fatal("expected error when store is nil")
	}

	st, err := store.OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	logger, err := New(st)
	if err != nil {
		t.Fatal(err)
	}

	// Empty chain is valid at GENESIS
	emptyRep, err := logger.Verify(ctx)
	if err != nil || !emptyRep.Valid || emptyRep.TotalEntries != 0 || emptyRep.HeadHash != GenesisHash {
		t.Fatalf("unexpected empty VerifyReport: %+v (%v)", emptyRep, err)
	}

	// Missing required fields fail closed
	if _, err := logger.Append(ctx, EntryInput{Actor: "", Action: "login", Status: "ok"}); !errors.Is(err, ErrInvalidAuditInput) {
		t.Fatalf("expected ErrInvalidAuditInput, got %v", err)
	}

	// Redaction check on first entry
	first, err := logger.Append(ctx, EntryInput{
		Timestamp: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		Actor:     "user:admin",
		Action:    "auth.setup",
		Target:    "users/admin",
		Status:    "ok",
		Summary:   "Setup completed with Authorization: Bearer topsecretvalue12345",
		Details: map[string]any{
			"setup_token": "syn_setup_sensitive_value",
			"password":    "PlaintextPassword!123",
			"header":      "Bearer anothersecret9876",
			"role":        "admin",
		},
	})
	if err != nil {
		t.Fatalf("Append first: %v", err)
	}
	if first.Seq != 1 || first.PrevHash != GenesisHash {
		t.Fatalf("expected seq=1 prev=GENESIS, got %+v", first)
	}
	if strings.Contains(first.Summary, "topsecretvalue12345") || first.Details["password"] != "[REDACTED]" || first.Details["setup_token"] != "[REDACTED]" {
		t.Fatalf("sensitive values leaked into audit entry: %+v", first)
	}

	// Concurrent appends preserve contiguous SHA-256 hash chain without race or duplicate seq
	var wg sync.WaitGroup
	for i := 0; i < 15; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if _, appErr := logger.Append(ctx, EntryInput{
				Actor:   "user:admin",
				Action:  "node.inspect",
				Target:  fmt.Sprintf("node-%02d", idx),
				Status:  "ok",
				Summary: fmt.Sprintf("Inspected node %d", idx),
			}); appErr != nil {
				t.Errorf("concurrent Append %d failed: %v", idx, appErr)
			}
		}(i)
	}
	wg.Wait()

	rep, err := logger.Verify(ctx)
	if err != nil || !rep.Valid || rep.TotalEntries != 16 {
		t.Fatalf("expected valid 16-entry audit chain, got %+v (%v)", rep, err)
	}

	entries, err := logger.List(ctx, 0)
	if err != nil || len(entries) != 16 || entries[0].Seq != 16 {
		t.Fatalf("List(0) mismatch: len=%d (%v)", len(entries), err)
	}
	capped, err := logger.List(ctx, 9999)
	if err != nil || len(capped) != 16 {
		t.Fatalf("List(9999) mismatch: len=%d (%v)", len(capped), err)
	}
}

func TestAuditVerifyDetectsRowModificationChainBreakAndDeletion(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	logger, err := New(st)
	if err != nil {
		t.Fatal(err)
	}

	for i := 1; i <= 4; i++ {
		if _, err := logger.Append(ctx, EntryInput{
			Actor:   "user:admin",
			Action:  fmt.Sprintf("step.%d", i),
			Status:  "ok",
			Summary: fmt.Sprintf("Original summary %d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Modify a single column in row 2 -> Verify MUST fail at seq 2
	var origSummary string
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT summary FROM audit_logs WHERE seq = 2`).Scan(&origSummary); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE audit_logs SET summary = 'tampered by attacker' WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	tamperRep, err := logger.Verify(ctx)
	if err != nil {
		t.Fatalf("Verify returned error: %v", err)
	}
	if tamperRep.Valid || tamperRep.BrokenAtSeq != 2 || !strings.Contains(tamperRep.ErrorReason, "entry_hash tamper") {
		t.Fatalf("expected Verify to detect tampered row 2, got %+v", tamperRep)
	}

	// Restore summary, then tamper row 2 summary AND recompute row 2 entry_hash -> Verify MUST fail at seq 3 prev_hash!
	var ts, actor, action, target, status, detailsJSON, prevHash string
	if err := st.ReaderDB().QueryRowContext(
		ctx,
		`SELECT timestamp, actor, action, target, status, details_json, prev_hash FROM audit_logs WHERE seq = 2`,
	).Scan(&ts, &actor, &action, &target, &status, &detailsJSON, &prevHash); err != nil {
		t.Fatal(err)
	}
	forgedHash := ComputeEntryHash(2, ts, actor, action, target, status, "forged summary", detailsJSON, prevHash)
	if _, err := st.WriterDB().ExecContext(
		ctx,
		`UPDATE audit_logs SET summary = 'forged summary', entry_hash = ? WHERE seq = 2`,
		forgedHash,
	); err != nil {
		t.Fatal(err)
	}
	chainRep, err := logger.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if chainRep.Valid || chainRep.BrokenAtSeq != 3 || !strings.Contains(chainRep.ErrorReason, "prev_hash mismatch") {
		t.Fatalf("expected Verify to detect broken chain link at seq 3, got %+v", chainRep)
	}

	// 3. Delete row 2 completely -> Verify MUST fail due to sequence gap!
	if _, err := st.WriterDB().ExecContext(ctx, `DELETE FROM audit_logs WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	gapRep, err := logger.Verify(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if gapRep.Valid || gapRep.BrokenAtSeq != 3 || !strings.Contains(gapRep.ErrorReason, "sequence gap") {
		t.Fatalf("expected Verify to detect deleted row gap at seq 3, got %+v", gapRep)
	}

	// Closed DB errors
	_ = st.Close()
	if _, err := logger.Append(ctx, EntryInput{Actor: "a", Action: "b", Status: "ok"}); err == nil {
		t.Fatal("expected error on closed Append")
	}
	if _, err := logger.Verify(ctx); err == nil {
		t.Fatal("expected error on closed Verify")
	}
	if _, err := logger.List(ctx, 10); err == nil {
		t.Fatal("expected error on closed List")
	}
}
