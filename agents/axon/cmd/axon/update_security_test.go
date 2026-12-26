package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

type testMinisignPair struct {
	keyID  uint64
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	pubB64 string
	pubTxt string
}

func newTestMinisignPair(t *testing.T) testMinisignPair {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	var idBytes [8]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	keyID := binary.LittleEndian.Uint64(idBytes[:])
	wire := make([]byte, 0, 42)
	wire = append(wire, "Ed"...)
	wire = append(wire, idBytes[:]...)
	wire = append(wire, pub...)
	pubB64 := base64.StdEncoding.EncodeToString(wire)
	pubTxt := fmt.Sprintf("untrusted comment: minisign test public key %016X\n%s\n", keyID, pubB64)
	return testMinisignPair{
		keyID:  keyID,
		pub:    pub,
		priv:   priv,
		pubB64: pubB64,
		pubTxt: pubTxt,
	}
}

func (p testMinisignPair) sign(t *testing.T, alg string, payload []byte, trustedComment string) string {
	t.Helper()
	var msg []byte
	switch alg {
	case "ED":
		sum, err := blake2bSum512(bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("blake2bSum512: %v", err)
		}
		msg = sum[:]
	case "Ed":
		msg = payload
	default:
		t.Fatalf("unsupported test alg %q", alg)
	}
	sig := ed25519.Sign(p.priv, msg)
	globalMsg := append(append([]byte(nil), sig...), []byte(trustedComment)...)
	globalSig := ed25519.Sign(p.priv, globalMsg)

	var idBytes [8]byte
	binary.LittleEndian.PutUint64(idBytes[:], p.keyID)
	primary := make([]byte, 0, 74)
	primary = append(primary, alg...)
	primary = append(primary, idBytes[:]...)
	primary = append(primary, sig...)
	return fmt.Sprintf(
		"untrusted comment: signature from test key %016X\n%s\ntrusted comment: %s\n%s\n",
		p.keyID,
		base64.StdEncoding.EncodeToString(primary),
		trustedComment,
		base64.StdEncoding.EncodeToString(globalSig),
	)
}

