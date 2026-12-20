package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func sampleBackupPolicy(id, kind string) BackupPolicyRecord {
	return BackupPolicyRecord{
		ID:             id,
		Name:           "Policy " + id,
		Kind:           kind,
		Enabled:        true,
		IntervalS:      3600,
		DrillIntervalS: 86400,
		RetainCount:    7,
		IncludeLexicon: true,
		PBSNode:        "localhost",
		PBSStaleHours:  26,
		PBSTimeoutMS:   10000,
		CreatedAt:      "2026-12-19T12:00:00Z",
		UpdatedAt:      "2026-12-19T12:00:00Z",
	}
}

func TestMigration0010FreshUpgradeAndChecksums(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v10", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v10 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 10 {
			t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 10", len(applied), LatestSchemaVersion)
		}
		if applied[9].Version != 10 || applied[9].Name != "p6_backup" {
			t.Fatalf("unexpected v10 migration metadata: %+v", applied[9])
		}

		for _, tbl := range []string{
			"backup_policies",
			"backup_runs",
			"backup_verify_results",
			"backup_restore_drills",
		} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`,
				tbl,
			).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, cnt, err)
			}
			rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
			if err != nil {
				t.Fatalf("PRAGMA table_info(%s): %v", tbl, err)
			}
			forbidden := map[string]bool{
				"base_url": true, "url": true, "auth_id": true, "auth_secret": true,
				"secret": true, "token": true, "password": true, "api_key": true, "key_base64": true,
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
					t.Fatalf("forbidden secret/URL column %s.%s present", tbl, name)
				}
			}
			_ = rows.Close()
		}

		for _, idx := range []string{
			"idx_backup_runs_policy_completed",
			"idx_backup_runs_status",
			"idx_backup_verify_policy_checked",
			"idx_backup_drills_policy_checked",
			"idx_backup_drills_run_checked",
		} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`,
				idx,
			).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
			}
		}
	})

	t.Run("upgrade-v9-to-v10-and-checksum-guard", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, DefaultDBFilename)
		all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		var v9 []Migration
		for _, m := range all {
			if m.Version <= 9 {
				v9 = append(v9, m)
			}
		}
		raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplyMigrations(ctx, raw, v9); err != nil {
			t.Fatalf("apply v1..v9: %v", err)
		}
		if _, err := raw.ExecContext(
			ctx,
			`INSERT INTO ai_conversations (id, project_id, title, created_by, created_at, updated_at) VALUES ('conv-v9', 'demo', 'Preserved', 'admin', '2026-12-19T10:00:00Z', '2026-12-19T10:00:00Z')`,
		); err != nil {
			t.Fatalf("seed v9 row: %v", err)
		}
		_ = raw.Close()

		st, err := OpenDataDir(ctx, dir)
		if err != nil {
			t.Fatalf("upgrade v9 -> v10: %v", err)
		}
		defer st.Close()

		conv, err := st.GetAIConversation(ctx, "conv-v9")
		if err != nil || conv.Title != "Preserved" {
			t.Fatalf("v9 data lost after upgrade: %+v (%v)", conv, err)
		}
		tampered := append([]Migration{}, all...)
		tampered[9].Checksum = strings.Repeat("a", 64)
		if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch on altered v10, got %v", err)
		}
	})
}

