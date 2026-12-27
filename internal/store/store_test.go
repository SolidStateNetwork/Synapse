package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func TestOpenFromEnvWALAndForwardOnlyMigrations(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	t.Setenv(DataDirEnvVar, tmpDir)

	resolvedDir, err := ResolveDataDir()
	if err != nil || resolvedDir != tmpDir {
		t.Fatalf("ResolveDataDir() = %q, %v; want %q", resolvedDir, err, tmpDir)
	}

	st, err := OpenFromEnv(ctx)
	if err != nil {
		t.Fatalf("OpenFromEnv failed: %v", err)
	}
	if st.DataDir() != tmpDir || st.DBPath() != filepath.Join(tmpDir, DefaultDBFilename) {
		t.Fatalf("unexpected DataDir=%q DBPath=%q", st.DataDir(), st.DBPath())
	}
	if st.WriterDB() == nil || st.ReaderDB() == nil {
		t.Fatal("expected non-nil WriterDB and ReaderDB")
	}

	mode, err := st.JournalMode(ctx)
	if err != nil || mode != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q (%v)", mode, err)
	}

	applied, err := st.AppliedMigrations(ctx)
	if err != nil || len(applied) != LatestSchemaVersion || applied[0].Version != 1 || applied[1].Version != 2 || applied[2].Version != 3 || applied[3].Version != 4 || applied[4].Version != 5 || applied[5].Version != 6 || applied[6].Version != 7 || applied[7].Version != 8 || applied[8].Version != 9 || applied[9].Version != 10 || applied[10].Version != 11 || applied[11].Version != 12 || applied[12].Version != 13 || applied[13].Version != 14 || applied[14].Version != 15 || applied[15].Version != 16 || applied[16].Version != 17 || applied[17].Version != 18 || applied[18].Version != 19 || applied[19].Version != 20 {
		t.Fatalf("expected 20 applied migrations (v1 through v20), got %+v (%v)", applied, err)
	}

	// Re-opening existing DB is idempotent
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	st2, err := OpenDataDir(ctx, tmpDir)
	if err != nil {
		t.Fatalf("re-open store: %v", err)
	}
	defer st2.Close()

	// Apply a forward migration step (nextVer), then test checksum mismatch and newer-DB rejection
	baseMigs, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	nextVer := baseMigs[len(baseMigs)-1].Version + 1
	extraMig := Migration{
		Version:  nextVer,
		Name:     "test_forward_column",
		SQL:      `CREATE TABLE test_p2a_extra (id TEXT PRIMARY KEY);`,
		Checksum: ComputeMigrationChecksum(`CREATE TABLE test_p2a_extra (id TEXT PRIMARY KEY);`),
	}
	allMigs := append(append([]Migration{}, baseMigs...), extraMig)
	if err := ApplyMigrations(ctx, st2.WriterDB(), allMigs); err != nil {
		t.Fatalf("apply forward migration: %v", err)
	}
	// Idempotent re-run
	if err := ApplyMigrations(ctx, st2.WriterDB(), allMigs); err != nil {
		t.Fatalf("re-apply forward migration: %v", err)
	}

	// Binary missing extraMig must reject newer DB
	if err := ApplyMigrations(ctx, st2.WriterDB(), baseMigs); !errors.Is(err, ErrDatabaseNewerThanBinary) {
		t.Fatalf("expected ErrDatabaseNewerThanBinary, got %v", err)
	}

	// Tampered checksum on extraMig must fail closed
	tamperedMigs := append(append([]Migration{}, baseMigs...), Migration{
		Version:  nextVer,
		Name:     "test_forward_column",
		SQL:      `CREATE TABLE test_p2a_extra (id TEXT PRIMARY KEY, altered INT);`,
		Checksum: ComputeMigrationChecksum(`CREATE TABLE test_p2a_extra (id TEXT PRIMARY KEY, altered INT);`),
	})
	if err := ApplyMigrations(ctx, st2.WriterDB(), tamperedMigs); !errors.Is(err, ErrMigrationChecksumMismatch) {
		t.Fatalf("expected ErrMigrationChecksumMismatch, got %v", err)
	}

	// Invalid SQL in nextVer+1 rolls back cleanly without recording it
	badMigs := append(allMigs, Migration{
		Version:  nextVer + 1,
		Name:     "broken_sql",
		SQL:      `THIS IS NOT VALID SQL;`,
		Checksum: ComputeMigrationChecksum(`THIS IS NOT VALID SQL;`),
	})
	if err := ApplyMigrations(ctx, st2.WriterDB(), badMigs); err == nil {
		t.Fatal("expected SQL syntax error in broken migration")
	}
	appliedAfterFail, err := st2.AppliedMigrations(ctx)
	if err != nil || len(appliedAfterFail) != len(allMigs) {
		t.Fatalf("expected failed migration to roll back cleanly, got %d applied", len(appliedAfterFail))
	}
}

