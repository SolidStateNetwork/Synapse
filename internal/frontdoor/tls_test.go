package frontdoor

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/crypto/acme"
)

func extractCSRPublicKeyFromJWSPayload(t *testing.T, b64Payload string) any {
	t.Helper()
	rawJSON, err := base64.RawURLEncoding.DecodeString(b64Payload)
	if err != nil {
		t.Fatalf("decode JWS payload: %v", err)
	}
	var body struct {
		CSR string `json:"csr"`
	}
	if err := json.Unmarshal(rawJSON, &body); err != nil {
		t.Fatalf("unmarshal CSR payload: %v", err)
	}
	csrDER, err := base64.RawURLEncoding.DecodeString(body.CSR)
	if err != nil {
		t.Fatalf("decode CSR DER: %v", err)
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		t.Fatalf("parse CSR: %v", err)
	}
	return csr.PublicKey
}

func generateSelfSignedCertFiles(t *testing.T, dir, commonName string, validFor time.Duration) (certFile, keyFile string, certDER []byte, key *ecdsa.PrivateKey) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: commonName},
		DNSNames:              []string{commonName, "localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(validFor),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	certFile = filepath.Join(dir, "server.crt")
	keyFile = filepath.Join(dir, "server.key")
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile, der, priv
}

func TestValidateListenSecurity(t *testing.T) {
	cases := []struct {
		name     string
		addr     string
		mode     string
		insecure bool
		wantErr  bool
	}{
		{"loopback ipv4 default off", "127.0.0.1:8090", "off", false, false},
		{"loopback ipv6 default off", "[::1]:8090", "", false, false},
		{"localhost default off", "localhost:8090", "off", false, false},
		{"wildcard without tls refused", "0.0.0.0:8090", "off", false, true},
		{"empty host without tls refused", ":8090", "off", false, true},
		{"wildcard with explicit insecure-http allowed", "0.0.0.0:8090", "off", true, false},
		{"wildcard with tls file allowed", "0.0.0.0:8443", "file", false, false},
		{"wildcard with tls acme allowed", ":443", "acme", false, false},
		{"invalid tls mode", "127.0.0.1:8090", "bogus", false, true},
		{"malformed listen address", "not-an-addr", "off", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateListenSecurity(tc.addr, tc.mode, tc.insecure)
			if tc.wantErr && err == nil {
				t.Fatalf("expected error for %+v", tc)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error for %+v: %v", tc, err)
			}
		})
	}
}