func TestBackupCheckConstraints(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	badPolicies := []struct {
		name string
		mod  func(*BackupPolicyRecord)
	}{
		{"bad_kind", func(p *BackupPolicyRecord) { p.Kind = "rsync" }},
		{"interval_low", func(p *BackupPolicyRecord) { p.IntervalS = 59 }},
		{"interval_high", func(p *BackupPolicyRecord) { p.IntervalS = 31536001 }},
		{"drill_mid", func(p *BackupPolicyRecord) { p.DrillIntervalS = 1800 }},
		{"drill_high", func(p *BackupPolicyRecord) { p.DrillIntervalS = 31536001 }},
		{"retain_zero", func(p *BackupPolicyRecord) { p.RetainCount = 0 }},
		{"retain_high", func(p *BackupPolicyRecord) { p.RetainCount = 10001 }},
		{"stale_low", func(p *BackupPolicyRecord) { p.PBSStaleHours = 0 }},
		{"stale_high", func(p *BackupPolicyRecord) { p.PBSStaleHours = 87601 }},
		{"timeout_low", func(p *BackupPolicyRecord) { p.PBSTimeoutMS = 999 }},
		{"timeout_high", func(p *BackupPolicyRecord) { p.PBSTimeoutMS = 30001 }},
	}
	for _, tc := range badPolicies {
		t.Run("policy_"+tc.name, func(t *testing.T) {
			p := sampleBackupPolicy("bad-"+tc.name, BackupPolicyKindCoreArchive)
			tc.mod(&p)
			if err := st.CreateBackupPolicy(ctx, p); err == nil {
				t.Fatalf("expected CHECK failure for %s", tc.name)
			}
		})
	}

	if _, err := st.WriterDB().ExecContext(ctx, `INSERT INTO backup_policies (id, name, kind, enabled, interval_s, created_at, updated_at) VALUES ('p-bad-en', 'Bad', 'core_archive', 2, 3600, '2026-12-19T12:00:00Z', '2026-12-19T12:00:00Z')`); err == nil {
		t.Fatal("expected CHECK failure for enabled=2")
	}
	if _, err := st.WriterDB().ExecContext(ctx, `INSERT INTO backup_policies (id, name, kind, include_lexicon, interval_s, created_at, updated_at) VALUES ('p-bad-lex', 'Bad', 'core_archive', 3, 3600, '2026-12-19T12:00:00Z', '2026-12-19T12:00:00Z')`); err == nil {
		t.Fatal("expected CHECK failure for include_lexicon=3")
	}

	good := sampleBackupPolicy("pol-check", BackupPolicyKindCoreArchive)
	if err := st.CreateBackupPolicy(ctx, good); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name string
		run  BackupRunRecord
	}{
		{"bad_status", BackupRunRecord{ID: "r1", PolicyID: good.ID, Status: "pending", StartedAt: "2026-12-19T12:00:00Z"}},
		{"upper_sha", BackupRunRecord{ID: "r2", PolicyID: good.ID, Status: "succeeded", CiphertextSHA256: strings.Repeat("A", 64), StartedAt: "2026-12-19T12:00:00Z"}},
		{"short_sha", BackupRunRecord{ID: "r3", PolicyID: good.ID, Status: "succeeded", CiphertextSHA256: strings.Repeat("a", 63), StartedAt: "2026-12-19T12:00:00Z"}},
		{"neg_bytes", BackupRunRecord{ID: "r4", PolicyID: good.ID, Status: "succeeded", PlaintextBytes: -1, StartedAt: "2026-12-19T12:00:00Z"}},
		{"bad_err", BackupRunRecord{ID: "r5", PolicyID: good.ID, Status: "failed", ErrorClass: "unknown_err", StartedAt: "2026-12-19T12:00:00Z"}},
	} {
		t.Run("run_"+tc.name, func(t *testing.T) {
			if err := st.InsertBackupRun(ctx, tc.run); err == nil {
				t.Fatalf("expected CHECK failure for run %s", tc.name)
			}
		})
	}

	if _, err := st.InsertBackupVerifyResult(ctx, BackupVerifyResultRecord{
		PolicyID: good.ID, Datastore: "main", ErrorClass: "bad_class", CheckedAt: "2026-12-19T12:00:00Z",
	}); err == nil {
		t.Fatal("expected CHECK failure for verify error_class")
	}
	if _, err := st.InsertBackupVerifyResult(ctx, BackupVerifyResultRecord{
		PolicyID: good.ID, Datastore: "main", SnapshotCount: -1, CheckedAt: "2026-12-19T12:00:00Z",
	}); err == nil {
		t.Fatal("expected CHECK failure for negative snapshot_count")
	}

	validRun := BackupRunRecord{
		ID: "run-ok", PolicyID: good.ID, Status: "succeeded",
		CiphertextSHA256: strings.Repeat("a", 64), StartedAt: "2026-12-19T12:00:00Z", CompletedAt: "2026-12-19T12:00:01Z",
	}
	if err := st.InsertBackupRun(ctx, validRun); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertBackupRestoreDrill(ctx, BackupRestoreDrillRecord{
		PolicyID: good.ID, RunID: validRun.ID, ErrorClass: "bad_drill", CheckedAt: "2026-12-19T12:01:00Z",
	}); err == nil {
		t.Fatal("expected CHECK failure for drill error_class")
	}
	if _, err := st.InsertBackupRestoreDrill(ctx, BackupRestoreDrillRecord{
		PolicyID: good.ID, RunID: validRun.ID, DurationMS: -5, CheckedAt: "2026-12-19T12:01:00Z",
	}); err == nil {
		t.Fatal("expected CHECK failure for negative duration_ms")
	}
}

