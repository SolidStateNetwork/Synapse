package backupsvc_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
	"github.com/SolidStateNetwork/Synapse/modules/backup"
)

type httpModuleCaller struct {
	modName string
	baseURL string
	token   string
	client  *http.Client
}

func (h *httpModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: name, Status: "healthy", CircuitState: "closed"}, nil
}

func (h *httpModuleCaller) CallJSONWithTimeout(ctx context.Context, name, method, path string, in, out any, budget time.Duration) error {
	if name != h.modName {
		return fmt.Errorf("unexpected module %q", name)
	}
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(callCtx, method, h.baseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(modulecontract.ModuleTokenHeader, h.token)
	resp, err := h.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func TestIntegrationBackupDrillTamperPBSPruneAndZeroSecretLeaks(t *testing.T) {
	ctx := context.Background()
	const (
		pbsAuthID     = "synapse@pbs!backupmon"
		pbsAuthSecret = "pbs-integration-secret-token-2026"
		projSecret    = "proj-db-integration-secret-2026"
		modToken      = "mod-backup-token-integration-12345"
	)

	var pbsHealthy atomic.Bool
	pbsHealthy.Store(true)
	var now atomic.Int64
	baseTime := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	now.Store(baseTime.Unix())
	clock := func() time.Time { return time.Unix(now.Load(), 0).UTC() }

	fakePBS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "PBSAPIToken="+pbsAuthID+":"+pbsAuthSecret {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/snapshots") {
			ts := baseTime.Add(-1 * time.Hour).Unix()
			state := "ok"
			if !pbsHealthy.Load() {
				state = "failed"
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"backup-time":%d,"verification":{"state":%q}}]}`, ts, state)
			return
		}
		if strings.Contains(r.URL.Path, "/tasks") {
			st := "OK"
			if !pbsHealthy.Load() {
				st = "verification failed"
			}
			_, _ = fmt.Fprintf(w, `{"data":[{"status":%q}]}`, st)
			return
		}
		http.NotFound(w, r)
	}))
	defer fakePBS.Close()

	eng, err := backup.New(backup.Config{
		Version:     backup.ModuleVersion,
		ModuleToken: modToken,
		Clock:       clock,
		HTTPClient:  fakePBS.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	modSrv := httptest.NewServer(eng.Handler())
	defer modSrv.Close()

	dataDir := t.TempDir()
	st, err := store.OpenDataDir(ctx, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	v, err := vault.New("integration-backup-master-secret-key-2026!", st)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Set(ctx, vault.PurposeProjectSecrets, "project:alpha", "DB_PASS", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}
	projDir := filepath.Join(dataDir, "projects", "alpha")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "Architecture.md"), []byte("Secret "+projSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	aud, err := audit.New(st)
	if err != nil {
		t.Fatal(err)
	}
	ob, err := events.New(st, events.Config{Now: clock})
	if err != nil {
		t.Fatal(err)
	}

	svc, err := backupsvc.New(backupsvc.Config{
		Store:                st,
		Audit:                aud,
		Outbox:               ob,
		ModuleCaller:         &httpModuleCaller{modName: backupsvc.ModuleName, baseURL: modSrv.URL, token: modToken, client: modSrv.Client()},
		Secrets:              v,
		Subkeys:              v,
		Clock:                clock,
		AllowInsecurePBSHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create core_archive and pbs_monitor policies.
	corePol, err := svc.CreatePolicy(ctx, "user:admin", backupsvc.PolicyInput{
		ID: "core-main", Name: "Core Main", Kind: backupsvc.KindCoreArchive,
		Enabled: true, IntervalS: 3600, DrillIntervalS: 3600, RetainCount: 2, IncludeLexicon: true,
	})
	if err != nil || corePol.ID != "core-main" {
		t.Fatalf("CreatePolicy core-main failed: %+v (%v)", corePol, err)
	}
	pbsPol, err := svc.CreatePolicy(ctx, "user:admin", backupsvc.PolicyInput{
		ID: "pbs-main", Name: "PBS Main", Kind: backupsvc.KindPBSMonitor,
		Enabled: true, IntervalS: 3600, RetainCount: 5, PBSDatastore: "prod-ds",
		PBSBaseURL: fakePBS.URL, PBSAuthID: pbsAuthID, PBSAuthSecret: pbsAuthSecret,
		PBSStaleHours: 24, PBSTimeoutMS: 5000,
	})
	if err != nil || !pbsPol.PBSConfigured {
		t.Fatalf("CreatePolicy pbs-main failed: %+v (%v)", pbsPol, err)
	}

	// 1. RunBackup -> .synbak (0600 inside 0700 dir) -> RunRestoreDrill (verified + sqlite_header_ok).
	run1, err := svc.RunBackup(ctx, "user:admin", "core-main")
	if err != nil || run1.Status != backupsvc.RunStatusSucceeded {
		t.Fatalf("RunBackup 1 failed: %+v (%v)", run1, err)
	}
	art1Path := filepath.Join(dataDir, filepath.FromSlash(run1.ArtifactRelPath))
	if info, statErr := os.Lstat(art1Path); statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 .synbak artifact at %s, info=%v err=%v", art1Path, info, statErr)
	}
	if dInfo, statErr := os.Lstat(filepath.Dir(art1Path)); statErr != nil || dInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 policy backup dir, info=%v err=%v", dInfo, statErr)
	}

	drillOK, err := svc.RunRestoreDrill(ctx, "user:admin", run1.ID)
	if err != nil || !drillOK.Verified || !drillOK.SQLiteHeaderOK || drillOK.ErrorClass != "" {
		t.Fatalf("expected verified restore drill, got %+v (%v)", drillOK, err)
	}
	polAfterDrill, _ := svc.GetPolicy(ctx, "core-main")
	runAfterDrill, _ := svc.GetRun(ctx, run1.ID)
	if polAfterDrill.LastDrillAt == "" || runAfterDrill.LastDrillAt == "" {
		t.Fatalf("expected last_drill_at updated on policy (%q) and run (%q)", polAfterDrill.LastDrillAt, runAfterDrill.LastDrillAt)
	}

	// 2. Tamper ciphertext on disk -> checksum_mismatch.
	artBytes, err := os.ReadFile(art1Path)
	if err != nil {
		t.Fatal(err)
	}
	var env backupsvc.SealedBackupEnvelope
	if err := json.Unmarshal(artBytes, &env); err != nil {
		t.Fatal(err)
	}
	ctBytes, _ := base64.StdEncoding.DecodeString(env.CiphertextBase64)
	ctBytes[0] ^= 0xFF
	tamperedEnv := env
	tamperedEnv.CiphertextBase64 = base64.StdEncoding.EncodeToString(ctBytes)
	tamperedBytes, _ := json.Marshal(tamperedEnv)
	if err := os.WriteFile(art1Path, tamperedBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	drillMismatch, err := svc.RunRestoreDrill(ctx, "user:admin", run1.ID)
	if err != nil || drillMismatch.Verified || drillMismatch.ErrorClass != "checksum_mismatch" {
		t.Fatalf("expected checksum_mismatch, got %+v (%v)", drillMismatch, err)
	}

	// 3. Update SQLite hash to match tampered ciphertext -> decrypt_failed.
	newSum := sha256.Sum256(ctBytes)
	newHex := hex.EncodeToString(newSum[:])
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE backup_runs SET ciphertext_sha256=? WHERE id=?`, newHex, run1.ID); err != nil {
		t.Fatal(err)
	}
	drillDecrypt, err := svc.RunRestoreDrill(ctx, "user:admin", run1.ID)
	if err != nil || drillDecrypt.Verified || drillDecrypt.ErrorClass != "decrypt_failed" {
		t.Fatalf("expected decrypt_failed, got %+v (%v)", drillDecrypt, err)
	}

	// Restore original artifact + digest for pruning assertions below.
	if err := os.WriteFile(art1Path, artBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.WriterDB().ExecContext(ctx, `UPDATE backup_runs SET ciphertext_sha256=? WHERE id=?`, run1.CiphertextSHA256, run1.ID); err != nil {
		t.Fatal(err)
	}

	// 4. VerifyPBS healthy (no verify.failed event) and unhealthy (emits backup.verify.failed).
	vrOK, err := svc.VerifyPBS(ctx, "user:admin", "pbs-main")
	if err != nil || !vrOK.Healthy || vrOK.SnapshotCount != 1 {
		t.Fatalf("expected healthy PBS verify, got %+v (%v)", vrOK, err)
	}
	var failEvents int
	_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, backupsvc.TopicBackupVerifyFailed).Scan(&failEvents)
	if failEvents != 0 {
		t.Fatalf("expected 0 backup.verify.failed events on healthy PBS, got %d", failEvents)
	}

	now.Add(60)
	pbsHealthy.Store(false)
	vrFail, err := svc.VerifyPBS(ctx, "user:admin", "pbs-main")
	if err != nil || vrFail.Healthy || vrFail.UnverifiedCount != 1 || vrFail.FailedVerifyCount != 1 {
		t.Fatalf("expected unhealthy PBS verify, got %+v (%v)", vrFail, err)
	}
	_ = st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM events WHERE topic=?`, backupsvc.TopicBackupVerifyFailed).Scan(&failEvents)
	if failEvents != 1 {
		t.Fatalf("expected 1 backup.verify.failed event on unhealthy PBS, got %d", failEvents)
	}

	// 5. Retention pruning via EvaluateAndRunDue (retain_count=2 with 3 succeeded runs).
	now.Add(120)
	run2, err := svc.RunBackup(ctx, "user:admin", "core-main")
	if err != nil || run2.Status != backupsvc.RunStatusSucceeded {
		t.Fatalf("RunBackup 2 failed: %+v (%v)", run2, err)
	}
	now.Add(120)
	run3, err := svc.RunBackup(ctx, "user:admin", "core-main")
	if err != nil || run3.Status != backupsvc.RunStatusSucceeded {
		t.Fatalf("RunBackup 3 failed: %+v (%v)", run3, err)
	}
	sum1, err := svc.EvaluateAndRunDue(ctx)
	if err != nil {
		t.Fatalf("EvaluateAndRunDue 1 failed: %v", err)
	}
	if len(sum1.PrunedRunIDs) != 1 || sum1.PrunedRunIDs[0] != run1.ID {
		t.Fatalf("expected run1 %s pruned, got %+v", run1.ID, sum1)
	}
	if _, err := os.Lstat(art1Path); !os.IsNotExist(err) {
		t.Fatalf("expected pruned .synbak removed from disk, err=%v", err)
	}
	prunedRec, _ := svc.GetRun(ctx, run1.ID)
	if prunedRec.PrunedAt == "" {
		t.Fatal("expected pruned_at populated on run1")
	}
	// Second run must NOT re-prune run1.
	now.Add(30)
	sum2, err := svc.EvaluateAndRunDue(ctx)
	if err != nil {
		t.Fatalf("EvaluateAndRunDue 2 failed: %v", err)
	}
	if len(sum2.PrunedRunIDs) != 0 {
		t.Fatalf("expected idempotent empty PruneRunIDs on second evaluate, got %+v", sum2.PrunedRunIDs)
	}

	// 6. Verify audit hash chain and ZERO plaintext secrets/derived keys in SQLite and .synbak.
	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit chain invalid: %+v (%v)", rep, err)
	}
	rawKey, err := v.DeriveSubkey(backupsvc.PurposeArchiveKeyPrefix + "core-main")
	if err != nil {
		t.Fatal(err)
	}
	derivedB64 := base64.StdEncoding.EncodeToString(rawKey)
	derivedHex := hex.EncodeToString(rawKey)
	forbidden := []string{pbsAuthSecret, pbsAuthID, projSecret, derivedB64, derivedHex}

	tableQueries := map[string]string{
		"backup_policies":       `SELECT id, name, kind, pbs_datastore, pbs_node FROM backup_policies`,
		"backup_runs":           `SELECT id, policy_id, status, artifact_rel_path, ciphertext_sha256, error_class FROM backup_runs`,
		"backup_verify_results": `SELECT policy_id, datastore, latest_backup_at, error_class FROM backup_verify_results`,
		"backup_restore_drills": `SELECT policy_id, run_id, error_class FROM backup_restore_drills`,
		"events":                `SELECT topic, idempotency_key, payload_json FROM events WHERE topic LIKE 'backup.%'`,
		"audit_logs":            `SELECT actor, action, target, summary, details_json FROM audit_logs`,
	}
	for tbl, q := range tableQueries {
		rows, qErr := st.ReaderDB().QueryContext(ctx, q)
		if qErr != nil {
			t.Fatalf("query %s: %v", tbl, qErr)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]string, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			joined := strings.Join(vals, " ")
			for _, sec := range forbidden {
				if strings.Contains(joined, sec) {
					_ = rows.Close()
					t.Fatalf("table %s leaked secret %q: %s", tbl, sec, joined)
				}
			}
		}
		_ = rows.Close()
	}

	// Also verify remaining .synbak artifacts contain zero plaintext secrets or derived key material.
	for _, r := range []store.BackupRunRecord{run2, run3} {
		data, err := os.ReadFile(filepath.Join(dataDir, filepath.FromSlash(r.ArtifactRelPath)))
		if err != nil {
			t.Fatal(err)
		}
		for _, sec := range forbidden {
			if bytes.Contains(data, []byte(sec)) {
				t.Fatalf(".synbak %s leaked secret %q", r.ID, sec)
			}
		}
		if bytes.Contains(data, rawKey) {
			t.Fatalf(".synbak %s leaked raw derived key", r.ID)
		}
	}
}
