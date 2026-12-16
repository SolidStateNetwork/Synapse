package minisign

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

type spyNotReadReader struct {
	called bool
}

func (s *spyNotReadReader) Read(_ []byte) (int, error) {
	s.called = true
	return 0, errors.New("spy reader must not be read before signature and manifest checks pass")
}

func sha256HexOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestVerifyChecksumManifest_ValidGNUAndBSDFormats(t *testing.T) {
	t.Parallel()

	tk := newDeterministicTestKey(t, 0x61, 0xABCD0001ABCD0002)
	pk, err := ParsePublicKey(tk.encodePubBase64())
	if err != nil {
		t.Fatal(err)
	}
	ring := KeyRing{pk}

	synapseBin := []byte("synapse-linux-amd64-binary-bytes")
	axonBin := []byte("axon-linux-arm64-binary-bytes")
	deploySh := []byte("#!/usr/bin/env bash\necho ok\n")

	manifest := strings.Join([]string{
		"",
		fmt.Sprintf("%s  synapse-linux-amd64", sha256HexOf(synapseBin)),
		fmt.Sprintf("%s *axon-linux-arm64", strings.ToUpper(sha256HexOf(axonBin))),
		"   ",
		fmt.Sprintf("%s  deploy-core.sh", sha256HexOf(deploySh)),
		"",
	}, "\r\n")

	sigBytes := tk.signMinisigForTest(t, AlgED, []byte(manifest), "release sums", "Synapse v2.5.1", "\n")

	for _, tc := range []struct {
		name     string
		artifact string
		payload  []byte
	}{
		{name: "GNU two-space entry", artifact: "synapse-linux-amd64", payload: synapseBin},
		{name: "BSD binary-star uppercase hex entry", artifact: "axon-linux-arm64", payload: axonBin},
		{name: "shell script entry", artifact: "deploy-core.sh", payload: deploySh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := VerifyChecksumManifest([]byte(manifest), sigBytes, ring, tc.artifact, bytes.NewReader(tc.payload))
			if err != nil {
				t.Fatalf("VerifyChecksumManifest() unexpected error: %v", err)
			}
			if res.Artifact != tc.artifact {
				t.Fatalf("Artifact = %q, want %q", res.Artifact, tc.artifact)
			}
			if res.SHA256Hex != sha256HexOf(tc.payload) {
				t.Fatalf("SHA256Hex = %q, want %q", res.SHA256Hex, sha256HexOf(tc.payload))
			}
			if res.KeyIDHex != pk.KeyIDHex() || res.Algorithm != AlgED || res.TrustedComment != "Synapse v2.5.1" {
				t.Fatalf("unexpected embedded Result metadata: %+v", res.Result)
			}
		})
	}
}

func TestVerifyChecksumManifest_VerifiesSignatureBeforeTrustingManifestOrArtifact(t *testing.T) {
	t.Parallel()

	trustedKey := newDeterministicTestKey(t, 0x62, 0x00000000000000AA)
	attackerKey := newDeterministicTestKey(t, 0x63, 0x00000000000000BB)
	trustedPub, _ := ParsePublicKey(trustedKey.encodePubBase64())
	ring := KeyRing{trustedPub}

	evilPayload := []byte("attacker-trojan-binary")
	evilManifest := []byte(fmt.Sprintf("%s  synapse-linux-amd64\n", sha256HexOf(evilPayload)))

	// Case 1: Malformed signature bytes — spy reader MUST NOT be touched.
	spy1 := &spyNotReadReader{}
	if _, err := VerifyChecksumManifest(evilManifest, []byte("not-a-minisig"), ring, "synapse-linux-amd64", spy1); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("malformed sig error = %v, want ErrInvalidSignature", err)
	}
	if spy1.called {
		t.Fatal("artifact reader was accessed despite malformed manifest signature")
	}

	// Case 2: Signed by unknown attacker key — spy reader MUST NOT be touched.
	attackerSig := attackerKey.signMinisigForTest(t, AlgED, evilManifest, "evil", "evil", "\n")
	spy2 := &spyNotReadReader{}
	if _, err := VerifyChecksumManifest(evilManifest, attackerSig, ring, "synapse-linux-amd64", spy2); !errors.Is(err, ErrKeyIDMismatch) {
		t.Fatalf("unknown signer error = %v, want ErrKeyIDMismatch", err)
	}
	if spy2.called {
		t.Fatal("artifact reader was accessed despite untrusted manifest signer")
	}

	// Case 3: Valid signature over original manifest, then manifest checksum modified to match evilPayload!
	goodManifest := []byte(fmt.Sprintf("%s  synapse-linux-amd64\n", sha256HexOf([]byte("authentic-binary"))))
	goodSig := trustedKey.signMinisigForTest(t, AlgED, goodManifest, "good", "good", "\n")
	spy3 := &spyNotReadReader{}
	if _, err := VerifyChecksumManifest(evilManifest, goodSig, ring, "synapse-linux-amd64", spy3); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered manifest error = %v, want ErrInvalidSignature", err)
	}
	if spy3.called {
		t.Fatal("artifact reader was accessed despite tampered signed manifest")
	}
}