func TestBackupPoliciesRunsVerifyDrillsAndCascades(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if pols, err := st.ListBackupPolicies(ctx); err != nil || pols == nil || len(pols) != 0 {
		t.Fatalf("expected non-nil empty policies slice, got %#v (%v)", pols, err)
	}
	if runs, err := st.ListBackupRuns(ctx, "", 0); err != nil || runs == nil || len(runs) != 0 {
		t.Fatalf("expected non-nil empty runs slice, got %#v (%v)", runs, err)
	}
	if vr, err := st.ListBackupVerifyResults(ctx, "", 999); err != nil || vr == nil || len(vr) != 0 {
		t.Fatalf("expected non-nil empty verify slice, got %#v (%v)", vr, err)
	}
	if dr, err := st.ListBackupRestoreDrills(ctx, "", "", -1); err != nil || dr == nil || len(dr) != 0 {
		t.Fatalf("expected non-nil empty drills slice, got %#v (%v)", dr, err)
	}

	p1 := sampleBackupPolicy("pol-alpha", BackupPolicyKindCoreArchive)
	if err := st.CreateBackupPolicy(ctx, p1); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateBackupPolicy(ctx, p1); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate policy, got %v", err)
	}
	got, err := st.GetBackupPolicy(ctx, p1.ID)
	if err != nil || got.Name != p1.Name || !got.Enabled || !got.IncludeLexicon {
		t.Fatalf("GetBackupPolicy mismatch: %+v (%v)", got, err)
	}
	if _, err := st.GetBackupPolicy(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	p1.Name = "Updated Alpha"
	p1.Enabled = false
	p1.RetainCount = 3
	if err := st.UpdateBackupPolicy(ctx, p1); err != nil {
		t.Fatalf("UpdateBackupPolicy: %v", err)
	}
	if err := st.UpdateBackupPolicy(ctx, sampleBackupPolicy("missing", BackupPolicyKindCoreArchive)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on update missing, got %v", err)
	}

	// Run lifecycle, pruning filter, and drill timestamp updates.
	run1 := BackupRunRecord{ID: "run-1", PolicyID: p1.ID, Status: "running", StartedAt: "2026-12-19T12:00:00Z"}
	if err := st.InsertBackupRun(ctx, run1); err != nil {
		t.Fatal(err)
	}
	if err := st.InsertBackupRun(ctx, run1); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate run, got %v", err)
	}
	sum := strings.Repeat("b", 64)
	if err := st.CompleteBackupRun(ctx, run1.ID, BackupRunCompletion{
		Status: "succeeded", ArtifactRelPath: "backups/pol-alpha/run-1.synbak",
		CiphertextSHA256: sum, PlaintextBytes: 100, CiphertextBytes: 128, EntryCount: 2,
		CompletedAt: "2026-12-19T12:00:05Z",
	}); err != nil {
		t.Fatalf("CompleteBackupRun: %v", err)
	}
	if err := st.CompleteBackupRun(ctx, "missing", BackupRunCompletion{Status: "failed", CompletedAt: "2026-12-19T12:00:05Z"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on complete missing, got %v", err)
	}

	run2 := BackupRunRecord{ID: "run-2", PolicyID: p1.ID, Status: "succeeded", CiphertextSHA256: sum, StartedAt: "2026-12-19T13:00:00Z", CompletedAt: "2026-12-19T13:00:05Z"}
	if err := st.InsertBackupRun(ctx, run2); err != nil {
		t.Fatal(err)
	}
	if err := st.MarkBackupRunPruned(ctx, run1.ID, "2026-12-19T14:00:00Z"); err != nil {
		t.Fatalf("MarkBackupRunPruned: %v", err)
	}
	if err := st.MarkBackupRunPruned(ctx, "missing", "2026-12-19T14:00:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on prune missing, got %v", err)
	}
	active, err := st.ListActiveBackupRunsForSchedule(ctx, 0)
	if err != nil || len(active) != 1 || active[0].ID != run2.ID {
		t.Fatalf("expected only unpruned run-2 in schedule list, got %+v (%v)", active, err)
	}
	allRuns, err := st.ListBackupRuns(ctx, p1.ID, 50)
	if err != nil || len(allRuns) != 2 {
		t.Fatalf("expected both runs in ListBackupRuns, got %+v (%v)", allRuns, err)
	}

	vr, err := st.InsertBackupVerifyResult(ctx, BackupVerifyResultRecord{
		PolicyID: p1.ID, Healthy: true, Datastore: "pbs-main", SnapshotCount: 5,
		LatestBackupAt: "2026-12-19T12:00:00Z", CheckedAt: "2026-12-19T13:05:00Z",
	})
	if err != nil || vr.ID <= 0 {
		t.Fatalf("InsertBackupVerifyResult failed: %+v (%v)", vr, err)
	}
	vrList, err := st.ListBackupVerifyResults(ctx, p1.ID, 10)
	if err != nil || len(vrList) != 1 || !vrList[0].Healthy {
		t.Fatalf("ListBackupVerifyResults mismatch: %+v (%v)", vrList, err)
	}

	dr, err := st.InsertBackupRestoreDrill(ctx, BackupRestoreDrillRecord{
		PolicyID: p1.ID, RunID: run2.ID, Verified: true, EntryCount: 2,
		SQLiteHeaderOK: true, DurationMS: 42, CheckedAt: "2026-12-19T13:10:00Z",
	})
	if err != nil || dr.ID <= 0 {
		t.Fatalf("InsertBackupRestoreDrill failed: %+v (%v)", dr, err)
	}
	if err := st.UpdateBackupDrillTimestamp(ctx, p1.ID, run2.ID, "2026-12-19T13:10:00Z"); err != nil {
		t.Fatalf("UpdateBackupDrillTimestamp: %v", err)
	}
	if err := st.UpdateBackupDrillTimestamp(ctx, p1.ID, "missing", "2026-12-19T13:10:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on missing run drill ts, got %v", err)
	}
	updatedPol, _ := st.GetBackupPolicy(ctx, p1.ID)
	updatedRun, _ := st.GetBackupRun(ctx, run2.ID)
	if updatedPol.LastDrillAt != "2026-12-19T13:10:00Z" || updatedRun.LastDrillAt != "2026-12-19T13:10:00Z" {
		t.Fatalf("drill timestamp not updated on policy=%q run=%q", updatedPol.LastDrillAt, updatedRun.LastDrillAt)
	}
	drList, err := st.ListBackupRestoreDrills(ctx, p1.ID, run2.ID, 10)
	if err != nil || len(drList) != 1 || !drList[0].Verified || !drList[0].SQLiteHeaderOK {
		t.Fatalf("ListBackupRestoreDrills mismatch: %+v (%v)", drList, err)
	}

	// Delete policy cascades runs, verify results, and drills.
	if err := st.DeleteBackupPolicy(ctx, p1.ID); err != nil {
		t.Fatalf("DeleteBackupPolicy: %v", err)
	}
	if err := st.DeleteBackupPolicy(ctx, p1.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on delete missing, got %v", err)
	}
	if remRuns, _ := st.ListBackupRuns(ctx, "", 100); len(remRuns) != 0 {
		t.Fatalf("expected cascade delete of runs, got %d", len(remRuns))
	}
	if remVR, _ := st.ListBackupVerifyResults(ctx, "", 100); len(remVR) != 0 {
		t.Fatalf("expected cascade delete of verify results, got %d", len(remVR))
	}
	if remDR, _ := st.ListBackupRestoreDrills(ctx, "", "", 100); len(remDR) != 0 {
		t.Fatalf("expected cascade delete of drills, got %d", len(remDR))
	}

	// Atomic MaxBackupPolicies = 100 cap.
	for i := range MaxBackupPolicies {
		if err := st.CreateBackupPolicy(ctx, sampleBackupPolicy(fmt.Sprintf("cap-%03d", i), BackupPolicyKindPBSMonitor)); err != nil {
			t.Fatalf("insert policy %d failed: %v", i, err)
		}
	}
	if err := st.CreateBackupPolicy(ctx, sampleBackupPolicy("cap-overflow", BackupPolicyKindPBSMonitor)); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("101st policy = %v, want ErrCapacityExceeded", err)
	}
}

