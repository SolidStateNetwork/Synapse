package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/agents/axon/internal/updater"
)

func seedMTLS13Fixture(t *testing.T, cfgDir string) (string, func()) {
	t.Helper()
	caPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign, BasicConstraintsValid: true, IsCA: true,
	}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caPriv.PublicKey, caPriv)
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	makeLeaf := func(serial int64, cn string, dns []string, eku x509.ExtKeyUsage) tls.Certificate {
		priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: cn}, DNSNames: dns,
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{eku},
		}
		der, _ := x509.CreateCertificate(rand.Reader, tmpl, caCert, &priv.PublicKey, caPriv)
		keyDER, _ := x509.MarshalECPrivateKey(priv)
		certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
		keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
		tc, err := tls.X509KeyPair(certPEM, keyPEM)
		if err != nil {
			t.Fatalf("X509KeyPair: %v", err)
		}
		return tc
	}
	srvCert := makeLeaf(2, "synapse-core-gateway", []string{"synapse-core-gateway"}, x509.ExtKeyUsageServerAuth)
	cliPriv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	cliTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "node-1"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cliDER, _ := x509.CreateCertificate(rand.Reader, cliTmpl, caCert, &cliPriv.PublicKey, caPriv)
	cliKeyDER, _ := x509.MarshalECPrivateKey(cliPriv)

	pool := x509.NewCertPool()
	pool.AddCert(caCert)
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13,
		Certificates: []tls.Certificate{srvCert}, ClientCAs: pool,
		ClientAuth: tls.RequireAndVerifyClientCert,
	})
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.(*tls.Conn).Handshake()
			_ = conn.Close()
		}
	}()
	_ = os.WriteFile(filepath.Join(cfgDir, "ca.crt"), caPEM, 0o600)
	_ = os.WriteFile(filepath.Join(cfgDir, "node.crt"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cliDER}), 0o600)
	_ = os.WriteFile(filepath.Join(cfgDir, "node.key"), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: cliKeyDER}), 0o600)
	cfgJSON := `{"node_id":"n1","core_http":"https://127.0.0.1:1","core_gateway":"` + ln.Addr().String() + `","cert_file":"` + filepath.Join(cfgDir, "node.crt") + `","key_file":"` + filepath.Join(cfgDir, "node.key") + `","ca_cert_file":"` + filepath.Join(cfgDir, "ca.crt") + `"}`
	_ = os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(cfgJSON), 0o600)
	return ln.Addr().String(), func() { _ = ln.Close(); <-done }
}