func TestMigrationParserEdgeCasesAndOpenValidation(t *testing.T) {
	ctx := context.Background()
	if _, err := Open(ctx, ""); err == nil {
		t.Fatal("expected error for empty dbPath")
	}
	if _, err := OpenDataDir(ctx, "   "); err == nil {
		t.Fatal("expected error for empty dataDir")
	}

	badNameFS := fstest.MapFS{
		"migs/invalid.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	if _, err := LoadMigrationsFromFS(badNameFS, "migs"); err == nil {
		t.Fatal("expected error for invalid migration filename")
	}

	badVerFS := fstest.MapFS{
		"migs/0000_zero.sql": &fstest.MapFile{Data: []byte("SELECT 1;")},
	}
	if _, err := LoadMigrationsFromFS(badVerFS, "migs"); err == nil {
		t.Fatal("expected error for zero migration version")
	}

	dupVerFS := fstest.MapFS{
		"migs/0001_first.sql":  &fstest.MapFile{Data: []byte("SELECT 1;")},
		"migs/0001_second.sql": &fstest.MapFile{Data: []byte("SELECT 2;")},
	}
	if _, err := LoadMigrationsFromFS(dupVerFS, "migs"); err == nil {
		t.Fatal("expected error for duplicate migration version")
	}

	if _, err := LoadMigrationsFromFS(dupVerFS, "missing-dir"); err == nil {
		t.Fatal("expected error for missing migrations dir")
	}

	// Corrupted non-SQLite file fails startup integrity / migration check
	corruptPath := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corruptPath, []byte("not-an-sqlite-database-header-payload-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(ctx, corruptPath); err == nil {
		t.Fatal("expected error opening corrupted sqlite database file")
	}
}

