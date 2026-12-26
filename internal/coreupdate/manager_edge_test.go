package coreupdate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStateAndCheckpointValidationErrors(t *testing.T) {
	if err := decodeStrictJSON([]byte(""), &struct{}{}, true); err == nil {
		t.Fatalf("expected empty JSON error")
	}
	good := UpdateState{
		Channel:       ChannelStable,
		ActiveSlot:    SlotA,
		ActiveVersion: "2.5.1",
		ActiveSHA256:  strings.Repeat("a", 64),
		UpdatedAt:     "2026-12-26T12:00:00Z",
	}
	bads := []func(*UpdateState){
		func(s *UpdateState) { s.Channel = "bad" },
		func(s *UpdateState) { s.ActiveSlot = "z" },
		func(s *UpdateState) { s.ActiveVersion = "bad" },
		func(s *UpdateState) { s.ActiveSHA256 = "BAD" },
		func(s *UpdateState) { s.StagedSlot = "z" },
		func(s *UpdateState) {
			s.StagedSlot = SlotB
			s.StagedVersion = "bad"
			s.StagedSHA256 = strings.Repeat("b", 64)
		},
		func(s *UpdateState) { s.StagedSlot = SlotB; s.StagedVersion = "2.6.0"; s.StagedSHA256 = "bad" },
		func(s *UpdateState) { s.PreviousSlot = "z" },
		func(s *UpdateState) {
			s.PreviousSlot = SlotB
			s.PreviousVersion = "bad"
			s.PreviousSHA256 = strings.Repeat("b", 64)
		},
		func(s *UpdateState) { s.PreviousSlot = SlotB; s.PreviousVersion = "2.4.0"; s.PreviousSHA256 = "bad" },
	}
	for i, mutate := range bads {
		st := good
		mutate(&st)
		if err := validateUpdateState(st); !errors.Is(err, ErrCorruptState) {
			t.Fatalf("case %d: expected ErrCorruptState, got %v", i, err)
		}
	}

	dataDir := t.TempDir()
	coreRoot, err := ensureLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer coreRoot.Close()

	// Corrupt state file JSON / unknown field.
	_ = writeFileAtomicInRoot(coreRoot, StateFileName, []byte(`{"unknown":true}`), 0o600)
	if _, err := readUpdateState(coreRoot); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on unknown field, got %v", err)
	}

	// Checkpoint validation & corrupt checkpoint read & prune negative.
	if err := writeCheckpoint(coreRoot, Checkpoint{ID: "bad-id"}); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on bad checkpoint ID, got %v", err)
	}
	if err := pruneCheckpoints(coreRoot, -1); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on negative maxKeep, got %v", err)
	}
	cpDir := filepath.Join(dataDir, RootDirName, CheckpointsDirName)
	_ = os.WriteFile(filepath.Join(cpDir, "ignore.txt"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(cpDir, "chk-core-corrupt.json"), []byte("{"), 0o600)
	if _, err := listCheckpoints(coreRoot, 5); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on corrupt checkpoint, got %v", err)
	}
}

