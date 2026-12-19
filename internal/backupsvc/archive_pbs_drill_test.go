package backupsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestRunBackupLexiconScrubSizeLimitAndSymlinkJail(t *testing.T) {
	ctx := context.Background()

	t.Run("scrubs-lexicon-and-excludes-non-allowlisted", func(t *testing.T) {
		var capturedReq ArchiveSealRequest
		caller := &spyCaller{
			mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
			fn: func(_ context.Context, _, path string, in, out any, _ time.Duration) error {
				if path == "/v1/archive-seal" {
					capturedReq = in.(ArchiveSealRequest)
					*(out.(*ArchiveSealResponse)) = ArchiveSealResponse{
						OK:               true,
						NonceBase64:      base64.StdEncoding.EncodeToString(make([]byte, 12)),
						CiphertextBase64: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef-sealed")),
						CiphertextSHA256: strings.Repeat("c", 64),
						PlaintextBytes:   123,
						CiphertextBytes:  23,
						EntryCount:       len(capturedReq.Entries),
					}
				}
				return nil
			},
		}
		sec := newSpySecrets()
		svc, st, _, _ := newTestFixture(t, caller, sec, false)
		if err := st.PutVaultEntry(ctx, store.VaultRecord{
			Scope: "proj:alpha", SecretKey: "API_TOKEN", Purpose: PurposeProjectSecrets,
			Nonce: make([]byte, 12), Ciphertext: []byte("dummy"),
		}); err != nil {
			t.Fatal(err)
		}
		const vaultSecret = "my-ultra-vault-secret-999"
		_ = sec.Set(ctx, PurposeProjectSecrets, "proj:alpha", "API_TOKEN", []byte(vaultSecret))

		projDir := filepath.Join(svc.dataDir, "projects", "alpha")
		if err := os.MkdirAll(projDir, 0o700); err != nil {
			t.Fatal(err)
		}
		archContent := "Token " + vaultSecret + "\nAuthorization: Bearer abcdef1234567890\npassword=inlineSecretValue!\n"
		if err := os.WriteFile(filepath.Join(projDir, "Architecture.md"), []byte(archContent), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(projDir, "Secrets.enc"), []byte("should-never-be-included"), 0o600); err != nil {
			t.Fatal(err)
		}

		if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
			ID: "core-daily", Name: "Core Daily", Kind: KindCoreArchive,
			Enabled: true, IntervalS: 3600, RetainCount: 3, IncludeLexicon: true,
		}); err != nil {
			t.Fatal(err)
		}

		run, err := svc.RunBackup(ctx, "admin", "core-daily")
		if err != nil {
			t.Fatalf("RunBackup failed: %v", err)
		}
		if run.Status != RunStatusSucceeded || run.CiphertextSHA256 != strings.Repeat("c", 64) {
			t.Fatalf("unexpected run: %+v", run)
		}

		foundArch := false
		for _, e := range capturedReq.Entries {
			if e.Name == "projects/alpha/Secrets.enc" {
				t.Fatal("non-allowlisted Secrets.enc must not be archived")
			}
			if e.Name == "projects/alpha/Architecture.md" {
				foundArch = true
				decoded, _ := base64.StdEncoding.DecodeString(e.ContentBase64)
				text := string(decoded)
				if strings.Contains(text, vaultSecret) || strings.Contains(text, "abcdef1234567890") || strings.Contains(text, "inlineSecretValue") {
					t.Fatalf("lexicon content leaked secrets: %q", text)
				}
				if !strings.Contains(text, RedactedPlaceholder) {
					t.Fatalf("expected redaction placeholder in %q", text)
				}
			}
		}
		if !foundArch {
			t.Fatal("expected projects/alpha/Architecture.md in seal request")
		}
	})

	t.Run("rejects-archive-exceeding-max-raw-bytes", func(t *testing.T) {
		caller := &spyCaller{mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}}
		sec := newSpySecrets()
		st, err := store.OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		aud, err := audit.New(st)
		if err != nil {
			t.Fatal(err)
		}
		ob, err := events.New(st, events.Config{})
		if err != nil {
			t.Fatal(err)
		}
		svc, err := New(Config{
			Store: st, Audit: aud, Outbox: ob, ModuleCaller: caller,
			Secrets: sec, Subkeys: sec, MaxRawArchiveBytes: 256,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
			ID: "core-tiny", Name: "Core Tiny", Kind: KindCoreArchive,
			Enabled: true, IntervalS: 3600, RetainCount: 2, IncludeLexicon: false,
		}); err != nil {
			t.Fatal(err)
		}
		run, err := svc.RunBackup(ctx, "admin", "core-tiny")
		if !errors.Is(err, ErrArchiveTooLarge) || run.Status != RunStatusFailed || run.ErrorClass != "size_limit" {
			t.Fatalf("expected ErrArchiveTooLarge/size_limit, got run=%+v err=%v", run, err)
		}
		var evCount int
		_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, TopicBackupRunFailed).Scan(&evCount)
		if evCount != 1 {
			t.Fatalf("expected 1 backup.run.failed event, got %d", evCount)
		}
	})

	t.Run("rejects-symlink-escape-in-projects-and-backups", func(t *testing.T) {
		caller := &spyCaller{
			mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
			fn: func(_ context.Context, _, path string, in, out any, _ time.Duration) error {
				if path == "/v1/archive-seal" {
					*(out.(*ArchiveSealResponse)) = ArchiveSealResponse{
						OK: true, NonceBase64: base64.StdEncoding.EncodeToString(make([]byte, 12)),
						CiphertextBase64: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")),
						CiphertextSHA256: strings.Repeat("d", 64), PlaintextBytes: 10, CiphertextBytes: 16, EntryCount: 1,
					}
				}
				return nil
			},
		}
		svc, _, _, _ := newTestFixture(t, caller, newSpySecrets(), false)
		outside := filepath.Join(t.TempDir(), "outside.md")
		_ = os.WriteFile(outside, []byte("outside-secret"), 0o600)

		projDir := filepath.Join(svc.dataDir, "projects", "symproj")
		_ = os.MkdirAll(projDir, 0o700)
		if err := os.Symlink(outside, filepath.Join(projDir, "Architecture.md")); err != nil {
			t.Skipf("symlinks unsupported: %v", err)
		}
		if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
			ID: "core-sym", Name: "Core Sym", Kind: KindCoreArchive,
			Enabled: true, IntervalS: 3600, RetainCount: 2, IncludeLexicon: true,
		}); err != nil {
			t.Fatal(err)
		}
		if run, err := svc.RunBackup(ctx, "admin", "core-sym"); !errors.Is(err, ErrPathViolation) || run.ErrorClass != "storage_failed" {
			t.Fatalf("expected ErrPathViolation for symlinked lexicon file, got %+v (%v)", run, err)
		}

		// Symlinked backups dir must fail RunBackup before writing outside.
		outsideDir := t.TempDir()
		_ = os.RemoveAll(filepath.Join(svc.dataDir, "projects"))
		_ = os.Symlink(outsideDir, filepath.Join(svc.dataDir, "backups"))
		if run, err := svc.RunBackup(ctx, "admin", "core-sym"); !errors.Is(err, ErrPathViolation) || run.ErrorClass != "storage_failed" {
			t.Fatalf("expected ErrPathViolation for symlinked backups dir, got %+v (%v)", run, err)
		}
	})
}

