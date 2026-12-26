package coreupdate

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
)

type testSigner struct {
	keyID uint64
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
	msPub minisign.PublicKey
}

func newTestSigner(t *testing.T) testSigner {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate ed25519 key: %v", err)
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		t.Fatalf("generate key id: %v", err)
	}
	keyID := binary.LittleEndian.Uint64(idBytes[:])
	wire := make([]byte, minisign.PublicKeyWireSize)
	copy(wire[0:2], minisign.AlgEd)
	binary.LittleEndian.PutUint64(wire[2:10], keyID)
	copy(wire[10:], pub)
	pubText := "untrusted comment: ephemeral test key\n" + base64.StdEncoding.EncodeToString(wire) + "\n"
	msPub, err := minisign.ParsePublicKey(pubText)
	if err != nil {
		t.Fatalf("parse ephemeral minisign pubkey: %v", err)
	}
	return testSigner{keyID: keyID, pub: pub, priv: priv, msPub: msPub}
}

func (s testSigner) signBytes(data []byte, trustedComment string) []byte {
	sig := ed25519.Sign(s.priv, data)
	primary := make([]byte, minisign.SignatureWireSize)
	copy(primary[0:2], minisign.AlgEd)
	binary.LittleEndian.PutUint64(primary[2:10], s.keyID)
	copy(primary[10:], sig)

	globalMsg := make([]byte, 0, len(sig)+len(trustedComment))
	globalMsg = append(globalMsg, sig...)
	globalMsg = append(globalMsg, []byte(trustedComment)...)
	globalSig := ed25519.Sign(s.priv, globalMsg)

	var b strings.Builder
	b.WriteString("untrusted comment: ephemeral test sig\n")
	b.WriteString(base64.StdEncoding.EncodeToString(primary))
	b.WriteString("\ntrusted comment: ")
	b.WriteString(trustedComment)
	b.WriteByte('\n')
	b.WriteString(base64.StdEncoding.EncodeToString(globalSig))
	b.WriteByte('\n')
	return []byte(b.String())
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestValidateFetchURL(t *testing.T) {
	okHTTPS := []string{
		"https://example.invalid/manifest.json",
		"https://10.0.0.5:8443/manifest.json",
		"https://192.168.1.10/SHA256SUMS.txt",
		"https://[fd00::1]:9443/bin",
		"https://127.0.0.1:8443/manifest.json",
	}
	for _, raw := range okHTTPS {
		if _, err := ValidateFetchURL(raw, false); err != nil {
			t.Fatalf("expected HTTPS URL %q allowed, got %v", raw, err)
		}
	}

	okLoopback := []string{
		"http://127.0.0.1:8080/m.json",
		"http://[::1]:8080/m.json",
		"http://localhost:8080/m.json",
		"http://LocalHost:8080/m.json",
	}
	for _, raw := range okLoopback {
		if _, err := ValidateFetchURL(raw, false); !errors.Is(err, ErrInsecureTransport) {
			t.Fatalf("expected ErrInsecureTransport without AllowLoopbackHTTP for %q, got %v", raw, err)
		}
		if _, err := ValidateFetchURL(raw, true); err != nil {
			t.Fatalf("expected loopback HTTP allowed for %q, got %v", raw, err)
		}
	}

	blocked := []string{
		"",
		"ftp://example.invalid/m.json",
		"https://user:pass@example.invalid/m.json",
		"https://example.invalid/m.json#frag",
		"https://example.invalid/m.json#",
		"https://[fe80::1%25eth0]/m.json",
		"https://[::ffff:127.0.0.1]:8443/m.json",
		"http://[::ffff:127.0.0.1]:8080/m.json",
		"http://localhost.:8080/m.json",
		"http://10.0.0.5:8080/m.json",
		"http://example.invalid/m.json",
		"http://0.0.0.0:8080/m.json",
		"https://169.254.169.254/latest/meta-data",
		"https://224.0.0.1/m.json",
	}
	for _, raw := range blocked {
		if _, err := ValidateFetchURL(raw, true); err == nil {
			t.Fatalf("expected URL %q rejected, got nil", raw)
		}
	}
}

func TestLoopbackMixedDNSRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	mixedLookup := func(ctx context.Context, host string) ([]net.IP, error) {
		return []net.IP{net.IPv4(127, 0, 0, 1), net.IPv4(93, 184, 216, 34)}, nil
	}
	client := newFetchHTTPClient(2*time.Second, true, "http", true, mixedLookup)
	_, err := client.Get("http://localhost:" + port + "/m.json")
	if !errors.Is(err, ErrInsecureTransport) {
		t.Fatalf("expected ErrInsecureTransport for mixed DNS, got %v", err)
	}
}

func TestFetchRedirectBlocked(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redir.Close()

	_, err := FetchChannelManifest(context.Background(), redir.URL, FetchOptions{
		AllowLoopbackHTTP: true,
		Timeout:           2 * time.Second,
	})
	if !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked, got %v", err)
	}
}

