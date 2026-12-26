package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

const (
	axonMinisignPubMaxBytes = 4096
	axonMinisignSigMaxBytes = 64 * 1024
	axonMinisignMaxLegacyEd = int64(64 * 1024 * 1024)
	axonUntrustedPrefix     = "untrusted comment: "
	axonTrustedPrefix       = "trusted comment: "
)

var (
	blake2bIV = [8]uint64{
		0x6a09e667f3bcc908, 0xbb67ae8584caa73b, 0x3c6ef372fe94f82b, 0xa54ff53a5f1d36f1,
		0x510e527fade682d1, 0x9b05688c2b3e6c1f, 0x1f83d9abfb41bd6b, 0x5be0cd19137e2179,
	}
	blake2bSigma = [12][16]uint8{
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
		{14, 10, 4, 8, 9, 15, 13, 6, 1, 12, 0, 2, 11, 7, 5, 3},
		{11, 8, 12, 0, 5, 2, 15, 13, 10, 14, 3, 6, 7, 1, 9, 4},
		{7, 9, 3, 1, 13, 12, 11, 14, 2, 6, 5, 10, 4, 0, 15, 8},
		{9, 0, 5, 7, 2, 4, 10, 15, 14, 1, 11, 12, 6, 8, 3, 13},
		{2, 12, 6, 10, 0, 11, 8, 3, 4, 13, 7, 5, 15, 14, 1, 9},
		{12, 5, 1, 15, 14, 13, 4, 10, 0, 7, 6, 3, 9, 2, 8, 11},
		{13, 11, 7, 14, 12, 1, 3, 9, 5, 0, 15, 4, 8, 6, 2, 10},
		{6, 15, 14, 9, 11, 3, 0, 8, 12, 2, 13, 7, 1, 4, 10, 5},
		{10, 2, 8, 4, 7, 6, 1, 5, 15, 11, 9, 14, 3, 12, 13, 0},
		{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
		{14, 10, 4, 8, 9, 15, 13, 6, 1, 12, 0, 2, 11, 7, 5, 3},
	}
)

func blake2bG(v *[16]uint64, a, b, c, d int, x, y uint64) {
	v[a] += v[b] + x
	v[d] = bits.RotateLeft64(v[d]^v[a], -32)
	v[c] += v[d]
	v[b] = bits.RotateLeft64(v[b]^v[c], -24)
	v[a] += v[b] + y
	v[d] = bits.RotateLeft64(v[d]^v[a], -16)
	v[c] += v[d]
	v[b] = bits.RotateLeft64(v[b]^v[c], -63)
}

func blake2bCompress(h *[8]uint64, block [128]byte, tLo uint64, final bool) {
	var m [16]uint64
	for i := range 16 {
		m[i] = binary.LittleEndian.Uint64(block[i*8 : i*8+8])
	}
	var v [16]uint64
	copy(v[:8], h[:])
	copy(v[8:], blake2bIV[:])
	v[12] ^= tLo
	if final {
		v[14] = ^v[14]
	}
	for r := range 12 {
		s := blake2bSigma[r]
		blake2bG(&v, 0, 4, 8, 12, m[s[0]], m[s[1]])
		blake2bG(&v, 1, 5, 9, 13, m[s[2]], m[s[3]])
		blake2bG(&v, 2, 6, 10, 14, m[s[4]], m[s[5]])
		blake2bG(&v, 3, 7, 11, 15, m[s[6]], m[s[7]])
		blake2bG(&v, 0, 5, 10, 15, m[s[8]], m[s[9]])
		blake2bG(&v, 1, 6, 11, 12, m[s[10]], m[s[11]])
		blake2bG(&v, 2, 7, 8, 13, m[s[12]], m[s[13]])
		blake2bG(&v, 3, 4, 9, 14, m[s[14]], m[s[15]])
	}
	for i := range 8 {
		h[i] ^= v[i] ^ v[i+8]
	}
}

// blake2bSum512 computes an unkeyed RFC 7693 BLAKE2b-512 digest using Go stdlib only.
func blake2bSum512(r io.Reader) ([64]byte, error) {
	h := blake2bIV
	h[0] ^= 0x01010040 // fanout=1, depth=1, digest=64
	var pending, buf [128]byte
	pendingLen := 0
	var total uint64
	for {
		n, err := io.ReadFull(r, buf[:])
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return [64]byte{}, err
		}
		if n > 0 {
			if pendingLen == 128 {
				total += 128
				blake2bCompress(&h, pending, total, false)
				pendingLen = 0
			}
			copy(pending[pendingLen:], buf[:n])
			pendingLen += n
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
	}
	clear(pending[pendingLen:])
	total += uint64(pendingLen)
	blake2bCompress(&h, pending, total, true)
	var out [64]byte
	for i := range 8 {
		binary.LittleEndian.PutUint64(out[i*8:i*8+8], h[i])
	}
	return out, nil
}

type axonMinisignKey struct {
	keyID  uint64
	pubKey ed25519.PublicKey
}

type axonMinisignSig struct {
	alg            string
	keyID          uint64
	primarySig     []byte
	trustedComment string
	globalSig      []byte
}

func normalizeMinisignLines(b []byte) ([]string, error) {
	if len(b) == 0 || bytes.IndexByte(b, 0) >= 0 {
		return nil, errors.New("empty or binary minisign input")
	}
	norm := strings.ReplaceAll(string(b), "\r\n", "\n")
	if strings.IndexByte(norm, '\r') >= 0 {
		return nil, errors.New("bare CR in minisign input")
	}
	norm = strings.TrimSuffix(norm, "\n")
	if norm == "" {
		return nil, errors.New("empty minisign lines")
	}
	return strings.Split(norm, "\n"), nil
}

func readBoundedRegular(path string, maxBytes int64) ([]byte, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() || linfo.Size() <= 0 || linfo.Size() > maxBytes {
		return nil, fmt.Errorf("file outside regular bounds (1..%d bytes)", maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) || finfo.Size() <= 0 || finfo.Size() > maxBytes {
		return nil, errors.New("file changed or outside regular bounds during open")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil || int64(len(data)) == 0 || int64(len(data)) > maxBytes {
		return nil, errors.New("file read failed or outside bounds")
	}
	return data, nil
}

func parseAxonMinisignKey(b []byte) (axonMinisignKey, error) {
	if len(b) > axonMinisignPubMaxBytes {
		return axonMinisignKey{}, errors.New("public key exceeds size limit")
	}
	lines, err := normalizeMinisignLines(b)
	if err != nil {
		return axonMinisignKey{}, err
	}
	var b64 string
	switch len(lines) {
	case 1:
		b64 = lines[0]
	case 2:
		if !strings.HasPrefix(lines[0], axonUntrustedPrefix) {
			return axonMinisignKey{}, errors.New("missing untrusted comment header")
		}
		b64 = lines[1]
	default:
		return axonMinisignKey{}, errors.New("expected 1 or 2 public key lines")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(b64)
	if err != nil || len(decoded) != 42 || string(decoded[0:2]) != "Ed" {
		return axonMinisignKey{}, errors.New("invalid minisign public key encoding")
	}
	pk := make(ed25519.PublicKey, ed25519.PublicKeySize)
	copy(pk, decoded[10:42])
	return axonMinisignKey{keyID: binary.LittleEndian.Uint64(decoded[2:10]), pubKey: pk}, nil
}

func parseAxonMinisignSig(b []byte) (axonMinisignSig, error) {
	if len(b) > axonMinisignSigMaxBytes {
		return axonMinisignSig{}, errors.New("signature exceeds size limit")
	}
	lines, err := normalizeMinisignLines(b)
	if err != nil {
		return axonMinisignSig{}, err
	}
	if len(lines) != 4 || !strings.HasPrefix(lines[0], axonUntrustedPrefix) || !strings.HasPrefix(lines[2], axonTrustedPrefix) {
		return axonMinisignSig{}, errors.New("invalid 4-line minisign signature format")
	}
	rawPrimary, err := base64.StdEncoding.Strict().DecodeString(lines[1])
	if err != nil || len(rawPrimary) != 74 {
		return axonMinisignSig{}, errors.New("invalid primary signature encoding")
	}
	alg := string(rawPrimary[0:2])
	if alg != "Ed" && alg != "ED" {
		return axonMinisignSig{}, errors.New("unsupported signature algorithm")
	}
	rawGlobal, err := base64.StdEncoding.Strict().DecodeString(lines[3])
	if err != nil || len(rawGlobal) != ed25519.SignatureSize {
		return axonMinisignSig{}, errors.New("invalid global signature encoding")
	}
	return axonMinisignSig{
		alg: alg, keyID: binary.LittleEndian.Uint64(rawPrimary[2:10]),
		primarySig:     append([]byte(nil), rawPrimary[10:74]...),
		trustedComment: strings.TrimPrefix(lines[2], axonTrustedPrefix),
		globalSig:      append([]byte(nil), rawGlobal...),
	}, nil
}

func loadAxonMinisignKeyRing(inlineKeys, keyFiles []string) ([]axonMinisignKey, error) {
	var ring []axonMinisignKey
	for _, raw := range inlineKeys {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: empty inline public key entry", updater.ErrSignatureInvalid)
		}
		k, err := parseAxonMinisignKey([]byte(trimmed))
		if err != nil {
			return nil, fmt.Errorf("%w: inline public key: %w", updater.ErrSignatureInvalid, err)
		}
		ring = append(ring, k)
	}
	for _, path := range keyFiles {
		trimmed := strings.TrimSpace(path)
		if trimmed == "" {
			return nil, fmt.Errorf("%w: empty public key file path", updater.ErrSignatureInvalid)
		}
		data, err := readBoundedRegular(trimmed, axonMinisignPubMaxBytes)
		if err != nil {
			return nil, fmt.Errorf("%w: reading public key file: %w", updater.ErrSignatureInvalid, err)
		}
		k, err := parseAxonMinisignKey(data)
		if err != nil {
			return nil, fmt.Errorf("%w: parsing public key file: %w", updater.ErrSignatureInvalid, err)
		}
		ring = append(ring, k)
	}
	return ring, nil
}

type axonSigVerifier struct {
	keys    []axonMinisignKey
	sigFile string
	sigURL  string
	client  *http.Client
	timeout time.Duration
}

func newAxonSigVerifier(keys []axonMinisignKey, sigFile, sigURL string, client *http.Client, timeout time.Duration) updater.SignatureVerifier {
	return &axonSigVerifier{keys: keys, sigFile: sigFile, sigURL: sigURL, client: client, timeout: timeout}
}

func (v *axonSigVerifier) Verify(ctx context.Context, artifactPath string, _ string) error {
	var (
		rawSig []byte
		err    error
	)
	if v.sigFile != "" {
		rawSig, err = readBoundedRegular(v.sigFile, axonMinisignSigMaxBytes)
	} else {
		rawSig, err = v.fetchSig(ctx)
	}
	if err != nil {
		return fmt.Errorf("%w: loading signature: %w", updater.ErrSignatureInvalid, sanitizeUpdateErr(err))
	}
	sig, err := parseAxonMinisignSig(rawSig)
	if err != nil {
		return fmt.Errorf("%w: %w", updater.ErrSignatureInvalid, err)
	}
	var matched []axonMinisignKey
	globalMsg := append(append([]byte(nil), sig.primarySig...), []byte(sig.trustedComment)...)
	for _, k := range v.keys {
		if k.keyID == sig.keyID && ed25519.Verify(k.pubKey, globalMsg, sig.globalSig) {
			matched = append(matched, k)
		}
	}
	if len(matched) == 0 {
		return fmt.Errorf("%w: no matching key verified trusted comment signature", updater.ErrSignatureInvalid)
	}
	linfo, err := os.Lstat(artifactPath)
	if err != nil || !linfo.Mode().IsRegular() || linfo.Size() <= 0 {
		return fmt.Errorf("%w: artifact must be a non-empty regular file", updater.ErrSignatureInvalid)
	}
	f, err := os.Open(artifactPath)
	if err != nil {
		return fmt.Errorf("%w: opening artifact: %w", updater.ErrSignatureInvalid, err)
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) || finfo.Size() <= 0 {
		return fmt.Errorf("%w: artifact changed during open", updater.ErrSignatureInvalid)
	}
	var payload []byte
	if sig.alg == "ED" {
		sum, err := blake2bSum512(f)
		if err != nil {
			return fmt.Errorf("%w: hashing artifact: %w", updater.ErrSignatureInvalid, err)
		}
		payload = sum[:]
	} else {
		payload, err = io.ReadAll(io.LimitReader(f, axonMinisignMaxLegacyEd+1))
		if err != nil || int64(len(payload)) > axonMinisignMaxLegacyEd {
			return fmt.Errorf("%w: legacy Ed payload read failed", updater.ErrSignatureInvalid)
		}
	}
	for _, k := range matched {
		if ed25519.Verify(k.pubKey, payload, sig.primarySig) {
			return nil
		}
	}
	return fmt.Errorf("%w: payload signature verification failed", updater.ErrSignatureInvalid)
}

func (v *axonSigVerifier) fetchSig(ctx context.Context) ([]byte, error) {
	if v.client == nil || v.sigURL == "" {
		return nil, errors.New("signature URL client not configured")
	}
	reqCtx := ctx
	if v.timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, v.timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, v.sigURL, nil)
	if err != nil {
		return nil, sanitizeUpdateErr(err)
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, sanitizeUpdateErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("signature endpoint returned HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, axonMinisignSigMaxBytes+1))
	if err != nil || len(data) == 0 || len(data) > axonMinisignSigMaxBytes {
		return nil, errors.New("signature response outside size bounds")
	}
	return data, nil
}