func TestBlake2bSum512RFC7693Vectors(t *testing.T) {
	b128 := make([]byte, 128)
	for i := range b128 {
		b128[i] = byte(i)
	}
	b129 := make([]byte, 129)
	for i := range b129 {
		b129[i] = byte(i)
	}
	b300 := make([]byte, 300)
	for i := range b300 {
		b300[i] = byte(i % 251)
	}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"empty", []byte{}, "786a02f742015903c6c6fd852552d272912f4740e15847618a86e217f71f5419d25e1031afee585313896444934eb04b903a685b1448b755d56f701afe9be2ce"},
		{"abc", []byte("abc"), "ba80a53f981c4d0d6a2797b69f12f6e94c212f14685ac4b74b12bb6fdbffa2d17d87c5392aab792dc252d5de4533cc9518d38aa8dbf1925ab92386edd4009923"},
		{"len128", b128, "2319e3789c47e2daa5fe807f61bec2a1a6537fa03f19ff32e87eecbfd64b7e0e8ccff439ac333b040f19b0c4ddd11a61e24ac1fe0f10a039806c5dcc0da3d115"},
		{"len129", b129, "f59711d44a031d5f97a9413c065d1e614c417ede998590325f49bad2fd444d3e4418be19aec4e11449ac1a57207898bc57d76a1bcf3566292c20c683a5c4648f"},
		{"len300", b300, "3a482b7748b0bdc43c3d00c080890c10e57a9aa5618f78b86067eb7eaae4942acd96d827accbc16958364ae5b0df6105bbd3b15445092eba1137b5f69c1070f1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum, err := blake2bSum512(bytes.NewReader(tc.data))
			if err != nil {
				t.Fatalf("blake2bSum512: %v", err)
			}
			got := hex.EncodeToString(sum[:])
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestMinisignParsingAndVerification(t *testing.T) {
	k1 := newTestMinisignPair(t)
	k2 := newTestMinisignPair(t)
	payload := []byte("axon-binary-payload-v3.0.0")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	tmp := t.TempDir()
	binPath := filepath.Join(tmp, "axon")
	if err := os.WriteFile(binPath, payload, 0o755); err != nil {
		t.Fatalf("WriteFile bin: %v", err)
	}
	pubPath := filepath.Join(tmp, "release.pub")
	if err := os.WriteFile(pubPath, []byte(k2.pubTxt), 0o600); err != nil {
		t.Fatalf("WriteFile pub: %v", err)
	}
	sigEDTxt := k2.sign(t, "ED", payload, "version:v3.0.0\tfile:axon")
	sigEDPath := filepath.Join(tmp, "axon.ED.minisig")
	if err := os.WriteFile(sigEDPath, []byte(sigEDTxt), 0o600); err != nil {
		t.Fatalf("WriteFile sigED: %v", err)
	}
	sigEdTxt := k2.sign(t, "Ed", payload, "version:v3.0.0\tfile:axon")
	sigEdPath := filepath.Join(tmp, "axon.Ed.minisig")
	if err := os.WriteFile(sigEdPath, []byte(sigEdTxt), 0o600); err != nil {
		t.Fatalf("WriteFile sigEd: %v", err)
	}

	ring, err := loadAxonMinisignKeyRing([]string{k1.pubB64}, []string{pubPath})
	if err != nil || len(ring) != 2 {
		t.Fatalf("loadAxonMinisignKeyRing: len=%d err=%v", len(ring), err)
	}
	for _, tc := range []struct {
		name    string
		sigPath string
	}{
		{"ED_blake2b", sigEDPath},
		{"Ed_pure", sigEdPath},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newAxonSigVerifier(ring, tc.sigPath, "", nil, 0)
			if err := v.Verify(context.Background(), binPath, hexSum); err != nil {
				t.Fatalf("Verify failed: %v", err)
			}
		})
	}

	// Tampered payload
	badBin := filepath.Join(tmp, "axon.bad")
	_ = os.WriteFile(badBin, append(payload, '!'), 0o755)
	if err := newAxonSigVerifier(ring, sigEDPath, "", nil, 0).Verify(context.Background(), badBin, hexSum); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("tampered payload: got %v, want ErrSignatureInvalid", err)
	}

	// Tampered trusted comment
	lines := strings.Split(strings.TrimSuffix(sigEDTxt, "\n"), "\n")
	lines[2] = "trusted comment: version:v9.9.9"
	badCommentPath := filepath.Join(tmp, "comment.minisig")
	_ = os.WriteFile(badCommentPath, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
	if err := newAxonSigVerifier(ring, badCommentPath, "", nil, 0).Verify(context.Background(), binPath, hexSum); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("tampered trusted comment: got %v, want ErrSignatureInvalid", err)
	}

	// Wrong key ID
	unknownKey := newTestMinisignPair(t)
	wrongSigPath := filepath.Join(tmp, "wrong.minisig")
	_ = os.WriteFile(wrongSigPath, []byte(unknownKey.sign(t, "ED", payload, "tc")), 0o600)
	if err := newAxonSigVerifier(ring, wrongSigPath, "", nil, 0).Verify(context.Background(), binPath, hexSum); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("wrong key ID: got %v, want ErrSignatureInvalid", err)
	}

	// Remote --sig-url fetch via loopback opt-in
	sigSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(sigEDTxt))
	}))
	defer sigSrv.Close()
	plan, err := prepareUpdateTransport(sigSrv.URL+"/axon.minisig", "", true, nil, 0)
	if err != nil {
		t.Fatalf("prepareUpdateTransport sig-url: %v", err)
	}
	if err := newAxonSigVerifier(ring, "", plan.effectiveURL, plan.client, 0).Verify(context.Background(), binPath, hexSum); err != nil {
		t.Fatalf("Verify remote sig-url: %v", err)
	}

	// Malformed inputs
	for _, raw := range []string{"", "a\x00b", "a\rb", "bad\nline", "untrusted comment: x\n!!!"} {
		if _, err := parseAxonMinisignKey([]byte(raw)); err == nil {
			t.Fatalf("expected parseAxonMinisignKey error for %q", raw)
		}
		if _, err := parseAxonMinisignSig([]byte(raw)); err == nil {
			t.Fatalf("expected parseAxonMinisignSig error for %q", raw)
		}
	}
	// Wrong key algorithm header
	badWire := make([]byte, 42)
	copy(badWire[0:2], "ED")
	if _, err := parseAxonMinisignKey([]byte(base64.StdEncoding.EncodeToString(badWire))); err == nil {
		t.Fatal("expected error for ED pubkey header")
	}

	// Fail-closed key/sig pairing
	if _, err := buildSignatureVerifier(updateOpts{pubkeys: []string{k1.pubB64}}, nil, 0, true); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("pubkey without sig: got %v, want ErrSignatureInvalid", err)
	}
	if _, err := buildSignatureVerifier(updateOpts{sigFile: sigEDPath}, nil, 0, true); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("sig without pubkey: got %v, want ErrSignatureInvalid", err)
	}
	if _, err := buildSignatureVerifier(updateOpts{sigFile: sigEDPath, sigURL: sigSrv.URL}, nil, 0, true); err == nil {
		t.Fatal("expected error when both sig-file and sig-url are set")
	}
}

