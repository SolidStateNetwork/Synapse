package minisign

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
)

type testKey struct {
	keyID uint64
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
}

func newDeterministicTestKey(t testing.TB, seedByte byte, keyID uint64) testKey {
	t.Helper()
	seed := bytes.Repeat([]byte{seedByte}, ed25519.SeedSize)
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	return testKey{
		keyID: keyID,
		pub:   pub,
		priv:  priv,
	}
}

func (tk testKey) encodePubBase64() string {
	raw := make([]byte, PublicKeyWireSize)
	copy(raw[0:2], AlgEd)
	binary.LittleEndian.PutUint64(raw[2:10], tk.keyID)
	copy(raw[10:42], tk.pub)
	return base64.StdEncoding.EncodeToString(raw)
}

func (tk testKey) encodePubFile(comment, lineEnding string) string {
	return "untrusted comment: " + comment + lineEnding + tk.encodePubBase64() + lineEnding
}

func TestParsePublicKey_ValidFormats(t *testing.T) {
	t.Parallel()

	// Official minisign specification public key structure vector:
	// "Ed" (0x45, 0x64) + 8-byte little-endian key ID E7620F1842B4E81F + 32-byte Ed25519 key.
	const officialSpecPubB64 = "RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3"

	tests := []struct {
		name        string
		input       string
		wantKeyID   uint64
		wantHex     string
		wantComment string
	}{
		{
			name:        "single-line base64 string",
			input:       officialSpecPubB64,
			wantKeyID:   0xE7620F1842B4E81F,
			wantHex:     "E7620F1842B4E81F",
			wantComment: "",
		},
		{
			name:        "single-line base64 with trailing LF",
			input:       officialSpecPubB64 + "\n",
			wantKeyID:   0xE7620F1842B4E81F,
			wantHex:     "E7620F1842B4E81F",
			wantComment: "",
		},
		{
			name:        "single-line base64 with trailing CRLF",
			input:       officialSpecPubB64 + "\r\n",
			wantKeyID:   0xE7620F1842B4E81F,
			wantHex:     "E7620F1842B4E81F",
			wantComment: "",
		},
		{
			name:        "two-line pub file LF",
			input:       "untrusted comment: minisign public key E7620F1842B4E81F\n" + officialSpecPubB64 + "\n",
			wantKeyID:   0xE7620F1842B4E81F,
			wantHex:     "E7620F1842B4E81F",
			wantComment: "minisign public key E7620F1842B4E81F",
		},
		{
			name:        "two-line pub file CRLF without trailing newline",
			input:       "untrusted comment: release key\r\n" + officialSpecPubB64,
			wantKeyID:   0xE7620F1842B4E81F,
			wantHex:     "E7620F1842B4E81F",
			wantComment: "release key",
		},
		{
			name:        "two-line pub file empty untrusted comment text",
			input:       "untrusted comment: \n" + officialSpecPubB64,
			wantKeyID:   0xE7620F1842B4E81F,
			wantHex:     "E7620F1842B4E81F",
			wantComment: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			pk, err := ParsePublicKey(tt.input)
			if err != nil {
				t.Fatalf("ParsePublicKey() unexpected error: %v", err)
			}
			if pk.Algorithm != AlgEd {
				t.Fatalf("Algorithm = %q, want %q", pk.Algorithm, AlgEd)
			}
			if pk.KeyID != tt.wantKeyID {
				t.Fatalf("KeyID = 0x%016X, want 0x%016X", pk.KeyID, tt.wantKeyID)
			}
			if pk.KeyIDHex() != tt.wantHex {
				t.Fatalf("KeyIDHex() = %q, want %q", pk.KeyIDHex(), tt.wantHex)
			}
			if pk.UntrustedComment != tt.wantComment {
				t.Fatalf("UntrustedComment = %q, want %q", pk.UntrustedComment, tt.wantComment)
			}
			if len(pk.PublicKey) != ed25519.PublicKeySize {
				t.Fatalf("len(PublicKey) = %d, want %d", len(pk.PublicKey), ed25519.PublicKeySize)
			}
			if err := pk.Validate(); err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
		})
	}
}