func TestUpdateEdgeCasesAndReasonClasses(t *testing.T) {
	cases := map[error]string{
		updater.ErrInsecureTransport:   "insecure_transport",
		updater.ErrSignatureInvalid:    "signature_invalid",
		updater.ErrChecksumMismatch:    "checksum_mismatch",
		updater.ErrCandidateValidation: "candidate_validation",
		updater.ErrPendingConfirmation: "pending_confirmation",
		updater.ErrNoRollbackSlot:      "no_rollback_slot",
		updater.ErrCorruptState:        "corrupt_state",
		updater.ErrDownloadTooLarge:    "download_too_large",
		updater.ErrProbeFatal:          "probe_fatal",
		errors.New("other"):            "invalid_config",
	}
	for err, want := range cases {
		if got := reasonClassForErr(err); got != want {
			t.Fatalf("reasonClassForErr(%v)=%q want %q", err, got, want)
		}
	}

	var buf bytes.Buffer
	emitUpdateError(&buf, false, "boom", "invalid_config")
	if !strings.Contains(buf.String(), "error (invalid_config): boom") {
		t.Fatalf("unexpected text error: %q", buf.String())
	}

	tmp := t.TempDir()
	pair := newTestMinisignPair(t)
	pubFile := filepath.Join(tmp, "env.pub")
	_ = os.WriteFile(pubFile, []byte(pair.pubTxt), 0o600)
	t.Setenv(axonUpdateRootEnvVar, filepath.Join(tmp, "env-root"))
	t.Setenv(axonUpdateMinisignPubEnv, pair.pubB64)
	t.Setenv(axonUpdateMinisignFileEnv, pubFile)
	t.Setenv(axonUpdateAllowLoopbackEnv, "1")

	opts, err := parseUpdateFlags("status", []string{}, &buf)
	if err != nil || !opts.allowLoopback || opts.rootDir != filepath.Join(tmp, "env-root") {
		t.Fatalf("parseUpdateFlags env: opts=%+v err=%v", opts, err)
	}
	// F-7: explicit --allow-loopback-http=false overrides AXON_UPDATE_ALLOW_LOOPBACK_HTTP=1
	optsFalse, err := parseUpdateFlags("status", []string{"--allow-loopback-http=false"}, &buf)
	if err != nil || optsFalse.allowLoopback {
		t.Fatalf("explicit false failed: opts=%+v err=%v", optsFalse, err)
	}
	inline, files := resolveKeys(opts)
	if len(inline) != 1 || len(files) != 1 {
		t.Fatalf("resolveKeys inline=%d files=%d", len(inline), len(files))
	}

	// F-7: unknown flag emits clean JSON on stderr (io.Discard on flag.FlagSet)
	var outBuf, errBuf bytes.Buffer
	if code := runUpdateWithIO(context.Background(), []string{"status", "--no-such-flag"}, &outBuf, &errBuf, updateHooks{}); code != 1 {
		t.Fatalf("unknown flag exit=%d want 1", code)
	}
	if got := decodeJSONMap(t, errBuf.String()); got["ok"] != false || got["reason_class"] != "invalid_config" {
		t.Fatalf("unexpected JSON stderr on unknown flag: %s", errBuf.String())
	}

	// Flag validation failures incl. rootDir == configDir
	sameDir := filepath.Join(tmp, "same")
	for _, args := range [][]string{
		{"--timeout", "0s"},
		{"--timeout", "61s"},
		{"--root-dir", sameDir, "--config-dir", sameDir},
		{"--restart-systemd", "--systemd-unit", "--now.service"},
		{"--unknown-flag"},
	} {
		if _, err := parseUpdateFlags("confirm", args, &buf); err == nil {
			t.Fatalf("expected parseUpdateFlags error for %v", args)
		}
	}
	if _, err := parseUpdateFlags("stage", []string{"--timeout", "3m"}, &buf); err == nil {
		t.Fatal("expected stage timeout > 2m error")
	}
	if _, err := parseUpdateFlags("confirm", []string{"--restart-systemd", "--systemd-unit", "axon.service"}, &buf); err != nil {
		t.Fatalf("valid systemd unit rejected: %v", err)
	}
	if rt := makeRestartTrigger(updateOpts{restartSystemd: true, systemdUnit: "axon.service"}, updateHooks{}); rt == nil {
		t.Fatal("expected non-nil systemd restart trigger")
	}
	if nowUTCWithHook(func() time.Time { return time.Unix(0, 0) }).Year() != 1970 {
		t.Fatal("clock hook ignored")
	}
}

