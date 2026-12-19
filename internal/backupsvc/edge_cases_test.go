package backupsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestAdditionalEdgeBranches(t *testing.T) {
	ctx := context.Background()
	sec := newSpySecrets()
	caller := &spyCaller{mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}}
	svc, st, aud, ob := newTestFixture(t, caller, sec, false)

	// Service with nil Secrets & nil Subkeys.
	svcNoSec, err := New(Config{Store: st, Audit: aud, Outbox: ob, ModuleCaller: caller})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svcNoSec.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "pbs-nosec", Name: "NoSec", Kind: KindPBSMonitor, IntervalS: 3600, PBSDatastore: "ds1",
		PBSBaseURL: "https://pbs.example.invalid", PBSAuthID: "a@pbs!b", PBSAuthSecret: "secret-1234",
	}); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable, got %v", err)
	}
	if _, err := svcNoSec.RunBackup(ctx, "admin", "any-pol"); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable, got %v", err)
	}
	if _, err := svcNoSec.RunRestoreDrill(ctx, "admin", "any-run"); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable, got %v", err)
	}

	// Input validation & ErrNotFound branches on mutations.
	if _, err := svc.RunBackup(ctx, "", "pol-a"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.RunBackup(ctx, "admin", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.VerifyPBS(ctx, "", "pol-a"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.VerifyPBS(ctx, "admin", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.VerifyPBS(ctx, "admin", "missing-pol"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.RunRestoreDrill(ctx, "", "run-a"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.RunRestoreDrill(ctx, "admin", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.UpdatePolicy(ctx, "", "pol-a", PolicyInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.UpdatePolicy(ctx, "admin", "BAD", PolicyInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if _, err := svc.UpdatePolicy(ctx, "admin", "missing-pol", PolicyInput{Name: "N", Kind: KindCoreArchive, IntervalS: 3600}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := svc.DeletePolicy(ctx, "", "pol-a"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if err := svc.DeletePolicy(ctx, "admin", "BAD"); !errors.Is(err, ErrInvalidInput) {
		t.Fatal(err)
	}
	if err := svc.DeletePolicy(ctx, "admin", "missing-pol"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if validPBSAuth("user@pbs!tok", "has space") || validPBSAuth("user@pbs!tok", "") {
		t.Fatal("expected invalid PBS auth secret rejected")
	}

	// Jail edge cases: invalid IDs, regular file as dir, symlinked projects/subdir, symlinked target file.
	if _, _, err := svc.resolveJailedArtifactPath("BAD", "run-1"); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	if _, _, err := svc.resolveJailedArtifactPath("pol-1", "BAD"); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	regFile := filepath.Join(t.TempDir(), "not-a-dir")
	_ = os.WriteFile(regFile, []byte("x"), 0o600)
	if err := checkNoSymlinkDir(regFile); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	if err := ensureJailedDir(regFile); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	if _, _, err := readJailedRegularFile(t.TempDir(), 64); !errors.Is(err, ErrPathViolation) {
		t.Fatal(err)
	}
	if err := svc.removeJailedArtifact("no-pol", "no-run"); err != nil {
		t.Fatal(err)
	}
	if err := svc.removePolicyBackupDir("no-pol"); err != nil {
		t.Fatal(err)
	}

	// Oversized envelope & symlinked artifact target rejected in writeJailedEnvelope.
	bigEnv := SealedBackupEnvelope{Format: BackupEnvelopeFormat, PolicyID: "p1", RunID: "r1", CiphertextBase64: strings.Repeat("a", MaxArchiveEnvelopeBytes)}
	if _, err := svc.writeJailedEnvelope("p1", "r1", bigEnv); !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("expected ErrArchiveTooLarge on envelope, got %v", err)
	}
	_ = os.Symlink(regFile, filepath.Join(svc.dataDir, "backups", "p1", "r-sym.synbak"))
	if _, err := svc.writeJailedEnvelope("p1", "r-sym", SealedBackupEnvelope{Format: BackupEnvelopeFormat}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation overwriting symlink, got %v", err)
	}

	// Symlinked projects dir & project subdir in collectScrubbedLexicon.
	projRoot := filepath.Join(svc.dataDir, "projects")
	_ = os.Symlink(t.TempDir(), projRoot)
	if _, _, _, err := svc.collectScrubbedLexicon(ctx, 0); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked projects root, got %v", err)
	}
	_ = os.Remove(projRoot)
	_ = os.MkdirAll(projRoot, 0o700)
	_ = os.Symlink(t.TempDir(), filepath.Join(projRoot, "symdir"))
	if _, _, _, err := svc.collectScrubbedLexicon(ctx, 0); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked project dir, got %v", err)
	}
	_ = os.Remove(filepath.Join(projRoot, "symdir"))

	// queryScheduleDue error when module returns !OK or RPC error, plus corrupt Vault PBS creds.
	_, _ = svc.CreatePolicy(ctx, "admin", PolicyInput{ID: "q-pol", Name: "Q", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1"})
	_ = sec.Set(ctx, PurposeBackupPBS, ScopeBackup, pbsSecretKey("q-pol"), []byte("{bad-json"))
	if _, err := svc.loadPBSCreds(ctx, "q-pol"); err == nil {
		t.Fatal("expected error loading corrupt PBS creds JSON")
	}
	sec.getErr = errors.New("vault decrypt err")
	if _, err := svc.resolveRedactSecrets(ctx); err != nil {
		t.Fatalf("expected nil when no scopes, got %v", err)
	}
	_ = st.PutVaultEntry(ctx, store.VaultRecord{Scope: "proj:sec", SecretKey: "K", Purpose: PurposeProjectSecrets, Nonce: make([]byte, 12), Ciphertext: []byte("c")})
	_ = sec.Set(ctx, PurposeProjectSecrets, "proj:sec", "K", []byte("secret-val-1234"))
	if _, err := svc.resolveRedactSecrets(ctx); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable on vault get error, got %v", err)
	}
	sec.getErr = nil

	caller.callErr = errors.New("rpc down")
	if _, err := svc.EvaluateAndRunDue(ctx); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable on schedule-due error, got %v", err)
	}
	caller.callErr = nil
	caller.fn = func(_ context.Context, _, path string, _, out any, _ time.Duration) error {
		if path == "/v1/schedule-due" {
			*(out.(*ScheduleDueResponse)) = ScheduleDueResponse{OK: false}
		}
		return nil
	}
	if _, err := svc.EvaluateAndRunDue(ctx); err == nil {
		t.Fatal("expected error on schedule-due !OK")
	}
}

func TestAdditionalClosedAndPartialBranches(t *testing.T) {
	ctx := context.Background()
	sec := newSpySecrets()
	caller := &spyCaller{mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}}
	svc, st, aud, ob := newTestFixture(t, caller, sec, false)

	// Partial PBS update preserving AuthID/AuthSecret, and invalid update URL/secret.
	if _, err := svc.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "pbs-part", Name: "Part", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1",
		PBSBaseURL: "https://pbs.example.invalid:8007", PBSAuthID: "user@pbs!tok", PBSAuthSecret: "sec-1234",
	}); err != nil {
		t.Fatal(err)
	}
	if up, err := svc.UpdatePolicy(ctx, "admin", "pbs-part", PolicyInput{
		Name: "Part2", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1",
		PBSBaseURL: "https://pbs2.example.invalid:8007",
	}); err != nil || up.PBSHost != "https://pbs2.example.invalid:8007" {
		t.Fatalf("partial PBS update failed: %+v (%v)", up, err)
	}
	if _, err := svc.UpdatePolicy(ctx, "admin", "pbs-part", PolicyInput{
		Name: "Part3", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1",
		PBSAuthID: "user2@pbs!tok",
	}); err != nil {
		t.Fatalf("partial AuthID update failed: %v", err)
	}
	if _, err := svc.UpdatePolicy(ctx, "admin", "pbs-part", PolicyInput{
		Name: "Bad", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1",
		PBSBaseURL: "http://plain.example.invalid",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on http update, got %v", err)
	}
	if _, err := svc.UpdatePolicy(ctx, "admin", "pbs-part", PolicyInput{
		Name: "Bad2", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1",
		PBSAuthSecret: "bad secret space",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on bad secret update, got %v", err)
	}

	// Non-nil interface holding wrong type / DecodeJSON oversized body.
	if err := DecodeJSON(strings.NewReader(strings.Repeat("a", maxJSONBodyBytes+10)), &PolicyInput{}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on oversized JSON, got %v", err)
	}
	if isNilInterface("non-nil") {
		t.Fatal("expected string not nil")
	}

	// Vault entries with non-project purpose are skipped; missing secrets with existing scope fails closed.
	_ = st.PutVaultEntry(ctx, store.VaultRecord{Scope: "proj:skip", SecretKey: "OTHER", Purpose: "other-purpose", Nonce: make([]byte, 12), Ciphertext: []byte("c")})
	_ = st.PutVaultEntry(ctx, store.VaultRecord{Scope: "proj:real", SecretKey: "REAL", Purpose: PurposeProjectSecrets, Nonce: make([]byte, 12), Ciphertext: []byte("c")})
	svcNoSec, _ := New(Config{Store: st, Audit: aud, Outbox: ob, ModuleCaller: caller})
	if _, err := svcNoSec.resolveRedactSecrets(ctx); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable with nil secrets and existing scope, got %v", err)
	}
	svcNoSec.deletePBSCreds(ctx, "pbs-part")

	// collectScrubbedLexicon ignores non-slug entries & regular files, and enforces cumulative size limit.
	projRoot := filepath.Join(svc.dataDir, "projects")
	_ = os.MkdirAll(filepath.Join(projRoot, "valid"), 0o700)
	_ = os.WriteFile(filepath.Join(projRoot, "INVALID_DIR"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(projRoot, "plainfile"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(projRoot, "valid", "Architecture.md"), []byte(strings.Repeat("x", 128)), 0o600)
	if _, _, _, err := svc.collectScrubbedLexicon(ctx, svc.maxRawArchiveBytes-10); !errors.Is(err, ErrArchiveTooLarge) {
		t.Fatalf("expected ErrArchiveTooLarge from lexicon cumulative cap, got %v", err)
	}

	// Mid-call module failure during RunBackup and RunRestoreDrill.
	var flip bool
	midCaller := &spyCaller{
		mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
		fn: func(_ context.Context, _, path string, _, out any, _ time.Duration) error {
			if flip && (path == "/v1/archive-seal" || path == "/v1/archive-verify") {
				return errors.New("module crashed")
			}
			return nil
		},
	}
	svcMid, stMid, _, _ := newTestFixture(t, midCaller, sec, false)
	_, _ = svcMid.CreatePolicy(ctx, "admin", PolicyInput{ID: "mid-core", Name: "Mid", Kind: KindCoreArchive, Enabled: true, IntervalS: 3600})
	flip = true
	midCaller.mod = store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"}
	midCaller.fn = func(_ context.Context, _, path string, _, _ any, _ time.Duration) error {
		midCaller.mu.Lock()
		midCaller.mod.Status = "failed"
		midCaller.mu.Unlock()
		return errors.New("module crashed")
	}
	if run, err := svcMid.RunBackup(ctx, "admin", "mid-core"); !errors.Is(err, ErrModuleUnavailable) || run.ErrorClass != "module_unavailable" {
		t.Fatalf("expected module_unavailable on mid-call crash, got %+v (%v)", run, err)
	}
	_ = stMid.InsertBackupRun(ctx, store.BackupRunRecord{
		ID: "mid-run-1", PolicyID: "mid-core", Status: RunStatusSucceeded,
		CiphertextSHA256: strings.Repeat("a", 64), StartedAt: "2026-12-19T12:00:00Z", CompletedAt: "2026-12-19T12:00:01Z",
	})
	_, _ = svcMid.writeJailedEnvelope("mid-core", "mid-run-1", SealedBackupEnvelope{
		Format: BackupEnvelopeFormat, PolicyID: "mid-core", RunID: "mid-run-1", CreatedAt: "2026-12-19T12:00:00Z",
	})
	midCaller.mod.Status = "healthy"
	if _, err := svcMid.RunRestoreDrill(ctx, "admin", "mid-run-1"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("expected ErrModuleUnavailable on mid-call drill crash, got %v", err)
	}
	// DeriveSubkey error during RunRestoreDrill.
	midCaller.mod.Status = "healthy"
	sec.deriveErr = errors.New("derive boom")
	if dr, err := svcMid.RunRestoreDrill(ctx, "admin", "mid-run-1"); err != nil || dr.ErrorClass != "secrets_unavailable" {
		t.Fatalf("expected secrets_unavailable on drill derive err, got %+v (%v)", dr, err)
	}
	sec.deriveErr = nil

	// Symlinked backups root & policy dir rejected in removePolicyBackupDir and checkJailedArtifactParents.
	symDir := t.TempDir()
	_ = os.RemoveAll(filepath.Join(svc.dataDir, "backups"))
	_ = os.Symlink(symDir, filepath.Join(svc.dataDir, "backups"))
	if err := svc.removePolicyBackupDir("pbs-part"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked backups root, got %v", err)
	}
	if _, _, err := svc.checkJailedArtifactParents("pbs-part", "run-1"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked backups root, got %v", err)
	}
	_ = os.Remove(filepath.Join(svc.dataDir, "backups"))
	_ = os.MkdirAll(filepath.Join(svc.dataDir, "backups"), 0o700)
	_ = os.Symlink(symDir, filepath.Join(svc.dataDir, "backups", "sym-pol"))
	if err := svc.removePolicyBackupDir("sym-pol"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked policy dir, got %v", err)
	}
	if _, _, err := svc.checkJailedArtifactParents("sym-pol", "run-1"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked policy dir, got %v", err)
	}

	// Non-empty filtered read-only queries + ErrNotFound on RunBackup/RunRestoreDrill.
	if _, err := svcMid.RunBackup(ctx, "admin", "missing-pol"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svcMid.RunRestoreDrill(ctx, "admin", "missing-run"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if rList, err := svcMid.ListRuns(ctx, "mid-core", 10); err != nil || len(rList) == 0 {
		t.Fatalf("expected non-empty filtered ListRuns, got %+v (%v)", rList, err)
	}
	if dList, err := svcMid.ListRestoreDrills(ctx, "mid-core", "mid-run-1", 10); err != nil || len(dList) == 0 {
		t.Fatalf("expected non-empty filtered ListRestoreDrills, got %+v (%v)", dList, err)
	}
	if _, err := svcMid.VerifyPBS(ctx, "admin", "missing-pol"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := svcNoSec.UpdatePolicy(ctx, "admin", "pbs-part", PolicyInput{
		Name: "PartNoSec", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600, PBSDatastore: "ds1",
		PBSBaseURL: "https://pbs.example.invalid:8007", PBSAuthID: "u@pbs!t", PBSAuthSecret: "sec-1234",
	}); !errors.Is(err, ErrSecretsUnavailable) {
		t.Fatalf("expected ErrSecretsUnavailable on UpdatePolicy with nil secrets, got %v", err)
	}
	if v, err := svc.VerifyPBS(ctx, "admin", "pbs-part"); err != nil || v.PolicyID != "pbs-part" {
		t.Fatalf("unexpected VerifyPBS: %+v (%v)", v, err)
	}
	if vList, err := svc.ListVerifyResults(ctx, "pbs-part", 10); err != nil || len(vList) != 1 {
		t.Fatalf("expected filtered ListVerifyResults, got %+v (%v)", vList, err)
	}
	if gRun, err := svcMid.GetRun(ctx, "mid-run-1"); err != nil || gRun.ID != "mid-run-1" {
		t.Fatalf("unexpected GetRun: %+v (%v)", gRun, err)
	}
	// Disabled policy skipped cleanly in queryScheduleDue.
	_, _ = svcMid.CreatePolicy(ctx, "admin", PolicyInput{ID: "dis-pol", Name: "Disabled", Kind: KindCoreArchive, Enabled: false, IntervalS: 3600})
	// removePolicyBackupDir rejects invalid ID directly.
	if err := svcMid.removePolicyBackupDir("BAD"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on bad policyID, got %v", err)
	}
	// New with explicit DataDir and auto-bound Subkeys from Secrets.
	customDir := t.TempDir()
	svcAuto, err := New(Config{Store: stMid, Audit: aud, Outbox: ob, ModuleCaller: midCaller, Secrets: sec, DataDir: customDir})
	if err != nil || svcAuto.dataDir != filepath.Clean(customDir) || svcAuto.subkeys == nil {
		t.Fatalf("expected custom DataDir and auto-bound Subkeys, got dir=%q subkeys=%v err=%v", svcAuto.dataDir, svcAuto.subkeys != nil, err)
	}
	// Closed store paths return errors cleanly.
	_ = st.Close()
	if _, err := svc.ListPolicies(ctx); err == nil {
		t.Fatal("expected error on closed store ListPolicies")
	}
	if _, err := svc.EvaluateAndRunDue(ctx); err == nil {
		t.Fatal("expected error on closed store EvaluateAndRunDue")
	}
	// RunBackup snapshot_failed when SQLite writer is closed.
	_ = stMid.Close()
	if run, err := svcMid.RunBackup(ctx, "admin", "mid-core"); err == nil || run.PolicyID != "" {
		// GetBackupPolicy fails on closed DB; verify error returned cleanly.
		t.Fatalf("expected error on closed DB RunBackup, got run=%+v err=%v", run, err)
	}
}

func TestAllowLoopbackPBSHTTPOptIn(t *testing.T) {
	ctx := context.Background()
	loopbackHosts := []string{
		"http://127.0.0.1:8007",
		"http://[::1]:8007",
		"http://localhost:8007",
		"http://LOCALHOST:8007",
	}
	nonLoopbackHosts := []string{
		"http://10.0.0.5:8007",
		"http://127.0.0.2:8007",
		"http://pbs.example.invalid",
	}

	caller := &spyCaller{
		mod: store.ModuleStateRecord{Status: "healthy", CircuitState: "closed"},
		fn: func(_ context.Context, _, path string, _, out any, _ time.Duration) error {
			if path == "/v1/pbs-status" {
				*(out.(*PBSStatusResponse)) = PBSStatusResponse{OK: true, Healthy: true, Datastore: "ds1"}
			}
			return nil
		},
	}

	// Default (both flags false): reject all http:// URLs including loopback.
	svcDefault, _, _, _ := newTestFixture(t, caller, newSpySecrets(), false)
	for _, rawURL := range append(append([]string{}, loopbackHosts...), nonLoopbackHosts...) {
		t.Run("default_reject_"+rawURL, func(t *testing.T) {
			if _, _, err := validatePBSBaseURL(rawURL, false, false); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %q with default flags, got %v", rawURL, err)
			}
			_, err := svcDefault.CreatePolicy(ctx, "admin", PolicyInput{
				ID: "pbs-def", Name: "PBS Def", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
				PBSDatastore: "ds1", PBSBaseURL: rawURL, PBSAuthID: "syn@pbs!tok", PBSAuthSecret: "sec-1234",
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("CreatePolicy(%q) default = %v, want ErrInvalidInput", rawURL, err)
			}
		})
	}

	// AllowLoopbackPBSHTTP=true: allow strictly 127.0.0.1, ::1, and case-insensitive localhost.
	svcLoop, _, _, _ := newTestFixture(t, caller, newSpySecrets(), false)
	svcLoop.allowLoopbackPBSHTTP = true
	for i, rawURL := range loopbackHosts {
		id := "pbs-loop-" + string(rune('a'+i))
		t.Run("loopback_allow_"+id, func(t *testing.T) {
			pol, err := svcLoop.CreatePolicy(ctx, "admin", PolicyInput{
				ID: id, Name: "PBS Loop", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
				PBSDatastore: "ds1", PBSBaseURL: rawURL, PBSAuthID: "syn@pbs!tok", PBSAuthSecret: "sec-1234",
			})
			if err != nil || !pol.PBSConfigured {
				t.Fatalf("expected %q allowed when AllowLoopbackPBSHTTP=true, got %+v (%v)", rawURL, pol, err)
			}
			vr, vErr := svcLoop.VerifyPBS(ctx, "admin", id)
			if vErr != nil || !vr.Healthy || vr.ErrorClass != "" {
				t.Fatalf("VerifyPBS(%q) = %+v (%v), want healthy", rawURL, vr, vErr)
			}
		})
	}
	for _, rawURL := range nonLoopbackHosts {
		t.Run("loopback_reject_"+rawURL, func(t *testing.T) {
			if _, _, err := validatePBSBaseURL(rawURL, false, true); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for non-loopback %q, got %v", rawURL, err)
			}
			_, err := svcLoop.CreatePolicy(ctx, "admin", PolicyInput{
				ID: "pbs-bad", Name: "PBS Bad", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
				PBSDatastore: "ds1", PBSBaseURL: rawURL, PBSAuthID: "syn@pbs!tok", PBSAuthSecret: "sec-1234",
			})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("CreatePolicy(%q) with AllowLoopbackPBSHTTP=true = %v, want ErrInvalidInput", rawURL, err)
			}
		})
	}

	// Defense-in-depth: VerifyPBS rejects a previously stored non-loopback http:// URL as invalid_target.
	_, err := svcLoop.CreatePolicy(ctx, "admin", PolicyInput{
		ID: "pbs-def-chk", Name: "PBS Def Chk", Kind: KindPBSMonitor, Enabled: true, IntervalS: 3600,
		PBSDatastore: "ds1", PBSBaseURL: "https://pbs.example.invalid:8007", PBSAuthID: "syn@pbs!tok", PBSAuthSecret: "sec-1234",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := svcLoop.savePBSCreds(ctx, "pbs-def-chk", storedPBSCredentials{
		BaseURL: "http://10.0.0.5:8007", SchemeHost: "http://10.0.0.5:8007", AuthID: "syn@pbs!tok", AuthSecret: "sec-1234",
	}); err != nil {
		t.Fatal(err)
	}
	vr, err := svcLoop.VerifyPBS(ctx, "admin", "pbs-def-chk")
	if err != nil || vr.Healthy || vr.ErrorClass != "invalid_target" {
		t.Fatalf("expected invalid_target for stored non-loopback http URL, got %+v (%v)", vr, err)
	}
}