func TestParsePublicKey_RejectsMalformedInputs(t *testing.T) {
	t.Parallel()

	tk := newDeterministicTestKey(t, 0x11, 0x0102030405060708)
	validB64 := tk.encodePubBase64()

	wrongAlgRaw := make([]byte, PublicKeyWireSize)
	copy(wrongAlgRaw[0:2], "ED") // Public keys in minisign MUST use "Ed", never "ED" or anything else.
	binary.LittleEndian.PutUint64(wrongAlgRaw[2:10], tk.keyID)
	copy(wrongAlgRaw[10:42], tk.pub)
	wrongAlgB64 := base64.StdEncoding.EncodeToString(wrongAlgRaw)

	shortRaw := make([]byte, PublicKeyWireSize-1)
	copy(shortRaw[0:2], AlgEd)
	shortB64 := base64.StdEncoding.EncodeToString(shortRaw)

	longRaw := make([]byte, PublicKeyWireSize+1)
	copy(longRaw[0:2], AlgEd)
	longB64 := base64.StdEncoding.EncodeToString(longRaw)

	tests := []struct {
		name  string
		input []byte
	}{
		{
			name:  "empty input",
			input: nil,
		},
		{
			name:  "single newline only",
			input: []byte("\n"),
		},
		{
			name:  "two-line file with empty base64 second line",
			input: []byte("untrusted comment: empty second line\n\n"),
		},
		{
			name:  "whitespace only",
			input: []byte("   \n"),
		},
		{
			name:  "oversized input",
			input: bytes.Repeat([]byte("A"), MaxPublicKeyFileBytes+1),
		},
		{
			name:  "embedded NUL byte",
			input: []byte("untrusted comment: bad\x00\n" + validB64),
		},
		{
			name:  "bare CR without LF",
			input: []byte("untrusted comment: bad\r" + validB64),
		},
		{
			name:  "missing untrusted comment prefix on two-line file",
			input: []byte("comment: wrong prefix\n" + validB64),
		},
		{
			name:  "trailing third line garbage",
			input: []byte("untrusted comment: ok\n" + validB64 + "\ntrailing garbage\n"),
		},
		{
			name:  "trailing blank line after EOF newline",
			input: []byte("untrusted comment: ok\n" + validB64 + "\n\n"),
		},
		{
			name:  "trailing garbage on base64 line",
			input: []byte(validB64 + " extra"),
		},
		{
			name:  "leading whitespace on base64 line",
			input: []byte(" " + validB64),
		},
		{
			name:  "malformed base64 characters",
			input: []byte("RW!!!not-valid-base64!!!"),
		},
		{
			name:  "decoded length 41 bytes (too short)",
			input: []byte(shortB64),
		},
		{
			name:  "decoded length 43 bytes (too long)",
			input: []byte(longB64),
		},
		{
			name:  "non-Ed algorithm header ED",
			input: []byte(wrongAlgB64),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParsePublicKeyBytes(tt.input)
			if !errors.Is(err, ErrInvalidPublicKey) {
				t.Fatalf("ParsePublicKeyBytes() error = %v, want ErrInvalidPublicKey", err)
			}
		})
	}
}

