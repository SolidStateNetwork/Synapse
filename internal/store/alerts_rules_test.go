package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestMigration0007FreshUpgradeAndChecksumImmutability(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v7", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v7 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 7 {
			t.Fatalf("applied migrations = %d (LatestSchemaVersion=%d)", len(applied), LatestSchemaVersion)
		}
		if applied[6].Version != 7 || applied[6].Name != "p4_alerts" {
			t.Fatalf("unexpected v7 migration metadata: %+v", applied[6])
		}

		for _, tbl := range []string{
			"alert_rules",
			"alert_silences",
			"alert_incidents",
			"alert_deliveries",
			"alert_briefings",
		} {
			var tblCount int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`,
				tbl,
			).Scan(&tblCount); err != nil || tblCount != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, tblCount, err)
			}
		}

		for _, idx := range []string{
			"idx_alert_incidents_state_updated",
			"idx_alert_incidents_dedup_key",
			"idx_alert_incidents_active_dedup",
			"idx_alert_deliveries_dedup_attempted",
			"idx_alert_briefings_generated",
		} {
			var idxCount int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`,
				idx,
			).Scan(&idxCount); err != nil || idxCount != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, idxCount, err)
			}
		}

		// Verify alert_deliveries contains zero credential, URL, token, or secret columns.
		rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(alert_deliveries)`)
		if err != nil {
			t.Fatalf("pragma table_info(alert_deliveries): %v", err)
		}
		defer rows.Close()
		forbidden := map[string]bool{
			"url": true, "webhook_url": true, "token": true, "bearer_token": true,
			"password": true, "signing_secret": true, "secret": true, "credentials_json": true,
		}
		cols := 0
		for rows.Next() {
			var cid, notNull, pk int
			var name, colType string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
				t.Fatalf("scan column: %v", err)
			}
			if forbidden[name] {
				t.Fatalf("forbidden secret-bearing column %q in alert_deliveries", name)
			}
			cols++
		}
		if cols != 8 {
			t.Fatalf("expected 8 columns in alert_deliveries, got %d", cols)
		}
	})

	t.Run("upgrade-v6-to-v7-preserves-health-rows-and-verifies-checksum", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), DefaultDBFilename)
		migs, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatalf("load migrations: %v", err)
		}
		if len(migs) != LatestSchemaVersion {
			t.Fatalf("loaded %d migrations, want %d", len(migs), LatestSchemaVersion)
		}

		rawDB, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatalf("open raw v6 db: %v", err)
		}
		if err := ApplyMigrations(ctx, rawDB, migs[:6]); err != nil {
			_ = rawDB.Close()
			t.Fatalf("apply v1..v6: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO health_monitors(id,name,kind,target,created_at,updated_at) VALUES ('mon-v6','Legacy V6','tcp','127.0.0.1:443','2026-12-16T00:00:00Z','2026-12-16T00:00:00Z')`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v6 monitor: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO health_host_metrics(node_id,ts,online,cpu_percent,ram_percent,disk_percent) VALUES ('node-v6','2026-12-16T01:00:00Z',1,12.5,34.0,50.0)`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v6 host metric: %v", err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatalf("close raw v6 db: %v", err)
		}

		st, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("upgrade v6 -> v7 failed: %v", err)
		}
		defer st.Close()

		mon, err := st.GetHealthMonitor(ctx, "mon-v6")
		if err != nil || mon.Name != "Legacy V6" {
			t.Fatalf("v6 monitor not preserved: %+v (%v)", mon, err)
		}
		hosts, err := st.ListLatestHostMetrics(ctx)
		if err != nil || len(hosts) != 1 || hosts[0].NodeID != "node-v6" {
			t.Fatalf("v6 host metrics not preserved: %+v (%v)", hosts, err)
		}

		if err := st.InsertAlertRule(ctx, AlertRuleRecord{
			ID:         "rule-after-v7",
			Name:       "After Upgrade",
			Enabled:    true,
			EventTypes: []string{"health.check.down"},
			Severities: []string{"critical"},
			Channels:   []string{"ntfy"},
			CreatedAt:  "2026-12-17T00:00:00Z",
			UpdatedAt:  "2026-12-17T00:00:00Z",
		}); err != nil {
			t.Fatalf("InsertAlertRule after v7 upgrade: %v", err)
		}

		tampered := append([]Migration{}, migs...)
		tampered[6].Checksum = "tampered-v7-checksum"
		if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch on v7 tamper, got %v", err)
		}
	})
}

func TestAlertRulesCRUDDefaultsOrderingAndAtomicCapacity(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	empty, err := st.ListAlertRules(ctx)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListAlertRules = %#v, %v", empty, err)
	}
	if _, err := st.GetAlertRule(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAlertRule missing = %v, want ErrNotFound", err)
	}
	if err := st.UpdateAlertRule(ctx, AlertRuleRecord{ID: "missing", Name: "X", CreatedAt: "2026-12-17T00:00:00Z", UpdatedAt: "2026-12-17T00:00:00Z"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateAlertRule missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteAlertRule(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteAlertRule missing = %v, want ErrNotFound", err)
	}

	r1 := AlertRuleRecord{
		ID:         "rule-b",
		Name:       "Rule B",
		Enabled:    true,
		EventTypes: []string{"health.check.down"},
		Severities: nil,
		Channels:   []string{"ntfy"},
		CreatedAt:  "2026-12-17T10:00:00Z",
		UpdatedAt:  "2026-12-17T10:00:00Z",
	}
	if err := st.InsertAlertRule(ctx, r1); err != nil {
		t.Fatalf("InsertAlertRule r1: %v", err)
	}
	if err := st.InsertAlertRule(ctx, r1); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate InsertAlertRule = %v, want ErrConflict", err)
	}

	got, err := st.GetAlertRule(ctx, "rule-b")
	if err != nil {
		t.Fatalf("GetAlertRule: %v", err)
	}
	if got.Name != "Rule B" || !got.Enabled || got.Severities == nil || len(got.Severities) != 0 ||
		got.Escalation == nil || len(got.Escalation) != 0 || got.QuietHours != nil {
		t.Fatalf("unexpected GetAlertRule defaults: %+v", got)
	}

	got.Name = "Rule B Updated"
	got.Enabled = false
	got.EntityFilter = "mon-edge"
	got.Severities = []string{"warning", "critical"}
	got.Channels = []string{"ntfy", "smtp"}
	got.QuietHours = &AlertQuietHours{
		Start:            "22:00",
		End:              "07:00",
		BypassSeverities: []string{"critical"},
	}
	got.Escalation = []AlertEscalationStep{
		{Step: 1, EscalateAfterS: 300, Channels: []string{"smtp"}},
	}
	got.CreatedAt = "1999-01-01T00:00:00Z" // must not overwrite original created_at
	got.UpdatedAt = "2026-12-17T11:00:00Z"
	if err := st.UpdateAlertRule(ctx, got); err != nil {
		t.Fatalf("UpdateAlertRule: %v", err)
	}

	updated, err := st.GetAlertRule(ctx, "rule-b")
	if err != nil {
		t.Fatalf("GetAlertRule after update: %v", err)
	}
	if updated.Name != "Rule B Updated" || updated.Enabled || updated.EntityFilter != "mon-edge" ||
		updated.CreatedAt != "2026-12-17T10:00:00Z" || updated.UpdatedAt != "2026-12-17T11:00:00Z" ||
		updated.QuietHours == nil || updated.QuietHours.Start != "22:00" || len(updated.Escalation) != 1 {
		t.Fatalf("unexpected updated rule: %+v", updated)
	}

	// Deterministic ID ordering + atomic 200-rule ceiling.
	if err := st.DeleteAlertRule(ctx, "rule-b"); err != nil {
		t.Fatalf("DeleteAlertRule: %v", err)
	}
	for i := 0; i < MaxAlertRules; i++ {
		rec := AlertRuleRecord{
			ID:         fmt.Sprintf("rule-%03d", i),
			Name:       fmt.Sprintf("Rule %03d", i),
			Enabled:    true,
			EventTypes: []string{"health.check.down"},
			Channels:   []string{"ntfy"},
			CreatedAt:  "2026-12-17T10:00:00Z",
			UpdatedAt:  "2026-12-17T10:00:00Z",
		}
		if err := st.InsertAlertRule(ctx, rec); err != nil {
			t.Fatalf("insert rule %d: %v", i, err)
		}
	}
	overflow := AlertRuleRecord{
		ID:         "rule-overflow",
		Name:       "Overflow",
		Enabled:    true,
		EventTypes: []string{"health.check.down"},
		Channels:   []string{"ntfy"},
		CreatedAt:  "2026-12-17T10:00:00Z",
		UpdatedAt:  "2026-12-17T10:00:00Z",
	}
	if err := st.InsertAlertRule(ctx, overflow); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded at %d rules, got %v", MaxAlertRules, err)
	}
	all, err := st.ListAlertRules(ctx)
	if err != nil || len(all) != MaxAlertRules || all[0].ID != "rule-000" || all[1].ID != "rule-001" {
		t.Fatalf("unexpected ListAlertRules count=%d err=%v", len(all), err)
	}
}

func TestAlertSilencesCRUDActiveFilteringPruningAndAtomicCapacity(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	if list, err := st.ListAlertSilences(ctx); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("empty ListAlertSilences = %#v, %v", list, err)
	}
	if active, err := st.ListActiveAlertSilences(ctx, "2026-12-17T12:00:00Z"); err != nil || active == nil || len(active) != 0 {
		t.Fatalf("empty ListActiveAlertSilences = %#v, %v", active, err)
	}
	if _, err := st.GetAlertSilence(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetAlertSilence missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteAlertSilence(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteAlertSilence missing = %v, want ErrNotFound", err)
	}

	nowUTC := "2026-12-17T12:00:00Z"
	s1 := AlertSilenceRecord{
		ID:        "sil-expired",
		Reason:    "Completed maintenance",
		Matcher:   AlertSilenceMatcher{RuleID: "rule-a"},
		StartsAt:  "2026-12-17T10:00:00Z",
		EndsAt:    "2026-12-17T11:30:00Z",
		CreatedBy: "admin",
		CreatedAt: "2026-12-17T09:55:00Z",
	}
	if err := st.InsertAlertSilence(ctx, s1, "2026-12-17T10:00:00Z"); err != nil {
		t.Fatalf("InsertAlertSilence s1: %v", err)
	}
	if err := st.InsertAlertSilence(ctx, s1, "2026-12-17T10:00:00Z"); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate InsertAlertSilence = %v, want ErrConflict", err)
	}

	for i := 0; i < MaxActiveAlertSilences; i++ {
		rec := AlertSilenceRecord{
			ID:        fmt.Sprintf("sil-active-%03d", i),
			Reason:    "Active window",
			Matcher:   AlertSilenceMatcher{MonitorID: fmt.Sprintf("mon-%03d", i), Tags: []string{"maint"}},
			StartsAt:  "2026-12-17T11:45:00Z",
			EndsAt:    "2026-12-17T14:00:00Z",
			CreatedBy: "admin",
			CreatedAt: nowUTC,
		}
		if err := st.InsertAlertSilence(ctx, rec, nowUTC); err != nil {
			t.Fatalf("insert active silence %d: %v", i, err)
		}
	}

	extra := AlertSilenceRecord{
		ID:        "sil-overflow",
		Reason:    "Too many active silences",
		Matcher:   AlertSilenceMatcher{Severity: "warning"},
		StartsAt:  "2026-12-17T12:00:00Z",
		EndsAt:    "2026-12-17T15:00:00Z",
		CreatedBy: "admin",
		CreatedAt: nowUTC,
	}
	if err := st.InsertAlertSilence(ctx, extra, nowUTC); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded at %d active silences, got %v", MaxActiveAlertSilences, err)
	}

	active, err := st.ListActiveAlertSilences(ctx, nowUTC)
	if err != nil || len(active) != MaxActiveAlertSilences {
		t.Fatalf("ListActiveAlertSilences = %d (%v), want %d", len(active), err, MaxActiveAlertSilences)
	}
	all, err := st.ListAlertSilences(ctx)
	if err != nil || len(all) != MaxActiveAlertSilences+1 {
		t.Fatalf("ListAlertSilences = %d (%v), want %d", len(all), err, MaxActiveAlertSilences+1)
	}

	got, err := st.GetAlertSilence(ctx, "sil-active-000")
	if err != nil || got.Matcher.MonitorID != "mon-000" || len(got.Matcher.Tags) != 1 {
		t.Fatalf("GetAlertSilence = %+v (%v)", got, err)
	}

	if err := st.PruneExpiredAlertSilences(ctx, nowUTC); err != nil {
		t.Fatalf("PruneExpiredAlertSilences: %v", err)
	}
	if _, err := st.GetAlertSilence(ctx, "sil-expired"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected expired silence pruned, got %v", err)
	}

	if err := st.DeleteAlertSilence(ctx, "sil-active-000"); err != nil {
		t.Fatalf("DeleteAlertSilence: %v", err)
	}
	if err := st.InsertAlertSilence(ctx, extra, nowUTC); err != nil {
		t.Fatalf("InsertAlertSilence after freeing slot: %v", err)
	}

	// Verify empty nowUTC fallback and legacy/null JSON column decoding resilience.
	if err := st.DeleteAlertSilence(ctx, "sil-overflow"); err != nil {
		t.Fatal(err)
	}
	futureSil := AlertSilenceRecord{
		ID:        "sil-default-now",
		Reason:    "Default clock fallback",
		Matcher:   AlertSilenceMatcher{RuleID: "rule-a"},
		StartsAt:  "2099-01-01T00:00:00Z",
		EndsAt:    "2099-01-02T00:00:00Z",
		CreatedBy: "admin",
		CreatedAt: nowUTC,
	}
	if err := st.InsertAlertSilence(ctx, futureSil, ""); err != nil {
		t.Fatalf("InsertAlertSilence empty nowUTC: %v", err)
	}
	if _, err := st.WriterDB().ExecContext(
		ctx,
		`INSERT INTO alert_rules(id,name,enabled,event_types_json,severities_json,entity_filter,channels_json,quiet_hours_json,escalation_json,created_at,updated_at)
		 VALUES ('rule-null-json','Null JSON',1,'null','','','null','null','null','2026-12-17T00:00:00Z','2026-12-17T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	nullRule, err := st.GetAlertRule(ctx, "rule-null-json")
	if err != nil || nullRule.EventTypes == nil || nullRule.Severities == nil || nullRule.Channels == nil || nullRule.Escalation == nil || nullRule.QuietHours != nil {
		t.Fatalf("unexpected null-JSON rule decode: %+v (%v)", nullRule, err)
	}
}