func TestSnapshotSQLiteBytes(t *testing.T) {
	ctx := context.Background()

	t.Run("file-backed-wal", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		if err := st.CreateBackupPolicy(ctx, sampleBackupPolicy("snap-pol", BackupPolicyKindCoreArchive)); err != nil {
			t.Fatal(err)
		}
		raw, err := st.SnapshotSQLiteBytes(ctx, 5<<20)
		if err != nil {
			t.Fatalf("SnapshotSQLiteBytes file: %v", err)
		}
		if len(raw) < 16 || string(raw[:16]) != sqliteFormat3Magic {
			t.Fatalf("invalid sqlite magic header in snapshot (len=%d)", len(raw))
		}
		if _, err := st.SnapshotSQLiteBytes(ctx, 128); !errors.Is(err, ErrSnapshotTooLarge) {
			t.Fatalf("expected ErrSnapshotTooLarge, got %v", err)
		}
		if _, err := st.SnapshotSQLiteBytes(ctx, 0); err == nil {
			t.Fatal("expected error for maxBytes <= 0")
		}
	})

	t.Run("memory-store", func(t *testing.T) {
		st, err := Open(ctx, ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		raw, err := st.SnapshotSQLiteBytes(ctx, 5<<20)
		if err != nil {
			t.Fatalf("SnapshotSQLiteBytes memory: %v", err)
		}
		if len(raw) < 16 || string(raw[:16]) != sqliteFormat3Magic {
			t.Fatalf("invalid sqlite magic header in memory snapshot (len=%d)", len(raw))
		}
	})
}