func TestPublicKeyAndKeyRing_ValidateAndLoadFile(t *testing.T) {
	t.Parallel()

	tk := newDeterministicTestKey(t, 0x22, 0xCAFEBABE01020304)
	dir := t.TempDir()

	pubPath := filepath.Join(dir, "release.pub")
	if err := os.WriteFile(pubPath, []byte(tk.encodePubFile("test release key", "\n")), 0o600); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadPublicKeyFile(pubPath)
	if err != nil {
		t.Fatalf("LoadPublicKeyFile() unexpected error: %v", err)
	}
	if loaded.KeyID != tk.keyID || !bytes.Equal(loaded.PublicKey, tk.pub) {
		t.Fatalf("loaded key mismatch: got keyID=%016X, want %016X", loaded.KeyID, tk.keyID)
	}

	// Missing file returns I/O error.
	if _, err := LoadPublicKeyFile(filepath.Join(dir, "missing.pub")); err == nil {
		t.Fatal("expected error for missing public key file")
	}

	// Directory path instead of file fails cleanly.
	if _, err := LoadPublicKeyFile(dir); err == nil {
		t.Fatal("expected error when loading directory as public key file")
	}

	// Oversized file fails with ErrInvalidPublicKey without unbounded read.
	hugePath := filepath.Join(dir, "huge.pub")
	if err := os.WriteFile(hugePath, bytes.Repeat([]byte("X"), MaxPublicKeyFileBytes+128), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPublicKeyFile(hugePath); !errors.Is(err, ErrInvalidPublicKey) {
		t.Fatalf("LoadPublicKeyFile(huge) error = %v, want ErrInvalidPublicKey", err)
	}

	// Manually constructed invalid PublicKey structs fail Validate.
	badAlg := PublicKey{Algorithm: "XX", KeyID: 1, PublicKey: make([]byte, ed25519.PublicKeySize)}
	if !errors.Is(badAlg.Validate(), ErrInvalidPublicKey) {
		t.Fatalf("badAlg.Validate() = %v, want ErrInvalidPublicKey", badAlg.Validate())
	}
	badLen := PublicKey{Algorithm: AlgEd, KeyID: 1, PublicKey: []byte{1, 2, 3}}
	if !errors.Is(badLen.Validate(), ErrInvalidPublicKey) {
		t.Fatalf("badLen.Validate() = %v, want ErrInvalidPublicKey", badLen.Validate())
	}

	// KeyRing validation.
	var emptyRing KeyRing
	if !errors.Is(emptyRing.Validate(), ErrKeyIDMismatch) {
		t.Fatalf("emptyRing.Validate() = %v, want ErrKeyIDMismatch", emptyRing.Validate())
	}
	badRing := KeyRing{loaded, badLen}
	if !errors.Is(badRing.Validate(), ErrInvalidPublicKey) {
		t.Fatalf("badRing.Validate() = %v, want ErrInvalidPublicKey", badRing.Validate())
	}
	goodRing := KeyRing{loaded}
	if err := goodRing.Validate(); err != nil {
		t.Fatalf("goodRing.Validate() unexpected error: %v", err)
	}
}

type propPubKeyInput struct {
	KeyID   uint64
	PubSeed [ed25519.SeedSize]byte
	TwoLine bool
	UseCRLF bool
	Comment string
}

func (propPubKeyInput) Generate(r *rand.Rand, _ int) reflect.Value {
	var in propPubKeyInput
	in.KeyID = r.Uint64()
	_, _ = r.Read(in.PubSeed[:])
	in.TwoLine = r.Intn(2) == 1
	in.UseCRLF = r.Intn(2) == 1
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 _-.:/"
	n := r.Intn(40)
	var sb strings.Builder
	for range n {
		sb.WriteByte(alphabet[r.Intn(len(alphabet))])
	}
	in.Comment = sb.String()
	return reflect.ValueOf(in)
}

func TestProperty_PublicKeyEncodeParseRoundtrip(t *testing.T) {
	t.Parallel()

	prop := func(in propPubKeyInput) bool {
		priv := ed25519.NewKeyFromSeed(in.PubSeed[:])
		pub := priv.Public().(ed25519.PublicKey)
		tk := testKey{keyID: in.KeyID, pub: pub, priv: priv}

		eol := "\n"
		if in.UseCRLF {
			eol = "\r\n"
		}
		var encoded string
		if in.TwoLine {
			encoded = tk.encodePubFile(in.Comment, eol)
		} else {
			encoded = tk.encodePubBase64()
		}

		parsed, err := ParsePublicKey(encoded)
		if err != nil {
			return false
		}
		if parsed.Algorithm != AlgEd || parsed.KeyID != in.KeyID || !bytes.Equal(parsed.PublicKey, pub) {
			return false
		}
		if in.TwoLine && parsed.UntrustedComment != in.Comment {
			return false
		}
		return true
	}

	if err := quick.Check(prop, &quick.Config{MaxCount: 200}); err != nil {
		t.Fatalf("public key roundtrip property failed: %v", err)
	}
}

func FuzzParsePublicKey(f *testing.F) {
	f.Add("RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3")
	f.Add("untrusted comment: minisign public key\nRWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3\n")
	f.Add("")
	f.Add("untrusted comment: malformed\nnot-base64\n")

	f.Fuzz(func(t *testing.T, raw string) {
		pk, err := ParsePublicKey(raw)
		if err != nil {
			if !errors.Is(err, ErrInvalidPublicKey) {
				t.Fatalf("unexpected non-ErrInvalidPublicKey error: %v", err)
			}
			return
		}
		if err := pk.Validate(); err != nil {
			t.Fatalf("parsed PublicKey failed Validate(): %v", err)
		}
		if len(pk.KeyIDHex()) != 16 {
			t.Fatalf("unexpected KeyIDHex length: %q", pk.KeyIDHex())
		}
	})
}