func TestUpdateStagePromoteAndDownloadErrors(t *testing.T) {
	tmp := t.TempDir()
	rootDir := filepath.Join(tmp, "updater")
	_, _ = writeFakeAxonScript(t, tmp, "v1", "v2.5.1")
	v1Path := filepath.Join(tmp, "v1")
	v2Bytes, v2SHA := writeFakeAxonScript(t, tmp, "v2", "v3.0.0")
	pair := newTestMinisignPair(t)
	pubFile := filepath.Join(tmp, "k.pub")
	sigFile := filepath.Join(tmp, "v2.minisig")
	_ = os.WriteFile(pubFile, []byte(pair.pubTxt), 0o600)
	_ = os.WriteFile(sigFile, []byte(pair.sign(t, "ED", v2Bytes, "v3")), 0o600)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/status500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/bad":
			_, _ = w.Write([]byte("wrong-payload-bytes"))
		case "/empty":
			w.WriteHeader(http.StatusOK)
		case "/badsig":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write(v2Bytes)
		}
	}))
	defer srv.Close()

	var outBuf, errBuf bytes.Buffer
	okHooks := updateHooks{
		Validator: updater.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return nil }),
		Restart:   updater.RestartTriggerFunc(func(_ context.Context, _, _ string) error { return nil }),
		Probe:     updater.TunnelProbeFunc(func(_ context.Context) error { return nil }),
	}

	badStageCases := [][]string{
		{"stage", "--root-dir", rootDir, "--sha256", v2SHA, "--url", srv.URL + "/ok", "--allow-loopback-http"},
		{"stage", "--root-dir", rootDir, "--sha256", "nothex", "--target-version", "v3.0.0", "--url", srv.URL + "/ok", "--allow-loopback-http"},
		{"stage", "--root-dir", rootDir, "--sha256", v2SHA, "--target-version", "v3.0.0", "--url", "ftp://bad/axon"},
		{"stage", "--root-dir", rootDir, "--bootstrap-from", v1Path, "--bootstrap-version", "v2.5.1", "--sha256", v2SHA, "--target-version", "v3.0.0", "--url", srv.URL + "/status500", "--allow-loopback-http"},
		{"stage", "--root-dir", rootDir, "--sha256", v2SHA, "--target-version", "v3.0.0", "--url", srv.URL + "/bad", "--allow-loopback-http"},
		{"stage", "--root-dir", rootDir, "--sha256", v2SHA, "--target-version", "v3.0.0", "--url", srv.URL + "/empty", "--allow-loopback-http"},
		{"stage", "--root-dir", rootDir, "--sha256", v2SHA, "--target-version", "v3.0.0", "--url", srv.URL + "/ok", "--sig-url", srv.URL + "/badsig", "--pubkey-file", pubFile, "--allow-loopback-http"},
		{"stage", "--root-dir", rootDir, "--sha256", v2SHA, "--target-version", "v3.0.0", "--url", srv.URL + "/ok", "--pubkey-file", pubFile, "--allow-loopback-http"},
	}
	for i, args := range badStageCases {
		outBuf.Reset()
		errBuf.Reset()
		if code := runUpdateWithIO(context.Background(), args, &outBuf, &errBuf, okHooks); code != 1 {
			t.Fatalf("case %d exit=%d want 1 (out=%s err=%s)", i, code, outBuf.String(), errBuf.String())
		}
	}
	// Empty body maps to checksum_mismatch (F-8 / D-4)
	if !strings.Contains(errBuf.String(), "signature_invalid") {
		t.Fatalf("expected signature_invalid for missing sig, got %s", errBuf.String())
	}

	// Stage valid signed plan with --json=false
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{
		"stage", "--root-dir", rootDir, "--sha256", v2SHA, "--target-version", "v3.0.0",
		"--url", srv.URL + "/ok", "--sig-file", sigFile, "--pubkey-file", pubFile,
		"--allow-loopback-http", "--json=false",
	}, &outBuf, &errBuf, okHooks); code != 0 || !strings.Contains(outBuf.String(), "axon update stage: ok") {
		t.Fatalf("text stage failed: code=%d out=%q err=%q", code, outBuf.String(), errBuf.String())
	}

	// F-1: apply with --pubkey-file and NO --sig-file MUST fail closed with signature_invalid even when sig_verified=true
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir, "--pubkey-file", pubFile}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("F-1 apply pubkey without sig exit=%d want 1", code)
	}
	if decodeJSONMap(t, errBuf.String())["reason_class"] != "signature_invalid" {
		t.Fatalf("F-1 expected signature_invalid, got %s", errBuf.String())
	}

	// Status includes staged_plan
	outBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 0 || !strings.Contains(outBuf.String(), "staged_plan") {
		t.Fatalf("status missing staged_plan: code=%d out=%q", code, outBuf.String())
	}

	// Promote with failing RestartTrigger rolls back to slot-a
	badRestart := updateHooks{
		Validator: okHooks.Validator,
		Restart:   updater.RestartTriggerFunc(func(_ context.Context, _, _ string) error { return errors.New("restart boom") }),
	}
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir}, &outBuf, &errBuf, badRestart); code != 1 {
		t.Fatalf("promote bad restart exit=%d want 1", code)
	}
	if slot, _, _ := updater.ReadCurrentPointer(rootDir); slot != updater.SlotA {
		t.Fatalf("expected slot-a after promote restart failure, got %s", slot)
	}

	// F-2: trailing JSON and missing fields rejected by readStagedPlan; F-10: status surfaces staged_plan_error
	_ = os.WriteFile(filepath.Join(rootDir, stagedPlanFileName), []byte(`{"from_slot":"a","target_slot":"b"} {}`), 0o600)
	if _, err := readStagedPlan(rootDir); err == nil {
		t.Fatal("expected trailing JSON error")
	}
	outBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"status", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 0 || !strings.Contains(outBuf.String(), "staged_plan_error") {
		t.Fatalf("F-10 status missing staged_plan_error: code=%d out=%q", code, outBuf.String())
	}
	_ = os.WriteFile(filepath.Join(rootDir, stagedPlanFileName), []byte(`{bad`), 0o600)
	if _, err := readStagedPlan(rootDir); err == nil {
		t.Fatal("expected bad JSON error")
	}

	// Confirm no pending update & rollback error paths
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"confirm", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 0 {
		t.Fatalf("confirm no-pending exit=%d err=%s", code, errBuf.String())
	}
	if code := runUpdateWithIO(context.Background(), []string{"rollback", "--root-dir", rootDir, "--reason", "https://bad.example"}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("rollback bad reason exit=%d want 1", code)
	}
	if code := runUpdateWithIO(context.Background(), []string{"rollback", "--root-dir", rootDir, "--reason", "ok"}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("rollback no previous slot exit=%d want 1", code)
	}

	// F-2: checkpoint mismatch rejected on promote
	st, _ := updater.ReadState(rootDir)
	wrongSum := sha256.Sum256([]byte("other"))
	cpID := "chk-axon-20261226T000000Z-abcdef"
	cpBytes, _ := json.Marshal(updater.Checkpoint{
		CheckpointID: cpID, ActiveSlot: st.ActiveSlot, ActiveSHA256: st.ActiveSHA256,
		ActiveVersion: st.ActiveVersion, TargetVersion: "v9.9.9", TargetSHA256: hex.EncodeToString(wrongSum[:]),
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	_ = os.WriteFile(filepath.Join(rootDir, "checkpoints", cpID+".json"), cpBytes, 0o600)
	plan := stagedPlan{
		FromSlot: st.ActiveSlot, FromSHA256: st.ActiveSHA256, FromVersion: st.ActiveVersion,
		TargetSlot: updater.SlotB, TargetSHA256: v2SHA, TargetVersion: "v3.0.0",
		CheckpointID: cpID, StagedAt: time.Now().UTC().Format(time.RFC3339),
	}
	_ = writeStagedPlanAtomic(rootDir, plan)
	outBuf.Reset()
	errBuf.Reset()
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir}, &outBuf, &errBuf, okHooks); code != 1 {
		t.Fatalf("F-2 checkpoint mismatch exit=%d want 1", code)
	}

	// Matching checkpoint + bad validator rejected on promote
	cpBytes, _ = json.Marshal(updater.Checkpoint{
		CheckpointID: cpID, ActiveSlot: st.ActiveSlot, ActiveSHA256: st.ActiveSHA256,
		ActiveVersion: st.ActiveVersion, TargetVersion: "v3.0.0", TargetSHA256: v2SHA,
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
	})
	_ = os.WriteFile(filepath.Join(rootDir, "checkpoints", cpID+".json"), cpBytes, 0o600)
	badVal := updateHooks{Validator: updater.BinaryValidatorFunc(func(_ context.Context, _, _ string) error { return errors.New("bad") })}
	if code := runUpdateWithIO(context.Background(), []string{"apply", "--root-dir", rootDir}, &outBuf, &errBuf, badVal); code != 1 {
		t.Fatalf("promote bad validator exit=%d want 1", code)
	}
}

