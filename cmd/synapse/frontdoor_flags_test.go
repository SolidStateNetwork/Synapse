package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/frontdoor"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func writeTestCertPair(t *testing.T, dir string) (string, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certFile := filepath.Join(dir, "srv.crt")
	keyFile := filepath.Join(dir, "srv.key")
	_ = os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	_ = os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	return certFile, keyFile
}

func TestFrontDoorCLIFlagsNonLoopbackGuardAndTLSBoot(t *testing.T) {
	t.Setenv(vault.MasterKeyEnvVar, "cmd-frontdoor-test-master-key-2026-aes-256-gcm")

	var out, errBuf safeBuffer
	// 1. Non-loopback without TLS or --insecure-http MUST refuse startup.
	if err := run(context.Background(), []string{"--listen", "0.0.0.0:18099", "--data-dir", t.TempDir(), "--modules", "none"}, &out, &errBuf); err == nil {
		t.Fatal("expected startup refusal for non-loopback plain HTTP without --insecure-http")
	}

	// 2. --legacy-web-url without .synapse-internal.token MUST refuse startup and explain why.
	if err := run(context.Background(), []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", t.TempDir(),
		"--modules", "none",
		"--legacy-web-url", "http://127.0.0.1:3000",
	}, &out, &errBuf); err == nil || !strings.Contains(err.Error(), frontdoor.InternalTokenFilename) {
		t.Fatalf("expected missing %s error, got %v", frontdoor.InternalTokenFilename, err)
	}

	// 3. Live --tls-mode=file + --legacy-web-url + --gateway-enroll-url=off boot & HTTPS /core/ + /api/health verification.
	fakeNext := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"next-ok","path":"` + r.URL.Path + `"}`))
	}))
	t.Cleanup(fakeNext.Close)

	dataDir := t.TempDir()
	_ = os.WriteFile(
		filepath.Join(dataDir, frontdoor.InternalTokenFilename),
		[]byte("syn_internal_cli_test_token_frontdoor_2026_abcdef012345\n"),
		0o600,
	)
	certFile, keyFile := writeTestCertPair(t, dataDir)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errBuf = safeBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{
			"--listen", "127.0.0.1:0",
			"--data-dir", dataDir,
			"--modules", "none",
			"--legacy-web-url", fakeNext.URL,
			"--gateway-enroll-url", "off",
			"--tls-mode", "file",
			"--tls-cert", certFile,
			"--tls-key", keyFile,
		}, &out, &errBuf)
	}()

	rx := regexp.MustCompile(`listening on https://(127\.0\.0\.1:\d+)`)
	var httpsURL string
	for i := 0; i < 400; i++ {
		if m := rx.FindStringSubmatch(errBuf.String()); len(m) == 2 {
			httpsURL = "https://" + m[1]
			break
		}
		select {
		case err := <-done:
			t.Fatalf("HTTPS server exited early: %v; stderr=%s", err, errBuf.String())
		default:
		}
		time.Sleep(25 * time.Millisecond)
	}
	if httpsURL == "" {
		cancel()
		<-done
		t.Fatalf("HTTPS server did not start; stderr=%s", errBuf.String())
	}

	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // local ephemeral test server
		},
	}
	resCore, err := client.Get(httpsURL + "/core/")
	if err != nil {
		t.Fatalf("GET /core/ over HTTPS: %v", err)
	}
	coreBody, _ := io.ReadAll(resCore.Body)
	_ = resCore.Body.Close()
	if resCore.StatusCode != http.StatusOK || !strings.Contains(string(coreBody), "./assets/app.js") {
		t.Fatalf("GET /core/ expected 200 SPA, got %d", resCore.StatusCode)
	}
	if resCore.Header.Get("Strict-Transport-Security") == "" {
		t.Fatal("expected HSTS header on HTTPS response")
	}

	resHealth, err := client.Get(httpsURL + "/api/health")
	if err != nil {
		t.Fatalf("GET /api/health over HTTPS: %v", err)
	}
	_ = resHealth.Body.Close()
	if resHealth.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/health expected 200, got %d", resHealth.StatusCode)
	}

	// Trigger SIGHUP reload (valid cert pair) and SIGHUP reload error (missing cert file) on POSIX hosts.
	if sendSIGHUPToSelf() {
		for i := 0; i < 60 && !strings.Contains(errBuf.String(), "reloaded TLS certificate on SIGHUP"); i++ {
			time.Sleep(15 * time.Millisecond)
		}
		if !strings.Contains(errBuf.String(), "reloaded TLS certificate on SIGHUP") {
			t.Fatalf("expected SIGHUP reload confirmation, stderr=%s", errBuf.String())
		}
		_ = os.Remove(certFile)
		_ = sendSIGHUPToSelf()
		for i := 0; i < 60 && !strings.Contains(errBuf.String(), "SIGHUP TLS reload failed"); i++ {
			time.Sleep(15 * time.Millisecond)
		}
		if !strings.Contains(errBuf.String(), "SIGHUP TLS reload failed") {
			t.Fatalf("expected SIGHUP reload failure log, stderr=%s", errBuf.String())
		}
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("HTTPS shutdown error: %v", err)
	}

	// 4. --tls-mode=acme + --acme-domain + --acme-http-addr startup & clean shutdown.
	acmeDir := t.TempDir()
	t.Setenv(ACMEDomainsEnvVar, "a.example.org")
	acmeCtx, acmeCancel := context.WithCancel(context.Background())
	defer acmeCancel()
	acmeErrBuf := safeBuffer{}
	acmeDone := make(chan error, 1)
	go func() {
		acmeDone <- run(acmeCtx, []string{
			"--listen", "127.0.0.1:0",
			"--data-dir", acmeDir,
			"--modules", "none",
			"--tls-mode", "acme",
			"--acme-domain", "b.example.org",
			"--acme-http-addr", "127.0.0.1:0",
		}, &out, &acmeErrBuf)
	}()
	for i := 0; i < 400; i++ {
		if strings.Contains(acmeErrBuf.String(), "listening on https://") {
			break
		}
		select {
		case err := <-acmeDone:
			t.Fatalf("ACME server exited early: %v; stderr=%s", err, acmeErrBuf.String())
		default:
		}
		time.Sleep(25 * time.Millisecond)
	}
	acmeCancel()
	if err := <-acmeDone; err != nil {
		t.Fatalf("ACME mode shutdown error: %v", err)
	}

	// 5. Helper branches & error paths in frontdoor_flags.go.
	var mf multiStringFlag
	_ = mf.Set("one.example.org, two.example.org")
	if mf.String() != "one.example.org,two.example.org" {
		t.Fatalf("unexpected multiStringFlag.String(): %s", mf.String())
	}
	if got := (&frontDoorCLIFlags{gatewayEnrollURL: "http://127.0.0.1:18081"}).resolvedGatewayEnrollURL(); got != "http://127.0.0.1:18081" {
		t.Fatalf("expected explicit gateway URL, got %s", got)
	}
	if got := (&frontDoorCLIFlags{legacyWebURL: "http://127.0.0.1:3000"}).resolvedGatewayEnrollURL(); got != defaultGatewayEnrollURL {
		t.Fatalf("expected default gateway URL, got %s", got)
	}
	if _, _, _, prepErr := prepareFrontDoorAndTLS(context.Background(), "0.0.0.0:18090", t.TempDir(), &frontDoorCLIFlags{tlsMode: "off"}, http.NotFoundHandler(), nil, &errBuf); prepErr == nil {
		t.Fatal("expected prepareFrontDoorAndTLS non-loopback refusal")
	}
	if _, _, _, prepErr := prepareFrontDoorAndTLS(context.Background(), "127.0.0.1:0", t.TempDir(), &frontDoorCLIFlags{tlsMode: "file"}, http.NotFoundHandler(), nil, &errBuf); prepErr == nil {
		t.Fatal("expected prepareFrontDoorAndTLS missing cert error")
	}
	occupiedLn, lnErr := net.Listen("tcp", "127.0.0.1:0")
	if lnErr != nil {
		t.Fatal(lnErr)
	}
	defer occupiedLn.Close()
	if _, _, _, prepErr := prepareFrontDoorAndTLS(context.Background(), "127.0.0.1:0", t.TempDir(), &frontDoorCLIFlags{
		tlsMode:      "acme",
		acmeDomains:  multiStringFlag{"occupied.example.org"},
		acmeHTTPAddr: occupiedLn.Addr().String(),
	}, http.NotFoundHandler(), nil, &errBuf); prepErr == nil {
		t.Fatal("expected occupied ACME HTTP-01 address error")
	}
}
