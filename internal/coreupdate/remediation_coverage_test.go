package coreupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestBootstrapAndStageRevertOnStateWriteFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink overwrite test requires POSIX")
	}
	// Bootstrap reverts newly created current pointer when update-state.json write fails.
	dd1 := t.TempDir()
	cr1, err := ensureLayout(dd1)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink("/nonexistent-target", filepath.Join(dd1, RootDirName, StateFileName))
	cr1.Close()

	mgr1, _ := NewManager(Config{DataDir: dd1, Channel: ChannelStable})
	if _, err := mgr1.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", ""); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked state in Bootstrap, got %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dd1, RootDirName, CurrentPointerName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected current pointer removed after failed initial Bootstrap, got err=%v", err)
	}

	// Bootstrap restores previous current pointer when overwriting an existing slot fails.
	dd2 := t.TempDir()
	mgr2, _ := NewManager(Config{DataDir: dd2, Channel: ChannelStable})
	if _, err := mgr2.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", ""); err != nil {
		t.Fatal(err)
	}
	statePath2 := filepath.Join(dd2, RootDirName, StateFileName)
	_ = os.Remove(statePath2)
	_ = os.Symlink("/nonexistent-target", statePath2)
	if _, err := mgr2.Bootstrap(context.Background(), SlotB, []byte("v2"), "2.6.0", ""); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on overwrite Bootstrap, got %v", err)
	}
	cr2, _ := ensureLayout(dd2)
	gotPtr, err := readCurrentPointer(cr2)
	cr2.Close()
	if err != nil || gotPtr != SlotA {
		t.Fatalf("expected current pointer reverted to SlotA, got %q err=%v", gotPtr, err)
	}

	// Stage removes staged slot binary if writeUpdateState fails after validation.
	signer := newTestSigner(t)
	v2 := []byte("v2-stage")
	v2SHA := sha256Hex(v2)
	artName := fmt.Sprintf("synapse_2.6.0_%s_%s", runtime.GOOS, runtime.GOARCH)
	sums := fmt.Sprintf("%s  %s\n", v2SHA, artName)
	sig := signer.signBytes([]byte(sums), "version=2.6.0 channel=stable")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/m":
			_ = json.NewEncoder(w).Encode(ChannelManifest{
				SchemaVersion: SchemaVersion, Channel: ChannelStable, GeneratedAt: "2026-12-26T12:00:00Z",
				Releases: []ChannelRelease{{
					Version: "2.6.0", PublishedAt: "2026-12-26T11:00:00Z", SumsURL: srv.URL + "/s", SumsSigURL: srv.URL + "/g",
					Artifacts: []ChannelArtifact{{OS: runtime.GOOS, Arch: runtime.GOARCH, Name: artName, URL: srv.URL + "/b", SHA256: v2SHA, SizeBytes: int64(len(v2))}},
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

	dd3 := t.TempDir()
	mgr3, _ := NewManager(Config{
		DataDir:           dd3,
		Channel:           ChannelStable,
		KeyRing:           minisign.KeyRing{signer.msPub},
		AllowLoopbackHTTP: true,
		Validator: BinaryValidatorFunc(func(ctx context.Context, binPath, expectedVersion string) error {
			sp := filepath.Join(dd3, RootDirName, StateFileName)
			_ = os.Remove(sp)
			return os.Symlink("/nonexistent-target", sp)
		}),
	})
	if _, err := mgr3.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr3.Stage(context.Background(), srv.URL+"/m", ChannelStable); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation when Stage writeUpdateState fails, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dd3, RootDirName, "slots", "slot-b", BinaryName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged binary removed after writeUpdateState failure, got err=%v", err)
	}
}

func TestEdgeHelpersAndCoverageBranches(t *testing.T) {
	// isLoopbackIPAnswer branches.
	if isLoopbackIPAnswer(nil) || isLoopbackIPAnswer(net.IP{1, 2}) || isLoopbackIPAnswer(net.IPv4(10, 0, 0, 1)) {
		t.Fatalf("expected invalid/non-loopback IPs rejected")
	}
	if !isLoopbackIPAnswer(net.IP{127, 0, 0, 1}) || !isLoopbackIPAnswer(net.IPv6loopback) {
		t.Fatalf("expected IPv4 and IPv6 loopback accepted")
	}

	// sanitizeHTTPError branches.
	if sanitizeHTTPError(nil, ErrHealthCheckFailed) != nil {
		t.Fatalf("expected nil pass-through")
	}
	plain := errors.New("plain")
	if got := sanitizeHTTPError(plain, ErrHealthCheckFailed); !errors.Is(got, ErrHealthCheckFailed) || !errors.Is(got, plain) {
		t.Fatalf("expected non-url.Error wrapped with fallback, got %v", got)
	}
	if sanitizeHTTPError(plain, nil) != plain {
		t.Fatalf("expected non-url.Error pass-through with nil fallback")
	}
	emptyUE := &url.Error{Op: "", URL: "https://example.invalid/?tok=SECRET", Err: nil}
	if got := sanitizeHTTPError(emptyUE, ErrHealthCheckFailed); !errors.Is(got, ErrHealthCheckFailed) || strings.Contains(got.Error(), "SECRET") {
		t.Fatalf("unexpected empty *url.Error sanitize result: %v", got)
	}
	nestedUE := &url.Error{Op: "Get", URL: "https://example.invalid/a?tok=S1", Err: &url.Error{Op: "Dial", URL: "https://example.invalid/b?tok=S2", Err: ErrInsecureTransport}}
	if got := sanitizeHTTPError(nestedUE, nil); !errors.Is(got, ErrInsecureTransport) || strings.Contains(got.Error(), "S1") || strings.Contains(got.Error(), "S2") {
		t.Fatalf("unexpected nested *url.Error sanitize result: %v", got)
	}

	// isPathWithin / isAllDigits / writeUpdateState size cap.
	if isPathWithin("/tmp/a", "") || !isPathWithin("/tmp/a", "/tmp/a") {
		t.Fatalf("isPathWithin edge cases failed")
	}
	if isAllDigits("") {
		t.Fatalf("expected empty string not all digits")
	}
	dd := t.TempDir()
	cr, err := ensureLayout(dd)
	if err != nil {
		t.Fatal(err)
	}
	defer cr.Close()
	oversized := UpdateState{
		Channel:       ChannelStable,
		ActiveSlot:    SlotA,
		ActiveVersion: "2.5.0",
		ActiveSHA256:  strings.Repeat("a", 64),
		UpdatedAt:     strings.Repeat("u", maxStateFileBytes+10),
	}
	if err := writeUpdateState(cr, oversized); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on oversized encoded state, got %v", err)
	}

	// writeStreamAtomicInRoot cleans up temp file on reader failure.
	if err := writeStreamAtomicInRoot(cr, "never-created", failingReader{}, 0o600); err == nil {
		t.Fatalf("expected error from failingReader")
	}
	if _, err := cr.Lstat("never-created"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected target absent after reader failure")
	}

	// acquireFileLock rejects directory lockfile and tightens loose file mode to 0600.
	if runtime.GOOS != "windows" {
		lockPath := filepath.Join(dd, RootDirName, LockFileName)
		_ = os.Mkdir(lockPath, 0o700)
		if _, err := acquireFileLock(cr, time.Now().UTC()); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("expected ErrPathViolation for directory lockfile, got %v", err)
		}
		_ = os.Remove(lockPath)
		_ = os.WriteFile(lockPath, []byte("old"), 0o644)
		unlock, err := acquireFileLock(cr, time.Now().UTC())
		if err != nil {
			t.Fatalf("expected lock acquire ok on loose regular file, got %v", err)
		}
		fi, err := os.Lstat(lockPath)
		unlock()
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("expected lockfile chmodded to 0600, got mode=%v err=%v", fi.Mode().Perm(), err)
		}
	}

	// fetchBoundedBytes and Probe handle truncated body read error cleanly without leaking URL.
	truncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("short"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer truncSrv.Close()
	c := newFetchHTTPClient(2*time.Second, true, "http", true, nil)
	if _, err := fetchBoundedBytes(context.Background(), c, truncSrv.URL+"/x?tok=SECRET", 1024); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("expected sanitized read error on truncated response, got %v", err)
	}
	prober := &LoopbackHealthProber{AllowLoopbackHTTP: true, Timeout: 2 * time.Second}
	if err := prober.Probe(context.Background(), truncSrv.URL+"/h?tok=SECRET", "2.6.0"); !errors.Is(err, ErrHealthCheckFailed) || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("expected sanitized ErrHealthCheckFailed on truncated response, got %v", err)
	}

	// ConfirmOrRollback with missing PreviousSlot fails rollback cleanly with rollback_failed.
	ddRB := t.TempDir()
	mRB, _ := NewManager(Config{
		DataDir:           ddRB,
		AllowLoopbackHTTP: true,
		PollInterval:      5 * time.Millisecond,
		HealthProber:      HealthProberFunc(func(ctx context.Context, _, _ string) error { return errors.New("down") }),
	})
	_, _ = mRB.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", "")
	crRB, _ := ensureLayout(ddRB)
	stRB, _ := mRB.Status()
	stRB.PendingConfirmation = true
	_ = writeUpdateState(crRB, stRB)
	crRB.Close()
	wd, err := mRB.ConfirmOrRollback(context.Background(), "http://127.0.0.1:8090/healthz", 20*time.Millisecond)
	if !errors.Is(err, ErrHealthCheckFailed) || wd.Outcome != "rollback_failed" {
		t.Fatalf("expected rollback_failed when no previous slot, got wd=%+v err=%v", wd, err)
	}

	// confirmIfMatches and rollbackIfMatches reject split-brain state.
	crRB2, _ := ensureLayout(ddRB)
	_ = writeCurrentPointer(crRB2, SlotB)
	crRB2.Close()
	if _, err := mRB.confirmIfMatches(context.Background(), SlotA, "2.5.0", stRB.ActiveSHA256); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on confirmIfMatches split-brain, got %v", err)
	}
	if _, err := mRB.rollbackIfMatches(context.Background(), SlotA, "2.5.0", stRB.ActiveSHA256, "r"); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on rollbackIfMatches split-brain, got %v", err)
	}
}

