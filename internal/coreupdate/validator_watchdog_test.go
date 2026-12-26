package coreupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

func TestValidatorAndHealthProberEdgeCases(t *testing.T) {
	val := &ExecBinaryValidator{}
	if err := val.Validate(context.Background(), "", "1.0.0"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected ErrCandidateValidation")
	}
	if err := val.Validate(context.Background(), "/nonexistent/synapse-missing", "1.0.0"); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected ErrCandidateValidation")
	}
	if runtime.GOOS != "windows" {
		tmp := t.TempDir()
		badJSONBin := filepath.Join(tmp, "bad-json")
		_ = os.WriteFile(badJSONBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'synapse 2.6.0'; exit 0; fi\necho 'not-json'\n"), 0o700)
		if err := val.Validate(context.Background(), badJSONBin, "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
			t.Fatalf("expected ErrCandidateValidation on bad audit JSON")
		}
		loudBin := filepath.Join(tmp, "loud")
		_ = os.WriteFile(loudBin, []byte("#!/bin/sh\nprintf '%0*d' 128 0\n"), 0o700)
		smallVal := &ExecBinaryValidator{MaxOutputBytes: 32}
		if err := smallVal.Validate(context.Background(), loudBin, "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
			t.Fatalf("expected ErrCandidateValidation on output overflow")
		}
		failAudit := filepath.Join(tmp, "fail-audit")
		_ = os.WriteFile(failAudit, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'synapse 2.6.0'; exit 0; fi\nexit 1\n"), 0o700)
		if err := val.Validate(context.Background(), failAudit, "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
			t.Fatalf("expected ErrCandidateValidation on --verify-audit exit 1")
		}
	}

	prober := &LoopbackHealthProber{AllowLoopbackHTTP: true, MaxResponseBytes: 256}
	if err := prober.Probe(context.Background(), "https://example.invalid/healthz", "2.6.0"); !errors.Is(err, ErrHealthCheckFailed) {
		t.Fatalf("expected non-loopback healthz rejected")
	}
	if err := prober.Probe(context.Background(), "http://10.0.0.1:8090/healthz", "2.6.0"); !errors.Is(err, ErrHealthCheckFailed) {
		t.Fatalf("expected non-loopback HTTP healthz rejected")
	}
	if err := prober.Probe(context.Background(), "http://[::ffff:127.0.0.1]:8090/healthz", "2.6.0"); !errors.Is(err, ErrHealthCheckFailed) {
		t.Fatalf("expected mapped IPv4 healthz rejected")
	}

	mode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "503":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "big":
			_, _ = w.Write([]byte(strings.Repeat("x", 512)))
		case "badjson":
			_, _ = w.Write([]byte("{"))
		case "badstatus":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "degraded", "service": "synapse-core", "version": "2.6.0"})
		case "badservice":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "other", "version": "2.6.0"})
		case "badver":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "synapse-core", "version": "2.5.1"})
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok", "service": "synapse-core", "version": "2.6.0"})
		}
	}))
	defer srv.Close()

	if err := prober.Probe(context.Background(), srv.URL, "2.6.0"); err != nil {
		t.Fatalf("expected ok probe, got %v", err)
	}
	for _, m := range []string{"503", "big", "badjson", "badstatus", "badservice", "badver"} {
		mode = m
		if err := prober.Probe(context.Background(), srv.URL, "2.6.0"); !errors.Is(err, ErrHealthCheckFailed) {
			t.Fatalf("mode %s: expected ErrHealthCheckFailed, got %v", m, err)
		}
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := prober.Probe(canceled, srv.URL, "2.6.0"); !errors.Is(err, ErrHealthCheckFailed) {
		t.Fatalf("expected ErrHealthCheckFailed on canceled context, got %v", err)
	}

	cb := &cappedBuffer{limit: 5}
	_, _ = cb.Write([]byte("abc"))
	_, _ = cb.Write([]byte("defgh"))
	_, _ = cb.Write([]byte("ij"))
	if !cb.overflow || cb.buf.String() != "abcde" {
		t.Fatalf("unexpected cappedBuffer state: overflow=%v buf=%q", cb.overflow, cb.buf.String())
	}
	t.Setenv("PATH", "")
	env := scrubbedValidatorEnv(t.TempDir())
	if len(env) != 3 || !strings.HasPrefix(env[0], "PATH=/usr/bin:/bin") {
		t.Fatalf("unexpected scrubbed env: %v", env)
	}
}