func TestCRUDUsersSessionsNodesSettingsVaultAndConcurrency(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("open :memory: store: %v", err)
	}
	defer st.Close()

	// 1. Users CRUD
	if count, err := st.CountUsers(ctx); err != nil || count != 0 {
		t.Fatalf("expected 0 initial users, got %d (%v)", count, err)
	}
	u := User{
		ID:                "usr-admin-1",
		Username:          "admin",
		PasswordHash:      "$argon2id$v=19$m=65536,t=3,p=4$salt$hash",
		Role:              "admin",
		TOTPEnabled:       false,
		RecoveryCodeHashs: []string{"rc-1", "rc-2"},
	}
	if err := st.CreateUser(ctx, u); err != nil {
		t.Fatalf("CreateUser failed: %v", err)
	}
	if err := st.CreateUser(ctx, u); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate user, got %v", err)
	}

	gotUser, err := st.GetUserByUsername(ctx, "admin")
	if err != nil || gotUser.ID != u.ID || len(gotUser.RecoveryCodeHashs) != 2 {
		t.Fatalf("GetUserByUsername mismatch: %+v (%v)", gotUser, err)
	}
	if _, err := st.GetUserByUsername(ctx, "nonexistent"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := st.UpdateUserPassword(ctx, u.ID, "new-hash"); err != nil {
		t.Fatalf("UpdateUserPassword: %v", err)
	}
	if err := st.UpdateUserPassword(ctx, "missing-id", "new-hash"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on missing user password update, got %v", err)
	}

	if err := st.UpdateUserTOTP(ctx, u.ID, true, 987654, []string{"rc-after"}); err != nil {
		t.Fatalf("UpdateUserTOTP: %v", err)
	}
	gotByID, err := st.GetUserByID(ctx, u.ID)
	if err != nil || !gotByID.TOTPEnabled || gotByID.TOTPLastStep != 987654 || gotByID.PasswordHash != "new-hash" {
		t.Fatalf("GetUserByID mismatch after updates: %+v (%v)", gotByID, err)
	}
	users, err := st.ListUsers(ctx)
	if err != nil || len(users) != 1 {
		t.Fatalf("ListUsers: %+v (%v)", users, err)
	}

	// 2. Sessions CRUD + Pruning
	now := time.Now().UTC()
	activeSess := Session{
		ID:            "sess-1",
		TokenHash:     "tokhash-1",
		CSRFTokenHash: "csrfhash-1",
		UserID:        u.ID,
		Role:          "admin",
		IPAddress:     "127.0.0.1",
		UserAgent:     "GoTest/1.0",
		CreatedAt:     now,
		LastActiveAt:  now,
		ExpiresAt:     now.Add(12 * time.Hour),
	}
	expiredSess := Session{
		ID:            "sess-exp",
		TokenHash:     "tokhash-exp",
		CSRFTokenHash: "csrfhash-exp",
		UserID:        u.ID,
		Role:          "admin",
		CreatedAt:     now.Add(-13 * time.Hour),
		LastActiveAt:  now.Add(-13 * time.Hour),
		ExpiresAt:     now.Add(-1 * time.Hour),
	}
	if err := st.CreateSession(ctx, activeSess); err != nil {
		t.Fatalf("CreateSession active: %v", err)
	}
	if err := st.CreateSession(ctx, activeSess); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate session, got %v", err)
	}
	if err := st.CreateSession(ctx, expiredSess); err != nil {
		t.Fatalf("CreateSession expired: %v", err)
	}

	pruned, err := st.PruneExpiredSessions(ctx, now)
	if err != nil || pruned != 1 {
		t.Fatalf("expected 1 pruned session, got %d (%v)", pruned, err)
	}
	if _, err := st.GetSessionByTokenHash(ctx, "tokhash-exp"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected pruned session ErrNotFound, got %v", err)
	}

	later := now.Add(5 * time.Minute)
	if err := st.TouchSession(ctx, "tokhash-1", later); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	if err := st.TouchSession(ctx, "missing", later); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on missing TouchSession, got %v", err)
	}
	loadedSess, err := st.GetSessionByTokenHash(ctx, "tokhash-1")
	if err != nil || !loadedSess.LastActiveAt.Equal(later) {
		t.Fatalf("GetSessionByTokenHash mismatch: %+v (%v)", loadedSess, err)
	}
	if err := st.DeleteSessionByTokenHash(ctx, "tokhash-1"); err != nil {
		t.Fatalf("DeleteSessionByTokenHash: %v", err)
	}
	_ = st.CreateSession(ctx, activeSess)
	if err := st.DeleteSessionsByUserID(ctx, u.ID); err != nil {
		t.Fatalf("DeleteSessionsByUserID: %v", err)
	}

	// 3. Nodes CRUD
	if err := st.UpsertNode(ctx, NodeRecord{}); err == nil {
		t.Fatal("expected error for empty node_id")
	}
	if err := st.UpsertNode(ctx, NodeRecord{
		NodeID:     "node-1",
		Tier:       "TIER_2_WORKSPACE_JAIL",
		Hostname:   "host-1",
		OSArch:     "linux/amd64",
		RemoteAddr: "127.0.0.1:40000",
		Online:     true,
	}); err != nil {
		t.Fatalf("UpsertNode insert: %v", err)
	}
	if err := st.UpsertNode(ctx, NodeRecord{
		NodeID:   "node-1",
		Tier:     "TIER_1_UNLEASHED",
		Hostname: "host-1-updated",
		Online:   false,
	}); err != nil {
		t.Fatalf("UpsertNode update: %v", err)
	}
	gotNode, err := st.GetNode(ctx, "node-1")
	if err != nil || gotNode.Hostname != "host-1-updated" || gotNode.Online {
		t.Fatalf("GetNode mismatch: %+v (%v)", gotNode, err)
	}
	nodes, err := st.ListNodes(ctx)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("ListNodes: %+v (%v)", nodes, err)
	}
	if err := st.DeleteNode(ctx, "node-1"); err != nil {
		t.Fatalf("DeleteNode: %v", err)
	}
	if _, err := st.GetNode(ctx, "node-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteNode, got %v", err)
	}

	// 4. Settings & VaultEntries CRUD + Concurrent WAL access on disk
	if err := st.SetSetting(ctx, "", "{}"); err == nil {
		t.Fatal("expected error for empty setting key")
	}
	if err := st.SetSetting(ctx, "ui.theme", `{"mode":"dark"}`); err != nil {
		t.Fatalf("SetSetting: %v", err)
	}
	if err := st.SetSetting(ctx, "ui.theme", `{"mode":"contrast"}`); err != nil {
		t.Fatalf("SetSetting update: %v", err)
	}
	gotSet, err := st.GetSetting(ctx, "ui.theme")
	if err != nil || gotSet.ValueJSON != `{"mode":"contrast"}` {
		t.Fatalf("GetSetting: %+v (%v)", gotSet, err)
	}
	allSets, err := st.ListSettings(ctx)
	if err != nil || len(allSets) != 1 {
		t.Fatalf("ListSettings: %+v (%v)", allSets, err)
	}
	if err := st.DeleteSetting(ctx, "ui.theme"); err != nil {
		t.Fatalf("DeleteSetting: %v", err)
	}
	if _, err := st.GetSetting(ctx, "ui.theme"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteSetting, got %v", err)
	}

	if err := st.PutVaultEntry(ctx, VaultRecord{
		Scope:      "project:demo",
		SecretKey:  "API_KEY",
		Purpose:    "project-secrets",
		Nonce:      []byte("123456789012"),
		Ciphertext: []byte("cipher-v1"),
	}); err != nil {
		t.Fatalf("PutVaultEntry: %v", err)
	}
	if err := st.PutVaultEntry(ctx, VaultRecord{
		Scope:      "project:demo",
		SecretKey:  "API_KEY",
		Purpose:    "project-secrets",
		Nonce:      []byte("123456789012"),
		Ciphertext: []byte("cipher-v2"),
	}); err != nil {
		t.Fatalf("PutVaultEntry update: %v", err)
	}
	vRec, err := st.GetVaultEntry(ctx, "project:demo", "API_KEY")
	if err != nil || string(vRec.Ciphertext) != "cipher-v2" {
		t.Fatalf("GetVaultEntry: %+v (%v)", vRec, err)
	}
	vKeys, err := st.ListVaultEntryKeys(ctx, "project:demo")
	if err != nil || len(vKeys) != 1 || vKeys[0] != "API_KEY" {
		t.Fatalf("ListVaultEntryKeys: %+v (%v)", vKeys, err)
	}
	if err := st.DeleteVaultEntry(ctx, "project:demo", "API_KEY"); err != nil {
		t.Fatalf("DeleteVaultEntry: %v", err)
	}
	if _, err := st.GetVaultEntry(ctx, "project:demo", "API_KEY"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after DeleteVaultEntry, got %v", err)
	}

	// Concurrent writer + reader stress check on file-backed WAL database
	diskStore, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer diskStore.Close()

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			key := fmt.Sprintf("cfg.%02d", idx)
			if err := diskStore.SetSetting(ctx, key, `{"ok":true}`); err != nil {
				t.Errorf("concurrent SetSetting %s: %v", key, err)
			}
			if _, err := diskStore.ListSettings(ctx); err != nil {
				t.Errorf("concurrent ListSettings: %v", err)
			}
		}(i)
	}
	wg.Wait()
}

