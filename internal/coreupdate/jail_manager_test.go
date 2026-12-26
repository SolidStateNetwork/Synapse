package coreupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
)

func seedProtectedFiles(t *testing.T, dataDir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{
		"synapse.db":          []byte("synthetic-sqlite-db-bytes"),
		"synapse.db-wal":      []byte("synthetic-wal-bytes"),
		".synapse-master.key": []byte("synthetic-master-key-bytes"),
		".synapse-api.token":  []byte("synthetic-token-bytes"),
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dataDir, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return files
}

func assertProtectedFilesUnchanged(t *testing.T, dataDir string, want map[string][]byte) {
	t.Helper()
	for name, content := range want {
		got, err := os.ReadFile(filepath.Join(dataDir, name))
		if err != nil {
			t.Fatalf("protected file %s unreadable: %v", name, err)
		}
		if !bytes.Equal(got, content) {
			t.Fatalf("protected file %s was altered", name)
		}
		fi, err := os.Stat(filepath.Join(dataDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("protected file %s perm changed to %o", name, fi.Mode().Perm())
		}
	}
}

func TestOpenDataDirRootRejectsSymlink(t *testing.T) {
	realDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "sym-data")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	if _, err := openDataDirRoot(linkDir); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for symlinked dataDir, got %v", err)
	}
}

func TestCurrentPointerFormatsAndRejections(t *testing.T) {
	dataDir := t.TempDir()
	coreRoot, err := ensureLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer coreRoot.Close()

	if _, err := readCurrentPointer(coreRoot); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing, got %v", err)
	}
	if err := writeCurrentPointer(coreRoot, SlotA); err != nil {
		t.Fatal(err)
	}
	got, err := readCurrentPointer(coreRoot)
	if err != nil || got != SlotA {
		t.Fatalf("expected SlotA, got %q err=%v", got, err)
	}

	// Relative matching symlink is accepted.
	_ = coreRoot.Remove(CurrentPointerName)
	if err := os.Symlink("slots/slot-b/synapse", filepath.Join(dataDir, RootDirName, CurrentPointerName)); err != nil {
		t.Fatal(err)
	}
	got, err = readCurrentPointer(coreRoot)
	if err != nil || got != SlotB {
		t.Fatalf("expected SlotB from matching symlink, got %q err=%v", got, err)
	}

	// Escaping symlink MUST return ErrPathViolation.
	_ = coreRoot.Remove(CurrentPointerName)
	if err := os.Symlink("../../outside", filepath.Join(dataDir, RootDirName, CurrentPointerName)); err != nil {
		t.Fatal(err)
	}
	if _, err := readCurrentPointer(coreRoot); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on escaping symlink, got %v", err)
	}

	// Invalid text content returns ErrCorruptState.
	_ = coreRoot.Remove(CurrentPointerName)
	if err := writeFileAtomicInRoot(coreRoot, CurrentPointerName, []byte("slots/slot-z/synapse\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readCurrentPointer(coreRoot); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on bad pointer text, got %v", err)
	}
}