func TestTLSFileModeAndSIGHUPHotReload(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, _, _ := generateSelfSignedCertFiles(t, dir, "first.synapse.internal", 48*time.Hour)

	if _, err := BuildRuntimeTLS(TLSOptions{Mode: "off"}); err != nil {
		t.Fatalf("BuildRuntimeTLS(off): %v", err)
	}
	if _, err := BuildRuntimeTLS(TLSOptions{Mode: "invalid-mode"}); err == nil {
		t.Fatal("expected error for invalid TLS mode")
	}
	if _, err := BuildRuntimeTLS(TLSOptions{Mode: "file", CertFile: filepath.Join(dir, "missing.crt"), KeyFile: keyFile}); err == nil {
		t.Fatal("expected error for missing cert file")
	}
	if _, err := BuildRuntimeTLS(TLSOptions{Mode: "file"}); err == nil {
		t.Fatal("expected error when cert/key paths omitted")
	}
	rt, err := BuildRuntimeTLS(TLSOptions{
		Mode:     "file",
		CertFile: certFile,
		KeyFile:  keyFile,
	})
	if err != nil {
		t.Fatalf("BuildRuntimeTLS(file): %v", err)
	}
	if rt.TLSConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("expected MinVersion TLS 1.2, got %x", rt.TLSConfig.MinVersion)
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tlsLn := tls.NewListener(rawLn, rt.TLSConfig)
	srv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("tls-ok"))
		}),
	}
	go func() { _ = srv.Serve(tlsLn) }()
	t.Cleanup(func() { _ = srv.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sigCh := make(chan os.Signal, 1)
	reloadedCh := make(chan error, 1)
	go rt.CertStore.WatchSignals(ctx, sigCh, func(rErr error) {
		reloadedCh <- rErr
	})

	fetchCN := func() string {
		t.Helper()
		client := &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // local ephemeral test listener
			},
		}
		resp, dErr := client.Get("https://" + rawLn.Addr().String() + "/")
		if dErr != nil {
			t.Fatalf("HTTPS GET failed: %v", dErr)
		}
		defer resp.Body.Close()
		_, _ = io.ReadAll(resp.Body)
		if resp.TLS == nil || len(resp.TLS.PeerCertificates) == 0 {
			t.Fatal("missing peer certificate")
		}
		return resp.TLS.PeerCertificates[0].Subject.CommonName
	}

	if cn := fetchCN(); cn != "first.synapse.internal" {
		t.Fatalf("initial CN=%q, want first.synapse.internal", cn)
	}

	// Rotate certificate files on disk and trigger SIGHUP reload.
	_, _, _, _ = generateSelfSignedCertFiles(t, dir, "rotated.synapse.internal", 48*time.Hour)
	sigCh <- syscall.SIGHUP
	if rErr := <-reloadedCh; rErr != nil {
		t.Fatalf("SIGHUP reload failed: %v", rErr)
	}
	if cn := fetchCN(); cn != "rotated.synapse.internal" {
		t.Fatalf("rotated CN=%q, want rotated.synapse.internal", cn)
	}
}