func TestNotFoundAndClosedDBErrorBranches(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := st.GetUserByID(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for GetUserByID, got %v", err)
	}
	if err := st.UpdateUserTOTP(ctx, "missing", false, 0, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for UpdateUserTOTP, got %v", err)
	}
	if err := st.DeleteNode(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for DeleteNode, got %v", err)
	}
	if err := st.DeleteSetting(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for DeleteSetting, got %v", err)
	}
	if err := st.DeleteVaultEntry(ctx, "s", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for DeleteVaultEntry, got %v", err)
	}

	// Default ResolveDataDir when SYNAPSE_DATA_DIR is blocked by a regular file
	blockerFile := filepath.Join(t.TempDir(), "file-not-dir")
	if err := os.WriteFile(blockerFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(DataDirEnvVar, filepath.Join(blockerFile, "sub"))
	if _, err := OpenFromEnv(ctx); err == nil {
		t.Fatal("expected error when SYNAPSE_DATA_DIR points under regular file")
	}
	if _, err := OpenDataDir(ctx, filepath.Join(blockerFile, "sub")); err == nil {
		t.Fatal("expected error when OpenDataDir points under regular file")
	}
	if _, err := Open(ctx, filepath.Join(blockerFile, "sub", "synapse.db")); err == nil {
		t.Fatal("expected error when Open points under regular file")
	}
	if _, err := Open(ctx, t.TempDir()); err == nil {
		t.Fatal("expected error when Open points to a directory instead of a file")
	}

	// Closed database error branches
	_ = st.Close()
	if _, err := st.CountUsers(ctx); err == nil {
		t.Fatal("expected error on closed CountUsers")
	}
	if _, err := st.ListUsers(ctx); err == nil {
		t.Fatal("expected error on closed ListUsers")
	}
	if _, err := st.GetUserByUsername(ctx, "a"); err == nil {
		t.Fatal("expected error on closed GetUserByUsername")
	}
	if err := st.CreateUser(ctx, User{ID: "1", Username: "a", PasswordHash: "h", Role: "admin"}); err == nil {
		t.Fatal("expected error on closed CreateUser")
	}
	if _, err := st.GetSessionByTokenHash(ctx, "h"); err == nil {
		t.Fatal("expected error on closed GetSessionByTokenHash")
	}
	if err := st.CreateSession(ctx, Session{ID: "1", TokenHash: "h", CSRFTokenHash: "c", UserID: "1", Role: "admin"}); err == nil {
		t.Fatal("expected error on closed CreateSession")
	}
	if _, err := st.PruneExpiredSessions(ctx, time.Now()); err == nil {
		t.Fatal("expected error on closed PruneExpiredSessions")
	}
	if err := st.UpsertNode(ctx, NodeRecord{NodeID: "n1", Tier: "TIER_1_UNLEASHED"}); err == nil {
		t.Fatal("expected error on closed UpsertNode")
	}
	if _, err := st.GetNode(ctx, "n1"); err == nil {
		t.Fatal("expected error on closed GetNode")
	}
	if _, err := st.ListNodes(ctx); err == nil {
		t.Fatal("expected error on closed ListNodes")
	}
	if _, err := st.GetSetting(ctx, "k"); err == nil {
		t.Fatal("expected error on closed GetSetting")
	}
	if _, err := st.ListSettings(ctx); err == nil {
		t.Fatal("expected error on closed ListSettings")
	}
	if _, err := st.GetVaultEntry(ctx, "s", "k"); err == nil {
		t.Fatal("expected error on closed GetVaultEntry")
	}
	if _, err := st.ListVaultEntryKeys(ctx, "s"); err == nil {
		t.Fatal("expected error on closed ListVaultEntryKeys")
	}
	if _, err := st.AppliedMigrations(ctx); err == nil {
		t.Fatal("expected error on closed AppliedMigrations")
	}
	if _, err := st.JournalMode(ctx); err == nil {
		t.Fatal("expected error on closed JournalMode")
	}
	if err := ApplyMigrations(ctx, st.WriterDB(), nil); err == nil {
		t.Fatal("expected error on closed ApplyMigrations")
	}
}
