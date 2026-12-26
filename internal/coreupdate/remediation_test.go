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
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFlockConcurrentMutualExclusion(t *testing.T) {
	dataDir := t.TempDir()
	coreRoot, err := ensureLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer coreRoot.Close()

	var wg sync.WaitGroup
	var won, busy, other atomic.Int32
	start := make(chan struct{})
	const workers = 8
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			unlock, err := acquireFileLock(coreRoot, time.Now().UTC())
			if err == nil {
				won.Add(1)
				time.Sleep(40 * time.Millisecond)
				unlock()
				return
			}
			if errors.Is(err, ErrLockBusy) {
				busy.Add(1)
				return
			}
			other.Add(1)
		}()
	}
	close(start)
	wg.Wait()
	if other.Load() != 0 || won.Load() != 1 || busy.Load() != workers-1 {
		t.Fatalf("unexpected flock contention result: won=%d busy=%d other=%d", won.Load(), busy.Load(), other.Load())
	}

	// Persistent lockfile keeps its exact inode across lock/unlock cycles.
	lockPath := filepath.Join(dataDir, RootDirName, LockFileName)
	beforeFI, err := os.Lstat(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := acquireFileLock(coreRoot, time.Now().UTC())
	if err != nil {
		t.Fatalf("expected re-acquire success, got %v", err)
	}
	unlock()
	afterFI, err := os.Lstat(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeFI, afterFI) {
		t.Fatalf("expected persistent lockfile inode preserved across unlock")
	}
}

func TestConfirmOrRollbackCASAbortsOnMidProbeMutation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		probeErr error
	}{
		{"confirm_path", nil},
		{"rollback_path", errors.New("probe failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			v1 := []byte("v1")
			v2 := []byte("v2")
			var mgr *Manager
			var mutated atomic.Bool
			mgr, err := NewManager(Config{
				DataDir:           dataDir,
				AllowLoopbackHTTP: true,
				PollInterval:      5 * time.Millisecond,
				HealthProber: HealthProberFunc(func(ctx context.Context, _ string, _ string) error {
					if mutated.CompareAndSwap(false, true) {
						// Mutate active tuple mid-probe so CAS MUST abort without clobbering.
						cr, err := ensureLayout(dataDir)
						if err != nil {
							return err
						}
						st, err := readUpdateState(cr)
						if err != nil {
							cr.Close()
							return err
						}
						st.ActiveVersion = "2.7.0"
						st.PendingConfirmation = false
						_ = writeUpdateState(cr, st)
						cr.Close()
					}
					return tc.probeErr
				}),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mgr.Bootstrap(context.Background(), SlotA, v1, "2.5.0", ""); err != nil {
				t.Fatal(err)
			}
			cr, _ := ensureLayout(dataDir)
			_ = os.WriteFile(filepath.Join(dataDir, RootDirName, "slots", "slot-b", BinaryName), v2, 0o700)
			st, _ := mgr.Status()
			st.StagedSlot, st.StagedVersion, st.StagedSHA256 = SlotB, "2.6.0", sha256Hex(v2)
			_ = writeUpdateState(cr, st)
			cr.Close()
			if _, err := mgr.Apply(context.Background()); err != nil {
				t.Fatal(err)
			}

			_, wdErr := mgr.ConfirmOrRollback(context.Background(), "http://127.0.0.1:8090/healthz", 30*time.Millisecond)
			if !errors.Is(wdErr, ErrCorruptState) {
				t.Fatalf("expected ErrCorruptState CAS conflict for %s, got %v", tc.name, wdErr)
			}
			after, err := mgr.Status()
			if err != nil {
				t.Fatal(err)
			}
			if after.ActiveSlot != SlotB || after.ActiveVersion != "2.7.0" || after.PendingConfirmation {
				t.Fatalf("CAS abort must not overwrite concurrent state, got %+v", after)
			}
		})
	}
}

func TestLoopbackHealthProberHTTPSLoopbackAndVersionPrefix(t *testing.T) {
	// HTTPS localhost resolving to non-loopback or mixed DNS MUST be rejected.
	for _, tc := range []struct {
		name string
		ips  []net.IP
	}{
		{"non_loopback", []net.IP{net.IPv4(93, 184, 216, 34)}},
		{"mixed", []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4(93, 184, 216, 34)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ips := tc.ips
			prober := &LoopbackHealthProber{
				AllowLoopbackHTTP: false,
				Timeout:           2 * time.Second,
				LookupIP: func(ctx context.Context, host string) ([]net.IP, error) {
					return ips, nil
				},
			}
			err := prober.Probe(context.Background(), "https://localhost:8443/healthz", "2.6.0")
			if !errors.Is(err, ErrHealthCheckFailed) || !errors.Is(err, ErrInsecureTransport) {
				t.Fatalf("expected ErrHealthCheckFailed+ErrInsecureTransport for %s, got %v", tc.name, err)
			}
		})
	}

	// Leading 'v' normalization between payload.Version and expectedVersion.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":  "ok",
			"service": "synapse-core",
			"version": "v2.6.0",
		})
	}))
	defer srv.Close()
	prober := &LoopbackHealthProber{AllowLoopbackHTTP: true, Timeout: 2 * time.Second}
	if err := prober.Probe(context.Background(), srv.URL, "2.6.0"); err != nil {
		t.Fatalf("expected leading 'v' normalized match, got %v", err)
	}
}

