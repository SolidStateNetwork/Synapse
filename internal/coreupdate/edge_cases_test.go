package coreupdate

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
)

func TestFetchAndLoopbackEdgeCases(t *testing.T) {
	// Valid loopback DNS lookup succeeds and connects.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/big":
			_, _ = w.Write([]byte(strings.Repeat("x", MaxChannelManifestBytes+10)))
		case "/500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/ok":
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())

	okLookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
	}
	client := newFetchHTTPClient(2*time.Second, true, "http", true, okLookup)
	if _, err := fetchBoundedBytes(context.Background(), client, "http://localhost:"+port+"/ok", 64); err != nil {
		t.Fatalf("expected localhost lookup connect ok, got %v", err)
	}
	if _, err := fetchBoundedBytes(context.Background(), client, "http://localhost:"+port+"/500", 64); err == nil {
		t.Fatalf("expected error on HTTP 500")
	}
	if _, err := fetchBoundedBytes(context.Background(), client, "http://localhost:"+port+"/big", MaxChannelManifestBytes); !errors.Is(err, ErrDownloadTooLarge) {
		t.Fatalf("expected ErrDownloadTooLarge, got %v", err)
	}

	// Empty DNS result, DNS error, non-localhost hostname, bad address, mapped IPv4.
	emptyLookup := func(ctx context.Context, host string) ([]net.IP, error) { return nil, nil }
	errLookup := func(ctx context.Context, host string) ([]net.IP, error) { return nil, errors.New("dns down") }
	badIPLookup := func(ctx context.Context, host string) ([]net.IP, error) { return []net.IP{net.IPv4(0, 0, 0, 0)}, nil }
	for _, tc := range []struct {
		name   string
		addr   string
		lookup func(context.Context, string) ([]net.IP, error)
	}{
		{"empty_dns", "localhost:" + port, emptyLookup},
		{"err_dns", "localhost:" + port, errLookup},
		{"blocked_dns", "localhost:" + port, badIPLookup},
		{"non_localhost", "example.invalid:" + port, okLookup},
		{"bad_addr", "no-port", okLookup},
		{"mapped_literal", "[::ffff:127.0.0.1]:" + port, okLookup},
		{"non_loopback_literal", "10.0.0.1:" + port, okLookup},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := dialPinnedLoopback(context.Background(), "tcp", tc.addr, tc.lookup, &net.Dialer{Timeout: time.Second}); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}

	// HTTPS TLS client branch check with httptest.NewTLSServer.
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("tls-ok"))
	}))
	defer tlsSrv.Close()
	httpsClient := newFetchHTTPClient(2*time.Second, false, "https", false, nil)
	tr := httpsClient.Transport.(*http.Transport)
	tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
	if data, err := fetchBoundedBytes(context.Background(), httpsClient, tlsSrv.URL, 64); err != nil || string(data) != "tls-ok" {
		t.Fatalf("expected HTTPS dial success, got %q err=%v", string(data), err)
	}

	// Verify trusted comment conflicts and optional pass.
	if err := verifyTrustedComment("timestamp:1", "2.6.0", ChannelStable, false); err != nil {
		t.Fatalf("expected optional comment pass, got %v", err)
	}
	if err := verifyTrustedComment("version=2.6.0 version=2.6.1", "2.6.0", ChannelStable, true); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected conflict error on version=, got %v", err)
	}
	if err := verifyTrustedComment("version=2.6.0 channel=stable channel=beta", "2.6.0", ChannelStable, true); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected conflict error on channel=, got %v", err)
	}
	if err := verifyTrustedComment("version=2.5.0", "2.6.0", ChannelStable, false); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected mismatch error on version=, got %v", err)
	}

	// DownloadAndVerifyToTemp edge cases.
	signer := newTestSigner(t)
	payload := []byte("hello-bin")
	digest := sha256Hex(payload)
	sums := fmt.Sprintf("%s  synapse_bin\n", digest)
	sig := signer.signBytes([]byte(sums), "version=2.6.0 channel=stable")
	artSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			_, _ = w.Write([]byte(sums))
		case "/sig":
			_, _ = w.Write(sig)
		case "/badsig":
			_, _ = w.Write([]byte("not-a-minisig"))
		case "/bin":
			_, _ = w.Write(payload)
		case "/500":
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer artSrv.Close()
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	opts := FetchOptions{AllowLoopbackHTTP: true, Channel: ChannelStable, Timeout: 2 * time.Second}
	rel := ChannelRelease{Version: "2.6.0", SumsURL: artSrv.URL + "/sums", SumsSigURL: artSrv.URL + "/sig"}
	art := ChannelArtifact{OS: "linux", Arch: "amd64", Name: "synapse_bin", URL: artSrv.URL + "/bin", SHA256: digest, SizeBytes: int64(len(payload))}

	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), nil, rel, art, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for nil root, got %v", err)
	}
	badURLRel := rel
	badURLRel.SumsURL = "http://10.0.0.1/sums"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, badURLRel, art, minisign.KeyRing{signer.msPub}, opts); err == nil {
		t.Fatalf("expected bad sums URL rejected")
	}
	badSigURLRel := rel
	badSigURLRel.SumsSigURL = "http://10.0.0.1/sig"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, badSigURLRel, art, minisign.KeyRing{signer.msPub}, opts); err == nil {
		t.Fatalf("expected bad sig URL rejected")
	}
	badArt := art
	badArt.URL = "http://10.0.0.1/bin"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, badArt, minisign.KeyRing{signer.msPub}, opts); err == nil {
		t.Fatalf("expected bad art URL rejected")
	}
	badSigRel := rel
	badSigRel.SumsSigURL = artSrv.URL + "/badsig"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, badSigRel, art, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid on bad sig syntax, got %v", err)
	}
	art500 := art
	art500.URL = artSrv.URL + "/500"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, art500, minisign.KeyRing{signer.msPub}, opts); err == nil {
		t.Fatalf("expected error on artifact HTTP 500")
	}
	artWrongSize := art
	artWrongSize.SizeBytes = int64(len(payload)) + 5
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, artWrongSize, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch on wrong SizeBytes, got %v", err)
	}
	artUnlisted := art
	artUnlisted.Name = "missing_bin"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, artUnlisted, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for unlisted artifact, got %v", err)
	}
}