func TestManagerAndWatchdogEdgeCases(t *testing.T) {
	if _, err := NewManager(Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty DataDir")
	}
	if _, err := NewManager(Config{DataDir: t.TempDir(), Channel: "invalid"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for invalid Channel")
	}

	// Manager on non-existent DataDir.
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	mgrMissing, err := NewManager(Config{DataDir: missingDir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgrMissing.Status(); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing, got %v", err)
	}
	if cps, err := mgrMissing.ListCheckpoints(5); err != nil || cps == nil || len(cps) != 0 {
		t.Fatalf("expected empty non-nil slice, got %#v err=%v", cps, err)
	}

	dataDir := t.TempDir()
	mgr, err := NewManager(Config{
		DataDir:           dataDir,
		AllowLoopbackHTTP: true,
		PollInterval:      5 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Bootstrap validation errors.
	if _, err := mgr.Bootstrap(context.Background(), "z", []byte("x"), "1.0.0", ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, nil, "1.0.0", ""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, []byte("x"), "bad", ""); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest")
	}
	if _, err := mgr.BootstrapFromExecutable(context.Background(), SlotA, "", "1.0.0"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	if _, err := mgr.BootstrapFromExecutable(context.Background(), SlotA, dataDir, "1.0.0"); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for directory exePath")
	}

	// Seed SlotA.
	if _, err := mgr.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.1", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Apply(context.Background()); !errors.Is(err, ErrNoStagedUpdate) {
		t.Fatalf("expected ErrNoStagedUpdate, got %v", err)
	}
	if st, err := mgr.Confirm(context.Background()); err != nil || st.PendingConfirmation {
		t.Fatalf("expected idempotent Confirm ok, got %+v err=%v", st, err)
	}
	if _, err := mgr.Check(context.Background(), "http://127.0.0.1:1/m", "badchan"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest")
	}
	if _, err := mgr.Stage(context.Background(), "http://127.0.0.1:1/m", "badchan"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest")
	}
	if _, err := mgr.ConfirmOrRollback(context.Background(), "http://127.0.0.1:1/h", 0); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig on zero timeout")
	}
	if wd, err := mgr.ConfirmOrRollback(context.Background(), "http://127.0.0.1:1/h", 50*time.Millisecond); err != nil || wd.Outcome != "noop" {
		t.Fatalf("expected noop when not pending, got %+v err=%v", wd, err)
	}

	// Tampered staged binary causes Apply to return ErrChecksumMismatch.
	coreRoot, err := ensureLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	st, _ := mgr.Status()
	_ = os.WriteFile(filepath.Join(dataDir, RootDirName, "slots", "slot-b", BinaryName), []byte("tampered"), 0o700)
	st.StagedSlot = SlotB
	st.StagedVersion = "2.6.0"
	st.StagedSHA256 = sha256Hex([]byte("expected"))
	_ = writeUpdateState(coreRoot, st)
	coreRoot.Close()
	if _, err := mgr.Apply(context.Background()); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on tampered staged binary, got %v", err)
	}

	// Watchdog retry then succeed via HealthProberFunc.
	var calls atomic.Int32
	mgr2, err := NewManager(Config{
		DataDir:           dataDir,
		AllowLoopbackHTTP: true,
		PollInterval:      5 * time.Millisecond,
		HealthProber: HealthProberFunc(func(ctx context.Context, url, ver string) error {
			if calls.Add(1) < 2 {
				return errors.New("not ready yet")
			}
			return nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	coreRoot, _ = ensureLayout(dataDir)
	st, _ = mgr2.Status()
	st.ActiveSlot = SlotB
	st.ActiveVersion = "2.6.0"
	st.ActiveSHA256 = sha256Hex([]byte("tampered"))
	st.PreviousSlot = SlotA
	st.PreviousVersion = "2.5.1"
	st.PreviousSHA256 = sha256Hex([]byte("v1"))
	st.StagedSlot, st.StagedVersion, st.StagedSHA256 = "", "", ""
	st.PendingConfirmation = true
	_ = writeCurrentPointer(coreRoot, SlotB)
	_ = writeUpdateState(coreRoot, st)
	coreRoot.Close()

	wd, err := mgr2.ConfirmOrRollback(context.Background(), "http://127.0.0.1:8090/healthz", 200*time.Millisecond)
	if err != nil || !wd.Confirmed || wd.Attempts < 2 {
		t.Fatalf("expected confirmed after retry, got wd=%+v err=%v", wd, err)
	}

	// Tampered previous slot makes Rollback fail with ErrChecksumMismatch and watchdog return rollback_failed.
	coreRoot, _ = ensureLayout(dataDir)
	st, _ = mgr2.Status()
	st.PreviousSHA256 = strings.Repeat("0", 64)
	st.PendingConfirmation = true
	_ = writeUpdateState(coreRoot, st)
	coreRoot.Close()
	if _, err := mgr2.Rollback(context.Background(), "manual"); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on tampered previous binary, got %v", err)
	}
	mgr2.cfg.HealthProber = HealthProberFunc(func(ctx context.Context, url, ver string) error {
		return errors.New("always fail")
	})
	wdFail, err := mgr2.ConfirmOrRollback(context.Background(), "http://127.0.0.1:8090/healthz", 25*time.Millisecond)
	if !errors.Is(err, ErrHealthCheckFailed) || wdFail.Outcome != "rollback_failed" {
		t.Fatalf("expected rollback_failed, got wd=%+v err=%v", wdFail, err)
	}
}

func TestManagerMissingStateAndPaths(t *testing.T) {
	emptyDataDir := t.TempDir()
	mgrEmpty, err := NewManager(Config{DataDir: emptyDataDir, AllowLoopbackHTTP: true, MaxDownloadBytes: 4})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgrEmpty.Status(); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing on empty dataDir")
	}
	if cps, err := mgrEmpty.ListCheckpoints(5); err != nil || cps == nil || len(cps) != 0 {
		t.Fatalf("expected empty non-nil slice")
	}
	if _, err := mgrEmpty.Check(context.Background(), "http://127.0.0.1:1/m", ""); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing on Check")
	}
	if _, err := mgrEmpty.Stage(context.Background(), "http://127.0.0.1:1/m", ""); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing on Stage")
	}
	if _, err := mgrEmpty.Apply(context.Background()); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing on Apply")
	}
	if _, err := mgrEmpty.Confirm(context.Background()); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing on Confirm")
	}
	if _, err := mgrEmpty.Rollback(context.Background(), "r"); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing on Rollback")
	}
	if _, err := mgrEmpty.ConfirmOrRollback(context.Background(), "http://127.0.0.1:1/h", time.Second); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing on ConfirmOrRollback")
	}
	bigExe := filepath.Join(t.TempDir(), "bigexe")
	_ = os.WriteFile(bigExe, []byte("1234567890"), 0o700)
	if _, err := mgrEmpty.BootstrapFromExecutable(context.Background(), SlotA, bigExe, "1.0.0"); !errors.Is(err, ErrDownloadTooLarge) {
		t.Fatalf("expected ErrDownloadTooLarge on oversize exe, got %v", err)
	}
	if _, err := mgrEmpty.BootstrapFromExecutable(context.Background(), SlotA, filepath.Join(t.TempDir(), "missing"), "1.0.0"); err == nil {
		t.Fatalf("expected error on missing exe")
	}
	if _, err := mgrEmpty.Bootstrap(context.Background(), SlotA, []byte("ok"), "1.0.0", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := mgrEmpty.Check(context.Background(), "http://10.0.0.1/m", ""); err == nil {
		t.Fatalf("expected error on Check invalid URL")
	}
	if _, err := mgrEmpty.Stage(context.Background(), "http://10.0.0.1/m", ""); err == nil {
		t.Fatalf("expected error on Stage invalid URL")
	}
	badChanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ChannelManifest{
			SchemaVersion: SchemaVersion, Channel: ChannelBeta, GeneratedAt: "2026-12-26T12:00:00Z",
			Releases: []ChannelRelease{{
				Version: "2.0.0", PublishedAt: "2026-12-26T11:00:00Z", SumsURL: "https://example.invalid/s", SumsSigURL: "https://example.invalid/g",
				Artifacts: []ChannelArtifact{{OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "synapse", URL: "https://example.invalid/b", SHA256: strings.Repeat("a", 64), SizeBytes: 4}},
			}},
		})
	}))
	defer badChanSrv.Close()
	if _, err := mgrEmpty.Check(context.Background(), badChanSrv.URL, ChannelStable); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on channel mismatch in Check, got %v", err)
	}
	if _, err := mgrEmpty.Stage(context.Background(), badChanSrv.URL, ChannelStable); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on channel mismatch in Stage, got %v", err)
	}
	goodChanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ChannelManifest{
			SchemaVersion: SchemaVersion, Channel: ChannelStable, GeneratedAt: "2026-12-26T12:00:00Z",
			Releases: []ChannelRelease{{
				Version: "2.0.0", PublishedAt: "2026-12-26T11:00:00Z", SumsURL: "https://example.invalid/s", SumsSigURL: "https://example.invalid/g",
				Artifacts: []ChannelArtifact{{OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "synapse", URL: "https://example.invalid/b", SHA256: strings.Repeat("a", 64), SizeBytes: 4}},
			}},
		})
	}))
	defer goodChanSrv.Close()
	if _, err := mgrEmpty.Stage(context.Background(), goodChanSrv.URL, ChannelStable); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid on Stage with empty KeyRing, got %v", err)
	}
	noopSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ChannelManifest{
			SchemaVersion: SchemaVersion, Channel: ChannelStable, GeneratedAt: "2026-12-26T12:00:00Z",
			Releases: []ChannelRelease{{
				Version: "1.0.0", PublishedAt: "2026-12-26T11:00:00Z", SumsURL: "https://example.invalid/s", SumsSigURL: "https://example.invalid/g",
				Artifacts: []ChannelArtifact{{OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "synapse", URL: "https://example.invalid/b", SHA256: strings.Repeat("a", 64), SizeBytes: 4}},
			}},
		})
	}))
	defer noopSrv.Close()
	if chk, err := mgrEmpty.Check(context.Background(), noopSrv.URL, ChannelStable); err != nil || chk.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false, got chk=%+v err=%v", chk, err)
	}
	cr, _ := ensureLayout(emptyDataDir)
	stBad, _ := mgrEmpty.Status()
	stBad.StagedSlot, stBad.StagedVersion, stBad.StagedSHA256 = SlotA, "2.0.0", strings.Repeat("a", 64)
	rawStaged, _ := json.Marshal(stBad)
	_ = writeFileAtomicInRoot(cr, StateFileName, rawStaged, 0o600)
	if _, err := mgrEmpty.Apply(context.Background()); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on staged==active, got %v", err)
	}
	stBad.StagedSlot, stBad.StagedVersion, stBad.StagedSHA256 = "", "", ""
	stBad.PreviousSlot, stBad.PreviousVersion, stBad.PreviousSHA256 = SlotA, "0.9.0", strings.Repeat("a", 64)
	rawPrev, _ := json.Marshal(stBad)
	_ = writeFileAtomicInRoot(cr, StateFileName, rawPrev, 0o600)
	cr.Close()
	if _, err := mgrEmpty.Rollback(context.Background(), "r"); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on previous==active, got %v", err)
	}
	symDD := t.TempDir()
	_ = os.Symlink(t.TempDir(), filepath.Join(symDD, RootDirName))
	mgrSym, _ := NewManager(Config{DataDir: symDD})
	if _, err := mgrSym.Status(); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on Status with symlinked core-updates, got %v", err)
	}
	if _, err := mgrSym.ListCheckpoints(5); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on ListCheckpoints with symlinked core-updates, got %v", err)
	}
}