func TestACMEManagerWhitelistCacheHTTP01AndMockDirectoryIssuance(t *testing.T) {
	dataDir := t.TempDir()

	// 1. Domain whitelist validation
	if _, err := BuildRuntimeTLS(TLSOptions{Mode: "acme", DataDir: dataDir}); !errors.Is(err, ErrACMEDomainRequired) {
		t.Fatalf("expected ErrACMEDomainRequired, got %v", err)
	}
	for _, bad := range []string{"127.0.0.1", "*.example.com", "example.com:443", "singlelabel"} {
		if _, err := NormalizeACMEDomains([]string{bad}); err == nil {
			t.Fatalf("expected NormalizeACMEDomains to reject %q", bad)
		}
	}

	// 2. Local mock RFC 8555 ACME CA server for offline issuance verification
	var mockCA *httptest.Server
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Mock ACME Root"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(365 * 24 * time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, _ := x509.ParseCertificate(caDER)

	var issuedLeafDER []byte
	var challAccepted atomic.Bool
	var useTLSALPN atomic.Bool
	mockCA = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Replay-Nonce", "nonce-12345")
		base := mockCA.URL
		switch r.URL.Path {
		case "/dir":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"newNonce":   base + "/nonce",
				"newAccount": base + "/acct",
				"newOrder":   base + "/order",
			})
		case "/nonce":
			w.WriteHeader(http.StatusNoContent)
		case "/acct":
			w.Header().Set("Location", base+"/acct/1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"status":"valid"}`))
		case "/order":
			challAccepted.Store(false)
			w.Header().Set("Location", base+"/order/1")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":         "pending",
				"authorizations": []string{base + "/authz/1"},
				"finalize":       base + "/finalize/1",
			})
		case "/authz/1":
			w.Header().Set("Content-Type", "application/json")
			st := "pending"
			if challAccepted.Load() {
				st = "valid"
			}
			chType := "http-01"
			if useTLSALPN.Load() {
				chType = "tls-alpn-01"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":     st,
				"identifier": map[string]string{"type": "dns", "value": "cockpit.example.org"},
				"challenges": []map[string]string{
					{"type": chType, "url": base + "/chall/1", "token": "tokabc123", "status": st},
				},
			})
		case "/chall/1":
			challAccepted.Store(true)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"valid","type":"http-01","token":"tokabc123"}`))
		case "/order/1":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":      "ready",
				"finalize":    base + "/finalize/1",
				"certificate": base + "/cert/1",
			})
		case "/order/1-valid":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":      "valid",
				"finalize":    base + "/finalize/1",
				"certificate": base + "/cert/1",
			})
		case "/finalize/1":
			var jws struct {
				Payload string `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&jws)
			csrPub := extractCSRPublicKeyFromJWSPayload(t, jws.Payload)
			leafTmpl := &x509.Certificate{
				SerialNumber: big.NewInt(99),
				Subject:      pkix.Name{CommonName: "cockpit.example.org"},
				DNSNames:     []string{"cockpit.example.org"},
				NotBefore:    time.Now().Add(-time.Hour),
				NotAfter:     time.Now().Add(90 * 24 * time.Hour),
				KeyUsage:     x509.KeyUsageDigitalSignature,
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}
			issuedLeafDER, _ = x509.CreateCertificate(rand.Reader, leafTmpl, caCert, csrPub, caKey)
			w.Header().Set("Location", base+"/order/1-valid")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status":      "valid",
				"certificate": base + "/cert/1",
			})
		case "/cert/1":
			w.Header().Set("Content-Type", "application/pem-certificate-chain")
			_ = pem.Encode(w, &pem.Block{Type: "CERTIFICATE", Bytes: issuedLeafDER})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockCA.Close)

	rt, err := BuildRuntimeTLS(TLSOptions{
		Mode:         "acme",
		ACMEDomains:  []string{"Cockpit.Example.org"},
		ACMEEmail:    "ops@example.org",
		ACMEHTTPAddr: "127.0.0.1:0",
		ACMEDirURL:   mockCA.URL + "/dir",
		DataDir:      dataDir,
	})
	if err != nil {
		t.Fatalf("BuildRuntimeTLS(acme): %v", err)
	}
	info, err := os.Stat(rt.ACME.CacheDir())
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("ACME cache dir expected 0700, got %v (err=%v)", info.Mode().Perm(), err)
	}

	// Nil ClientHelloInfo and unwhitelisted SNI host rejected before touching disk or network.
	if _, err := rt.ACME.GetCertificate(nil); !errors.Is(err, ErrACMEHostNotAllowed) {
		t.Fatalf("expected ErrACMEHostNotAllowed on nil hello, got %v", err)
	}
	if _, err := rt.ACME.GetCertificate(&tls.ClientHelloInfo{ServerName: "evil.example.net"}); !errors.Is(err, ErrACMEHostNotAllowed) {
		t.Fatalf("expected ErrACMEHostNotAllowed, got %v", err)
	}

	// Cold cache: exercises full RFC 8555 ACME issuance against mockCA, persisting 0600 account.key + domain.pem!
	issued, err := rt.ACME.GetCertificate(&tls.ClientHelloInfo{ServerName: "cockpit.example.org"})
	if err != nil || issued == nil || issued.Leaf.Subject.CommonName != "cockpit.example.org" {
		t.Fatalf("cold-cache ACME GetCertificate against mockCA failed: cert=%v err=%v", issued, err)
	}
	// Warm memory cache hit + cold disk reload on fresh manager instance
	warm, err := rt.ACME.GetCertificate(&tls.ClientHelloInfo{ServerName: "cockpit.example.org"})
	if err != nil || warm != issued {
		t.Fatalf("expected warm memory cache hit, got err=%v", err)
	}
	rtReloaded, err := BuildRuntimeTLS(TLSOptions{
		Mode:        "acme",
		ACMEDomains: []string{"cockpit.example.org"},
		DataDir:     dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	fromDisk, err := rtReloaded.ACME.GetCertificate(&tls.ClientHelloInfo{ServerName: "cockpit.example.org"})
	if err != nil || fromDisk == nil {
		t.Fatalf("disk cache reload failed: %v", err)
	}
	cached := issued

	// TLS-ALPN-01 branch when ALPN challenge cert is staged
	rt.ACME.mu.Lock()
	rt.ACME.alpnCerts["cockpit.example.org"] = cached
	rt.ACME.httpTokens["chall-tok"] = "chall-tok.keyauth"
	rt.ACME.mu.Unlock()

	alpnOut, err := rt.ACME.GetCertificate(&tls.ClientHelloInfo{
		ServerName:      "cockpit.example.org",
		SupportedProtos: []string{acme.ALPNProto},
	})
	if err != nil || alpnOut != cached {
		t.Fatalf("TLS-ALPN-01 GetCertificate failed: %v", err)
	}

	// HTTP-01 handler: serves token for whitelisted host, 301 HTTPS redirect on other paths, 403 on unwhitelisted host.
	recChall := httptest.NewRecorder()
	reqChall := httptest.NewRequest(http.MethodGet, "http://cockpit.example.org/.well-known/acme-challenge/chall-tok", nil)
	rt.ACMEHTTPHandler.ServeHTTP(recChall, reqChall)
	if recChall.Code != http.StatusOK || strings.TrimSpace(recChall.Body.String()) != "chall-tok.keyauth" {
		t.Fatalf("HTTP-01 challenge response failed: code=%d body=%q", recChall.Code, recChall.Body.String())
	}

	recRedir := httptest.NewRecorder()
	reqRedir := httptest.NewRequest(http.MethodGet, "http://cockpit.example.org:8080/dashboard?x=1", nil)
	rt.ACMEHTTPHandler.ServeHTTP(recRedir, reqRedir)
	if recRedir.Code != http.StatusMovedPermanently || recRedir.Header().Get("Location") != "https://cockpit.example.org/dashboard?x=1" {
		t.Fatalf("HTTP-01 HTTPS redirect failed: code=%d loc=%q", recRedir.Code, recRedir.Header().Get("Location"))
	}

	// Also test tls-alpn-01 issuance path + account.key disk reload + bad --acme-http-addr + 404 HTTP-01 token
	useTLSALPN.Store(true)
	rtALPN, err := BuildRuntimeTLS(TLSOptions{
		Mode:         "acme",
		ACMEDomains:  []string{"cockpit.example.org"},
		ACMECacheDir: filepath.Join(t.TempDir(), "acme-alpn"),
		ACMEDirURL:   mockCA.URL + "/dir",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Copy existing account.key to exercise reload of persisted account.key
	acctBytes, _ := os.ReadFile(filepath.Join(rt.ACME.CacheDir(), "account.key"))
	_ = os.WriteFile(filepath.Join(rtALPN.ACME.CacheDir(), "account.key"), acctBytes, 0o600)
	if _, err := rtALPN.ACME.GetCertificate(&tls.ClientHelloInfo{ServerName: "cockpit.example.org"}); err != nil {
		t.Fatalf("TLS-ALPN-01 mockCA issuance failed: %v", err)
	}
	if _, err := BuildRuntimeTLS(TLSOptions{
		Mode:         "acme",
		ACMEDomains:  []string{"cockpit.example.org"},
		ACMEHTTPAddr: "invalid-addr-no-port",
		DataDir:      dataDir,
	}); err == nil {
		t.Fatal("expected error for invalid --acme-http-addr")
	}

	recMissingTok := httptest.NewRecorder()
	rt.ACMEHTTPHandler.ServeHTTP(recMissingTok, httptest.NewRequest(http.MethodGet, "http://cockpit.example.org/.well-known/acme-challenge/unknown", nil))
	if recMissingTok.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown HTTP-01 token, got %d", recMissingTok.Code)
	}

	recForbid := httptest.NewRecorder()
	reqForbid := httptest.NewRequest(http.MethodGet, "http://unlisted.example.org/.well-known/acme-challenge/chall-tok", nil)
	rt.ACMEHTTPHandler.ServeHTTP(recForbid, reqForbid)
	if recForbid.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unwhitelisted HTTP-01 host, got %d", recForbid.Code)
	}
}