func TestExtraBranchCoverage(t *testing.T) {
	// dialPinnedLoopback canceled context during retry.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	loopLookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4(127, 0, 0, 1)}, nil
	}
	if _, err := dialPinnedLoopback(canceled, "tcp", "localhost:1", loopLookup, &net.Dialer{Timeout: 50 * time.Millisecond}); err == nil {
		t.Fatalf("expected error with canceled context")
	}

	// DownloadAndVerifyToTemp HTTP 500 on /sums and /sig.
	signer := newTestSigner(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			_, _ = w.Write([]byte("ok"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	opts := FetchOptions{AllowLoopbackHTTP: true, Timeout: 2 * time.Second}
	art := ChannelArtifact{OS: "linux", Arch: "amd64", Name: "synapse", URL: srv.URL + "/ok", SHA256: strings.Repeat("a", 64), SizeBytes: 2}
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, ChannelRelease{Version: "2.0.0", SumsURL: srv.URL + "/500", SumsSigURL: srv.URL + "/ok"}, art, minisign.KeyRing{signer.msPub}, opts); err == nil {
		t.Fatalf("expected error on /sums 500")
	}
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, ChannelRelease{Version: "2.0.0", SumsURL: srv.URL + "/ok", SumsSigURL: srv.URL + "/500"}, art, minisign.KeyRing{signer.msPub}, opts); err == nil {
		t.Fatalf("expected error on /sig 500")
	}

	// promoteTempInRoot missing temp file & readCurrentPointer slot-b regular file.
	if err := promoteTempInRoot(root, "missing.tmp", SlotA); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist promoting missing temp, got %v", err)
	}
	if err := writeCurrentPointer(root, SlotB); err != nil {
		t.Fatal(err)
	}
	if got, err := readCurrentPointer(root); err != nil || got != SlotB {
		t.Fatalf("expected SlotB from regular file pointer, got %q err=%v", got, err)
	}

	// isAllowedLoopbackHost rejects arbitrary hostnames and mapped IPv4.
	if isAllowedLoopbackHost("example.invalid") || isAllowedLoopbackHost("::ffff:127.0.0.1") {
		t.Fatalf("expected disallowed loopback hosts rejected")
	}

	// Stage with no matching platform -> ErrNoEligibleRelease.
	noPlatSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ChannelManifest{
			SchemaVersion: SchemaVersion, Channel: ChannelStable, GeneratedAt: "2026-12-26T12:00:00Z",
			Releases: []ChannelRelease{{
				Version: "2.0.0", PublishedAt: "2026-12-26T11:00:00Z", SumsURL: srv.URL + "/ok", SumsSigURL: srv.URL + "/ok",
				Artifacts: []ChannelArtifact{{OS: "plan9", Arch: "386", Name: "synapse", URL: srv.URL + "/ok", SHA256: strings.Repeat("a", 64), SizeBytes: 2}},
			}},
		})
	}))
	defer noPlatSrv.Close()
	dd := t.TempDir()
	mgr, _ := NewManager(Config{DataDir: dd, KeyRing: minisign.KeyRing{signer.msPub}, AllowLoopbackHTTP: true})
	_, _ = mgr.Bootstrap(context.Background(), SlotA, []byte("v1"), "1.0.0", "")
	if _, err := mgr.Check(context.Background(), noPlatSrv.URL, ""); !errors.Is(err, ErrNoEligibleRelease) {
		t.Fatalf("expected ErrNoEligibleRelease on Check, got %v", err)
	}
	if _, err := mgr.Stage(context.Background(), noPlatSrv.URL, ""); !errors.Is(err, ErrNoEligibleRelease) {
		t.Fatalf("expected ErrNoEligibleRelease on Stage, got %v", err)
	}

	// ConfirmOrRollback on valid server and Stage with ErrCandidateValidation passthrough.
	payload := []byte("v2")
	sha := sha256Hex(payload)
	sums := fmt.Sprintf("%s  synapse\n", sha)
	sig := signer.signBytes([]byte(sums), "version=2.0.0 channel=stable")
	var valSrv *httptest.Server
	valSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/m":
			_ = json.NewEncoder(w).Encode(ChannelManifest{
				SchemaVersion: SchemaVersion, Channel: ChannelStable, GeneratedAt: "2026-12-26T12:00:00Z",
				Releases: []ChannelRelease{{
					Version: "2.0.0", PublishedAt: "2026-12-26T11:00:00Z", SumsURL: valSrv.URL + "/s", SumsSigURL: valSrv.URL + "/g",
					Artifacts: []ChannelArtifact{{OS: runtime.GOOS, Arch: runtime.GOARCH, Name: "synapse", URL: valSrv.URL + "/b", SHA256: sha, SizeBytes: int64(len(payload))}},
				}},
			})
		case "/s":
			_, _ = w.Write([]byte(sums))
		case "/g":
			_, _ = w.Write(sig)
		case "/b":
			_, _ = w.Write(payload)
		}
	}))
	defer valSrv.Close()
	dd2 := t.TempDir()
	m2, _ := NewManager(Config{
		DataDir: dd2, KeyRing: minisign.KeyRing{signer.msPub}, AllowLoopbackHTTP: true,
		Validator: BinaryValidatorFunc(func(ctx context.Context, binPath, ver string) error { return ErrCandidateValidation }),
	})
	_, _ = m2.Bootstrap(context.Background(), SlotA, []byte("v1"), "1.0.0", "")
	if _, err := m2.Stage(context.Background(), valSrv.URL+"/m", ""); !errors.Is(err, ErrCandidateValidation) {
		t.Fatalf("expected direct ErrCandidateValidation passthrough, got %v", err)
	}
}