func TestRestoreDrillMissingCorruptAndSymlinkArtifact(t *testing.T) {
	ctx := context.Background()
	caller := &spyCaller{mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}}
	svc, st, _, _ := newTestFixture(t, caller, newSpySecrets(), false)

	if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "core-drill", Name: "Core Drill", Kind: KindCoreArchive,
		Enabled: true, IntervalS: 3600, RetainCount: 2, IncludeLexicon: false,
	}); err != nil {
		t.Fatal(err)
	}
	run := store.BackupRunRecord{
		ID: "run-miss", PolicyID: "core-drill", Status: RunStatusSucceeded,
		ArtifactRelPath:  "backups/core-drill/run-miss.synbak",
		CiphertextSHA256: strings.Repeat("e", 64),
		StartedAt:        "2026-12-19T12:00:00Z", CompletedAt: "2026-12-19T12:00:05Z",
	}
	if err := st.InsertBackupRun(ctx, run); err != nil {
		t.Fatal(err)
	}

	dr, err := svc.RunRestoreDrill(ctx, "admin", "run-miss")
	if err != nil || dr.Verified || dr.ErrorClass != "artifact_missing" {
		t.Fatalf("expected artifact_missing drill, got %+v (%v)", dr, err)
	}

	// Corrupt JSON envelope.
	polDir := filepath.Join(svc.dataDir, "backups", "core-drill")
	_ = os.MkdirAll(polDir, 0o700)
	artPath := filepath.Join(polDir, "run-miss.synbak")
	_ = os.WriteFile(artPath, []byte("{not-json"), 0o600)
	dr, err = svc.RunRestoreDrill(ctx, "admin", "run-miss")
	if err != nil || dr.Verified || dr.ErrorClass != "corrupt_archive" {
		t.Fatalf("expected corrupt_archive drill, got %+v (%v)", dr, err)
	}

	// Symlinked .synbak must return ErrPathViolation.
	outside := filepath.Join(t.TempDir(), "evil.synbak")
	rawEnv, _ := json.Marshal(SealedBackupEnvelope{Format: BackupEnvelopeFormat, PolicyID: "core-drill", RunID: "run-miss"})
	_ = os.WriteFile(outside, rawEnv, 0o600)
	_ = os.Remove(artPath)
	if err := os.Symlink(outside, artPath); err != nil {
		t.Skipf("symlinks unsupported: %v", err)
	}
	if _, err := svc.RunRestoreDrill(ctx, "admin", "run-miss"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for symlinked .synbak, got %v", err)
	}
	// Deleting a symlinked artifact during prune must fail closed.
	if _, err := svc.pruneRunIDs(ctx, []string{"run-miss", "pbs-verify-1", "missing-run"}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation pruning symlinked .synbak, got %v", err)
	}
}