func TestVerifyTrustedCommentHardening(t *testing.T) {
	// Missing channel= when expectedChannel != "" and requireSignedComment == true.
	if err := verifyTrustedComment("version=2.6.0", "2.6.0", ChannelStable, true); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected missing channel= rejected, got %v", err)
	}
	// Unexpected channel= when expectedChannel == "" and requireSignedComment == true.
	if err := verifyTrustedComment("version=2.6.0 channel=beta", "2.6.0", "", true); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected unexpected channel= rejected, got %v", err)
	}
	// Allowed when expectedChannel == "" and no channel= present.
	if err := verifyTrustedComment("version=2.6.0", "2.6.0", "", true); err != nil {
		t.Fatalf("expected version-only comment accepted when expectedChannel empty, got %v", err)
	}
	// Vertical tab (\v) and form feed (\f) separators work.
	if err := verifyTrustedComment("version=2.6.0\vchannel=stable\fextra=1", "2.6.0", ChannelStable, true); err != nil {
		t.Fatalf("expected \\v/\\f separators accepted, got %v", err)
	}
	if err := verifyTrustedComment("version=2.6.0\vchannel=beta", "2.6.0", ChannelStable, true); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected mismatched channel after \\v rejected, got %v", err)
	}
}

func TestURLErrorSanitizationAndRollbackReason(t *testing.T) {
	const reqSecret = "REQ_SECRET_TOKEN_123"
	const redirSecret = "REDIR_SECRET_TOKEN_456"

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/next?redir="+redirSecret, http.StatusFound)
	}))
	defer redir.Close()

	_, err := FetchChannelManifest(context.Background(), redir.URL+"/m?tok="+reqSecret, FetchOptions{
		AllowLoopbackHTTP: true,
		Timeout:           2 * time.Second,
	})
	if !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked, got %v", err)
	}
	if strings.Contains(err.Error(), reqSecret) || strings.Contains(err.Error(), redirSecret) {
		t.Fatalf("secret leaked in FetchChannelManifest error: %v", err)
	}

	// Verify sanitizeHTTPError preserves sentinels and drops URLs for generic failures.
	for _, s := range []error{ErrRedirectBlocked, ErrInsecureTransport, context.DeadlineExceeded, context.Canceled} {
		ue := &url.Error{Op: "Get", URL: "https://example.invalid/x?tok=" + reqSecret, Err: s}
		got := sanitizeHTTPError(ue, ErrHealthCheckFailed)
		if !errors.Is(got, s) || !errors.Is(got, ErrHealthCheckFailed) || strings.Contains(got.Error(), reqSecret) {
			t.Fatalf("sanitizeHTTPError(%v) bad result: %v", s, got)
		}
	}
	genericUE := &url.Error{Op: "Get", URL: "https://example.invalid/x?tok=" + reqSecret, Err: errors.New("boom")}
	if got := sanitizeHTTPError(genericUE, ErrHealthCheckFailed); strings.Contains(got.Error(), reqSecret) || !errors.Is(got, ErrHealthCheckFailed) {
		t.Fatalf("expected sanitized generic url.Error, got %v", got)
	}
	if got := sanitizeHTTPError(genericUE, nil); strings.Contains(got.Error(), reqSecret) {
		t.Fatalf("expected sanitized generic url.Error without fallback, got %v", got)
	}

	// Watchdog must not persist query tokens from *url.Error into LastRollbackReason.
	dataDir := t.TempDir()
	v1, v2 := []byte("v1"), []byte("v2")
	mgr, _ := NewManager(Config{
		DataDir:           dataDir,
		AllowLoopbackHTTP: true,
		PollInterval:      5 * time.Millisecond,
		HealthProber: HealthProberFunc(func(ctx context.Context, u, ver string) error {
			return &url.Error{Op: "Get", URL: u, Err: ErrRedirectBlocked}
		}),
	})
	_, _ = mgr.Bootstrap(context.Background(), SlotA, v1, "2.5.0", "")
	cr, _ := ensureLayout(dataDir)
	_ = os.WriteFile(filepath.Join(dataDir, RootDirName, "slots", "slot-b", BinaryName), v2, 0o700)
	st, _ := mgr.Status()
	st.StagedSlot, st.StagedVersion, st.StagedSHA256 = SlotB, "2.6.0", sha256Hex(v2)
	_ = writeUpdateState(cr, st)
	cr.Close()
	_, _ = mgr.Apply(context.Background())

	wd, wdErr := mgr.ConfirmOrRollback(context.Background(), redir.URL+"/healthz?tok="+reqSecret, 25*time.Millisecond)
	if !errors.Is(wdErr, ErrHealthCheckFailed) || !wd.RolledBack {
		t.Fatalf("expected rolled back on redirect, got wd=%+v err=%v", wd, wdErr)
	}
	if strings.Contains(wd.Reason, reqSecret) || strings.Contains(wd.State.LastRollbackReason, reqSecret) {
		t.Fatalf("secret token leaked into rollback reason: %q", wd.State.LastRollbackReason)
	}
}