func TestFetchControlCheckAndRemainingBranches(t *testing.T) {
	ctrlHTTP := makeFetchControlCheck(true, "http", true)
	if err := ctrlHTTP("tcp", "127.0.0.1:8080", nil); err != nil {
		t.Fatalf("expected loopback allowed, got %v", err)
	}
	for _, bad := range []string{"0.0.0.0:8080", "169.254.169.254:80", "no-port", "[::ffff:127.0.0.1]:8080", "10.0.0.1:8080"} {
		if err := ctrlHTTP("tcp", bad, nil); !errors.Is(err, ErrInsecureTransport) {
			t.Fatalf("expected ErrInsecureTransport for %q, got %v", bad, err)
		}
	}
	ctrlHTTPS := makeFetchControlCheck(false, "https", false)
	if err := ctrlHTTPS("tcp", "10.0.0.1:443", nil); err != nil {
		t.Fatalf("expected private RFC1918 HTTPS allowed, got %v", err)
	}
	if _, err := ValidateFetchURL("://bad-url", true); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on malformed URL, got %v", err)
	}
	if _, err := ValidateFetchURL("http://127.0.0.1:8080/ok", true); err != nil {
		t.Fatalf("expected loopback ok, got %v", err)
	}
	if _, err := ValidateFetchURL("https://example.invalid/ok", false); err != nil {
		t.Fatalf("expected https ok, got %v", err)
	}
	d := t.TempDir()
	_ = os.Mkdir(filepath.Join(d, "dirfile"), 0o700)
	r, _ := os.OpenRoot(d)
	defer r.Close()
	if err := writeFileAtomicInRoot(r, "dirfile", []byte("x"), 0o600); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation overwriting directory, got %v", err)
	}
	if runtime.GOOS != "windows" {
		trailing := filepath.Join(d, "trailing-audit")
		_ = os.WriteFile(trailing, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo 'synapse 2.6.0'; exit 0; fi\necho '{\"valid\":true} {}'\n"), 0o700)
		val := &ExecBinaryValidator{}
		if err := val.Validate(context.Background(), trailing, "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
			t.Fatalf("expected ErrCandidateValidation on trailing JSON")
		}
		badVer := filepath.Join(d, "bad-ver")
		_ = os.WriteFile(badVer, []byte("#!/bin/sh\nexit 1\n"), 0o700)
		if err := val.Validate(context.Background(), badVer, "2.6.0"); !errors.Is(err, ErrCandidateValidation) {
			t.Fatalf("expected ErrCandidateValidation on --version exit 1")
		}
	}
}

