package minisign

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"

	"golang.org/x/crypto/blake2b"
)

// signMinisigForTest is an unexported test-only minisign signer helper used exclusively
// by unit and property tests. It is never compiled into production binaries.
func (tk testKey) signMinisigForTest(
	t testing.TB,
	alg string,
	payload []byte,
	untrustedComment string,
	trustedComment string,
	lineEnding string,
) []byte {
	t.Helper()
	var msgToSign []byte
	switch alg {
	case AlgED:
		sum := blake2b.Sum512(payload)
		msgToSign = sum[:]
	case AlgEd:
		msgToSign = payload
	default:
		t.Fatalf("unsupported test alg %q", alg)
	}

	primarySig := ed25519.Sign(tk.priv, msgToSign)
	wireSig := make([]byte, SignatureWireSize)
	copy(wireSig[0:2], alg)
	binary.LittleEndian.PutUint64(wireSig[2:10], tk.keyID)
	copy(wireSig[10:SignatureWireSize], primarySig)

	globalInput := make([]byte, 0, len(primarySig)+len(trustedComment))
	globalInput = append(globalInput, primarySig...)
	globalInput = append(globalInput, []byte(trustedComment)...)
	globalSig := ed25519.Sign(tk.priv, globalInput)

	var buf strings.Builder
	buf.WriteString("untrusted comment: " + untrustedComment + lineEnding)
	buf.WriteString(base64.StdEncoding.EncodeToString(wireSig) + lineEnding)
	buf.WriteString("trusted comment: " + trustedComment + lineEnding)
	buf.WriteString(base64.StdEncoding.EncodeToString(globalSig) + lineEnding)
	return []byte(buf.String())
}

func TestFixedWireVectors_CrossImplementationRFC8032(t *testing.T) {
	t.Parallel()

	// Independent OpenSSL 3 wire test vectors derived from RFC 8032 Section 7.1 Test 1
	// public specification seed (never a real release signing key).
	const fixedPub = "untrusted comment: RFC 8032 test vector public key A1B2C3D4E5F60718\n" +
		"RWQYB/bl1MOyoddamAGCsQq31Uv+08lkBzoO4XLz2qYjJa8CGmj3B1Ea\n"
	const fixedMsg = "synapse-minisign-wire-vector-v1\n"
	const fixedTrusted = "timestamp:1797500000\tfile:synapse-linux-amd64"

	const fixedSigED = "untrusted comment: signature from minisign test vector\n" +
		"RUQYB/bl1MOyodvc95x1OBT29p4ZQZ+l6e6NN4gRas86PmKI67cpZJoGkEc3rimBiI/hsGzko/1nhlC7v5F6DjqN8bHN83+VYQw=\n" +
		"trusted comment: timestamp:1797500000\tfile:synapse-linux-amd64\n" +
		"pKKKIwCNgN0y619GBbrElDqVvqBcDt8VSavWDVnQkkU34Tn1S16imZTYXW5iJL1P3JDoO3QPyFBPP7BDjNXHAA==\n"

	const fixedSigEdCRLF = "untrusted comment: legacy Ed signature\r\n" +
		"RWQYB/bl1MOyoZDLX1BGtS5avb7GZ6vxWBa0qgbttCZQ4A1dc3qMVRqRWTzxRlv2huzRhkNw2H0OyLoCIk0SvpYfwFid7v6lhAE=\r\n" +
		"trusted comment: timestamp:1797500000\tfile:synapse-linux-amd64\r\n" +
		"VOX9qmzmyq9v19/c/AQCGQfC+UMXKyMpCykxIiJeB5/YM+Cev075yyQYgf6CtQU37fgwCnLVlSwKSrFOK0Y9Aw==\r\n"

	pk, err := ParsePublicKey(fixedPub)
	if err != nil {
		t.Fatalf("ParsePublicKey() failed: %v", err)
	}

	for _, tc := range []struct {
		name    string
		rawSig  string
		wantAlg string
	}{
		{name: "prehashed ED LF", rawSig: fixedSigED, wantAlg: AlgED},
		{name: "legacy Ed CRLF", rawSig: fixedSigEdCRLF, wantAlg: AlgEd},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sig, err := ParseSignature([]byte(tc.rawSig))
			if err != nil {
				t.Fatalf("ParseSignature() failed: %v", err)
			}
			res, err := pk.VerifyBytes([]byte(fixedMsg), sig)
			if err != nil {
				t.Fatalf("VerifyBytes() failed: %v", err)
			}
			if res.KeyIDHex != "A1B2C3D4E5F60718" || res.KeyID != 0xA1B2C3D4E5F60718 {
				t.Fatalf("unexpected KeyID: %s (%016X)", res.KeyIDHex, res.KeyID)
			}
			if res.Algorithm != tc.wantAlg {
				t.Fatalf("Algorithm = %q, want %q", res.Algorithm, tc.wantAlg)
			}
			if res.TrustedComment != fixedTrusted {
				t.Fatalf("TrustedComment = %q, want %q", res.TrustedComment, fixedTrusted)
			}
		})
	}
}