func TestOversizedRollbackReasonAndTruncateUTF8(t *testing.T) {
	// Multi-byte rune truncation must never split a UTF-8 rune.
	s := strings.Repeat("ä", 300) // 2 bytes per rune -> 600 bytes
	got := truncateUTF8(s, maxRollbackReasonBytes)
	if len(got) > maxRollbackReasonBytes || !utf8.ValidString(got) {
		t.Fatalf("truncateUTF8 invalid: len=%d valid=%v", len(got), utf8.ValidString(got))
	}
	if truncateUTF8("abc", 0) != "" || truncateUTF8("", 10) != "" {
		t.Fatalf("truncateUTF8 empty edge broken")
	}

	dataDir := t.TempDir()
	v1, v2 := []byte("v1"), []byte("v2")
	mgr, _ := NewManager(Config{DataDir: dataDir, Channel: ChannelStable})
	_, _ = mgr.Bootstrap(context.Background(), SlotA, v1, "2.5.0", strings.Repeat("k", 200))
	st, _ := mgr.Status()
	if len(st.ActiveKeyID) != maxKeyIDBytes {
		t.Fatalf("expected ActiveKeyID capped at %d, got %d", maxKeyIDBytes, len(st.ActiveKeyID))
	}
	cr, _ := ensureLayout(dataDir)
	_ = os.WriteFile(filepath.Join(dataDir, RootDirName, "slots", "slot-b", BinaryName), v2, 0o700)
	st.StagedSlot, st.StagedVersion, st.StagedSHA256 = SlotB, "2.6.0", sha256Hex(v2)
	_ = writeUpdateState(cr, st)
	cr.Close()
	_, _ = mgr.Apply(context.Background())

	hugeReason := strings.Repeat("r", maxStateFileBytes+4096)
	rb, err := mgr.Rollback(context.Background(), hugeReason)
	if err != nil {
		t.Fatalf("Rollback with huge reason failed: %v", err)
	}
	if len(rb.Reason) != maxRollbackReasonBytes || len(rb.State.LastRollbackReason) != maxRollbackReasonBytes {
		t.Fatalf("expected reason capped at %d, got %d", maxRollbackReasonBytes, len(rb.Reason))
	}
	if _, err := mgr.Status(); err != nil {
		t.Fatalf("update-state.json unreadable after huge reason rollback: %v", err)
	}
}

func TestSplitBrainPointerDetection(t *testing.T) {
	dataDir := t.TempDir()
	mgr, _ := NewManager(Config{DataDir: dataDir, Channel: ChannelStable})
	if _, err := mgr.Bootstrap(context.Background(), SlotA, []byte("v1"), "2.5.0", ""); err != nil {
		t.Fatal(err)
	}
	cr, _ := ensureLayout(dataDir)
	defer cr.Close()

	ptr, err := readCurrentPointer(cr)
	if err != nil || ptr != SlotA {
		t.Fatalf("expected readCurrentPointer SlotA, got %q err=%v", ptr, err)
	}

	// Flip current pointer to SlotB while update-state.json says SlotA.
	if err := writeCurrentPointer(cr, SlotB); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Status(); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on split-brain Status, got %v", err)
	}
	if _, err := mgr.Confirm(context.Background()); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on split-brain Confirm, got %v", err)
	}

	// Remove current pointer while update-state.json still exists.
	_ = cr.Remove(CurrentPointerName)
	if _, err := mgr.Status(); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState on missing current pointer, got %v", err)
	}
}

