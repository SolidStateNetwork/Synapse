package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const (
	// DataDirEnvVar matches the v2.5.1 runtime data directory configuration variable.
	DataDirEnvVar = "SYNAPSE_DATA_DIR"
	// DefaultDataDir is the standard Linux persistent state root for Synapse.
	DefaultDataDir = "/var/lib/synapse"
	// DefaultDBFilename is the SQLite state database filename inside SYNAPSE_DATA_DIR.
	DefaultDBFilename = "synapse.db"
)

var (
	// ErrNotFound is returned when a requested entity does not exist.
	ErrNotFound = errors.New("store: record not found")
	// ErrConflict is returned when a unique constraint is violated.
	ErrConflict = errors.New("store: conflicting record already exists")
)

// Store manages the pure-Go SQLite single-writer and concurrent-reader pools (ADR-020).
type Store struct {
	dataDir        string
	dbPath         string
	writer         *sql.DB
	reader         *sql.DB
	upsertNodeStmt *sql.Stmt
}

// ResolveDataDir resolves SYNAPSE_DATA_DIR (defaulting to /var/lib/synapse) and ensures 0700 permissions.
func ResolveDataDir() (string, error) {
	dir := strings.TrimSpace(os.Getenv(DataDirEnvVar))
	if dir == "" {
		dir = DefaultDataDir
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("ensure data dir %s: %w", dir, err)
	}
	_ = os.Chmod(dir, 0o700)
	return dir, nil
}

// OpenFromEnv opens and migrates <SYNAPSE_DATA_DIR>/synapse.db.
func OpenFromEnv(ctx context.Context) (*Store, error) {
	dataDir, err := ResolveDataDir()
	if err != nil {
		return nil, err
	}
	return OpenDataDir(ctx, dataDir)
}

// OpenDataDir opens and migrates <dataDir>/synapse.db using a single-writer WAL pool.
func OpenDataDir(ctx context.Context, dataDir string) (*Store, error) {
	cleanDir := strings.TrimSpace(dataDir)
	if cleanDir == "" {
		return nil, errors.New("store: dataDir must not be empty")
	}
	if err := os.MkdirAll(cleanDir, 0o700); err != nil {
		return nil, fmt.Errorf("create dataDir %s: %w", cleanDir, err)
	}
	_ = os.Chmod(cleanDir, 0o700)
	dbPath := filepath.Join(cleanDir, DefaultDBFilename)
	s, err := Open(ctx, dbPath)
	if err != nil {
		return nil, err
	}
	s.dataDir = cleanDir
	return s, nil
}

// Open opens a pure-Go SQLite database at dbPath (or ":memory:"), enforces WAL/busy_timeout/foreign_keys,
// runs a startup quick_check, and applies all embedded forward-only schema migrations.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	cleanPath := strings.TrimSpace(dbPath)
	if cleanPath == "" {
		return nil, errors.New("store: dbPath must not be empty")
	}

	isMemory := cleanPath == ":memory:"
	var writerDSN, readerDSN string
	if isMemory {
		writerDSN = "file::memory:?mode=memory&cache=shared&_busy_timeout=15000&_txlock=immediate&_pragma=busy_timeout(15000)&_pragma=foreign_keys(ON)"
		readerDSN = "file::memory:?mode=memory&cache=shared&_busy_timeout=15000&_pragma=busy_timeout(15000)&_pragma=foreign_keys(ON)"
	} else {
		if err := os.MkdirAll(filepath.Dir(cleanPath), 0o700); err != nil {
			return nil, fmt.Errorf("create db parent dir: %w", err)
		}
		f, err := os.OpenFile(cleanPath, os.O_RDWR|os.O_CREATE, 0o600)
		if err != nil {
			return nil, fmt.Errorf("touch sqlite file %s: %w", cleanPath, err)
		}
		_ = f.Close()
		_ = os.Chmod(cleanPath, 0o600)
		writerDSN = buildFileSQLiteDSN(cleanPath, true)
		readerDSN = buildFileSQLiteDSN(cleanPath, false)
	}

	writer, err := sql.Open("sqlite", writerDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite writer: %w", err)
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)

	var reader *sql.DB
	if isMemory {
		reader = writer
	} else {
		reader, err = sql.Open("sqlite", readerDSN)
		if err != nil {
			_ = writer.Close()
			return nil, fmt.Errorf("open sqlite reader: %w", err)
		}
		reader.SetMaxOpenConns(4)
		reader.SetMaxIdleConns(4)
	}

	s := &Store{
		dataDir: filepath.Dir(cleanPath),
		dbPath:  cleanPath,
		writer:  writer,
		reader:  reader,
	}

	if err := s.verifyStartupIntegrity(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}

	migs, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
	if err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := ApplyMigrations(ctx, s.writer, migs); err != nil {
		_ = s.Close()
		return nil, err
	}
	stmt, err := s.writer.PrepareContext(ctx, upsertNodeSQL)
	if err != nil {
		_ = s.Close()
		return nil, fmt.Errorf("prepare upsert node stmt: %w", err)
	}
	s.upsertNodeStmt = stmt

	return s, nil
}

func buildFileSQLiteDSN(dbPath string, immediateTxLock bool) string {
	slashPath := filepath.ToSlash(dbPath)
	q := url.Values{}
	q.Set("_busy_timeout", "15000")
	if immediateTxLock {
		q.Set("_txlock", "immediate")
	}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "busy_timeout(15000)")
	q.Add("_pragma", "foreign_keys(ON)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "cache_size(-32000)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "wal_autocheckpoint(4000)")
	return "file:" + slashPath + "?" + q.Encode()
}

func (s *Store) verifyStartupIntegrity(ctx context.Context) error {
	var checkResult string
	if err := s.writer.QueryRowContext(ctx, `PRAGMA quick_check(1)`).Scan(&checkResult); err != nil {
		return fmt.Errorf("sqlite startup quick_check: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(checkResult), "ok") {
		return fmt.Errorf("sqlite startup quick_check failed: %s", checkResult)
	}
	return nil
}

// JournalMode reports the active SQLite journal_mode (e.g. "wal").
func (s *Store) JournalMode(ctx context.Context) (string, error) {
	var mode string
	if err := s.writer.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&mode); err != nil {
		return "", err
	}
	return strings.ToLower(strings.TrimSpace(mode)), nil
}

// WriterDB returns the serialized single-writer *sql.DB handle.
func (s *Store) WriterDB() *sql.DB { return s.writer }

// ReaderDB returns the concurrent reader *sql.DB handle.
func (s *Store) ReaderDB() *sql.DB { return s.reader }

// DataDir returns the store's resolved data directory.
func (s *Store) DataDir() string { return s.dataDir }

// DBPath returns the SQLite database path.
func (s *Store) DBPath() string { return s.dbPath }

// Close closes prepared statements and both reader and writer database pools cleanly.
func (s *Store) Close() error {
	var firstErr error
	if s.upsertNodeStmt != nil {
		if err := s.upsertNodeStmt.Close(); err != nil {
			firstErr = err
		}
	}
	if s.reader != nil && s.reader != s.writer {
		if err := s.reader.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if s.writer != nil {
		if err := s.writer.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
