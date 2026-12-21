package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestMigration0012FreshUpgradeChecksumsAndForbiddenColumns(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v12-schema-and-secret-free-columns", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v12 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 12 {
			t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 12", len(applied), LatestSchemaVersion)
		}
		if applied[11].Version != 12 || applied[11].Name != "p6_panic" {
			t.Fatalf("unexpected v12 migration metadata: %+v", applied[11])
		}

		forbidden := map[string]bool{
			"secret": true, "totp_secret": true, "secret_base32": true,
			"seed": true, "totp_seed": true, "code": true, "totp_code": true,
			"key_base64": true, "raw_key": true, "password": true, "token": true,
		}
		for _, tbl := range []string{"panic_states", "panic_totp_verifications", "panic_drills", "panic_action_log"} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, cnt, err)
			}
			rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
			if err != nil {
				t.Fatalf("PRAGMA table_info(%s): %v", tbl, err)
			}
			for rows.Next() {
				var cid, notnull, pk int
				var name, colType string
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err != nil {
					_ = rows.Close()
					t.Fatal(err)
				}
				if forbidden[strings.ToLower(name)] {
					_ = rows.Close()
					t.Fatalf("forbidden secret/code column %q found in %s", name, tbl)
				}
			}
			_ = rows.Close()
		}
		for _, idx := range []string{"idx_panic_totp_verifications_node_checked", "idx_panic_drills_node_checked", "idx_panic_action_log_node_seq"} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
			}
		}
	})

	t.Run("upgrade-v11-to-v12-preserves-data-and-checks-checksum", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, DefaultDBFilename)
		all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		var v11 []Migration
		for _, m := range all {
			if m.Version <= 11 {
				v11 = append(v11, m)
			}
		}
		raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplyMigrations(ctx, raw, v11); err != nil {
			t.Fatalf("apply v1..v11: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `INSERT INTO projects (id,name,description,source,created_at,updated_at) VALUES ('p11','P11','','native','2026-12-20T00:00:00Z','2026-12-20T00:00:00Z')`); err != nil {
			t.Fatalf("seed v11 project: %v", err)
		}
		_ = raw.Close()

		st, err := OpenDataDir(ctx, dir)
		if err != nil {
			t.Fatalf("upgrade v11->v12: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil || len(applied) != LatestSchemaVersion || applied[11].Version != 12 {
			t.Fatalf("expected %d applied migrations including v12, got %+v (%v)", LatestSchemaVersion, applied, err)
		}
		var projCnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id='p11'`).Scan(&projCnt); err != nil || projCnt != 1 {
			t.Fatalf("v11 row lost after upgrade: cnt=%d err=%v", projCnt, err)
		}

		tampered := append([]Migration{}, all...)
		tampered[11].Checksum = strings.Repeat("0", 64)
		if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch, got %v", err)
		}
	})
}

func TestPanicCheckConstraintsAndCapacityGuard(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	badStates := []struct {
		name string
		mod  func(*PanicStateRecord)
	}{
		{"invalid-level", func(r *PanicStateRecord) { r.CurrentLevel = "DEFCON_9" }},
		{"invalid-profile", func(r *PanicStateRecord) { r.RecommendedFirewallProfile = "open" }},
		{"ssh-port-zero", func(r *PanicStateRecord) { r.SSHPort = 0 }},
		{"wg-port-high", func(r *PanicStateRecord) { r.WireGuardPort = 70000 }},
		{"tunnel-port-zero", func(r *PanicStateRecord) { r.CoreTunnelPort = 0 }},
		{"negative-step", func(r *PanicStateRecord) { r.LastAcceptedStep = -1 }},
	}
	for _, tc := range badStates {
		t.Run("state-"+tc.name, func(t *testing.T) {
			rec := DefaultPanicStateRecord("node-check")
			rec.UpdatedAt = "2026-12-20T12:00:00Z"
			tc.mod(&rec)
			if err := st.UpsertPanicState(ctx, rec); err == nil {
				t.Fatalf("expected CHECK constraint error for %s", tc.name)
			}
		})
	}

	for _, tc := range []struct {
		name string
		fn   func() error
	}{
		{"verify-purpose", func() error {
			_, e := st.InsertPanicTOTPVerification(ctx, PanicTOTPVerificationRecord{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "bad", CheckedAt: "2026-12-20T12:00:00Z"})
			return e
		}},
		{"verify-errclass", func() error {
			_, e := st.InsertPanicTOTPVerification(ctx, PanicTOTPVerificationRecord{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "transition", ErrorClass: "unknown_err", CheckedAt: "2026-12-20T12:00:00Z"})
			return e
		}},
		{"drill-errclass", func() error {
			return st.InsertPanicDrill(ctx, PanicDrillRecord{ID: "d-bad-1", NodeID: "n1", KeyID: "k1", Actor: "u:a", ErrorClass: "bad_err", CheckedAt: "2026-12-20T12:00:00Z"})
		}},
		{"drill-neg-count", func() error {
			return st.InsertPanicDrill(ctx, PanicDrillRecord{ID: "d-bad-2", NodeID: "n1", KeyID: "k1", Actor: "u:a", ActionCount: -1, CheckedAt: "2026-12-20T12:00:00Z"})
		}},
		{"action-invalid", func() error {
			_, e := st.WriterDB().ExecContext(ctx, `INSERT INTO panic_action_log (node_id,actor,source,action,prev_hash,entry_hash,created_at) VALUES ('n1','u:a','human','invalid_action','GENESIS',?,'2026-12-20T12:00:00Z')`, strings.Repeat("a", 64))
			return e
		}},
		{"action-uppercase-hash", func() error {
			_, e := st.WriterDB().ExecContext(ctx, `INSERT INTO panic_action_log (node_id,actor,source,action,prev_hash,entry_hash,created_at) VALUES ('n1','u:a','human','level_changed','GENESIS',?,'2026-12-20T12:00:00Z')`, strings.Repeat("A", 64))
			return e
		}},
	} {
		if tc.fn() == nil {
			t.Fatalf("expected CHECK error for %s", tc.name)
		}
	}

	// Capacity guard: MaxPanicStates = 200.
	for i := range MaxPanicStates {
		rec := DefaultPanicStateRecord(fmt.Sprintf("node-%03d", i))
		rec.UpdatedAt = "2026-12-20T12:00:00Z"
		if err := st.UpsertPanicState(ctx, rec); err != nil {
			t.Fatalf("insert node-%03d: %v", i, err)
		}
	}
	existing := DefaultPanicStateRecord("node-000")
	existing.UpdatedAt = "2026-12-20T12:01:00Z"
	existing.CurrentLevel = "DEFCON_4"
	if err := st.UpsertPanicState(ctx, existing); err != nil {
		t.Fatalf("updating existing node at cap must succeed: %v", err)
	}
	overflow := DefaultPanicStateRecord("node-overflow")
	overflow.UpdatedAt = "2026-12-20T12:02:00Z"
	if err := st.UpsertPanicState(ctx, overflow); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("201st distinct node = %v, want ErrCapacityExceeded", err)
	}
}

func TestPanicAtomicTransitionReplayAndConcurrency(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if _, err := st.GetPanicState(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	makeInput := func(step int64, level string) CommitPanicTransitionInput {
		stRec := DefaultPanicStateRecord("global")
		stRec.CurrentLevel, stRec.LockdownActive, stRec.TOTPConfigured = level, level == "DEFCON_1", true
		stRec.LastAcceptedStep, stRec.ShieldPorts = step, []int{80, 443}
		stRec.UpdatedBy, stRec.UpdatedAt = "user:admin", "2026-12-20T12:00:00Z"
		return CommitPanicTransitionInput{
			State: stRec,
			Verification: PanicTOTPVerificationRecord{
				NodeID: "global", Actor: "user:admin", Source: "human", Purpose: "transition",
				Verified: true, MatchedStep: step, CheckedAt: "2026-12-20T12:00:00Z",
			},
			Action: PanicActionInput{
				NodeID: "global", Actor: "user:admin", Source: "human", Action: "lockdown_triggered",
				PreviousLevel: "DEFCON_5", TargetLevel: level, Reason: "drill", CreatedAt: "2026-12-20T12:00:00Z",
			},
		}
	}

	const workers = 6
	var okCount, conflictCount atomic.Int32
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			_, cErr := st.CommitPanicTransitionTx(ctx, makeInput(100, "DEFCON_1"))
			switch {
			case cErr == nil:
				okCount.Add(1)
			case errors.Is(cErr, ErrConflict):
				conflictCount.Add(1)
			default:
				t.Errorf("unexpected concurrent error: %v", cErr)
			}
		}()
	}
	wg.Wait()
	if okCount.Load() != 1 || conflictCount.Load() != workers-1 {
		t.Fatalf("ok=%d conflict=%d, want 1 and %d", okCount.Load(), conflictCount.Load(), workers-1)
	}
	// Older step must also be rejected with zero side effects.
	if _, err := st.CommitPanicTransitionTx(ctx, makeInput(99, "DEFCON_5")); !errors.Is(err, ErrConflict) {
		t.Fatalf("older step = %v, want ErrConflict", err)
	}

	got, err := st.GetPanicState(ctx, "global")
	if err != nil || got.CurrentLevel != "DEFCON_1" || got.LastAcceptedStep != 100 || !got.LockdownActive {
		t.Fatalf("unexpected state after replay attempt: %+v (%v)", got, err)
	}
	actions, err := st.ListPanicActions(ctx, "global", 0)
	if err != nil || len(actions) != 1 {
		t.Fatalf("expected 1 action row, got %+v (%v)", actions, err)
	}
	states, err := st.ListPanicStates(ctx)
	if err != nil || len(states) != 1 {
		t.Fatalf("expected 1 state row, got %+v (%v)", states, err)
	}

	// Rotation verification rejects replay and advances step atomically.
	rotVer := PanicTOTPVerificationRecord{
		NodeID: "global", Actor: "user:admin", Source: "human", Purpose: "rotate_totp",
		Verified: true, MatchedStep: 100, CheckedAt: "2026-12-20T12:01:00Z",
	}
	if err := st.RecordPanicTOTPRotationVerificationTx(ctx, "global", "user:admin", "2026-12-20T12:01:00Z", rotVer); !errors.Is(err, ErrConflict) {
		t.Fatalf("rotation replay = %v, want ErrConflict", err)
	}
	rotVer.MatchedStep = 101
	if err := st.RecordPanicTOTPRotationVerificationTx(ctx, "global", "user:admin", "2026-12-20T12:01:00Z", rotVer); err != nil {
		t.Fatalf("rotation step 101 failed: %v", err)
	}
	rotNew := PanicTOTPVerificationRecord{
		NodeID: "fresh-rot", Actor: "user:admin", Source: "human", Purpose: "rotate_totp",
		Verified: true, MatchedStep: 50, CheckedAt: "2026-12-20T12:01:00Z",
	}
	if err := st.RecordPanicTOTPRotationVerificationTx(ctx, "fresh-rot", "user:admin", "2026-12-20T12:01:00Z", rotNew); err != nil {
		t.Fatalf("fresh-rot failed: %v", err)
	}
}

func TestPanicLedgerListsCountDrillsAndChainVerification(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	// Empty chain & empty non-nil lists.
	if ok, cnt, err := st.VerifyPanicActionChain(ctx); err != nil || !ok || cnt != 0 {
		t.Fatalf("empty chain = (%v, %d, %v), want (true, 0, nil)", ok, cnt, err)
	}
	if v, err := st.ListPanicTOTPVerifications(ctx, "none", 999); err != nil || v == nil || len(v) != 0 {
		t.Fatalf("empty verifications = %#v (%v)", v, err)
	}
	if d, err := st.ListPanicDrills(ctx, "none", 0); err != nil || d == nil || len(d) != 0 {
		t.Fatalf("empty drills = %#v (%v)", d, err)
	}
	if a, err := st.ListPanicActions(ctx, "none", 0); err != nil || a == nil || len(a) != 0 {
		t.Fatalf("empty actions = %#v (%v)", a, err)
	}

	// CountFailedPanicTOTPSince excludes non-secret rejections and handles RFC3339 vs RFC3339Nano.
	seed := []PanicTOTPVerificationRecord{
		{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "transition", ErrorClass: "invalid_code", CheckedAt: "2026-12-20T11:50:00Z"},
		{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "transition", ErrorClass: "invalid_code", CheckedAt: "2026-12-20T12:00:00.500000000Z"},
		{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "transition", ErrorClass: "replayed_code", CheckedAt: "2026-12-20T12:01:00Z"},
		{NodeID: "n1", Actor: "ai:bot", Source: "ai", Purpose: "transition", ErrorClass: "ai_actor_forbidden", CheckedAt: "2026-12-20T12:02:00Z"},
		{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "transition", ErrorClass: "rate_limited", CheckedAt: "2026-12-20T12:02:30Z"},
		{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "transition", ErrorClass: "module_unavailable", CheckedAt: "2026-12-20T12:02:40Z"},
		{NodeID: "n1", Actor: "u:a", Source: "human", Purpose: "transition", ErrorClass: "totp_not_configured", CheckedAt: "2026-12-20T12:02:50Z"},
	}
	for _, r := range seed {
		if _, err := st.InsertPanicTOTPVerification(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	cnt, err := st.CountFailedPanicTOTPSince(ctx, "n1", "2026-12-20T12:00:00Z")
	if err != nil || cnt != 2 {
		t.Fatalf("CountFailedPanicTOTPSince = %d (%v), want 2", cnt, err)
	}
	if _, err := st.CountFailedPanicTOTPSince(ctx, "n1", "not-a-time"); err == nil {
		t.Fatal("expected error for invalid since timestamp")
	}
	if vs, err := st.ListPanicTOTPVerifications(ctx, "", 5); err != nil || len(vs) != 5 {
		t.Fatalf("ListPanicTOTPVerifications global limit=5 got %d (%v)", len(vs), err)
	}

	// Drills CRUD & duplicate conflict.
	drill := PanicDrillRecord{
		ID: "drl-1", NodeID: "n1", KeyID: "bgk-n1", Actor: "user:admin",
		Verified: true, DecryptOK: true, AIBlocked: true, LockdownVerified: true,
		ProtectedPortsPreserved: true, ReplayBlocked: true, ReleaseVerified: true,
		ActionChainValid: true, ActionCount: 4, FinalChainHash: strings.Repeat("b", 64),
		CheckedAt: "2026-12-20T12:05:00Z",
	}
	if err := st.InsertPanicDrill(ctx, drill); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertPanicDrill(ctx, drill); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate drill = %v, want ErrConflict", err)
	}
	if got, err := st.GetPanicDrill(ctx, "drl-1"); err != nil || !got.Verified || got.ActionCount != 4 {
		t.Fatalf("GetPanicDrill = %+v (%v)", got, err)
	}
	if _, err := st.GetPanicDrill(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetPanicDrill missing = %v, want ErrNotFound", err)
	}
	if ds, err := st.ListPanicDrills(ctx, "n1", 10); err != nil || len(ds) != 1 {
		t.Fatalf("ListPanicDrills(n1) = %d (%v)", len(ds), err)
	}
	if ds, err := st.ListPanicDrills(ctx, "", 10); err != nil || len(ds) != 1 {
		t.Fatalf("ListPanicDrills(all) = %d (%v)", len(ds), err)
	}

	// Action chain append, verify, tamper detection, and seq-gap detection.
	for i := range 3 {
		if _, err := st.AppendPanicAction(ctx, PanicActionInput{
			NodeID: "n1", Actor: "user:admin", Source: "human", Action: "level_changed",
			PreviousLevel: "DEFCON_5", TargetLevel: "DEFCON_4", Reason: fmt.Sprintf("step-%d", i),
			CreatedAt: "2026-12-20T12:10:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if ok, cnt, err := st.VerifyPanicActionChain(ctx); err != nil || !ok || cnt != 3 {
		t.Fatalf("valid chain = (%v, %d, %v), want (true, 3, nil)", ok, cnt, err)
	}
	if as, err := st.ListPanicActions(ctx, "", 10); err != nil || len(as) != 3 {
		t.Fatalf("ListPanicActions(all) = %d (%v)", len(as), err)
	}

	// Tamper row 2 reason.
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE panic_action_log SET reason='tampered' WHERE seq=2`); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := st.VerifyPanicActionChain(ctx); err != nil || ok {
		t.Fatalf("expected tampered chain invalid, got ok=%v err=%v", ok, err)
	}

	// Test sequence gap detection on a clean store.
	st2, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	for i := range 3 {
		if _, err := st2.AppendPanicAction(ctx, PanicActionInput{
			NodeID: "n1", Actor: "user:admin", Source: "human", Action: "bundle_sealed",
			Reason: fmt.Sprintf("r-%d", i), CreatedAt: "2026-12-20T12:10:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st2.WriterDB().ExecContext(ctx, `DELETE FROM panic_action_log WHERE seq=2`); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := st2.VerifyPanicActionChain(ctx); err != nil || ok {
		t.Fatalf("expected gap chain invalid, got ok=%v err=%v", ok, err)
	}

	// Test tail deletion + append caught by sqlite_sequence high-water mark.
	st3, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st3.Close()
	for range 2 {
		_, _ = st3.AppendPanicAction(ctx, PanicActionInput{
			NodeID: "n1", Actor: "user:admin", Source: "human", Action: "bundle_sealed",
			CreatedAt: "2026-12-20T12:10:00Z",
		})
	}
	_, _ = st3.WriterDB().ExecContext(ctx, `DELETE FROM panic_action_log WHERE seq=2`)
	rec3, err := st3.AppendPanicAction(ctx, PanicActionInput{
		NodeID: "n1", Actor: "user:admin", Source: "human", Action: "bundle_sealed",
		CreatedAt: "2026-12-20T12:11:00Z",
	})
	if err != nil || rec3.Seq != 3 {
		t.Fatalf("expected high-water seq 3, got %+v (%v)", rec3, err)
	}
	if ok, _, err := st3.VerifyPanicActionChain(ctx); err != nil || ok {
		t.Fatalf("expected tail-delete+append chain invalid, got ok=%v err=%v", ok, err)
	}

	// Port slice fallback/invalid JSON helpers.
	if got := encodePortSlice(nil, "[80]", "[]"); got != "[80]" {
		t.Fatalf("encodePortSlice fallback = %q", got)
	}
	if got := encodePortSlice(nil, "", "[22]"); got != "[22]" {
		t.Fatalf("encodePortSlice default = %q", got)
	}
	if got := decodePortSlice(""); len(got) != 0 {
		t.Fatalf("decodePortSlice empty = %v", got)
	}
	if got := decodePortSlice("bad"); len(got) != 0 {
		t.Fatalf("decodePortSlice bad = %v", got)
	}

	// Closed DB errors.
	_ = st.Close()
	closedErrs := []struct {
		name string
		err  error
	}{
		{"ListPanicStates", func() error { _, e := st.ListPanicStates(ctx); return e }()},
		{"GetPanicState", func() error { _, e := st.GetPanicState(ctx, "global"); return e }()},
		{"UpsertPanicState", st.UpsertPanicState(ctx, DefaultPanicStateRecord("x"))},
		{"CommitPanicTransitionTx", func() error { _, e := st.CommitPanicTransitionTx(ctx, CommitPanicTransitionInput{}); return e }()},
		{"RecordPanicTOTPRotationVerificationTx", st.RecordPanicTOTPRotationVerificationTx(ctx, "x", "a", "2026-12-20T00:00:00Z", PanicTOTPVerificationRecord{})},
		{"InsertPanicTOTPVerification", func() error { _, e := st.InsertPanicTOTPVerification(ctx, PanicTOTPVerificationRecord{}); return e }()},
		{"ListPanicTOTPVerifications", func() error { _, e := st.ListPanicTOTPVerifications(ctx, "", 10); return e }()},
		{"InsertPanicDrill", st.InsertPanicDrill(ctx, PanicDrillRecord{})},
		{"GetPanicDrill", func() error { _, e := st.GetPanicDrill(ctx, "x"); return e }()},
		{"ListPanicDrills", func() error { _, e := st.ListPanicDrills(ctx, "", 10); return e }()},
		{"AppendPanicAction", func() error { _, e := st.AppendPanicAction(ctx, PanicActionInput{}); return e }()},
		{"ListPanicActions", func() error { _, e := st.ListPanicActions(ctx, "", 10); return e }()},
		{"VerifyPanicActionChain", func() error { _, _, e := st.VerifyPanicActionChain(ctx); return e }()},
	}
	for _, tc := range closedErrs {
		if tc.err == nil {
			t.Fatalf("expected closed %s error", tc.name)
		}
	}
}
