package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

//go:embed migrations/*.sql
var embeddedMigrationsFS embed.FS

// LatestSchemaVersion tracks the highest embedded forward-only migration version:
// 0001_p2a_core, 0002_p2b_modules_events_jobs, 0003_p2c_projects,
// 0004_p3a_widgets_status, 0005_p3b_health, 0006_p3b_host_metrics,
// 0007_p4_alerts, 0008_p4_logs, 0009_p5_ai, 0010_p6_backup, 0011_p6c_checkpoints_firewall,
// 0012_p6_panic, 0013_p7_stacks, 0014_p7_deploy, 0015_p7_edge, 0016_p7_security,
// 0017_p7c_stage6, 0018_p8_archive, 0019_p8_coreupdate_gates, 0020_p8_cockpit_usage.
const LatestSchemaVersion = 20

var (
	// ErrMigrationChecksumMismatch indicates an already-applied migration SQL was altered.
	ErrMigrationChecksumMismatch = errors.New("store: applied migration checksum mismatch")
	// ErrDatabaseNewerThanBinary indicates the SQLite file has migrations unknown to this binary.
	ErrDatabaseNewerThanBinary = errors.New("store: database schema version is newer than binary")
)

// Migration describes a single numbered forward-only SQL migration step.
type Migration struct {
	Version  int
	Name     string
	SQL      string
	Checksum string
}

// AppliedMigration records a migration row persisted in schema_migrations.
type AppliedMigration struct {
	Version   int
	Name      string
	Checksum  string
	AppliedAt string
}

// ComputeMigrationChecksum computes a canonical SHA-256 hex digest over LF-normalized SQL content.
func ComputeMigrationChecksum(rawSQL string) string {
	normalized := strings.ReplaceAll(rawSQL, "\r\n", "\n")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

// LoadMigrationsFromFS parses numbered NNNN_name.sql files from an fs.FS directory in ascending order.
func LoadMigrationsFromFS(fsys fs.FS, dir string) ([]Migration, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("read migrations dir %s: %w", dir, err)
	}
	var out []Migration
	seen := make(map[int]string)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		ver, label, parseErr := parseMigrationFilename(entry.Name())
		if parseErr != nil {
			return nil, parseErr
		}
		if prev, dup := seen[ver]; dup {
			return nil, fmt.Errorf("duplicate migration version %d (%s and %s)", ver, prev, entry.Name())
		}
		seen[ver] = entry.Name()
		rawBytes, readErr := fs.ReadFile(fsys, path.Join(dir, entry.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("read migration %s: %w", entry.Name(), readErr)
		}
		sqlText := strings.ReplaceAll(string(rawBytes), "\r\n", "\n")
		out = append(out, Migration{
			Version:  ver,
			Name:     label,
			SQL:      sqlText,
			Checksum: ComputeMigrationChecksum(sqlText),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Version < out[j].Version
	})
	return out, nil
}

func parseMigrationFilename(filename string) (int, string, error) {
	base := strings.TrimSuffix(filename, ".sql")
	idx := strings.IndexByte(base, '_')
	if idx <= 0 || idx == len(base)-1 {
		return 0, "", fmt.Errorf("invalid migration filename %q: expected NNNN_description.sql", filename)
	}
	ver, err := strconv.Atoi(base[:idx])
	if err != nil || ver <= 0 {
		return 0, "", fmt.Errorf("invalid migration version in %q", filename)
	}
	return ver, base[idx+1:], nil
}

// ApplyMigrations executes forward-only SQL migrations atomically and verifies applied checksums.
func ApplyMigrations(ctx context.Context, db *sql.DB, migrations []Migration) error {
	const createTableSQL = `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version INTEGER PRIMARY KEY,
    name TEXT NOT NULL,
    checksum TEXT NOT NULL,
    applied_at TEXT NOT NULL
);`
	if _, err := db.ExecContext(ctx, createTableSQL); err != nil {
		return fmt.Errorf("init schema_migrations table: %w", err)
	}

	known := make(map[int]Migration, len(migrations))
	for _, m := range migrations {
		known[m.Version] = m
	}

	rows, err := db.QueryContext(ctx, `SELECT version, name, checksum, applied_at FROM schema_migrations ORDER BY version ASC`)
	if err != nil {
		return fmt.Errorf("query applied migrations: %w", err)
	}
	applied := make(map[int]AppliedMigration)
	for rows.Next() {
		var am AppliedMigration
		if scanErr := rows.Scan(&am.Version, &am.Name, &am.Checksum, &am.AppliedAt); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan applied migration: %w", scanErr)
		}
		applied[am.Version] = am
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate applied migrations: %w", err)
	}
	_ = rows.Close()

	for ver, am := range applied {
		expected, exists := known[ver]
		if !exists {
			return fmt.Errorf("%w: database contains unknown version %d (%s)", ErrDatabaseNewerThanBinary, ver, am.Name)
		}
		if am.Checksum != expected.Checksum {
			return fmt.Errorf("%w: version %d (%s) expected %s, got %s", ErrMigrationChecksumMismatch, ver, expected.Name, expected.Checksum, am.Checksum)
		}
	}

	sorted := make([]Migration, len(migrations))
	copy(sorted, migrations)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Version < sorted[j].Version
	})

	for _, m := range sorted {
		if _, done := applied[m.Version]; done {
			continue
		}
		tx, txErr := db.BeginTx(ctx, nil)
		if txErr != nil {
			return fmt.Errorf("begin migration tx %d: %w", m.Version, txErr)
		}
		if _, execErr := tx.ExecContext(ctx, m.SQL); execErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("execute migration %04d_%s: %w", m.Version, m.Name, execErr)
		}
		nowUTC := time.Now().UTC().Format(time.RFC3339Nano)
		if _, recErr := tx.ExecContext(
			ctx,
			`INSERT INTO schema_migrations (version, name, checksum, applied_at) VALUES (?, ?, ?, ?)`,
			m.Version,
			m.Name,
			m.Checksum,
			nowUTC,
		); recErr != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %04d_%s: %w", m.Version, m.Name, recErr)
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return fmt.Errorf("commit migration %04d_%s: %w", m.Version, m.Name, commitErr)
		}
	}
	return nil
}

// AppliedMigrations lists all recorded schema_migrations rows in ascending version order.
func (s *Store) AppliedMigrations(ctx context.Context) ([]AppliedMigration, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT version, name, checksum, applied_at FROM schema_migrations ORDER BY version ASC`)
	if err != nil {
		return nil, fmt.Errorf("list applied migrations: %w", err)
	}
	defer rows.Close()

	var out []AppliedMigration
	for rows.Next() {
		var am AppliedMigration
		if err := rows.Scan(&am.Version, &am.Name, &am.Checksum, &am.AppliedAt); err != nil {
			return nil, err
		}
		out = append(out, am)
	}
	return out, rows.Err()
}