func TestBackupPBSErrorsDrillsAndEvaluateWorkflow(t *testing.T) {
	ctx := context.Background()
	sec := newSpySecrets()
	var mode string
	caller := &spyCaller{
		mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
		fn: func(_ context.Context, _, path string, _, out any, _ time.Duration) error {
			switch path {
			case "/v1/archive-seal":
				if mode == "bad-seal" {
					*(out.(*ArchiveSealResponse)) = ArchiveSealResponse{OK: false}
					return nil
				}
				if mode == "seal-err" {
					return errors.New("seal ipc err")
				}
				*(out.(*ArchiveSealResponse)) = ArchiveSealResponse{
					OK: true, NonceBase64: base64.StdEncoding.EncodeToString(make([]byte, 12)),
					CiphertextBase64: base64.StdEncoding.EncodeToString([]byte("0123456789abcdef")),
					CiphertextSHA256: strings.Repeat("f", 64), PlaintextBytes: 100, CiphertextBytes: 16, EntryCount: 2,
				}
			case "/v1/pbs-status":
				if mode == "pbs-err" {
					return errors.New("pbs ipc err")
				}
				if mode == "pbs-bad-ok" {
					*(out.(*PBSStatusResponse)) = PBSStatusResponse{OK: false}
					return nil
				}
				*(out.(*PBSStatusResponse)) = PBSStatusResponse{OK: true, Healthy: true, Datastore: "ds1", SnapshotCount: 1}
			case "/v1/archive-verify":
				if mode == "verify-no-sqlite" {
					*(out.(*ArchiveVerifyResponse)) = ArchiveVerifyResponse{
						OK: true, Verified: true,
						RestoredEntries: []RestoredEntry{{Name: "manifest.json", SQLiteHeaderOK: false}},
					}
					return nil
				}
				if mode == "verify-err" {
					return errors.New("verify ipc err")
				}
				*(out.(*ArchiveVerifyResponse)) = ArchiveVerifyResponse{
					OK: true, Verified: true,
					RestoredEntries: []RestoredEntry{{Name: "core-db.sqlite", SQLiteHeaderOK: true}},
				}
			case "/v1/schedule-due":
				*(out.(*ScheduleDueResponse)) = ScheduleDueResponse{
					OK:        true,
					DueRuns:   []DueRun{{PolicyID: "ev-core", Reason: "initial"}, {PolicyID: "ev-pbs", Reason: "initial"}},
					DueDrills: []DueDrill{{PolicyID: "ev-core", TargetRunID: "ev-run-1", Reason: "initial"}},
				}
			}
			return nil
		},
	}
	svc, st, _, _ := newTestFixture(t, caller, sec, true)

	// RunBackup with wrong policy kind & seal failures.
	_, _ = svc.CreatePolicy(ctx, "admin", PolicyInput{ID: "ev-pbs", Name: "PBS", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1"})
	_, _ = svc.CreatePolicy(ctx, "admin", PolicyInput{ID: "ev-core", Name: "Core", Kind: KindCoreArchive, Enabled: true, IntervalS: 3600, RetainCount: 2})
	if _, err := svc.RunBackup(ctx, "admin", "ev-pbs"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for RunBackup on pbs_monitor, got %v", err)
	}
	if _, err := svc.VerifyPBS(ctx, "admin", "ev-core"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for VerifyPBS on core_archive, got %v", err)
	}
	mode = "bad-seal"
	if run, err := svc.RunBackup(ctx, "admin", "ev-core"); err == nil || run.ErrorClass != "seal_failed" {
		t.Fatalf("expected seal_failed on !OK, got %+v (%v)", run, err)
	}
	mode = "seal-err"
	if run, err := svc.RunBackup(ctx, "admin", "ev-core"); err == nil || run.ErrorClass != "seal_failed" {
		t.Fatalf("expected seal_failed on RPC error, got %+v (%v)", run, err)
	}
	sec.deriveErr = errors.New("derive fail")
	if run, err := svc.RunBackup(ctx, "admin", "ev-core"); !errors.Is(err, ErrSecretsUnavailable) || run.ErrorClass != "seal_failed" {
		t.Fatalf("expected ErrSecretsUnavailable on derive error, got %+v (%v)", run, err)
	}
	sec.deriveErr = nil

	// VerifyPBS missing creds, invalid stored URL, !OK, and RPC error.
	if vr, err := svc.VerifyPBS(ctx, "admin", "ev-pbs"); !errors.Is(err, ErrSecretsUnavailable) || vr.ErrorClass != "secrets_unavailable" {
		t.Fatalf("expected secrets_unavailable, got %+v (%v)", vr, err)
	}
	_, _ = svc.UpdatePolicy(ctx, "admin", "ev-pbs", PolicyInput{
		Name: "PBS", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1",
		PBSBaseURL: "http://127.0.0.1:18007", PBSAuthID: "a@pbs!b", PBSAuthSecret: "sec-1234",
	})
	mode = "pbs-bad-ok"
	if vr, err := svc.VerifyPBS(ctx, "admin", "ev-pbs"); err != nil || vr.ErrorClass != "bad_response" {
		t.Fatalf("expected bad_response, got %+v (%v)", vr, err)
	}
	mode = "pbs-err"
	if _, err := svc.VerifyPBS(ctx, "admin", "ev-pbs"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable, got %v", err)
	}
	badCredRaw, _ := json.Marshal(storedPBSCredentials{BaseURL: "ftp://bad.invalid", SchemeHost: "ftp://bad.invalid", AuthID: "a", AuthSecret: "b"})
	_ = sec.Set(ctx, PurposeBackupPBS, ScopeBackup, pbsSecretKey("ev-pbs"), badCredRaw)
	if vr, err := svc.VerifyPBS(ctx, "admin", "ev-pbs"); err != nil || vr.ErrorClass != "invalid_target" {
		t.Fatalf("expected invalid_target for bad stored URL, got %+v (%v)", vr, err)
	}
	goodCredRaw, _ := json.Marshal(storedPBSCredentials{BaseURL: "http://127.0.0.1:18007", SchemeHost: "http://127.0.0.1:18007", AuthID: "a@pbs!b", AuthSecret: "sec-1234"})
	_ = sec.Set(ctx, PurposeBackupPBS, ScopeBackup, pbsSecretKey("ev-pbs"), goodCredRaw)

	// Restore drill edge cases: running status, pruned, invalid envelope, verify-no-sqlite, verify-err.
	_ = st.InsertBackupRun(ctx, store.BackupRunRecord{ID: "ev-run-run", PolicyID: "ev-core", Status: RunStatusRunning, StartedAt: "2026-12-19T12:00:00Z"})
	if _, err := svc.RunRestoreDrill(ctx, "admin", "ev-run-run"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for running drill, got %v", err)
	}
	_ = st.InsertBackupRun(ctx, store.BackupRunRecord{ID: "ev-run-pruned", PolicyID: "ev-core", Status: RunStatusSucceeded, CiphertextSHA256: strings.Repeat("a", 64), StartedAt: "2026-12-19T12:00:00Z", CompletedAt: "2026-12-19T12:00:01Z", PrunedAt: "2026-12-19T13:00:00Z"})
	if dr, err := svc.RunRestoreDrill(ctx, "admin", "ev-run-pruned"); err != nil || dr.ErrorClass != "artifact_missing" {
		t.Fatalf("expected artifact_missing for pruned run, got %+v (%v)", dr, err)
	}
	_ = st.InsertBackupRun(ctx, store.BackupRunRecord{ID: "ev-run-1", PolicyID: "ev-core", Status: RunStatusSucceeded, CiphertextSHA256: strings.Repeat("f", 64), StartedAt: "2026-12-19T12:00:00Z", CompletedAt: "2026-12-19T12:00:01Z"})
	_, _ = svc.writeJailedEnvelope("ev-core", "ev-run-1", SealedBackupEnvelope{Format: "wrong", PolicyID: "ev-core", RunID: "ev-run-1"})
	if dr, err := svc.RunRestoreDrill(ctx, "admin", "ev-run-1"); err != nil || dr.ErrorClass != "invalid_input" {
		t.Fatalf("expected invalid_input for bad envelope format, got %+v (%v)", dr, err)
	}
	_, _ = svc.writeJailedEnvelope("ev-core", "ev-run-1", SealedBackupEnvelope{Format: BackupEnvelopeFormat, PolicyID: "ev-core", RunID: "ev-run-1", CreatedAt: "2026-12-19T12:00:00Z"})
	mode = "verify-no-sqlite"
	if dr, err := svc.RunRestoreDrill(ctx, "admin", "ev-run-1"); err != nil || dr.ErrorClass != "invalid_sqlite" {
		t.Fatalf("expected invalid_sqlite, got %+v (%v)", dr, err)
	}
	mode = "verify-err"
	if dr, err := svc.RunRestoreDrill(ctx, "admin", "ev-run-1"); err != nil || dr.ErrorClass != "corrupt_archive" {
		t.Fatalf("expected corrupt_archive on verify RPC error, got %+v (%v)", dr, err)
	}

	// EvaluateAndRunDue executes due core backup, due PBS verify, and due restore drill.
	mode = ""
	sum, err := svc.EvaluateAndRunDue(ctx)
	if err != nil || sum.RunsExecuted != 1 || sum.VerifiesExecuted != 1 || sum.DrillsExecuted != 1 {
		t.Fatalf("unexpected EvaluateAndRunDue summary: %+v (%v)", sum, err)
	}

	// removePolicyBackupDir removes policy folder inside jail.
	if err := svc.DeletePolicy(ctx, "admin", "ev-core"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(svc.dataDir, "backups", "ev-core")); !os.IsNotExist(err) {
		t.Fatalf("expected policy backup dir removed, err=%v", err)
	}
	// Verify oversized file check in readJailedRegularFile.
	bigPath := filepath.Join(t.TempDir(), "big.bin")
	_ = os.WriteFile(bigPath, make([]byte, 64), 0o600)
	if _, _, err := readJailedRegularFile(bigPath, 16); !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("expected ErrArchiveTooLarge, got %v", err)
	}
}