func TestResolveStrictLoopbackAndMTLS13Probe(t *testing.T) {
	if addr, err := resolveStrictLoopback("127.0.0.1", ""); err != nil || addr != "127.0.0.1:80" {
		t.Fatalf("127.0.0.1 default port: addr=%q err=%v", addr, err)
	}
	if _, err := resolveStrictLoopback("localhost", "8080"); err != nil {
		t.Fatalf("localhost loopback rejected: %v", err)
	}
	if _, err := resolveStrictLoopback("example.invalid", "8080"); !errors.Is(err, updater.ErrInsecureTransport) {
		t.Fatalf("non-localhost rejected wrong err: %v", err)
	}
	if _, err := prepareUpdateTransport("https://198.51.100.1/a", filepath.Join(t.TempDir(), "missing.pem"), false, nil, 0); !errors.Is(err, updater.ErrInvalidConfig) {
		t.Fatalf("missing CA file wrong err: %v", err)
	}
	badCA := filepath.Join(t.TempDir(), "bad.pem")
	_ = os.WriteFile(badCA, []byte("not-a-pem"), 0o600)
	if _, err := prepareUpdateTransport("https://198.51.100.1/a", badCA, false, nil, 0); !errors.Is(err, updater.ErrInvalidConfig) {
		t.Fatalf("invalid CA PEM wrong err: %v", err)
	}
	if _, err := readBoundedRegular(t.TempDir(), 100); err == nil {
		t.Fatal("expected readBoundedRegular error on directory")
	}
	if _, err := loadAxonMinisignKeyRing([]string{"badkey"}, nil); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("bad inline pubkey wrong err: %v", err)
	}
	if _, err := loadAxonMinisignKeyRing(nil, []string{filepath.Join(t.TempDir(), "missing.pub")}); !errors.Is(err, updater.ErrSignatureInvalid) {
		t.Fatalf("missing pubkey file wrong err: %v", err)
	}
	rt := &pinnedLoopbackRT{expectedHost: "127.0.0.1:9999", pinnedAddr: "127.0.0.1:9999"}
	req, _ := http.NewRequest(http.MethodGet, "https://198.51.100.99:9999/x", nil)
	if _, err := rt.RoundTrip(req); !errors.Is(err, updater.ErrInsecureTransport) {
		t.Fatalf("pinnedLoopbackRT wrong host err: %v", err)
	}

	// F-3: real loopback TLS 1.3 mTLS handshake probe passes when healthy and fails transiently when closed
	cfgDir := filepath.Join(t.TempDir(), "mtls-cfg")
	_ = os.MkdirAll(cfgDir, 0o700)
	_, stop := seedMTLS13Fixture(t, cfgDir)
	if err := diagnosticsTunnelProbe(cfgDir).Probe(context.Background()); err != nil {
		stop()
		t.Fatalf("expected strict mTLS 1.3 probe pass, got %v", err)
	}
	stop()
	if err := diagnosticsTunnelProbe(cfgDir).Probe(context.Background()); err == nil || errors.Is(err, updater.ErrProbeFatal) {
		t.Fatalf("expected transient mTLS 1.3 probe error after stop, got %v", err)
	}

	// Extra minisign edge cases & token redaction
	if _, err := parseAxonMinisignKey(bytes.Repeat([]byte("a"), axonMinisignPubMaxBytes+1)); err == nil {
		t.Fatal("expected oversized pubkey error")
	}
	if _, err := parseAxonMinisignKey([]byte("a\nb\nc\n")); err == nil {
		t.Fatal("expected 3-line pubkey error")
	}
	if _, err := parseAxonMinisignSig(bytes.Repeat([]byte("a"), axonMinisignSigMaxBytes+1)); err == nil {
		t.Fatal("expected oversized sig error")
	}
	if _, err := normalizeMinisignLines([]byte("\n")); err == nil {
		t.Fatal("expected empty lines error")
	}
	if strings.Contains(sanitizeUpdateErr(errors.New("leaked syn_abcdefgh1234")).Error(), "syn_abcdefgh1234") {
		t.Fatal("sanitizeUpdateErr failed to redact token")
	}
}