func TestValidateUpdateStateContradictorySlots(t *testing.T) {
	sha := strings.Repeat("a", 64)
	base := UpdateState{
		Channel:       ChannelStable,
		ActiveSlot:    SlotA,
		ActiveVersion: "2.5.1",
		ActiveSHA256:  sha,
		UpdatedAt:     "2026-12-26T12:00:00Z",
	}
	cases := []struct {
		name string
		mut  func(*UpdateState)
	}{
		{"staged_eq_active", func(s *UpdateState) { s.StagedSlot, s.StagedVersion, s.StagedSHA256 = SlotA, "2.6.0", sha }},
		{"previous_eq_active", func(s *UpdateState) { s.PreviousSlot, s.PreviousVersion, s.PreviousSHA256 = SlotA, "2.4.0", sha }},
		{"orphan_staged_version", func(s *UpdateState) { s.StagedVersion = "2.6.0" }},
		{"orphan_staged_sha", func(s *UpdateState) { s.StagedSHA256 = sha }},
		{"orphan_staged_key", func(s *UpdateState) { s.StagedKeyID = "abc" }},
		{"orphan_staged_at", func(s *UpdateState) { s.StagedAt = "2026-12-26T12:00:00Z" }},
		{"orphan_previous_version", func(s *UpdateState) { s.PreviousVersion = "2.4.0" }},
		{"orphan_previous_sha", func(s *UpdateState) { s.PreviousSHA256 = sha }},
		{"orphan_previous_key", func(s *UpdateState) { s.PreviousKeyID = "abc" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := base
			tc.mut(&st)
			if err := validateUpdateState(st); !errors.Is(err, ErrCorruptState) {
				t.Fatalf("%s: expected ErrCorruptState, got %v", tc.name, err)
			}
		})
	}
}

