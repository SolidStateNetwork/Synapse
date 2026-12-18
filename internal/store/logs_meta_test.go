package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
)

func TestMigration0008FreshUpgradeAndChecksumImmutability(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v8", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v8 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 8 {
			t.Fatalf("applied migrations = %d (LatestSchemaVersion=%d), want >= 8", len(applied), LatestSchemaVersion)
		}
		if applied[7].Version != 8 || applied[7].Name != "p4_logs" {
			t.Fatalf("unexpected v8 migration metadata: %+v", applied[7])
		}

		for _, tbl := range []string{"log_saved_queries", "log_stream_bookmarks"} {
			var tblCount int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`,
				tbl,
			).Scan(&tblCount); err != nil || tblCount != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, tblCount, err)
			}

			rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
			if err != nil {
				t.Fatalf("pragma table_info(%s): %v", tbl, err)
			}
			forbidden := map[string]bool{
				"raw_lines": true, "entries": true, "cursor": true, "payload": true,
				"secret": true, "secrets": true, "redact_secrets": true, "token": true, "password": true,
			}
			for rows.Next() {
				var cid, notNull, pk int
				var name, colType string
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
					_ = rows.Close()
					t.Fatalf("scan column: %v", err)
				}
				if forbidden[name] {
					_ = rows.Close()
					t.Fatalf("forbidden raw-log/secret column %q in %s", name, tbl)
				}
			}
			_ = rows.Close()
		}
	})

	t.Run("upgrade-v7-to-v8-preserves-alerts-and-verifies-checksum", func(t *testing.T) {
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
			t.Fatalf("open raw v7 db: %v", err)
		}
		if err := ApplyMigrations(ctx, rawDB, migs[:7]); err != nil {
			_ = rawDB.Close()
			t.Fatalf("apply v1..v7: %v", err)
		}
		if _, err := rawDB.ExecContext(
			ctx,
			`INSERT INTO alert_rules(id,name,enabled,event_types_json,severities_json,entity_filter,channels_json,quiet_hours_json,escalation_json,created_at,updated_at)
			 VALUES ('rule-v7','Legacy V7 Rule',1,'["health.check.down"]','["critical"]','','["webhook"]','','[]','2026-12-17T00:00:00Z','2026-12-17T00:00:00Z')`,
		); err != nil {
			_ = rawDB.Close()
			t.Fatalf("seed v7 alert rule: %v", err)
		}
		if err := rawDB.Close(); err != nil {
			t.Fatalf("close raw v7 db: %v", err)
		}

		st, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("upgrade v7 -> v8 failed: %v", err)
		}
		defer st.Close()

		rule, err := st.GetAlertRule(ctx, "rule-v7")
		if err != nil || rule.Name != "Legacy V7 Rule" {
			t.Fatalf("v7 alert rule not preserved: %+v (%v)", rule, err)
		}

		if err := st.InsertLogSavedQuery(ctx, LogSavedQueryRecord{
			ID:         "query-after-v8",
			Name:       "Core Journal Errors",
			Source:     "journald",
			Target:     "synapse.service",
			Level:      "error",
			Contains:   "timeout",
			LimitLines: 100,
			CreatedBy:  "user:admin",
			CreatedAt:  "2026-12-18T12:00:00Z",
			UpdatedAt:  "2026-12-18T12:00:00Z",
		}); err != nil {
			t.Fatalf("InsertLogSavedQuery after v8 upgrade: %v", err)
		}

		tampered := append([]Migration{}, migs...)
		tampered[7].Checksum = "tampered-v8-checksum"
		if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch on v8 tamper, got %v", err)
		}
	})

	t.Run("sql-check-constraints", func(t *testing.T) {
		st := openTestStore(t)

		badQueries := []struct {
			name string
			rec  LogSavedQueryRecord
		}{
			{
				name: "invalid source",
				rec: LogSavedQueryRecord{
					ID: "bad-src", Name: "Bad", Source: "syslog", Target: "synapse",
					Level: "", LimitLines: 100, CreatedBy: "user:admin",
					CreatedAt: "2026-12-18T00:00:00Z", UpdatedAt: "2026-12-18T00:00:00Z",
				},
			},
			{
				name: "invalid level",
				rec: LogSavedQueryRecord{
					ID: "bad-lvl", Name: "Bad", Source: "docker", Target: "core",
					Level: "debug", LimitLines: 100, CreatedBy: "user:admin",
					CreatedAt: "2026-12-18T00:00:00Z", UpdatedAt: "2026-12-18T00:00:00Z",
				},
			},
			{
				name: "limit zero",
				rec: LogSavedQueryRecord{
					ID: "bad-lim-0", Name: "Bad", Source: "docker", Target: "core",
					Level: "", LimitLines: 0, CreatedBy: "user:admin",
					CreatedAt: "2026-12-18T00:00:00Z", UpdatedAt: "2026-12-18T00:00:00Z",
				},
			},
			{
				name: "limit above 500",
				rec: LogSavedQueryRecord{
					ID: "bad-lim-501", Name: "Bad", Source: "docker", Target: "core",
					Level: "", LimitLines: 501, CreatedBy: "user:admin",
					CreatedAt: "2026-12-18T00:00:00Z", UpdatedAt: "2026-12-18T00:00:00Z",
				},
			},
		}
		for _, tc := range badQueries {
			t.Run(tc.name, func(t *testing.T) {
				if err := st.InsertLogSavedQuery(ctx, tc.rec); err == nil {
					t.Fatalf("expected SQLite CHECK constraint failure for %s", tc.name)
				}
			})
		}

		if err := st.InsertLogBookmark(ctx, LogBookmarkRecord{
			ID:        "bad-bm-src",
			Name:      "Bad Source",
			Source:    "k8s",
			Target:    "pod-1",
			AnchorTS:  "2026-12-18T00:00:00Z",
			CreatedBy: "user:admin",
			CreatedAt: "2026-12-18T00:00:00Z",
		}); err == nil {
			t.Fatal("expected SQLite CHECK constraint failure for invalid bookmark source")
		}
	})
}

func TestLogSavedQueriesCRUDOrderingAndAtomicCapacity(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	empty, err := st.ListLogSavedQueries(ctx)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListLogSavedQueries = %#v, %v", empty, err)
	}
	if _, err := st.GetLogSavedQuery(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetLogSavedQuery missing = %v, want ErrNotFound", err)
	}
	if err := st.UpdateLogSavedQuery(ctx, LogSavedQueryRecord{
		ID: "missing", Name: "X", Source: "docker", Target: "c1", LimitLines: 100,
		CreatedBy: "user:admin", CreatedAt: "2026-12-18T00:00:00Z", UpdatedAt: "2026-12-18T00:00:00Z",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateLogSavedQuery missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteLogSavedQuery(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteLogSavedQuery missing = %v, want ErrNotFound", err)
	}

	qB := LogSavedQueryRecord{
		ID:         "query-b",
		Name:       "Workspace App Logs",
		Source:     "workspace",
		Target:     "demo/app.log",
		Level:      "warn",
		Contains:   "retry",
		LimitLines: 250,
		CreatedBy:  "user:admin",
		CreatedAt:  "2026-12-18T10:00:00Z",
		UpdatedAt:  "2026-12-18T10:00:00Z",
	}
	qA := LogSavedQueryRecord{
		ID:         "query-a",
		Name:       "Docker Gateway Errors",
		Source:     "docker",
		Target:     "synapse-core",
		Level:      "error",
		Contains:   "",
		LimitLines: 100,
		CreatedBy:  "user:admin",
		CreatedAt:  "2026-12-18T09:00:00Z",
		UpdatedAt:  "2026-12-18T09:00:00Z",
	}
	if err := st.InsertLogSavedQuery(ctx, qB); err != nil {
		t.Fatalf("InsertLogSavedQuery qB: %v", err)
	}
	if err := st.InsertLogSavedQuery(ctx, qB); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate InsertLogSavedQuery = %v, want ErrConflict", err)
	}
	if err := st.InsertLogSavedQuery(ctx, qA); err != nil {
		t.Fatalf("InsertLogSavedQuery qA: %v", err)
	}

	list, err := st.ListLogSavedQueries(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "query-a" || list[1].ID != "query-b" {
		t.Fatalf("ListLogSavedQueries ordering = %+v (%v)", list, err)
	}

	updated := qA
	updated.Name = "Updated Gateway Errors"
	updated.Contains = "fatal"
	updated.LimitLines = 500
	updated.CreatedBy = "tampered-actor"
	updated.CreatedAt = "1999-01-01T00:00:00Z"
	updated.UpdatedAt = "2026-12-18T11:00:00Z"
	if err := st.UpdateLogSavedQuery(ctx, updated); err != nil {
		t.Fatalf("UpdateLogSavedQuery: %v", err)
	}
	got, err := st.GetLogSavedQuery(ctx, "query-a")
	if err != nil {
		t.Fatalf("GetLogSavedQuery: %v", err)
	}
	if got.Name != "Updated Gateway Errors" || got.Contains != "fatal" || got.LimitLines != 500 ||
		got.CreatedBy != "user:admin" || got.CreatedAt != "2026-12-18T09:00:00Z" || got.UpdatedAt != "2026-12-18T11:00:00Z" {
		t.Fatalf("GetLogSavedQuery after update = %+v", got)
	}

	if err := st.DeleteLogSavedQuery(ctx, "query-a"); err != nil {
		t.Fatalf("DeleteLogSavedQuery: %v", err)
	}
	if err := st.DeleteLogSavedQuery(ctx, "query-b"); err != nil {
		t.Fatalf("DeleteLogSavedQuery qB: %v", err)
	}

	for i := 0; i < MaxLogSavedQueries; i++ {
		id := fmt.Sprintf("sq-%03d", i)
		if err := st.InsertLogSavedQuery(ctx, LogSavedQueryRecord{
			ID: id, Name: "Query " + id, Source: "journald", Target: "synapse.service",
			Level: "", LimitLines: 50, CreatedBy: "user:admin",
			CreatedAt: "2026-12-18T12:00:00Z", UpdatedAt: "2026-12-18T12:00:00Z",
		}); err != nil {
			t.Fatalf("InsertLogSavedQuery %d: %v", i, err)
		}
	}
	if err := st.InsertLogSavedQuery(ctx, LogSavedQueryRecord{
		ID: "sq-overflow", Name: "Overflow", Source: "journald", Target: "synapse.service",
		Level: "", LimitLines: 50, CreatedBy: "user:admin",
		CreatedAt: "2026-12-18T12:00:00Z", UpdatedAt: "2026-12-18T12:00:00Z",
	}); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("201st InsertLogSavedQuery = %v, want ErrCapacityExceeded", err)
	}
}

func TestLogBookmarksCRUDOrderingAndAtomicCapacity(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	empty, err := st.ListLogBookmarks(ctx)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("empty ListLogBookmarks = %#v, %v", empty, err)
	}
	if _, err := st.GetLogBookmark(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetLogBookmark missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteLogBookmark(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteLogBookmark missing = %v, want ErrNotFound", err)
	}

	bmOlder := LogBookmarkRecord{
		ID:        "bm-older",
		Name:      "Deploy Start",
		Source:    "journald",
		Target:    "synapse.service",
		AnchorTS:  "2026-12-18T08:00:00Z",
		Note:      "Before rollout",
		CreatedBy: "user:admin",
		CreatedAt: "2026-12-18T08:01:00Z",
	}
	bmNewer := LogBookmarkRecord{
		ID:        "bm-newer",
		Name:      "Error Spike",
		Source:    "workspace",
		Target:    "demo/app.log",
		AnchorTS:  "2026-12-18T09:30:00Z",
		Note:      "Investigating spike",
		CreatedBy: "user:admin",
		CreatedAt: "2026-12-18T09:31:00Z",
	}
	if err := st.InsertLogBookmark(ctx, bmOlder); err != nil {
		t.Fatalf("InsertLogBookmark older: %v", err)
	}
	if err := st.InsertLogBookmark(ctx, bmOlder); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate InsertLogBookmark = %v, want ErrConflict", err)
	}
	if err := st.InsertLogBookmark(ctx, bmNewer); err != nil {
		t.Fatalf("InsertLogBookmark newer: %v", err)
	}

	got, err := st.GetLogBookmark(ctx, "bm-newer")
	if err != nil || got.AnchorTS != "2026-12-18T09:30:00Z" || got.Note != "Investigating spike" {
		t.Fatalf("GetLogBookmark = %+v (%v)", got, err)
	}

	list, err := st.ListLogBookmarks(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "bm-newer" || list[1].ID != "bm-older" {
		t.Fatalf("ListLogBookmarks ordering = %+v (%v)", list, err)
	}

	if err := st.DeleteLogBookmark(ctx, "bm-older"); err != nil {
		t.Fatalf("DeleteLogBookmark older: %v", err)
	}
	if err := st.DeleteLogBookmark(ctx, "bm-newer"); err != nil {
		t.Fatalf("DeleteLogBookmark newer: %v", err)
	}

	for i := 0; i < MaxLogBookmarks; i++ {
		id := fmt.Sprintf("bm-%03d", i)
		if err := st.InsertLogBookmark(ctx, LogBookmarkRecord{
			ID: id, Name: "BM " + id, Source: "docker", Target: "core",
			AnchorTS: "2026-12-18T12:00:00Z", CreatedBy: "user:admin", CreatedAt: "2026-12-18T12:00:00Z",
		}); err != nil {
			t.Fatalf("InsertLogBookmark %d: %v", i, err)
		}
	}
	if err := st.InsertLogBookmark(ctx, LogBookmarkRecord{
		ID: "bm-overflow", Name: "Overflow", Source: "docker", Target: "core",
		AnchorTS: "2026-12-18T12:00:00Z", CreatedBy: "user:admin", CreatedAt: "2026-12-18T12:00:00Z",
	}); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("201st InsertLogBookmark = %v, want ErrCapacityExceeded", err)
	}
}

func TestListVaultScopesByPurposeAndClosedDBErrors(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	scopes, err := st.ListVaultScopesByPurpose(ctx, "project-secrets")
	if err != nil || scopes == nil || len(scopes) != 0 {
		t.Fatalf("empty ListVaultScopesByPurpose = %#v, %v", scopes, err)
	}
	blankScopes, err := st.ListVaultScopesByPurpose(ctx, "   ")
	if err != nil || blankScopes == nil || len(blankScopes) != 0 {
		t.Fatalf("blank ListVaultScopesByPurpose = %#v, %v", blankScopes, err)
	}

	entries := []VaultRecord{
		{Scope: "project:zeta", SecretKey: "DB_PASS", Purpose: "project-secrets", Nonce: []byte("123456789012"), Ciphertext: []byte("ct1")},
		{Scope: "project:alpha", SecretKey: "API_TOKEN", Purpose: "project-secrets", Nonce: []byte("123456789012"), Ciphertext: []byte("ct2")},
		{Scope: "project:alpha", SecretKey: "SIGN_KEY", Purpose: "project-secrets", Nonce: []byte("123456789012"), Ciphertext: []byte("ct3")},
		{Scope: "alerts", SecretKey: "webhook", Purpose: "module:alerts:channels", Nonce: []byte("123456789012"), Ciphertext: []byte("ct4")},
	}
	for _, rec := range entries {
		if err := st.PutVaultEntry(ctx, rec); err != nil {
			t.Fatalf("PutVaultEntry %s/%s: %v", rec.Scope, rec.SecretKey, err)
		}
	}

	got, err := st.ListVaultScopesByPurpose(ctx, "project-secrets")
	if err != nil || len(got) != 2 || got[0] != "project:alpha" || got[1] != "project:zeta" {
		t.Fatalf("ListVaultScopesByPurpose(project-secrets) = %#v (%v), want [project:alpha project:zeta]", got, err)
	}

	_ = st.Close()
	if err := st.InsertLogSavedQuery(ctx, LogSavedQueryRecord{ID: "q1"}); err == nil {
		t.Fatal("expected error on closed InsertLogSavedQuery")
	}
	if err := st.UpdateLogSavedQuery(ctx, LogSavedQueryRecord{ID: "q1"}); err == nil {
		t.Fatal("expected error on closed UpdateLogSavedQuery")
	}
	if err := st.DeleteLogSavedQuery(ctx, "q1"); err == nil {
		t.Fatal("expected error on closed DeleteLogSavedQuery")
	}
	if _, err := st.GetLogSavedQuery(ctx, "q1"); err == nil {
		t.Fatal("expected error on closed GetLogSavedQuery")
	}
	if _, err := st.ListLogSavedQueries(ctx); err == nil {
		t.Fatal("expected error on closed ListLogSavedQueries")
	}
	if err := st.InsertLogBookmark(ctx, LogBookmarkRecord{ID: "b1"}); err == nil {
		t.Fatal("expected error on closed InsertLogBookmark")
	}
	if err := st.DeleteLogBookmark(ctx, "b1"); err == nil {
		t.Fatal("expected error on closed DeleteLogBookmark")
	}
	if _, err := st.GetLogBookmark(ctx, "b1"); err == nil {
		t.Fatal("expected error on closed GetLogBookmark")
	}
	if _, err := st.ListLogBookmarks(ctx); err == nil {
		t.Fatal("expected error on closed ListLogBookmarks")
	}
	if _, err := st.ListVaultScopesByPurpose(ctx, "project-secrets"); err == nil {
		t.Fatal("expected error on closed ListVaultScopesByPurpose")
	}
}