func TestParseSignature_RejectsMalformedAndOversized(t *testing.T) {
	t.Parallel()

	tk := newDeterministicTestKey(t, 0x31, 0x1122334455667788)
	validBytes := tk.signMinisigForTest(t, AlgED, []byte("hello"), "sig", "trusted", "\n")
	validLines := strings.Split(strings.TrimSuffix(string(validBytes), "\n"), "\n")

	badAlgRaw := make([]byte, SignatureWireSize)
	copy(badAlgRaw[0:2], "EX")
	badAlgB64 := base64.StdEncoding.EncodeToString(badAlgRaw)

	shortSigB64 := base64.StdEncoding.EncodeToString(make([]byte, SignatureWireSize-1))
	shortGlobalB64 := base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize-1))

	tests := []struct {
		name  string
		input []byte
	}{
		{name: "empty", input: nil},
		{name: "oversized > 64 KiB", input: bytes.Repeat([]byte("A"), MaxSignatureBytes+1)},
		{name: "embedded NUL", input: append([]byte("untrusted comment: \x00\n"), validBytes...)},
		{name: "bare CR", input: []byte(strings.Join(validLines, "\r"))},
		{name: "truncated 3 lines", input: []byte(strings.Join(validLines[:3], "\n"))},
		{name: "extra 5th line", input: []byte(string(validBytes) + "extra line\n")},
		{name: "trailing blank line", input: []byte(string(validBytes) + "\n")},
		{name: "missing untrusted comment prefix", input: []byte("bad: 1\n" + strings.Join(validLines[1:], "\n"))},
		{name: "malformed line 2 base64", input: []byte(validLines[0] + "\n!!!bad!!!\n" + validLines[2] + "\n" + validLines[3])},
		{name: "wrong line 2 byte length", input: []byte(validLines[0] + "\n" + shortSigB64 + "\n" + validLines[2] + "\n" + validLines[3])},
		{name: "unsupported signature algorithm EX", input: []byte(validLines[0] + "\n" + badAlgB64 + "\n" + validLines[2] + "\n" + validLines[3])},
		{name: "missing trusted comment prefix", input: []byte(validLines[0] + "\n" + validLines[1] + "\ncomment: no-trusted-prefix\n" + validLines[3])},
		{name: "malformed line 4 base64", input: []byte(validLines[0] + "\n" + validLines[1] + "\n" + validLines[2] + "\n@@@bad@@@")},
		{name: "wrong line 4 byte length", input: []byte(validLines[0] + "\n" + validLines[1] + "\n" + validLines[2] + "\n" + shortGlobalB64)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if _, err := ParseSignature(tt.input); !errors.Is(err, ErrInvalidSignature) {
				t.Fatalf("ParseSignature() error = %v, want ErrInvalidSignature", err)
			}
		})
	}
}