func TestManifestValidationAndOverflowFixes(t *testing.T) {
	// uint64 overflow numeric prerelease comparison (len 20 > len 19).
	if cmp, err := CompareVersions("1.0.0-18446744073709551616", "1.0.0-9999999999999999999"); err != nil || cmp <= 0 {
		t.Fatalf("expected 20-digit prerelease > 19-digit prerelease, got %d err=%v", cmp, err)
	}

	digest := strings.Repeat("d", 64)
	// Duplicate (os, arch) artifact in one release rejected.
	dupPlat := fmt.Sprintf(`{"schema_version":"%s","channel":"stable","generated_at":"2026-12-26T12:00:00Z","releases":[{"version":"2.6.0","published_at":"2026-12-26T11:00:00Z","sums_url":"https://example.invalid/s","sums_sig_url":"https://example.invalid/g","artifacts":[{"os":"linux","arch":"amd64","name":"a1","url":"https://example.invalid/b1","sha256":"%s","size_bytes":10},{"os":"linux","arch":"amd64","name":"a2","url":"https://example.invalid/b2","sha256":"%s","size_bytes":10}]}]}`, SchemaVersion, digest, digest)
	if _, err := ParseChannelManifest([]byte(dupPlat)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on duplicate os/arch, got %v", err)
	}

	// min_version > version rejected.
	minGtVer := fmt.Sprintf(`{"schema_version":"%s","channel":"stable","generated_at":"2026-12-26T12:00:00Z","releases":[{"version":"2.6.0","min_version":"2.7.0","published_at":"2026-12-26T11:00:00Z","sums_url":"https://example.invalid/s","sums_sig_url":"https://example.invalid/g","artifacts":[{"os":"linux","arch":"amd64","name":"a1","url":"https://example.invalid/b1","sha256":"%s","size_bytes":10}]}]}`, SchemaVersion, digest)
	if _, err := ParseChannelManifest([]byte(minGtVer)); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on min_version > version, got %v", err)
	}

	// SelectRelease when cmp == 0 and curVer < minVer returns ErrMinVersionNotMet (not ErrDowngradeBlocked).
	eqMin := ChannelManifest{
		SchemaVersion: SchemaVersion,
		Channel:       ChannelStable,
		Releases: []ChannelRelease{{
			Version:    "2.6.0",
			MinVersion: "2.7.0",
			Artifacts:  []ChannelArtifact{{OS: "linux", Arch: "amd64", Name: "synapse", URL: "https://example.invalid/b", SHA256: digest, SizeBytes: 10}},
		}},
	}
	if _, _, err := SelectRelease(eqMin, ChannelStable, "2.6.0", "linux", "amd64"); !errors.Is(err, ErrMinVersionNotMet) {
		t.Fatalf("expected ErrMinVersionNotMet when cmp==0 and curVer<minVer, got %v", err)
	}
}

func TestLoudBinConcurrentOutputAndValidatorHardening(t *testing.T) {
	if runtime.GOOS != "windows" {
		tmp := t.TempDir()
		loudBin := filepath.Join(tmp, "loud-both")
		// Writes > 64 KiB to stdout and > 64 KiB to stderr concurrently (> 128 KiB combined).
		script := "#!/bin/sh\nawk 'BEGIN{for(i=0;i<7000;i++){print \"0123456789\"; print \"abcdefghij\" > \"/dev/stderr\"}}'\n"
		if err := os.WriteFile(loudBin, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		val := &ExecBinaryValidator{MaxOutputBytes: 4096, Timeout: 5 * time.Second}
		if err := val.Validate(context.Background(), loudBin, "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
			t.Fatalf("expected ErrCandidateValidation on loud combined output, got %v", err)
		}
	}

	// Verify scrubbedValidatorEnv strips empty and relative PATH entries.
	relEntry := "relative/bin"
	absDir := t.TempDir()
	t.Setenv("PATH", string(filepath.ListSeparator)+relEntry+string(filepath.ListSeparator)+"."+string(filepath.ListSeparator)+absDir)
	env := scrubbedValidatorEnv(t.TempDir())
	if env[0] != "PATH="+absDir {
		t.Fatalf("expected only absolute PATH entry %q, got %q", absDir, env[0])
	}

	// Verify isPathWithin catches nested dir and allows sibling dir.
	base := t.TempDir()
	nested := filepath.Join(base, "sub")
	sibling := t.TempDir()
	if !isPathWithin(nested, base) || isPathWithin(sibling, base) {
		t.Fatalf("isPathWithin unexpected result for nested/sibling")
	}
}