func TestJailLockAndSlotsEdgeCases(t *testing.T) {
	if otherSlot(SlotB) != SlotA || otherSlot(SlotA) != SlotB {
		t.Fatalf("otherSlot broken")
	}
	if _, err := openDataDirRoot(""); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig for empty dataDir, got %v", err)
	}
	regFile := filepath.Join(t.TempDir(), "not-a-dir")
	_ = os.WriteFile(regFile, []byte("x"), 0o600)
	if _, err := openDataDirRoot(regFile); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for regular file dataDir, got %v", err)
	}

	dataDir := t.TempDir()
	coreRoot, err := ensureLayout(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer coreRoot.Close()

	// openSubRoot guards.
	if _, err := openSubRoot(nil, "x", false); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	if _, err := openSubRoot(coreRoot, "../x", false); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for traversal")
	}
	if _, err := openSubRoot(coreRoot, "nonexistent", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist")
	}
	_ = os.Symlink(t.TempDir(), filepath.Join(dataDir, RootDirName, "symdir"))
	if _, err := openSubRoot(coreRoot, "symdir", false); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for symlink subdir")
	}
	_ = os.WriteFile(filepath.Join(dataDir, RootDirName, "filedir"), []byte("x"), 0o600)
	if _, err := openSubRoot(coreRoot, "filedir", false); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for non-dir")
	}

	// readRegularFileInRoot guards.
	if _, err := readRegularFileInRoot(coreRoot, "../x", 10); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation")
	}
	if _, err := readRegularFileInRoot(coreRoot, "symdir", 10); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation")
	}
	_ = os.WriteFile(filepath.Join(dataDir, RootDirName, "bigfile"), []byte(strings.Repeat("a", 20)), 0o600)
	if _, err := readRegularFileInRoot(coreRoot, "bigfile", 10); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState for oversized regular file, got %v", err)
	}

	// writeFileAtomicInRoot guards.
	if err := writeFileAtomicInRoot(coreRoot, "../bad", []byte("x"), 0o600); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation")
	}
	_ = os.Symlink("filedir", filepath.Join(dataDir, RootDirName, "symtarget"))
	if err := writeFileAtomicInRoot(coreRoot, "symtarget", []byte("x"), 0o600); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on existing symlink")
	}

	// promoteTempInRoot / removeSlotBinary / hashFileInSlot guards.
	if err := promoteTempInRoot(coreRoot, "tmp", "z"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	if err := promoteTempInRoot(coreRoot, "../tmp", SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation")
	}
	if err := promoteTempInRoot(coreRoot, "symtarget", SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for symlinked temp")
	}
	if err := removeSlotBinary(coreRoot, "z"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	if _, err := hashFileInSlot(coreRoot, "z"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	_ = os.Symlink("/etc/hosts", filepath.Join(dataDir, RootDirName, "slots", "slot-a", BinaryName))
	if _, err := hashFileInSlot(coreRoot, SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for symlinked slot binary, got %v", err)
	}
	_ = removeSlotBinary(coreRoot, SlotA)

	// writeCurrentPointer / readCurrentPointer guards.
	if err := writeCurrentPointer(coreRoot, "z"); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig")
	}
	_ = os.Symlink("slots/slot-a/synapse", filepath.Join(dataDir, RootDirName, CurrentPointerName))
	if got, err := readCurrentPointer(coreRoot); err != nil || got != SlotA {
		t.Fatalf("expected SlotA symlink read, got %q err=%v", got, err)
	}
	if err := writeCurrentPointer(coreRoot, SlotB); err != nil {
		t.Fatalf("expected replacing valid relative symlink allowed, got %v", err)
	}
	_ = coreRoot.Remove(CurrentPointerName)
	_ = os.Symlink("../../escape", filepath.Join(dataDir, RootDirName, CurrentPointerName))
	if err := writeCurrentPointer(coreRoot, SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation refusing to overwrite escaping symlink")
	}
	_ = coreRoot.Remove(CurrentPointerName)
	_ = os.Mkdir(filepath.Join(dataDir, RootDirName, CurrentPointerName), 0o700)
	if _, err := readCurrentPointer(coreRoot); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for directory current pointer")
	}
	if err := writeCurrentPointer(coreRoot, SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for directory current pointer on write")
	}
	_ = os.Remove(filepath.Join(dataDir, RootDirName, CurrentPointerName))

	// Lock contention, symlink lock, and stale lock recovery.
	now := time.Now().UTC()
	unlock, err := acquireFileLock(coreRoot, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquireFileLock(coreRoot, now); !errors.Is(err, ErrLockBusy) {
		t.Fatalf("expected ErrLockBusy, got %v", err)
	}
	unlock()

	// Persistent lockfile remains on disk after unlock and releases immediately regardless of PID content.
	lockPath := filepath.Join(dataDir, RootDirName, LockFileName)
	if fi, err := os.Lstat(lockPath); err != nil || !fi.Mode().IsRegular() {
		t.Fatalf("expected persistent regular lockfile after unlock, fi=%v err=%v", fi, err)
	}
	_ = os.WriteFile(lockPath, []byte(fmt.Sprintf("%d unheld\n", os.Getpid())), 0o600)
	unlock2, err := acquireFileLock(coreRoot, now)
	if err != nil {
		t.Fatalf("expected un-flocked lockfile to be acquirable immediately, got %v", err)
	}
	unlock2()
	_ = coreRoot.Remove(LockFileName)

	// Symlink lock rejected with ErrPathViolation.
	_ = os.Symlink("filedir", lockPath)
	if _, err := acquireFileLock(coreRoot, now); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation on symlink lock, got %v", err)
	}
	_ = coreRoot.Remove(LockFileName)

	// Extra branch coverage: dialPinnedLoopback closed port, FetchChannelManifest invalid URL,
	// default timeout client, control char name, removeSlotBinary/hashFileInSlot on empty root.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, closedPort, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()
	loopLookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
	}
	if _, err := dialPinnedLoopback(context.Background(), "tcp", "localhost:"+closedPort, loopLookup, &net.Dialer{Timeout: 200 * time.Millisecond}); err == nil {
		t.Fatalf("expected dial error on closed loopback port")
	}
	if _, err := FetchChannelManifest(context.Background(), "http://10.0.0.1/m.json", FetchOptions{AllowLoopbackHTTP: true}); err == nil {
		t.Fatalf("expected error on non-loopback HTTP manifest URL")
	}
	_ = newFetchHTTPClient(0, false, "https", false, nil)
	if isSafeSingleName("") || isSafeSingleName("bad\x01name") {
		t.Fatalf("expected unsafe single names rejected")
	}
	if isSafeArtifactName(".") || isSafeArtifactName("bad\x01art") {
		t.Fatalf("expected unsafe artifact names rejected")
	}
	if comparePreIdent("99999999999999999999999999", "99999999999999999999999998") <= 0 {
		t.Fatalf("expected overflow numeric prerelease lexicographic fallback")
	}
	emptyDir := t.TempDir()
	emptyRoot, err := os.OpenRoot(emptyDir)
	if err != nil {
		t.Fatal(err)
	}
	defer emptyRoot.Close()
	if err := removeSlotBinary(emptyRoot, SlotA); err != nil {
		t.Fatalf("expected nil removing from empty root, got %v", err)
	}
	if _, err := hashFileInSlot(emptyRoot, SlotA); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist hashing empty root, got %v", err)
	}
	if cps, err := listCheckpoints(emptyRoot, 5); err != nil || cps == nil || len(cps) != 0 {
		t.Fatalf("expected empty non-nil checkpoint slice on empty root, got %#v err=%v", cps, err)
	}
	if err := pruneCheckpoints(emptyRoot, 5); err != nil {
		t.Fatalf("expected nil pruning empty root, got %v", err)
	}
	if _, err := readRegularFileInRoot(emptyRoot, "missing", 10); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist reading missing file")
	}
	// Ensure writeFileAtomicInRoot overwrites existing regular file cleanly.
	if err := writeFileAtomicInRoot(emptyRoot, "state.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomicInRoot(emptyRoot, "state.json", []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Mkdir(filepath.Join(emptyDir, "slots"), 0o700)
	if err := removeSlotBinary(emptyRoot, SlotB); err != nil {
		t.Fatalf("expected nil removing missing slot dir, got %v", err)
	}
	if _, err := hashFileInSlot(emptyRoot, SlotB); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected ErrNotExist hashing missing slot dir, got %v", err)
	}
	// Symlinked subdirs in ensureLayout / state / checkpoints / promote / remove / hash.
	for _, sub := range []string{SlotsDirName, filepath.Join(SlotsDirName, "slot-a"), CheckpointsDirName} {
		tmp := t.TempDir()
		if sub != SlotsDirName && sub != CheckpointsDirName {
			_ = os.MkdirAll(filepath.Join(tmp, RootDirName, SlotsDirName), 0o700)
		} else {
			_ = os.MkdirAll(filepath.Join(tmp, RootDirName), 0o700)
		}
		_ = os.Symlink(t.TempDir(), filepath.Join(tmp, RootDirName, sub))
		if _, err := ensureLayout(tmp); !errors.Is(err, ErrPathViolation) {
			t.Fatalf("expected ErrPathViolation for symlinked %s, got %v", sub, err)
		}
	}
	// Symlinked slots dir rejects promoteTempInRoot, removeSlotBinary, hashFileInSlot.
	symRootDir := t.TempDir()
	_ = os.Symlink(t.TempDir(), filepath.Join(symRootDir, SlotsDirName))
	_ = os.Symlink(t.TempDir(), filepath.Join(symRootDir, CheckpointsDirName))
	_ = os.Symlink("/etc/hosts", filepath.Join(symRootDir, StateFileName))
	_ = os.WriteFile(filepath.Join(symRootDir, "cand.tmp"), []byte("x"), 0o600)
	symRoot, _ := os.OpenRoot(symRootDir)
	defer symRoot.Close()
	if err := promoteTempInRoot(symRoot, "cand.tmp", SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation promoting into symlinked slots")
	}
	if err := removeSlotBinary(symRoot, SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation removing from symlinked slots")
	}
	if _, err := hashFileInSlot(symRoot, SlotA); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation hashing symlinked slots")
	}
	if err := writeCheckpoint(symRoot, Checkpoint{ID: "chk-core-1"}); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation writing into symlinked checkpoints")
	}
	if err := pruneCheckpoints(symRoot, 1); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation pruning symlinked checkpoints")
	}
	if _, err := listCheckpoints(symRoot, 1); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation listing symlinked checkpoints")
	}
	if _, err := readUpdateState(symRoot); !errors.Is(err, ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation reading symlinked state")
	}
	if err := writeUpdateState(symRoot, UpdateState{}); !errors.Is(err, ErrCorruptState) {
		t.Fatalf("expected ErrCorruptState writing invalid state")
	}
	_ = json.Valid([]byte("{}"))
}