func TestVerify_FailureModesAndKeyRotationOverlap(t *testing.T) {
	t.Parallel()

	currentKey := newDeterministicTestKey(t, 0x41, 0x1000000000000001)
	nextKey := newDeterministicTestKey(t, 0x42, 0x2000000000000002)
	retiredKey := newDeterministicTestKey(t, 0x43, 0x3000000000000003)

	curPub, _ := ParsePublicKey(currentKey.encodePubBase64())
	nextPub, _ := ParsePublicKey(nextKey.encodePubBase64())
	retiredPub, _ := ParsePublicKey(retiredKey.encodePubBase64())
	ring := KeyRing{curPub, nextPub}

	payload := []byte("synapse release binary payload v2.5.1")

	// 1. Key-rotation overlap: both current and next keys verify; retired key is rejected.
	for _, signer := range []testKey{currentKey, nextKey} {
		sigBytes := signer.signMinisigForTest(t, AlgED, payload, "release", "v2.5.1", "\n")
		sig, err := ParseSignature(sigBytes)
		if err != nil {
			t.Fatal(err)
		}
		res, err := VerifyBytes(payload, sig, ring)
		if err != nil {
			t.Fatalf("expected key %016X in overlap ring to verify: %v", signer.keyID, err)
		}
		if res.KeyID != signer.keyID {
			t.Fatalf("matched KeyID = %016X, want %016X", res.KeyID, signer.keyID)
		}
	}

	retiredSig, _ := ParseSignature(retiredKey.signMinisigForTest(t, AlgED, payload, "old", "v2.4.0", "\n"))
	if _, err := VerifyBytes(payload, retiredSig, ring); !errors.Is(err, ErrKeyIDMismatch) {
		t.Fatalf("retired key error = %v, want ErrKeyIDMismatch", err)
	}
	if _, err := VerifyBytes(payload, retiredSig, nil); !errors.Is(err, ErrKeyIDMismatch) {
		t.Fatalf("empty ring error = %v, want ErrKeyIDMismatch", err)
	}

	// 2. Duplicate KeyID collision in KeyRing succeeds if the second matching key is authentic.
	collidingFake := PublicKey{Algorithm: AlgEd, KeyID: currentKey.keyID, PublicKey: retiredPub.PublicKey}
	collisionRing := KeyRing{collidingFake, curPub}
	curSig, _ := ParseSignature(currentKey.signMinisigForTest(t, AlgED, payload, "col", "ok", "\n"))
	if _, err := collisionRing.VerifyBytes(payload, curSig); err != nil {
		t.Fatalf("expected second matching KeyID entry to verify: %v", err)
	}

	// 3. 1-bit payload tamper fails for both ED and Ed.
	for _, alg := range []string{AlgED, AlgEd} {
		sig, _ := ParseSignature(currentKey.signMinisigForTest(t, alg, payload, "u", "trusted-ok", "\n"))
		tampered := append([]byte(nil), payload...)
		tampered[len(tampered)/2] ^= 0x01
		if _, err := ring.VerifyBytes(tampered, sig); !errors.Is(err, ErrInvalidSignature) {
			t.Fatalf("alg %s 1-bit payload flip error = %v, want ErrInvalidSignature", alg, err)
		}
	}

	// 4. CRITICAL: Tampered trusted comment WITH valid primary payload signature MUST fail closed!
	tamperedCommentSig := curSig
	tamperedCommentSig.TrustedComment = "ok-tampered-by-attacker"
	if _, err := ring.VerifyBytes(payload, tamperedCommentSig); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("tampered trusted comment error = %v, want ErrInvalidSignature", err)
	}

	// 5. Swapped KeyID (claiming nextKey's KeyID on currentKey's signature) fails closed.
	swappedKeyIDSig := curSig
	swappedKeyIDSig.KeyID = nextKey.keyID
	if _, err := ring.VerifyBytes(payload, swappedKeyIDSig); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("swapped KeyID error = %v, want ErrInvalidSignature", err)
	}

	// 6. Structurally invalid Signature / KeyRing / nil reader defensive checks.
	if _, err := ring.VerifyReader(nil, curSig); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("nil reader error = %v, want ErrInvalidSignature", err)
	}
	if _, err := ring.VerifyBytes(payload, Signature{Algorithm: "ZZ"}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("invalid Signature struct error = %v, want ErrInvalidSignature", err)
	}
	if _, err := ring.VerifyBytes(payload, Signature{Algorithm: AlgED, Signature: []byte{1}}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("short primary Signature struct error = %v, want ErrInvalidSignature", err)
	}
	if _, err := ring.VerifyBytes(payload, Signature{Algorithm: AlgED, Signature: make([]byte, ed25519.SignatureSize), GlobalSignature: []byte{1}}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("short global Signature struct error = %v, want ErrInvalidSignature", err)
	}
	badRing := KeyRing{{Algorithm: "XX", KeyID: currentKey.keyID, PublicKey: []byte{1}}}
	if _, err := badRing.VerifyBytes(payload, curSig); !errors.Is(err, ErrInvalidPublicKey) {
		t.Fatalf("invalid PublicKey in ring error = %v, want ErrInvalidPublicKey", err)
	}
}

type chunkedPatternReader struct {
	remaining int64
	chunkMax  int
	failErr   error
}

