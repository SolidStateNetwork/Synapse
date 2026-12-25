package securitysvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestBlocklistHardeningAndScoreANDSemantics(t *testing.T) {
	ctx := context.Background()
	env := newTestEnv(t, false)

	// [M-04] Empty or unknown autonomy tier fails closed.
	if err := validateRequiredTierAndApproval("", ""); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected empty tier to require approval, got %v", err)
	}
	if err := validateRequiredTierAndApproval("UNKNOWN_TIER", "apr-1"); !errors.Is(err, ErrValidationFailed) {
		t.Fatalf("expected unknown tier rejected, got %v", err)
	}

	// [M-05] UNIQUE tuple pre-check returns ErrConflict before checkpoint/apply.
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-owner", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.88", Protocol: "tcp", Port: 443, ApprovalID: "apr-1",
	}); err != nil {
		t.Fatal(err)
	}
	appliedBefore := len(env.applier.applied)
	chksBefore := env.checkpoints.calls
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-dup", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.88", Protocol: "tcp", Port: 443, ApprovalID: "apr-1",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate tuple, got %v", err)
	}
	if len(env.applier.applied) != appliedBefore || env.checkpoints.calls != chksBefore {
		t.Fatalf("expected applier/checkpoint untouched on tuple conflict")
	}

	// Updating applied entry to new tuple removes old rule.
	removedBefore := len(env.applier.removed)
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-owner", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.89", Protocol: "tcp", Port: 443, ApprovalID: "apr-2",
	}); err != nil {
		t.Fatal(err)
	}
	if len(env.applier.removed) != removedBefore+1 {
		t.Fatalf("expected superseded tuple removed, removed=%v", env.applier.removed)
	}

	// [L-02] Post-scrub truncation handles 236-char + secret expansion cleanly.
	if err := env.vlt.Set(ctx, VaultPurposeProjectSecrets, "proj-1", "S", []byte("secr")); err != nil {
		t.Fatal(err)
	}
	longReason := strings.Repeat("r", 235) + " secr"
	blLong, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "bl-long", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "203.0.113.44", Protocol: "tcp", Port: 443, Reason: longReason, ApprovalID: "apr-1",
	})
	if err != nil || len([]rune(blLong.Reason)) > maxReasonRunes || strings.Contains(blLong.Reason, "secr") {
		t.Fatalf("expected scrubbed+truncated reason, got len=%d reason=%q err=%v", len([]rune(blLong.Reason)), blLong.Reason, err)
	}

	// [M-06] DeleteBlocklistEntry commit failure triggers compensating ApplyBlocklistEntry + audit.
	if _, err := env.st.WriterDB().ExecContext(ctx, `
		CREATE TRIGGER fail_bl_del BEFORE DELETE ON security_blocklist_entries
		WHEN OLD.id = 'bl-long'
		BEGIN SELECT RAISE(ABORT, 'forced delete fail'); END;
	`); err != nil {
		t.Fatal(err)
	}
	appliedBefore = len(env.applier.applied)
	if err := env.svc.DeleteBlocklistEntry(ctx, "bl-long", "apr-del", "alice"); err == nil {
		t.Fatal("expected delete DB failure")
	}
	if len(env.applier.applied) != appliedBefore+1 {
		t.Fatalf("expected compensating ApplyBlocklistEntry after delete commit fail")
	}
	if _, err := env.st.WriterDB().ExecContext(ctx, `DROP TRIGGER fail_bl_del`); err != nil {
		t.Fatal(err)
	}

	// [L-03] IP-shaped entry_id delete summary has IP stripped.
	if _, err := env.svc.UpsertBlocklistEntry(ctx, BlocklistUpsertInput{
		EntryID: "198.51.100.77", ProjectID: "proj-1", NodeID: "node-a",
		CIDROrIP: "198.51.100.77", Protocol: "tcp", Port: 8445, ApprovalID: "apr-1",
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.svc.DeleteBlocklistEntry(ctx, "198.51.100.77", "apr-del", "alice"); err != nil {
		t.Fatal(err)
	}
	var delPayload string
	if err := env.st.ReaderDB().QueryRowContext(ctx, `SELECT payload_json FROM events WHERE topic=? ORDER BY id DESC LIMIT 1`, TopicSecurityBlocklistUpdated).Scan(&delPayload); err != nil {
		t.Fatal(err)
	}
	var dp map[string]any
	if err := json.Unmarshal([]byte(delPayload), &dp); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dp["summary"].(string), "198.51.100.77") {
		t.Fatalf("expected IP-shaped entry_id scrubbed from delete summary: %s", delPayload)
	}

	// [M-10] EvaluateScore uses AND-semantics across enabled LAPI targets and includes node-level findings.
	if err := env.st.CreateSecurityLAPITarget(ctx, store.SecurityLAPITargetRecord{
		ID: "l-and-1", Name: "L1", NodeID: "node-and", EndpointMode: "both", AuthScheme: "none",
		Enabled: true, LastReachable: true, LastSummaryJSON: "{}", CreatedAt: env.svc.nowRFC3339(), UpdatedAt: env.svc.nowRFC3339(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := env.st.CreateSecurityLAPITarget(ctx, store.SecurityLAPITargetRecord{
		ID: "l-and-2", Name: "L2", NodeID: "node-and", EndpointMode: "both", AuthScheme: "none",
		Enabled: true, LastReachable: false, LastSummaryJSON: "{}", CreatedAt: env.svc.nowRFC3339(), UpdatedAt: env.svc.nowRFC3339(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.st.CommitSecurityFindingsTx(ctx, []store.SecurityFindingRecord{
		{ID: "node-lvl", ProjectID: "", NodeID: "node-and", Category: "intrusion", Severity: "high", Status: "open", Summary: "node level", LastSeenAt: env.svc.nowRFC3339()},
	}, nil); err != nil {
		t.Fatal(err)
	}
	scAnd, err := env.svc.EvaluateScore(ctx, ScoreEvalInput{ProjectID: "proj-and", NodeID: "node-and"})
	if err != nil || scAnd.LAPIReachable || scAnd.OpenIntrusionCount != 1 {
		t.Fatalf("expected LAPIReachable=false (AND-semantics) and OpenIntrusionCount=1, got %+v err=%v", scAnd, err)
	}
}