func TestDownloadAndVerifyToTempSuccessAndPreStagingGate(t *testing.T) {
	signer := newTestSigner(t)
	payload := []byte("#!/bin/sh\necho synapse 2.6.0\n")
	digest := sha256Hex(payload)
	sums := fmt.Sprintf("%s  synapse_2.6.0_linux_amd64\n", digest)
	sig := signer.signBytes([]byte(sums), "version=2.6.0\tchannel=stable")

	var artifactHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			_, _ = w.Write([]byte(sums))
		case "/sig":
			_, _ = w.Write(sig)
		case "/bin":
			artifactHits.Add(1)
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	rel := ChannelRelease{
		Version:    "2.6.0",
		SumsURL:    srv.URL + "/sums",
		SumsSigURL: srv.URL + "/sig",
	}
	art := ChannelArtifact{
		OS:        "linux",
		Arch:      "amd64",
		Name:      "synapse_2.6.0_linux_amd64",
		URL:       srv.URL + "/bin",
		SHA256:    strings.ToUpper(digest),
		SizeBytes: int64(len(payload)),
	}
	opts := FetchOptions{
		AllowLoopbackHTTP:    true,
		RequireSignedComment: true,
		Channel:              ChannelStable,
		Timeout:              5 * time.Second,
	}

	tmpName, gotSHA, gotKeyID, err := DownloadAndVerifyToTemp(context.Background(), root, rel, art, minisign.KeyRing{signer.msPub}, opts)
	if err != nil {
		t.Fatalf("DownloadAndVerifyToTemp failed: %v", err)
	}
	if gotSHA != digest || gotKeyID != signer.msPub.KeyIDHex() || tmpName == "" {
		t.Fatalf("unexpected result: tmp=%q sha=%q key=%q", tmpName, gotSHA, gotKeyID)
	}
	if artifactHits.Load() != 1 {
		t.Fatalf("expected 1 artifact hit, got %d", artifactHits.Load())
	}
	if _, err := root.Lstat(tmpName); err != nil {
		t.Fatalf("expected temp file to exist: %v", err)
	}
	_ = root.Remove(tmpName)

	// Empty KeyRing must fail before touching server.
	artifactHits.Store(0)
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, art, nil, opts); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for empty keyring, got %v", err)
	}

	// Bad signature MUST block BEFORE touching /bin.
	otherSigner := newTestSigner(t)
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, art, minisign.KeyRing{otherSigner.msPub}, opts); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for wrong key, got %v", err)
	}
	if artifactHits.Load() != 0 {
		t.Fatalf("artifact URL MUST NOT be requested when signature fails, got %d hits", artifactHits.Load())
	}

	// Missing version= comment when RequireSignedComment=true must fail.
	noCommentSig := signer.signBytes([]byte(sums), "timestamp:123")
	srvNoComment := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			_, _ = w.Write([]byte(sums))
		case "/sig":
			_, _ = w.Write(noCommentSig)
		case "/bin":
			artifactHits.Add(1)
			_, _ = w.Write(payload)
		}
	}))
	defer srvNoComment.Close()
	relNC := ChannelRelease{Version: "2.6.0", SumsURL: srvNoComment.URL + "/sums", SumsSigURL: srvNoComment.URL + "/sig"}
	artNC := art
	artNC.URL = srvNoComment.URL + "/bin"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, relNC, artNC, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid when version= comment missing, got %v", err)
	}
	if artifactHits.Load() != 0 {
		t.Fatalf("artifact URL MUST NOT be requested when trusted comment fails")
	}

	// Mismatched channel= comment must fail.
	wrongChanSig := signer.signBytes([]byte(sums), "version=2.6.0 channel=beta")
	srvWrongChan := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			_, _ = w.Write([]byte(sums))
		case "/sig":
			_, _ = w.Write(wrongChanSig)
		case "/bin":
			artifactHits.Add(1)
			_, _ = w.Write(payload)
		}
	}))
	defer srvWrongChan.Close()
	relWC := ChannelRelease{Version: "2.6.0", SumsURL: srvWrongChan.URL + "/sums", SumsSigURL: srvWrongChan.URL + "/sig"}
	artWC := art
	artWC.URL = srvWrongChan.URL + "/bin"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, relWC, artWC, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid when channel= mismatches, got %v", err)
	}

	// Tampered binary MUST fail AND unlink temp file immediately.
	tampered := append([]byte(nil), payload...)
	tampered[0] ^= 0xff
	srvTamper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sums":
			_, _ = w.Write([]byte(sums))
		case "/sig":
			_, _ = w.Write(sig)
		case "/bin":
			_, _ = w.Write(tampered)
		}
	}))
	defer srvTamper.Close()
	relT := ChannelRelease{Version: "2.6.0", SumsURL: srvTamper.URL + "/sums", SumsSigURL: srvTamper.URL + "/sig"}
	artT := art
	artT.URL = srvTamper.URL + "/bin"
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, relT, artT, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch for tampered artifact, got %v", err)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("expected zero leftover temp files after tamper failure, found %d", len(entries))
	}

	// Oversized download cap enforced & temp unlinked.
	optsSmall := opts
	optsSmall.MaxDownloadBytes = 8
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, art, minisign.KeyRing{signer.msPub}, optsSmall); !errors.Is(err, ErrDownloadTooLarge) {
		t.Fatalf("expected ErrDownloadTooLarge, got %v", err)
	}
	entries, _ = os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("expected zero leftover temp files after oversize failure, found %d", len(entries))
	}

	// Manifest sha256 mismatch against valid signed SHA256SUMS.txt must fail.
	artBadManifest := art
	artBadManifest.SHA256 = strings.Repeat("0", 64)
	if _, _, _, err := DownloadAndVerifyToTemp(context.Background(), root, rel, artBadManifest, minisign.KeyRing{signer.msPub}, opts); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("expected ErrChecksumMismatch when manifest sha256 differs, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, tmpName)); err == nil {
		t.Fatalf("expected no stale temp file")
	}
}