func (c *chunkedPatternReader) Read(p []byte) (int, error) {
	if c.failErr != nil {
		return 0, c.failErr
	}
	if c.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(p)
	if c.chunkMax > 0 && n > c.chunkMax {
		n = c.chunkMax
	}
	if int64(n) > c.remaining {
		n = int(c.remaining)
	}
	for i := range n {
		p[i] = byte((c.remaining - int64(i)) & 0xFF)
	}
	c.remaining -= int64(n)
	return n, nil
}

func TestVerify_StreamingLargeEDOversizedLegacyEdAndFiles(t *testing.T) {
	t.Parallel()

	tk := newDeterministicTestKey(t, 0x55, 0x9988776655443322)
	pk, _ := ParsePublicKey(tk.encodePubBase64())
	ring := KeyRing{pk}

	// 1. Streaming 5 MiB reader in small chunks for prehashed "ED".
	const streamSize = 5 * 1024 * 1024
	hasher, err := blake2b.New512(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(hasher, &chunkedPatternReader{remaining: streamSize, chunkMax: 4096}); err != nil {
		t.Fatal(err)
	}
	var digest [64]byte
	copy(digest[:], hasher.Sum(nil))
	primary := ed25519.Sign(tk.priv, digest[:])
	trusted := "large-binary-stream"
	global := ed25519.Sign(tk.priv, append(append([]byte(nil), primary...), []byte(trusted)...))
	streamSig := Signature{
		Algorithm:       AlgED,
		KeyID:           tk.keyID,
		Signature:       primary,
		TrustedComment:  trusted,
		GlobalSignature: global,
	}

	res, err := VerifyReader(&chunkedPatternReader{remaining: streamSize, chunkMax: 1021}, streamSig, ring)
	if err != nil {
		t.Fatalf("streaming 5 MiB ED verification failed: %v", err)
	}
	if res.Algorithm != AlgED || res.KeyIDHex != pk.KeyIDHex() {
		t.Fatalf("unexpected streaming Result: %+v", res)
	}

	// Reader I/O error propagates for both ED and Ed.
	ioBoom := errors.New("simulated disk read failure")
	if _, err := pk.VerifyReader(&chunkedPatternReader{failErr: ioBoom}, streamSig); !errors.Is(err, ioBoom) {
		t.Fatalf("expected ED reader I/O error propagation, got %v", err)
	}
	legacySmallSig, _ := ParseSignature(tk.signMinisigForTest(t, AlgEd, []byte("small"), "u", "t", "\n"))
	if _, err := pk.VerifyReader(&chunkedPatternReader{failErr: ioBoom}, legacySmallSig); !errors.Is(err, ioBoom) {
		t.Fatalf("expected Ed reader I/O error propagation, got %v", err)
	}

	// 2. Legacy "Ed" rejects payloads exceeding MaxLegacyEdBytes (64 MiB).
	oversizedReader := &chunkedPatternReader{remaining: MaxLegacyEdBytes + 1, chunkMax: 64 * 1024}
	if _, err := VerifyReader(oversizedReader, legacySmallSig, ring); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized legacy Ed reader error = %v, want ErrPayloadTooLarge", err)
	}
	if _, err := verifyBytesWithLimit(make([]byte, 128), legacySmallSig, ring, 64); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("oversized legacy Ed bytes error = %v, want ErrPayloadTooLarge", err)
	}

	// 3. File helpers: LoadSignatureFile and VerifyFile.
	dir := t.TempDir()
	binPath := filepath.Join(dir, "synapse-linux-amd64")
	sigPath := binPath + ".minisig"
	binData := []byte("static-elf-payload-fixture")
	if err := os.WriteFile(binPath, binData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigPath, tk.signMinisigForTest(t, AlgED, binData, "file", "v2.5.1", "\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyFile(binPath, sigPath, ring); err != nil {
		t.Fatalf("VerifyFile() unexpected error: %v", err)
	}
	if _, err := VerifyFile(filepath.Join(dir, "missing"), sigPath, ring); err == nil {
		t.Fatal("expected error for missing payload file")
	}
	if _, err := VerifyFile(dir, sigPath, ring); err == nil {
		t.Fatal("expected error when payload path is a directory")
	}
	if _, err := VerifyFile(binPath, filepath.Join(dir, "missing.minisig"), ring); err == nil {
		t.Fatal("expected error for missing signature file")
	}
}

