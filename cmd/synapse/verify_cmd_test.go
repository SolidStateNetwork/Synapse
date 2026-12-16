package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
	"golang.org/x/crypto/blake2b"
)

type cliTestSigner struct {
	keyID  uint64
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
	pubB64 string
}

func newCLITestSigner(seedByte byte, keyID uint64) cliTestSigner {
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seedByte}, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	rawPub := make([]byte, minisign.PublicKeyWireSize)
	copy(rawPub[0:2], minisign.AlgEd)
	binary.LittleEndian.PutUint64(rawPub[2:10], keyID)
	copy(rawPub[10:minisign.PublicKeyWireSize], pub)
	return cliTestSigner{
		keyID:  keyID,
		pub:    pub,
		priv:   priv,
		pubB64: base64.StdEncoding.EncodeToString(rawPub),
	}
}

func (s cliTestSigner) signED(payload []byte, trustedComment string) []byte {
	digest := blake2b.Sum512(payload)
	primary := ed25519.Sign(s.priv, digest[:])
	wire := make([]byte, minisign.SignatureWireSize)
	copy(wire[0:2], minisign.AlgED)
	binary.LittleEndian.PutUint64(wire[2:10], s.keyID)
	copy(wire[10:minisign.SignatureWireSize], primary)

	globalIn := append(append([]byte(nil), primary...), []byte(trustedComment)...)
	global := ed25519.Sign(s.priv, globalIn)

	return []byte(fmt.Sprintf(
		"untrusted comment: test signature\n%s\ntrusted comment: %s\n%s\n",
		base64.StdEncoding.EncodeToString(wire),
		trustedComment,
		base64.StdEncoding.EncodeToString(global),
	))
}