func TestVerifyChecksumManifest_RejectsTraversalMissingConflictingAndTamperedArtifacts(t *testing.T) {
	t.Parallel()

	tk := newDeterministicTestKey(t, 0x64, 0x5555666677778888)
	pk, _ := ParsePublicKey(tk.encodePubBase64())
	ring := KeyRing{pk}

	goodBin := []byte("verified-axon-binary")
	goodHash := sha256HexOf(goodBin)
	otherHash := sha256HexOf([]byte("different-binary"))

	validManifest := []byte(fmt.Sprintf("%s  axon-linux-amd64\n", goodHash))
	validSig := tk.signMinisigForTest(t, AlgED, validManifest, "sums", "v2.5.1", "\n")

	// 1. Path traversal and missing artifact names all fail with ErrArtifactNotListed.
	for _, badName := range []string{
		"",
		".",
		"..",
		"../axon-linux-amd64",
		"sub/axon-linux-amd64",
		`sub\axon-linux-amd64`,
		"axon..linux",
		" axon-linux-amd64",
		"axon-linux-amd64 ",
		"axon\x00linux",
		"axon\nlinux",
		"unlisted-binary",
	} {
		spy := &spyNotReadReader{}
		if _, err := VerifyChecksumManifest(validManifest, validSig, ring, badName, spy); !errors.Is(err, ErrArtifactNotListed) {
			t.Fatalf("artifactName %q: error = %v, want ErrArtifactNotListed", badName, err)
		}
		if spy.called {
			t.Fatalf("artifactName %q: reader should not be read when artifact is invalid/unlisted", badName)
		}
	}

	// 2. Checksum mismatch (1-bit flip in artifact stream) fails with ErrChecksumMismatch.
	corruptedBin := append([]byte(nil), goodBin...)
	corruptedBin[0] ^= 0x80
	if _, err := VerifyChecksumManifest(validManifest, validSig, ring, "axon-linux-amd64", bytes.NewReader(corruptedBin)); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("corrupted artifact error = %v, want ErrChecksumMismatch", err)
	}

	// 3. Nil reader or failing artifact reader fails cleanly.
	if _, err := VerifyChecksumManifest(validManifest, validSig, ring, "axon-linux-amd64", nil); err == nil {
		t.Fatal("expected error for nil artifact reader")
	}
	readBoom := errors.New("artifact stream I/O failure")
	if _, err := VerifyChecksumManifest(validManifest, validSig, ring, "axon-linux-amd64", &chunkedPatternReader{failErr: readBoom}); !errors.Is(err, readBoom) {
		t.Fatalf("expected reader error propagation, got %v", err)
	}

	// 4. Oversized manifest > MaxManifestBytes fails with ErrPayloadTooLarge before verification.
	hugeSums := bytes.Repeat([]byte("a"), MaxManifestBytes+1)
	if _, err := VerifyChecksumManifest(hugeSums, validSig, ring, "axon-linux-amd64", bytes.NewReader(goodBin)); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized manifest error = %v, want ErrPayloadTooLarge", err)
	}

	// 5. Malformed and conflicting duplicate entries in signed SHA256SUMS.txt fail with ErrInvalidManifest.
	malformedManifests := []struct {
		name string
		body string
	}{
		{
			name: "conflicting duplicate entries for same basename",
			body: fmt.Sprintf("%s  axon-linux-amd64\n%s  axon-linux-amd64\n", goodHash, otherHash),
		},
		{
			name: "duplicate identical entries for same basename",
			body: fmt.Sprintf("%s  axon-linux-amd64\n%s *axon-linux-amd64\n", goodHash, goodHash),
		},
		{
			name: "blank-only manifest with zero entries",
			body: "   \n\t\n",
		},
		{
			name: "short hex digest",
			body: "abcd  axon-linux-amd64\n",
		},
		{
			name: "non-hex characters in 64-char digest",
			body: strings.Repeat("z", 64) + "  axon-linux-amd64\n",
		},
		{
			name: "single space separator without asterisk",
			body: fmt.Sprintf("%s axon-linux-amd64\n", goodHash),
		},
		{
			name: "path traversal filename inside manifest",
			body: fmt.Sprintf("%s  ../axon-linux-amd64\n", goodHash),
		},
		{
			name: "subdirectory slash inside manifest filename",
			body: fmt.Sprintf("%s  release-dist/axon-linux-amd64\n", goodHash),
		},
		{
			name: "embedded NUL inside manifest",
			body: fmt.Sprintf("%s  axon\x00linux\n", goodHash),
		},
		{
			name: "bare CR inside manifest",
			body: fmt.Sprintf("%s  axon-linux-amd64\r%s  other\n", goodHash, otherHash),
		},
	}

	for _, tc := range malformedManifests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := []byte(tc.body)
			sig := tk.signMinisigForTest(t, AlgED, raw, "signed-bad-manifest", "test", "\n")
			_, err := VerifyChecksumManifest(raw, sig, ring, "axon-linux-amd64", bytes.NewReader(goodBin))
			if !errors.Is(err, ErrInvalidManifest) {
				t.Fatalf("manifest %q: error = %v, want ErrInvalidManifest", tc.name, err)
			}
		})
	}
}