type propSigCase struct {
	Seed     [ed25519.SeedSize]byte
	KeyID    uint64
	Payload  []byte
	UsePreED bool
	ChunkLen uint8
	FlipBit  uint16
}

func (propSigCase) Generate(r *rand.Rand, _ int) reflect.Value {
	var c propSigCase
	_, _ = r.Read(c.Seed[:])
	c.KeyID = r.Uint64()
	c.Payload = make([]byte, 1+r.Intn(512))
	_, _ = r.Read(c.Payload)
	c.UsePreED = r.Intn(2) == 1
	c.ChunkLen = uint8(1 + r.Intn(64))
	c.FlipBit = uint16(r.Intn(len(c.Payload) * 8))
	return reflect.ValueOf(c)
}

func TestProperty_SignVerifyEquivalenceAndBitFlipSoundness(t *testing.T) {
	t.Parallel()

	prop := func(c propSigCase) bool {
		priv := ed25519.NewKeyFromSeed(c.Seed[:])
		pub := priv.Public().(ed25519.PublicKey)
		tk := testKey{keyID: c.KeyID, pub: pub, priv: priv}
		pk, err := ParsePublicKey(tk.encodePubBase64())
		if err != nil {
			return false
		}
		alg := AlgEd
		if c.UsePreED {
			alg = AlgED
		}
		rawSig := tk.signMinisigForTest(t, alg, c.Payload, "prop", "trusted-prop", "\n")
		sig, err := ParseSignature(rawSig)
		if err != nil {
			return false
		}

		// Streaming chunked reader must agree identically with VerifyBytes.
		r1, err1 := pk.VerifyBytes(c.Payload, sig)
		r2, err2 := pk.VerifyReader(iotestChunkReader(c.Payload, int(c.ChunkLen)), sig)
		if err1 != nil || err2 != nil || r1 != r2 {
			return false
		}

		// Single-bit payload flip must fail closed.
		flipped := append([]byte(nil), c.Payload...)
		flipped[int(c.FlipBit)/8] ^= 1 << (c.FlipBit % 8)
		if _, err := pk.VerifyBytes(flipped, sig); !errors.Is(err, ErrInvalidSignature) {
			return false
		}

		// Single-bit trusted-comment mutation must fail closed even with valid payload signature.
		badTrusted := sig
		badTrusted.TrustedComment += "!"
		if _, err := pk.VerifyBytes(c.Payload, badTrusted); !errors.Is(err, ErrInvalidSignature) {
			return false
		}
		return true
	}

	if err := quick.Check(prop, &quick.Config{MaxCount: 100}); err != nil {
		t.Fatalf("signature soundness property failed: %v", err)
	}
}

func iotestChunkReader(data []byte, chunk int) io.Reader {
	pr, pw := io.Pipe()
	go func() {
		for len(data) > 0 {
			n := chunk
			if n > len(data) {
				n = len(data)
			}
			_, _ = pw.Write(data[:n])
			data = data[n:]
		}
		_ = pw.Close()
	}()
	return pr
}

func FuzzParseSignature(f *testing.F) {
	f.Add([]byte("untrusted comment: sig\n" +
		"RUQYB/bl1MOyodvc95x1OBT29p4ZQZ+l6e6NN4gRas86PmKI67cpZJoGkEc3rimBiI/hsGzko/1nhlC7v5F6DjqN8bHN83+VYQw=\n" +
		"trusted comment: timestamp:1797500000\n" +
		"pKKKIwCNgN0y619GBbrElDqVvqBcDt8VSavWDVnQkkU34Tn1S16imZTYXW5iJL1P3JDoO3QPyFBPP7BDjNXHAA==\n"))
	f.Add([]byte(""))
	f.Add([]byte("untrusted comment: bad\nabc\ntrusted comment: t\ndef\n"))

	f.Fuzz(func(t *testing.T, raw []byte) {
		sig, err := ParseSignature(raw)
		if err != nil {
			if !errors.Is(err, ErrInvalidSignature) {
				t.Fatalf("unexpected error type: %v", err)
			}
			return
		}
		if sig.Algorithm != AlgEd && sig.Algorithm != AlgED {
			t.Fatalf("unexpected algorithm %q", sig.Algorithm)
		}
		if len(sig.Signature) != ed25519.SignatureSize || len(sig.GlobalSignature) != ed25519.SignatureSize {
			t.Fatalf("unexpected signature lengths: %d / %d", len(sig.Signature), len(sig.GlobalSignature))
		}
	})
}