func TestExtraRemediationBoundaries(t *testing.T) {
	// ExecBinaryValidator rejects ephemeral dir overlapping DataDir.
	val := &ExecBinaryValidator{DataDir: os.TempDir()}
	if err := val.Validate(context.Background(), "/nonexistent-bin", "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected ErrCandidateValidation when tmpDir inside DataDir, got %v", err)
	}

	// ensureLayout rejects empty path and regular file, and creates missing directory.
	if _, err := ensureLayout(""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty ensureLayout path")
	}
	regFile := filepath.Join(t.TempDir(), "not-dir")
	_ = os.WriteFile(regFile, []byte("x"), 0o600)
	if _, err := ensureLayout(regFile); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for regular file ensureLayout")
	}
	newDD := filepath.Join(t.TempDir(), "nested", "data")
	crNew, err := ensureLayout(newDD)
	if err != nil {
		t.Fatalf("expected ensureLayout to create missing dir, got %v", err)
	}
	defer crNew.Close()

	// readCurrentPointer rejects oversized regular file; hashFileInSlot rejects missing binary.
	_ = writeFileAtomicInRoot(crNew, CurrentPointerName, []byte(strings.Repeat("x", maxPointerFileBytes+10)), 0o600)
	if _, err := readCurrentPointer(crNew); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on oversized current pointer, got %v", err)
	}
	if _, err := hashFileInSlot(crNew, SlotA); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist hashing empty slot, got %v", err)
	}

	// Bootstrap fails cleanly if current pointer is an escaping symlink.
	if runtime.GOOS != "windows" {
		_ = crNew.Remove(CurrentPointerName)
		_ = os.Symlink("../../outside", filepath.Join(newDD, RootDirName, CurrentPointerName))
		mgrBadPtr, _ := NewManager(Config{DataDir: newDD, Channel: ChannelStable})
		if _, err := mgrBadPtr.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", ""); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("expected ErrPathViolation on escaping current symlink in Bootstrap, got %v", err)
		}
		_ = crNew.Remove(CurrentPointerName)
	}

	// verifyAndSwitchSlot fails cleanly when target slot binary is missing (Apply and Rollback).
	ddMiss := t.TempDir()
	mgrMiss, _ := NewManager(Config{DataDir: ddMiss, Channel: ChannelStable})
	_, _ = mgrMiss.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", "")
	crM, _ := ensureLayout(ddMiss)
	stM, _ := mgrMiss.Status()
	stM.StagedSlot, stM.StagedVersion, stM.StagedSHA256 = SlotB, "2.6.0", strings.Repeat("b", 64)
	_ = writeUpdateState(crM, stM)
	if _, err := mgrMiss.Apply(context.Background()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist on Apply with missing staged binary, got %v", err)
	}
	stM.StagedSlot, stM.StagedVersion, stM.StagedSHA256 = "", "", ""
	stM.PreviousSlot, stM.PreviousVersion, stM.PreviousSHA256 = SlotB, "2.4.0", strings.Repeat("b", 64)
	_ = writeUpdateState(crM, stM)
	crM.Close()
	if _, err := mgrMiss.Rollback(context.Background(), "r"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist on Rollback with missing previous binary, got %v", err)
	}

	// DownloadAndVerifyToTemp handles truncated artifact stream and artifact redirect without leaking token.
	signer := newTestSigner(t)
	payload := []byte("0123456789abcdef")
	sha := sha256Hex(payload)
	sums := fmt.Sprintf("%s  synapse\n", sha)
	sig := signer.signBytes([]byte(sums), "version=2.6.0 channel=stable")
	var artSrv *httptest.Server
	artSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			_, _ = w.Write([]byte(sums))
		case "/sig":
			_, _ = w.Write(sig)
		case "/redir":
			http.Redirect(w, r, artSrv.URL+"/sums?secret=REDIR_TOK", http.StatusFound)
		case "/trunc":
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("hi"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
		}
	}))
	defer artSrv.Close()
	opts := FetchOptions{AllowLoopbackHTTP: true, RequireSignedComment: true, Channel: ChannelStable, Timeout: 2 * time.Second}
	rel := ChannelRelease{Version: "2.6.0", SumsURL: artSrv.URL + "/sums", SumsSigURL: artSrv.URL + "/sig"}
	artRedir := ChannelArtifact{OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "synapse", URL: artSrv.URL + "/redir?tok=ART_TOK", SHA256: sha, SizeBytes: int64(len(payload))}
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), crNew, rel, artRedir, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrRedirectBlocked) || strings.Contains(err.Error(), "ART_TOK") || strings.Contains(err.Error(), "REDIR_TOK") {
		t.Fatalf("expected sanitized ErrRedirectBlocked on artifact redirect, got %v", err)
	}
	artTrunc := artRedir
	artTrunc.URL = artSrv.URL + "/trunc?tok=ART_TOK"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), crNew, rel, artTrunc, minisign.KeyRing{signer.msPub}, opts); err == nil || strings.Contains(err.Error(), "ART_TOK") {
		t.Fatalf("expected sanitized error on truncated artifact stream, got %v", err)
	}

	// SelectRelease invalid channel.
	if _, _, err := SelectRelease(ChannelManifest{}, "nightly", "1.0.0", "linux", "amd64"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest for invalid channel in SelectRelease, got %v", err)
	}

	// Manager returns ErrLockBusy when .update.lock is held.
	crMiss, _ := ensureLayout(ddMiss)
	unlockHeld, err := acquireFileLock(crMiss, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgrMiss.Confirm(context.Background()); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("expected ErrLockBusy from locked Manager op, got %v", err)
	}
	unlockHeld()
	crMiss.Close()

	// loadVerifiedStateLocked returns ErrPathViolation for escaping current symlink.
	if runtime.GOOS != "windows" {
		ptrPath := filepath.Join(ddMiss, RootDirName, CurrentPointerName)
		_ = os.Remove(ptrPath)
		_ = os.Symlink("../../escape", ptrPath)
		if _, err := mgrMiss.Status(); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("expected ErrPathViolation on escaping current symlink in Status, got %v", err)
		}
	}

	// ConfirmOrRollback handles context cancellation while sleeping between poll attempts.
	ddCan := t.TempDir()
	mgrCan, _ := NewManager(Config{
		DataDir:           ddCan,
		AllowLoopbackHTTP: true,
		PollInterval:      200 * time.Millisecond,
		HealthProber:      HealthProberFunc(func(ctx context.Context, _, _ string) error { return errors.New("not ready") }),
	})
	_, _ = mgrCan.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", "")
	crCan, _ := ensureLayout(ddCan)
	stCan, _ := mgrCan.Status()
	stCan.PendingConfirmation = true
	_ = writeUpdateState(crCan, stCan)
	crCan.Close()
	if wd, err := mgrCan.ConfirmOrRollback(context.Background(), "http://127.0.0.1:8090/healthz", 30*time.Millisecond); !errors.Is(err, ErrHealthCheckFailed) || wd.Outcome != "rollback_failed" {
		t.Fatalf("expected rollback_failed on poll cancel timeout, got wd=%+v err=%v", wd, err)
	}
}