func TestVerifyArtifactWithSums_FileWorkflow(t *testing.T) {
	t.Parallel()

	tk := newDeterministicTestKey(t, 0x65, 0x1234432112344321)
	pk, _ := ParsePublicKey(tk.encodePubBase64())
	ring := KeyRing{pk}

	dir := t.TempDir()
	artData := []byte("synapse-release-artifact-bytes")
	artPath := filepath.Join(dir, "synapse-linux-amd64")
	sumsPath := filepath.Join(dir, "SHA256SUMS.txt")
	sigPath := filepath.Join(dir, "SHA256SUMS.txt.minisig")

	sumsBytes := []byte(fmt.Sprintf("%s  synapse-linux-amd64\n", sha256HexOf(artData)))
	sigBytes := tk.signMinisigForTest(t, AlgED, sumsBytes, "sums", "release-v2.5.1", "\n")

	if err := os.WriteFile(artPath, artData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sumsPath, sumsBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, sigBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	// Default basename derivation when artifactName is empty.
	res, err := VerifyArtifactWithSums(sumsPath, sigPath, artPath, "", ring)
	if err != nil {
		t.Fatalf("VerifyArtifactWithSums() unexpected error: %v", err)
	}
	if res.Artifact != "synapse-linux-amd64" || res.SHA256Hex != sha256HexOf(artData) {
		t.Fatalf("unexpected ChecksumResult: %+v", res)
	}

	// Explicit artifactName override works when downloaded under a temporary local filename.
	stagedPath := filepath.Join(dir, "download.tmp")
	if err := os.WriteFile(stagedPath, artData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyArtifactWithSums(sumsPath, sigPath, stagedPath, "synapse-linux-amd64", ring); err != nil {
		t.Fatalf("explicit artifactName override failed: %v", err)
	}

	// Explicit path-traversal artifactName fails closed with ErrArtifactNotListed (never stripped by filepath.Base!).
	if _, err := VerifyArtifactWithSums(sumsPath, sigPath, stagedPath, "../synapse-linux-amd64", ring); !errors.Is(err, ErrArtifactNotListed) {
		t.Fatalf("traversal artifactName error = %v, want ErrArtifactNotListed", err)
	}

	// Error cases on missing/non-regular files.
	if _, err := VerifyArtifactWithSums(filepath.Join(dir, "missing"), sigPath, artPath, "", ring); err == nil {
		t.Fatal("expected error for missing sums file")
	}
	if _, err := VerifyArtifactWithSums(sumsPath, filepath.Join(dir, "missing"), artPath, "", ring); err == nil {
		t.Fatal("expected error for missing sig file")
	}
	if _, err := VerifyArtifactWithSums(sumsPath, sigPath, filepath.Join(dir, "missing"), "synapse-linux-amd64", ring); err == nil {
		t.Fatal("expected error for missing artifact file")
	}
	if _, err := VerifyArtifactWithSums(sumsPath, sigPath, dir, "synapse-linux-amd64", ring); err == nil {
		t.Fatal("expected error when artifactPath is a directory")
	}
}

type propManifestCase struct {
	Seed    [ed25519.SeedSize]byte
	KeyID   uint64
	Content []byte
	FlipBit uint16
}

func (propManifestCase) Generate(r *rand.Rand, _ int) reflect.Value {
	var c propManifestCase
	_, _ = r.Read(c.Seed[:])
	c.KeyID = r.Uint64()
	c.Content = make([]byte, 1+r.Intn(256))
	_, _ = r.Read(c.Content)
	c.FlipBit = uint16(r.Intn(len(c.Content) * 8))
	return reflect.ValueOf(c)
}

func TestProperty_SignedChecksumManifestSoundness(t *testing.T) {
	t.Parallel()

	prop := func(c propManifestCase) bool {
		priv := ed25519.NewKeyFromSeed(c.Seed[:])
		pub := priv.Public().(ed25519.PublicKey)
		tk := testKey{keyID: c.KeyID, pub: pub, priv: priv}
		pk, err := ParsePublicKey(tk.encodePubBase64())
		if err != nil {
			return false
		}
		ring := KeyRing{pk}

		sums := []byte(fmt.Sprintf("%s  artifact.bin\n", sha256HexOf(c.Content)))
		sig := tk.signMinisigForTest(t, AlgED, sums, "prop", "sums", "\n")

		res, err := VerifyChecksumManifest(sums, sig, ring, "artifact.bin", bytes.NewReader(c.Content))
		if err != nil || res.SHA256Hex != sha256HexOf(c.Content) {
			return false
		}

		tampered := append([]byte(nil), c.Content...)
		tampered[int(c.FlipBit)/8] ^= 1 << (c.FlipBit % 8)
		_, err = VerifyChecksumManifest(sums, sig, ring, "artifact.bin", bytes.NewReader(tampered))
		return errors.Is(err, ErrChecksumMismatch)
	}

	if err := quick.Check(prop, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatalf("manifest soundness property failed: %v", err)
	}
}