func TestAlertsRulesAndSilencesClosedDatabaseErrors(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	r := AlertRuleRecord{ID: "r", Name: "R", EventTypes: []string{"health.check.down"}, Channels: []string{"ntfy"}, CreatedAt: "2026-12-17T00:00:00Z", UpdatedAt: "2026-12-17T00:00:00Z"}
	s := AlertSilenceRecord{ID: "s", Reason: "R", Matcher: AlertSilenceMatcher{RuleID: "r"}, StartsAt: "2026-12-17T00:00:00Z", EndsAt: "2026-12-17T01:00:00Z", CreatedBy: "admin", CreatedAt: "2026-12-17T00:00:00Z"}
	if err := st.InsertAlertRule(ctx, r); err == nil {
		t.Fatal("expected closed DB error on InsertAlertRule")
	}
	if err := st.UpdateAlertRule(ctx, r); err == nil {
		t.Fatal("expected closed DB error on UpdateAlertRule")
	}
	if err := st.DeleteAlertRule(ctx, "r"); err == nil {
		t.Fatal("expected closed DB error on DeleteAlertRule")
	}
	if _, err := st.GetAlertRule(ctx, "r"); err == nil {
		t.Fatal("expected closed DB error on GetAlertRule")
	}
	if _, err := st.ListAlertRules(ctx); err == nil {
		t.Fatal("expected closed DB error on ListAlertRules")
	}
	if err := st.InsertAlertSilence(ctx, s, "2026-12-17T00:00:00Z"); err == nil {
		t.Fatal("expected closed DB error on InsertAlertSilence")
	}
	if err := st.DeleteAlertSilence(ctx, "s"); err == nil {
		t.Fatal("expected closed DB error on DeleteAlertSilence")
	}
	if _, err := st.GetAlertSilence(ctx, "s"); err == nil {
		t.Fatal("expected closed DB error on GetAlertSilence")
	}
	if _, err := st.ListAlertSilences(ctx); err == nil {
		t.Fatal("expected closed DB error on ListAlertSilences")
	}
	if _, err := st.ListActiveAlertSilences(ctx, "2026-12-17T00:00:00Z"); err == nil {
		t.Fatal("expected closed DB error on ListActiveAlertSilences")
	}
	if err := st.PruneExpiredAlertSilences(ctx, "2026-12-17T00:00:00Z"); err == nil {
		t.Fatal("expected closed DB error on PruneExpiredAlertSilences")
	}
}