func TestFinalBranchCoverage(t *testing.T) {
	// Symlinked dataDir fails withLockedRoot via Bootstrap.
	symLink := filepath.Join(t.TempDir(), "sym-dd")
	_ = os.Symlink(t.TempDir(), symLink)
	mSym, _ := NewManager(Config{DataDir: symLink})
	if _, err := mSym.Bootstrap(context.Background(), SlotA, []byte("x"), "1.0.0", ""); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlinked dataDir Bootstrap, got %v", err)
	}
	// Missing update-state.json inside existing core-updates dir returns ErrStateMissing.
	dd := t.TempDir()
	cr, _ := ensureLayout(dd)
	if _, err := readUpdateState(cr); !errors.Is(err, ErrStateMissing) {
		t.Fatalf("expected ErrStateMissing, got %v", err)
	}
	cr.Close()
	// SelectRelease with direct-struct invalid MinVersion returns ErrInvalidManifest.
	badMin := ChannelManifest{
		SchemaVersion: SchemaVersion, Channel: ChannelStable,
		Releases: []ChannelRelease{{
			Version: "2.0.0", MinVersion: "not-semver",
			Artifacts: []ChannelArtifact{{OS: "linux", Arch: "amd64", Name: "synapse", URL: "https://example.invalid/b", SHA256: strings.Repeat("a", 64), SizeBytes: 1}},
		}},
	}
	if _, _, err := SelectRelease(badMin, ChannelStable, "1.0.0", "linux", "amd64"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on invalid MinVersion in SelectRelease, got %v", err)
	}
	// isSafeSingleName edge cases.
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "a\x7fb", "a..b"} {
		if isSafeSingleName(bad) {
			t.Fatalf("expected %q unsafe", bad)
		}
	}
	// isSafeArtifactName edge cases.
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "a b", "a\x00b", "a\x7fb"} {
		if isSafeArtifactName(bad) {
			t.Fatalf("expected artifact %q unsafe", bad)
		}
	}
	// LoopbackHealthProber default timeout against invalid scheme & closed loopback port.
	prober := &LoopbackHealthProber{AllowLoopbackHTTP: true}
	if err := prober.Probe(context.Background(), "http://127.0.0.1:0/healthz", "1.0.0"); !errors.Is(err, ErrHealthCheckFailed) {
		t.Fatalf("expected ErrHealthCheckFailed on port 0, got %v", err)
	}
	// ParseChannelManifest valid SemVer with build metadata + comparePreIdent numeric vs alpha.
	if v, err := ParseSemVer("1.2.3+build.42"); err != nil || v.Build != "build.42" {
		t.Fatalf("unexpected build metadata parse: %+v err=%v", v, err)
	}
	if cmp, err := CompareVersions("1.0.0-1", "1.0.0-alpha"); err != nil || cmp >= 0 {
		t.Fatalf("expected numeric prerelease < alpha, got %d err=%v", cmp, err)
	}
	if cmp, err := CompareVersions("1.0.0-alpha", "1.0.0-1"); err != nil || cmp <= 0 {
		t.Fatalf("expected alpha prerelease > numeric, got %d err=%v", cmp, err)
	}
	// Acquire lock fails cleanly with ErrLockBusy while another holder holds flock.
	cr2, _ := ensureLayout(dd)
	defer cr2.Close()
	heldUnlock, err := acquireFileLock(cr2, time.Now().UTC())
	if err != nil {
		t.Fatalf("expected initial lock acquire ok, got %v", err)
	}
	if _, err := acquireFileLock(cr2, time.Now().UTC()); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("expected ErrLockBusy on held flock, got %v", err)
	}
	heldUnlock()
	// Manager.Confirm on valid pending=true clears flag.
	st := UpdateState{Channel: ChannelStable, ActiveSlot: SlotA, ActiveVersion: "1.0.0", ActiveSHA256: strings.Repeat("a", 64), PendingConfirmation: true, UpdatedAt: "2026-12-26T12:00:00Z"}
	_ = writeCurrentPointer(cr2, SlotA)
	_ = writeUpdateState(cr2, st)
	mgr, _ := NewManager(Config{DataDir: dd})
	got, err := mgr.Confirm(context.Background())
	if err != nil || got.PendingConfirmation {
		t.Fatalf("expected Confirm to clear PendingConfirmation, got %+v err=%v", got, err)
	}
	// SelectRelease with direct-struct invalid release version.
	badVerManifest := ChannelManifest{
		SchemaVersion: SchemaVersion, Channel: ChannelStable,
		Releases: []ChannelRelease{{
			Version:   "bad",
			Artifacts: []ChannelArtifact{{OS: "linux", Arch: "amd64", Name: "synapse"}},
		}},
	}
	if _, _, err := SelectRelease(badVerManifest, ChannelStable, "1.0.0", "linux", "amd64"); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected ErrInvalidManifest on bad release version, got %v", err)
	}
}