func TestVerifySubcommand_Mode1DirectFileAndKeyRotation(t *testing.T) {
	dir := t.TempDir()
	curKey := newCLITestSigner(0x71, 0x0A0B0C0D0E0F1011)
	nextKey := newCLITestSigner(0x72, 0x2233445566778899)

	binData := []byte("synapse-static-binary-fixture-v2.5.1")
	sum := sha256.Sum256(binData)
	wantSHA := hex.EncodeToString(sum[:])

	binPath := filepath.Join(dir, "synapse-linux-amd64")
	sigPath := binPath + ".minisig"
	nextPubFile := filepath.Join(dir, "next.pub")

	if err := os.WriteFile(binPath, binData, 0o600); err != nil {
		t.Fatal(err)
	}
	// Sign with nextKey to verify rotation overlap (--pubkey cur --pubkey-file next.pub).
	if err := os.WriteFile(sigPath, nextKey.signED(binData, "release:v2.5.1"), 0o600); err != nil {
		t.Fatal(err)
	}
	pubFileContent := "untrusted comment: next release key\n" + nextKey.pubB64 + "\n"
	if err := os.WriteFile(nextPubFile, []byte(pubFileContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Human-readable output.
	var out, errBuf bytes.Buffer
	code := runMain([]string{
		"verify",
		"--file", binPath,
		"--sig", sigPath,
		"--pubkey", curKey.pubB64,
		"--pubkey-file", nextPubFile,
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "mode=file") ||
		!strings.Contains(out.String(), "key_id=2233445566778899") ||
		!strings.Contains(out.String(), wantSHA) {
		t.Fatalf("unexpected human output: %s", out.String())
	}

	// 2. Compact --json output.
	out.Reset()
	errBuf.Reset()
	code = runMain([]string{
		"verify",
		"--file", binPath,
		"--sig", sigPath,
		"--pubkey", curKey.pubB64,
		"--pubkey", nextKey.pubB64,
		"--json",
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected exit 0 with --json, got %d (stderr=%s)", code, errBuf.String())
	}

	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output %q: %v", out.String(), err)
	}
	if parsed["ok"] != true ||
		parsed["mode"] != "file" ||
		parsed["key_id"] != "2233445566778899" ||
		parsed["algorithm"] != "ED" ||
		parsed["trusted_comment"] != "release:v2.5.1" ||
		parsed["sha256"] != wantSHA ||
		parsed["artifact"] != "synapse-linux-amd64" {
		t.Fatalf("unexpected JSON fields: %#v", parsed)
	}
}

func TestVerifySubcommand_Mode2SignedSHA256SUMS(t *testing.T) {
	dir := t.TempDir()
	signer := newCLITestSigner(0x73, 0xFFEEDDCCBBAA9988)

	axonData := []byte("axon-linux-arm64-binary-payload")
	axonSum := sha256.Sum256(axonData)
	axonSHA := hex.EncodeToString(axonSum[:])

	stagedArtifact := filepath.Join(dir, "downloaded-axon.tmp")
	sumsPath := filepath.Join(dir, "SHA256SUMS.txt")
	sumsSigPath := filepath.Join(dir, "SHA256SUMS.txt.minisig")

	manifest := []byte(fmt.Sprintf("%s  axon-linux-arm64\n", axonSHA))
	if err := os.WriteFile(stagedArtifact, axonData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sumsPath, manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sumsSigPath, signer.signED(manifest, "sums:v2.5.1"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Verify with explicit --artifact-name and --json.
	var out, errBuf bytes.Buffer
	code := runMain([]string{
		"verify",
		"--sums", sumsPath,
		"--sums-sig", sumsSigPath,
		"--artifact", stagedArtifact,
		"--artifact-name", "axon-linux-arm64",
		"--pubkey", signer.pubB64,
		"--json",
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected Mode 2 exit 0, got %d (stderr=%s)", code, errBuf.String())
	}

	var parsed map[string]any
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid Mode 2 JSON %q: %v", out.String(), err)
	}
	if parsed["ok"] != true ||
		parsed["mode"] != "sums" ||
		parsed["key_id"] != "FFEEDDCCBBAA9988" ||
		parsed["algorithm"] != "ED" ||
		parsed["trusted_comment"] != "sums:v2.5.1" ||
		parsed["sha256"] != axonSHA ||
		parsed["artifact"] != "axon-linux-arm64" {
		t.Fatalf("unexpected Mode 2 JSON fields: %#v", parsed)
	}

	// Also verify human-readable Mode 2 output when artifact basename matches directly.
	namedPath := filepath.Join(dir, "axon-linux-arm64")
	if err := os.WriteFile(namedPath, axonData, 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	code = runMain([]string{
		"verify",
		"--sums", sumsPath,
		"--sums-sig", sumsSigPath,
		"--artifact", namedPath,
		"--pubkey", signer.pubB64,
	}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("expected human Mode 2 exit 0, got %d (stderr=%s)", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "mode=sums") || !strings.Contains(out.String(), axonSHA) {
		t.Fatalf("unexpected human Mode 2 output: %s", out.String())
	}
}

func TestVerifySubcommand_ValidationAndVerificationErrors(t *testing.T) {
	dir := t.TempDir()
	signer := newCLITestSigner(0x74, 0x1111222233334444)
	otherSigner := newCLITestSigner(0x75, 0x5555666677778888)

	goodFile := filepath.Join(dir, "payload.bin")
	goodSig := filepath.Join(dir, "payload.bin.minisig")
	badFile := filepath.Join(dir, "corrupted.bin")
	sumsPath := filepath.Join(dir, "SHA256SUMS.txt")
	sumsSigPath := filepath.Join(dir, "SHA256SUMS.txt.minisig")

	payload := []byte("authentic-bytes")
	sum := sha256.Sum256(payload)
	sumsBytes := []byte(fmt.Sprintf("%s  payload.bin\n", hex.EncodeToString(sum[:])))

	_ = os.WriteFile(goodFile, payload, 0o600)
	_ = os.WriteFile(goodSig, signer.signED(payload, "ok"), 0o600)
	_ = os.WriteFile(badFile, []byte("corrupted-bytes"), 0o600)
	_ = os.WriteFile(sumsPath, sumsBytes, 0o600)
	_ = os.WriteFile(sumsSigPath, signer.signED(sumsBytes, "sums"), 0o600)

	cases := []struct {
		name string
		args []string
	}{
		{
			name: "unknown CLI flag",
			args: []string{"verify", "--unknown-flag"},
		},
		{
			name: "unexpected positional argument",
			args: []string{"verify", "--file", goodFile, "--sig", goodSig, "--pubkey", signer.pubB64, "extra"},
		},
		{
			name: "neither Mode 1 nor Mode 2 flags supplied",
			args: []string{"verify", "--pubkey", signer.pubB64},
		},
		{
			name: "conflicting Mode 1 and Mode 2 flags",
			args: []string{"verify", "--file", goodFile, "--sig", goodSig, "--sums", sumsPath, "--pubkey", signer.pubB64},
		},
		{
			name: "Mode 1 missing --sig",
			args: []string{"verify", "--file", goodFile, "--pubkey", signer.pubB64},
		},
		{
			name: "Mode 1 missing --file",
			args: []string{"verify", "--sig", goodSig, "--pubkey", signer.pubB64},
		},
		{
			name: "Mode 2 missing --sums-sig",
			args: []string{"verify", "--sums", sumsPath, "--artifact", goodFile, "--pubkey", signer.pubB64},
		},
		{
			name: "Mode 2 missing --artifact",
			args: []string{"verify", "--sums", sumsPath, "--sums-sig", sumsSigPath, "--pubkey", signer.pubB64},
		},
		{
			name: "zero public keys supplied",
			args: []string{"verify", "--file", goodFile, "--sig", goodSig},
		},
		{
			name: "malformed --pubkey value",
			args: []string{"verify", "--file", goodFile, "--sig", goodSig, "--pubkey", "not-a-valid-pubkey"},
		},
		{
			name: "missing --pubkey-file path",
			args: []string{"verify", "--file", goodFile, "--sig", goodSig, "--pubkey-file", filepath.Join(dir, "missing.pub")},
		},
		{
			name: "Mode 1 wrong public key (KeyID mismatch)",
			args: []string{"verify", "--file", goodFile, "--sig", goodSig, "--pubkey", otherSigner.pubB64},
		},
		{
			name: "Mode 1 tampered file payload",
			args: []string{"verify", "--file", badFile, "--sig", goodSig, "--pubkey", signer.pubB64},
		},
		{
			name: "Mode 1 missing file path",
			args: []string{"verify", "--file", filepath.Join(dir, "missing"), "--sig", goodSig, "--pubkey", signer.pubB64},
		},
		{
			name: "Mode 1 directory instead of regular file",
			args: []string{"verify", "--file", dir, "--sig", goodSig, "--pubkey", signer.pubB64},
		},
		{
			name: "Mode 2 SHA-256 mismatch with --json",
			args: []string{"verify", "--sums", sumsPath, "--sums-sig", sumsSigPath, "--artifact", badFile, "--artifact-name", "payload.bin", "--pubkey", signer.pubB64, "--json"},
		},
		{
			name: "Mode 2 path traversal --artifact-name",
			args: []string{"verify", "--sums", sumsPath, "--sums-sig", sumsSigPath, "--artifact", goodFile, "--artifact-name", "../payload.bin", "--pubkey", signer.pubB64},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out, errBuf bytes.Buffer
			code := runMain(tc.args, &out, &errBuf)
			if code != 1 {
				t.Fatalf("expected exit code 1, got %d (stdout=%s stderr=%s)", code, out.String(), errBuf.String())
			}
			if strings.Contains(strings.Join(tc.args, " "), "--json") {
				var parsed map[string]any
				if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
					t.Fatalf("expected valid JSON error payload on --json failure, got %q: %v", out.String(), err)
				}
				if parsed["ok"] != false {
					t.Fatalf("expected ok=false in JSON failure output, got %#v", parsed)
				}
			}
		})
	}
}