func TestCheckpointsListAndPrune(t *testing.T) {
	dataDir := t.TempDir()
	coreRoot, err := ensureLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer coreRoot.Close()

	// Empty list must be non-nil slice.
	empty, err := listCheckpoints(coreRoot, 10)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v err=%v", empty, err)
	}

	base := time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)
	for i := range 55 {
		ts := base.Add(time.Duration(i) * time.Second)
		id := fmt.Sprintf("chk-core-%s-%012x", ts.Format("20060102T150405Z"), i)
		cp := Checkpoint{
			ID:            id,
			Action:        "stage",
			ActiveSlot:    SlotA,
			ActiveVersion: "2.5.1",
			TargetSlot:    SlotB,
			TargetVersion: "2.6.0",
			CreatedAt:     ts.Format(time.RFC3339),
		}
		if err := writeCheckpoint(coreRoot, cp); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneCheckpoints(coreRoot, MaxCheckpoints); err != nil {
		t.Fatal(err)
	}
	cps, err := listCheckpoints(coreRoot, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(cps) != MaxCheckpoints {
		t.Fatalf("expected %d checkpoints after prune, got %d", MaxCheckpoints, len(cps))
	}
	if cps[0].ID < cps[len(cps)-1].ID {
		t.Fatalf("expected newest-first order: first=%s last=%s", cps[0].ID, cps[len(cps)-1].ID)
	}
}

func TestManagerLifecycleAndWatchdogRollback(t *testing.T) {
	signer := newTestSigner(t)
	dataDir := t.TempDir()
	protected := seedProtectedFiles(t, dataDir)

	v1 := []byte("synapse-binary-v2.5.1")
	v2 := []byte("synapse-binary-v2.6.0")
	v2SHA := sha256Hex(v2)
	artName := fmt.Sprintf("synapse_2.6.0_%s_%s", runtime.GOOS, runtime.GOARCH)
	sums := fmt.Sprintf("%s  %s\n", v2SHA, artName)
	sig := signer.signBytes([]byte(sums), "version=2.6.0\tchannel=stable")

	var healthVersion string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			m := ChannelManifest{
				SchemaVersion: SchemaVersion,
				Channel:       ChannelStable,
				GeneratedAt:   "2026-12-26T12:00:00Z",
				Releases: []ChannelRelease{
					{
						Version:     "2.6.0",
						PublishedAt: "2026-12-26T11:00:00Z",
						SumsURL:     srv.URL + "/sums",
						SumsSigURL:  srv.URL + "/sig",
						Artifacts: []ChannelArtifact{
							{
								OS:        runtime.GOOS,
								Arch:      runtime.GOARCH,
								Name:      artName,
								URL:       srv.URL + "/bin",
								SHA256:    v2SHA,
								SizeBytes: int64(len(v2)),
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/sums":
			_, _ = w.Write([]byte(sums))
		case "/sig":
			_, _ = w.Write(sig)
		case "/bin":
			_, _ = w.Write(v2)
		case "/healthz":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":  "ok",
				"service": "synapse-core",
				"version": healthVersion,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	mgr, err := NewManager(Config{
		DataDir:           dataDir,
		Channel:           ChannelStable,
		KeyRing:           minisign.KeyRing{signer.msPub},
		AllowLoopbackHTTP: true,
		PollInterval:      10 * time.Millisecond,
		Validator: BinaryValidatorFunc(func(ctx context.Context, binPath, expectedVersion string) error {
			return nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Missing state initially.
	if _, err := mgr.Status(); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing, got %v", err)
	}

	// Bootstrap slot a with v2.5.1.
	st, err := mgr.Bootstrap(context.Background(), SlotA, v1, "2.5.1", signer.msPub.KeyIDHex())
	if err != nil {
		t.Fatalf("Bootstrap failed: %v", err)
	}
	if st.ActiveSlot != SlotA || st.ActiveVersion != "2.5.1" {
		t.Fatalf("unexpected state: %+v", st)
	}

	// Check finds 2.6.0.
	chk, err := mgr.Check(context.Background(), srv.URL+"/manifest.json", ChannelStable)
	if err != nil || !chk.UpdateAvailable || chk.TargetVersion != "2.6.0" {
		t.Fatalf("Check unexpected: chk=%+v err=%v", chk, err)
	}

	// Stage promotes to slot b.
	stg, err := mgr.Stage(context.Background(), srv.URL+"/manifest.json", ChannelStable)
	if err != nil || stg.Outcome != "ok" || stg.TargetSlot != SlotB || stg.CheckpointID == "" {
		t.Fatalf("Stage unexpected: stg=%+v err=%v", stg, err)
	}

	// Apply switches current to slot b, sets PendingConfirmation.
	app, err := mgr.Apply(context.Background())
	if err != nil || app.ActiveSlot != SlotB || !app.State.PendingConfirmation {
		t.Fatalf("Apply unexpected: app=%+v err=%v", app, err)
	}

	// Second Apply while pending MUST fail with ErrPendingConfirmation.
	if _, err := mgr.Apply(context.Background()); !errors.Is(err, ErrPendingConfirmation) {
		t.Fatalf("expected ErrPendingConfirmation, got %v", err)
	}
	// Stage while pending MUST fail with ErrPendingConfirmation.
	if _, err := mgr.Stage(context.Background(), srv.URL+"/manifest.json", ChannelStable); !errors.Is(err, ErrPendingConfirmation) {
		t.Fatalf("expected ErrPendingConfirmation on Stage, got %v", err)
	}

	// Stale version on /healthz (un-restarted v2.5.1) MUST trigger auto-rollback!
	healthVersion = "2.5.1"
	wd, err := mgr.ConfirmOrRollback(context.Background(), srv.URL+"/healthz", 80*time.Millisecond)
	if !errors.Is(err, ErrHealthCheckFailed) || !wd.RolledBack || wd.State.ActiveSlot != SlotA || wd.State.ActiveVersion != "2.5.1" {
		t.Fatalf("expected auto-rollback on stale version, got wd=%+v err=%v", wd, err)
	}
	assertProtectedFilesUnchanged(t, dataDir, protected)

	// No rollback slot left after rollback -> ErrNoRollbackSlot.
	if _, err := mgr.Rollback(context.Background(), "manual"); !errors.Is(err, ErrNoRollbackSlot) {
		t.Fatalf("expected ErrNoRollbackSlot, got %v", err)
	}

	// Re-stage, re-apply, confirm with matching /healthz version.
	if _, err := mgr.Stage(context.Background(), srv.URL+"/manifest.json", ChannelStable); err != nil {
		t.Fatalf("re-Stage failed: %v", err)
	}
	if _, err := mgr.Apply(context.Background()); err != nil {
		t.Fatalf("re-Apply failed: %v", err)
	}
	healthVersion = "2.6.0"
	wdOK, err := mgr.ConfirmOrRollback(context.Background(), srv.URL+"/healthz", 200*time.Millisecond)
	if err != nil || !wdOK.Confirmed || wdOK.State.PendingConfirmation {
		t.Fatalf("expected confirmed watchdog result, got wd=%+v err=%v", wdOK, err)
	}

	// Check after confirming reports no_op.
	stgNoop, err := mgr.Stage(context.Background(), srv.URL+"/manifest.json", ChannelStable)
	if err != nil || stgNoop.Outcome != "noop" {
		t.Fatalf("expected noop stage on current version, got stg=%+v err=%v", stgNoop, err)
	}

	cps, err := mgr.ListCheckpoints(10)
	if err != nil || len(cps) == 0 {
		t.Fatalf("expected checkpoints, got len=%d err=%v", len(cps), err)
	}
	assertProtectedFilesUnchanged(t, dataDir, protected)
}

func TestStageValidatorFailureCleansStagedBinary(t *testing.T) {
	signer := newTestSigner(t)
	dataDir := t.TempDir()
	v1 := []byte("v2.5.1")
	v2 := []byte("v2.6.0-bad")
	v2SHA := sha256Hex(v2)
	artName := fmt.Sprintf("synapse_2.6.0_%s_%s", runtime.GOOS, runtime.GOARCH)
	sums := fmt.Sprintf("%s  %s\n", v2SHA, artName)
	sig := signer.signBytes([]byte(sums), "version=2.6.0 channel=stable")

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/m":
			_ = json.NewEncoder(w).Encode(ChannelManifest{
				SchemaVersion: SchemaVersion,
				Channel:       ChannelStable,
				GeneratedAt:   "2026-12-26T12:00:00Z",
				Releases: []ChannelRelease{{
					Version:     "2.6.0",
					PublishedAt: "2026-12-26T11:00:00Z",
					SumsURL:     srv.URL + "/s",
					SumsSigURL:  srv.URL + "/g",
					Artifacts: []ChannelArtifact{{
						OS: runtime.GOOS, Arch: runtime.GOARCH, Name: artName,
						URL: srv.URL + "/b", SHA256: v2SHA, SizeBytes: int64(len(v2)),
					}},
				}},
			})
		case "/s":
			_, _ = w.Write([]byte(sums))
		case "/g":
			_, _ = w.Write(sig)
		case "/b":
			_, _ = w.Write(v2)
		}
	}))
	defer srv.Close()

	mgr, err := NewManager(Config{
		DataDir:           dataDir,
		Channel:           ChannelStable,
		KeyRing:           minisign.KeyRing{signer.msPub},
		AllowLoopbackHTTP: true,
		Validator: BinaryValidatorFunc(func(ctx context.Context, binPath, expectedVersion string) error {
			return errors.New("synthetic self-test failure")
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Bootstrap(context.Background(), SlotA, v1, "2.5.1", signer.msPub.KeyIDHex()); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Stage(context.Background(), srv.URL+"/m", ChannelStable); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected ErrCandidateValidation, got %v", err)
	}
	// Staged binary must be removed and active pointer unchanged.
	if _, err := os.Stat(filepath.Join(dataDir, RootDirName, "slots", "slot-b", BinaryName)); !os.IsNotExist(err) {
		t.Fatalf("expected failed staged binary to be deleted, stat err=%v", err)
	}
	st, err := mgr.Status()
	if err != nil || st.ActiveSlot != SlotA || st.StagedSlot != "" {
		t.Fatalf("expected clean state on slot a after failed validation, got %+v err=%v", st, err)
	}
}

func TestExecBinaryValidatorAndBootstrapFromExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell stub test requires POSIX /bin/sh")
	}
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "synapse-fake")
	script := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "synapse 2.6.0 (test)"
  exit 0
fi
if [ "$1" = "--data-dir" ] && [ "$3" = "--verify-audit" ]; then
  echo '{"valid":true,"total_entries":0,"head_hash":"","last_hash":""}'
  exit 0
fi
exit 1
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	val := &ExecBinaryValidator{}
	if err := val.Validate(context.Background(), fakeBin, "2.6.0"); err != nil {
		t.Fatalf("expected ExecBinaryValidator pass, got %v", err)
	}
	if err := val.Validate(context.Background(), fakeBin, "2.6.1"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected ErrCandidateValidation on version mismatch, got %v", err)
	}

	// Reject version prefix match (2.6.0 vs 2.6).
	if err := val.Validate(context.Background(), fakeBin, "2.6"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected ErrCandidateValidation on partial version match, got %v", err)
	}

	// Reject valid:false audit report.
	badAudit := filepath.Join(tmp, "synapse-bad-audit")
	badScript := `#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "synapse 2.6.0 (test)"
  exit 0
fi
echo '{"valid":false,"error":"broken"}'
exit 0
`
	if err := os.WriteFile(badAudit, []byte(badScript), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := val.Validate(context.Background(), badAudit, "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected ErrCandidateValidation on valid:false audit, got %v", err)
	}

	// BootstrapFromExecutable.
	dataDir := t.TempDir()
	mgr, err := NewManager(Config{DataDir: dataDir, Channel: ChannelStable})
	if err != nil {
		t.Fatal(err)
	}
	st, err := mgr.BootstrapFromExecutable(context.Background(), SlotA, fakeBin, "2.6.0")
	if err != nil {
		t.Fatalf("BootstrapFromExecutable failed: %v", err)
	}
	if st.ActiveSlot != SlotA || st.ActiveVersion != "2.6.0" || !strings.HasPrefix(st.ActiveSHA256, "") || len(st.ActiveSHA256) != 64 {
		t.Fatalf("unexpected bootstrap state: %+v", st)
	}
}
