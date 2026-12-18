package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestHealthMigrationFreshAndExisting(t *testing.T) {
	for _, existing := range []bool{false, true} {
		name := "fresh"
		if existing {
			name = "existing-v4"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "health.db")
			migrations, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
			if err != nil {
				t.Fatal(err)
			}
			if len(migrations) != LatestSchemaVersion {
				t.Fatalf("migration count = %d, want %d", len(migrations), LatestSchemaVersion)
			}
			if existing {
				db, err := sql.Open("sqlite", buildFileSQLiteDSN(path, true))
				if err != nil {
					t.Fatal(err)
				}
				if err := ApplyMigrations(ctx, db, migrations[:4]); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(`INSERT INTO settings(key,value_json,updated_at) VALUES ('health-sentinel','{}','2026-12-14T00:00:00Z')`); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			st, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			applied, err := st.AppliedMigrations(ctx)
			if err != nil || len(applied) != LatestSchemaVersion {
				t.Fatalf("applied = %v, %v", applied, err)
			}
			for i, migration := range migrations {
				if applied[i].Checksum != migration.Checksum {
					t.Fatalf("checksum changed at %d", i)
				}
			}
			if existing {
				if _, err := st.GetSetting(ctx, "health-sentinel"); err != nil {
					t.Fatal(err)
				}
			}
			for _, table := range []string{"health_monitors", "health_probe_samples", "health_incidents", "health_cert_notifications"} {
				var count int
				if err := st.ReaderDB().QueryRow(`SELECT count(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
					t.Fatalf("%s: %d, %v", table, count, err)
				}
			}
			if err := ApplyMigrations(ctx, st.WriterDB(), migrations); err != nil {
				t.Fatal(err)
			}
			tampered := append([]Migration{}, migrations...)
			tampered[4].Checksum = "changed"
			if err := ApplyMigrations(ctx, st.WriterDB(), tampered); !errors.Is(err, ErrMigrationChecksumMismatch) {
				t.Fatalf("checksum: %v", err)
			}
		})
	}
}

func TestHealthSchemaConstraintsAndCascade(t *testing.T) {
	st, err := OpenDataDir(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	db := st.WriterDB()
	const insert = `INSERT INTO health_monitors(id,name,kind,target,created_at,updated_at) VALUES (?,?,?,?,?,?)`
	if _, err := db.Exec(insert, "monitor-a", "Service", "tcp", "127.0.0.1:80", "2026-12-14T00:00:00Z", "2026-12-14T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, statement string }{
		{"kind", `UPDATE health_monitors SET kind='icmp'`},
		{"state", `UPDATE health_monitors SET state='invalid'`},
		{"interval", `UPDATE health_monitors SET interval_s=14`},
		{"timeout", `UPDATE health_monitors SET timeout_ms=10001`},
		{"failure", `UPDATE health_monitors SET failure_threshold=0`},
		{"recovery", `UPDATE health_monitors SET recovery_threshold=6`},
		{"counter", `UPDATE health_monitors SET consecutive_failures=-1`},
		{"enabled", `UPDATE health_monitors SET enabled=2`},
		{"sample-parent", `INSERT INTO health_probe_samples(monitor_id,ts,state) VALUES ('missing','2026-12-14T00:00:00Z','up')`},
		{"incident-parent", `INSERT INTO health_incidents(id,monitor_id,started_at) VALUES ('missing','missing','2026-12-14T00:00:00Z')`},
		{"sample-state", `INSERT INTO health_probe_samples(monitor_id,ts,state) VALUES ('monitor-a','2026-12-14T00:00:00Z','unknown')`},
		{"sample-error", `INSERT INTO health_probe_samples(monitor_id,ts,state,error_class) VALUES ('monitor-a','2026-12-14T00:00:00Z','down','raw-error')`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := db.Exec(tc.statement); err == nil {
				t.Fatal("expected constraint rejection")
			}
		})
	}
	for _, statement := range []string{
		`INSERT INTO health_probe_samples(monitor_id,ts,state) VALUES ('monitor-a','2026-12-14T00:00:00Z','up')`,
		`INSERT INTO health_incidents(id,monitor_id,started_at) VALUES ('incident-a','monitor-a','2026-12-14T00:00:00Z')`,
		`INSERT INTO health_cert_notifications(monitor_id,threshold,not_after) VALUES ('monitor-a',14,'2026-12-28T12:34:56Z')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(`INSERT INTO health_incidents(id,monitor_id,started_at) VALUES ('incident-b','monitor-a','2026-12-14T00:01:00Z')`); err == nil {
		t.Fatal("multiple open incidents accepted")
	}
	if _, err := db.Exec(`INSERT INTO health_cert_notifications(monitor_id,threshold,not_after) VALUES ('monitor-a',14,'2026-12-28T12:34:56Z')`); err == nil {
		t.Fatal("duplicate certificate notification accepted")
	}
	if _, err := db.Exec(`UPDATE health_incidents SET resolved_at='2026-12-14T00:02:00Z' WHERE id='incident-a'`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO health_incidents(id,monitor_id,started_at) VALUES ('incident-b','monitor-a','2026-12-14T00:03:00Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM health_monitors WHERE id='monitor-a'`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"health_probe_samples", "health_incidents", "health_cert_notifications"} {
		var count int
		if err := db.QueryRow(`SELECT count(*) FROM ` + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("cascade %s: %d, %v", table, count, err)
		}
	}
}