func TestPrepareUpdateTransportGuards(t *testing.T) {
	// HTTPS TLS server with custom --ca-file
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer tlsSrv.Close()
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tlsSrv.Certificate().Raw})
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatalf("WriteFile ca: %v", err)
	}
	tp, err := prepareUpdateTransport(tlsSrv.URL+"/axon", caFile, false, nil, 0)
	if err != nil {
		t.Fatalf("prepareUpdateTransport HTTPS with CA: %v", err)
	}
	resp, err := tp.client.Get(tp.effectiveURL)
	if err != nil {
		t.Fatalf("HTTPS GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status=%d want 200", resp.StatusCode)
	}

	// Plain HTTP rejected without loopback opt-in
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redir" {
			http.Redirect(w, r, "/target", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("loopback-ok"))
	}))
	defer httpSrv.Close()
	if _, err := prepareUpdateTransport(httpSrv.URL+"/axon", "", false, nil, 0); !errors.Is(err, updater.ErrInsecureTransport) {
		t.Fatalf("plain HTTP without opt-in: got %v, want ErrInsecureTransport", err)
	}

	// Plain HTTP loopback succeeds with opt-in and rewrites manager URL to https://
	lbTP, err := prepareUpdateTransport(httpSrv.URL+"/axon", "", true, nil, 0)
	if err != nil {
		t.Fatalf("loopback HTTP opt-in failed: %v", err)
	}
	if !strings.HasPrefix(lbTP.effectiveURL, "https://") {
		t.Fatalf("expected https rewritten effectiveURL, got %q", lbTP.effectiveURL)
	}
	lbResp, err := lbTP.client.Get(lbTP.effectiveURL)
	if err != nil {
		t.Fatalf("loopback GET failed: %v", err)
	}
	_ = lbResp.Body.Close()

	// Redirect blocked fail-closed
	redirTP, err := prepareUpdateTransport(httpSrv.URL+"/redir", "", true, nil, 0)
	if err != nil {
		t.Fatalf("redir transport: %v", err)
	}
	if _, err := redirTP.client.Get(redirTP.effectiveURL); err == nil {
		t.Fatal("expected redirect to be blocked")
	} else if !errors.Is(err, updater.ErrInsecureTransport) {
		t.Fatalf("redirect err=%v want ErrInsecureTransport", err)
	} else if strings.Contains(sanitizeUpdateErr(err).Error(), httpSrv.URL) {
		t.Fatalf("sanitized error leaked URL: %v", sanitizeUpdateErr(err))
	}

	// Rejected URLs (non-loopback, IPv4-mapped IPv6, userinfo, fragment, secret query)
	badURLs := []string{
		"",
		"http://198.51.100.10/axon",
		"http://[::ffff:127.0.0.1]:8080/axon",
		"https://user:pass@198.51.100.10/axon",
		"https://198.51.100.10/axon#frag",
		"https://198.51.100.10/axon?token=supersecret12345",
		"https://198.51.100.10/axon?x=syn_1234567890",
		"https://198.51.100.10/axon?bad=%ZZ",
		"https://198.51.100.10/syn_1234567890/axon",
		"ftp://198.51.100.10/axon",
		"https://198.51.100.10/ax\non",
	}
	for _, raw := range badURLs {
		_, err := prepareUpdateTransport(raw, "", true, nil, 0)
		if !errors.Is(err, updater.ErrInsecureTransport) {
			t.Fatalf("URL %q: got %v, want ErrInsecureTransport", raw, err)
		}
		if strings.Contains(err.Error(), "supersecret12345") || strings.Contains(err.Error(), "user:pass") {
			t.Fatalf("URL %q leaked secret in error: %v", raw, err)
		}
	}

	// Validation helpers: reason, systemd unit, symlinked dir, whitespace-only pubkey
	if err := validateReason("scheduled upgrade"); err != nil {
		t.Fatalf("valid reason rejected: %v", err)
	}
	for _, bad := range []string{"bad\nreason", "see https://example.com", "token syn_abcdefgh1234", strings.Repeat("a", 257), "zero\u200bwidth"} {
		if err := validateReason(bad); err == nil {
			t.Fatalf("expected validateReason failure for %q", bad)
		}
	}
	for _, good := range []string{"axon.service", "axon-edge.service", "axon@node1.service"} {
		if err := validateSystemdUnit(good); err != nil {
			t.Fatalf("valid unit %q rejected: %v", good, err)
		}
	}
	for _, bad := range []string{"", "axon", "--now.service", "sshd.service", "axon.service;id", "../axon.service", "axon.timer"} {
		if err := validateSystemdUnit(bad); err == nil {
			t.Fatalf("expected validateSystemdUnit failure for %q", bad)
		}
	}
	if _, err := loadAxonMinisignKeyRing([]string{"   "}, nil); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("whitespace pubkey err=%v want ErrSignatureInvalid", err)
	}
	realDir := t.TempDir()
	linkDir := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if err := validateNoSymlinkDir(linkDir); err == nil {
		t.Fatal("expected symlink dir to be rejected")
	}
}
