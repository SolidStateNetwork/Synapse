package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
	"github.com/hashicorp/yamux"
)

func TestInitGatewayRuntimeDebugAndSelfHealingTunnelLoop(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("SYNAPSE_DATA_DIR", tmpDir)
	t.Setenv("SYNAPSE_DEBUG", "1")
	t.Setenv("SYNAPSE_TUNNEL_PORT", "9443")

	authority, nodeHub, _, _, _, tunnelPort, err := initGatewayRuntime(true)
	if err != nil {
		t.Fatalf("initGatewayRuntime(true) failed: %v", err)
	}
	if tunnelPort != 9443 || !nodeHub.IsDebugEnabled() {
		t.Fatalf("expected tunnelPort=9443 and debugEnabled=true, got %d / %v", tunnelPort, nodeHub.IsDebugEnabled())
	}

	sshLog := filepath.Join(tmpDir, "ssh-calls.log")
	mockSSH := filepath.Join(tmpDir, "ssh")
	if err := os.WriteFile(mockSSH, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+sshLog+"'\nsleep 0.02\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write mock ssh: %v", err)
	}
	dummyKey := filepath.Join(tmpDir, "id_ed25519")
	if err := os.WriteFile(dummyKey, []byte("DUMMY_SSH_KEY"), 0o600); err != nil {
		t.Fatalf("write dummy ssh key: %v", err)
	}
	defaultKH := filepath.Join(tmpDir, "ssh_known_hosts")
	validKHContent := []byte("# pinned host\n127.0.0.1 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestDummyKeyMaterial\n")
	altKH := filepath.Join(tmpDir, "custom_known_hosts")
	symlinkKH := filepath.Join(tmpDir, "link_known_hosts")

	t.Setenv("HOME", tmpDir)
	t.Setenv("PATH", tmpDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SYNAPSE_AUTO_SSH_TUNNEL", "1")
	t.Setenv("SYNAPSE_SSH_REVERSE_HOST", "tunnel-test@127.0.0.1")
	t.Setenv("SYNAPSE_SSH_KEY_PATH", dummyKey)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", "")

	// Fail-closed checks: ssh MUST NOT be invoked when known_hosts is missing, empty, comment-only, symlink, or inputs invalid.
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	_ = os.WriteFile(defaultKH, nil, 0o600)
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	_ = os.WriteFile(defaultKH, []byte("  # comment only\n\n"), 0o600)
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	_ = os.WriteFile(altKH, validKHContent, 0o600)
	if err := os.Symlink(altKH, symlinkKH); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", symlinkKH)
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", "   ")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", "/tmp/bad path")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", "relative/known_hosts")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", filepath.Join(tmpDir, "bad%uknown"))
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", filepath.Join(tmpDir, "bad,known"))
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", altKH)
	t.Setenv("SYNAPSE_SSH_REVERSE_HOST", "-oProxyCommand=evil")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_REVERSE_HOST", "tunnel-test@127.0.0.1")
	for _, badPort := range []string{"badport", "+9443", "9443\n"} {
		t.Setenv("SYNAPSE_REMOTE_TUNNEL_PORT", badPort)
		runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	}
	if validateTCPPortString("") || validateSSHReverseHost("") {
		t.Fatalf("expected empty port and host to be rejected")
	}
	t.Setenv("SYNAPSE_REMOTE_TUNNEL_PORT", "9443")
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", tmpDir)
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", "")
	t.Setenv("SYNAPSE_DATA_DIR", "   ")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_DATA_DIR", tmpDir)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", altKH)
	t.Setenv("SYNAPSE_SSH_KEY_PATH", "-badkey")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KEY_PATH", "")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KEY_PATH", dummyKey)
	t.Setenv("SYNAPSE_AUTO_SSH_TUNNEL", "0")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Nanosecond)
	if _, err := os.Stat(sshLog); err == nil {
		t.Fatalf("expected zero ssh invocations during fail-closed R20 checks")
	}

	// Valid default known_hosts + custom SYNAPSE_SSH_KNOWN_HOSTS + unset SYNAPSE_SSH_KEY_PATH fallback
	t.Setenv("SYNAPSE_AUTO_SSH_TUNNEL", "1")
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", "")
	if err := os.WriteFile(defaultKH, validKHContent, 0o600); err != nil {
		t.Fatal(err)
	}
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 2, time.Millisecond)
	t.Setenv("SYNAPSE_SSH_KNOWN_HOSTS", altKH)
	_ = os.MkdirAll(filepath.Join(tmpDir, ".ssh"), 0o700)
	_ = os.WriteFile(filepath.Join(tmpDir, ".ssh", "id_ed25519"), []byte("DUMMY_SSH_KEY"), 0o600)
	t.Setenv("SYNAPSE_SSH_KEY_PATH", "")
	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 2, time.Nanosecond)
	t.Setenv("SYNAPSE_SSH_KEY_PATH", dummyKey)

	logBytes, err := os.ReadFile(sshLog)
	if err != nil {
		t.Fatalf("expected ssh invocations to be recorded: %v", err)
	}
	logText := string(logBytes)
	if strings.Contains(logText, "StrictHostKeyChecking=no") {
		t.Fatalf("unexpected StrictHostKeyChecking=no in ssh args: %s", logText)
	}
	for _, want := range []string{
		"StrictHostKeyChecking=yes",
		"UserKnownHostsFile=" + defaultKH,
		"UserKnownHostsFile=" + altKH,
		"GlobalKnownHostsFile=/dev/null",
		"UpdateHostKeys=no",
		"VerifyHostKeyDNS=no",
		"IdentitiesOnly=yes",
		" -- tunnel-test@127.0.0.1",
	} {
		if !strings.Contains(logText, want) {
			t.Fatalf("expected %q in ssh log, got: %s", want, logText)
		}
	}

	// Connect a live mTLS node so hasOnline=true branch is exercised
	tlsLis, err := tls.Listen("tcp", "127.0.0.1:0", authority.ServerTLSConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer tlsLis.Close()
	go func() {
		_ = nodeHub.ServeMTLS(tlsLis)
	}()

	tok := authority.CreateJoinToken("proj-tun", tunnelv1.Tier1Unleashed, time.Minute)
	priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	csrDER, _ := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "tun-online-node"},
	}, priv)
	csrPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER})
	certPEM, _, _, err := authority.SignNodeCSR(tunnelv1.CSRBootstrapRequest{
		JoinToken: tok.Token,
		NodeID:    "tun-online-node",
		CSRPerm:   csrPEM,
	})
	if err != nil {
		t.Fatal(err)
	}
	keyDER, _ := x509.MarshalECPrivateKey(priv)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cliCert, _ := tls.X509KeyPair(certPEM, keyPEM)
	caPool := x509.NewCertPool()
	caPool.AppendCertsFromPEM(authority.CACertPEM)

	cliConn, err := tls.Dial("tcp", tlsLis.Addr().String(), &tls.Config{
		Certificates: []tls.Certificate{cliCert},
		RootCAs:      caPool,
		MinVersion:   tls.VersionTLS13,
		ServerName:   "synapse-core-gateway",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cliConn.Close()
	ymSrv, err := yamux.Server(cliConn, yamux.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer ymSrv.Close()

	for i := 0; i < 30 && len(nodeHub.ListNodes()) == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}

	runSelfHealingMuscleTunnelLoop(nodeHub, 9443, 1, time.Microsecond)

	// Verify panic recovery when nodeHub is nil
	runSelfHealingMuscleTunnelLoop(nil, 9443, 1, time.Nanosecond)
}

func TestEnsureCoreHAScript_SSHHostKeyPinning(t *testing.T) {
	scriptPath := filepath.Join("..", "..", "scripts", "ensure-core-ha.sh")
	tmpDir := t.TempDir()
	fakeHome := filepath.Join(tmpDir, "home")
	fakeBin := filepath.Join(tmpDir, "bin")
	_ = os.MkdirAll(fakeHome, 0o700)
	_ = os.MkdirAll(fakeBin, 0o700)
	_ = os.WriteFile(filepath.Join(fakeBin, "systemctl"), []byte("#!/bin/sh\nexit 0\n"), 0o755)

	validKH := filepath.Join(tmpDir, "known_hosts")
	_ = os.WriteFile(validKH, []byte("127.0.0.1 ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITestDummyKeyMaterial\n"), 0o600)
	emptyKH := filepath.Join(tmpDir, "empty_known_hosts")
	_ = os.WriteFile(emptyKH, nil, 0o600)
	linkKH := filepath.Join(tmpDir, "link_known_hosts")
	if err := os.Symlink(validKH, linkKH); err != nil {
		t.Fatal(err)
	}

	runScript := func(knownHosts, host, port string) error {
		cmd := exec.Command("bash", scriptPath)
		cmd.Env = []string{
			"HOME=" + fakeHome,
			"PATH=" + fakeBin + string(os.PathListSeparator) + os.Getenv("PATH"),
			"SYNAPSE_DATA_DIR=" + filepath.Join(tmpDir, "data"),
			"SYNAPSE_SSH_KNOWN_HOSTS=" + knownHosts,
			"SYNAPSE_SSH_REVERSE_HOST=" + host,
			"SYNAPSE_REMOTE_TUNNEL_PORT=" + port,
		}
		return cmd.Run()
	}

	commentKH := filepath.Join(tmpDir, "comment_known_hosts")
	_ = os.WriteFile(commentKH, []byte("  # comment only\n"), 0o600)
	for _, tc := range []struct {
		name, kh, host, port string
	}{
		{"missing", filepath.Join(tmpDir, "missing"), "user@127.0.0.1", "9443"},
		{"empty", emptyKH, "user@127.0.0.1", "9443"},
		{"comment-only", commentKH, "user@127.0.0.1", "9443"},
		{"symlink", linkKH, "user@127.0.0.1", "9443"},
		{"relative-kh", "relative/known_hosts", "user@127.0.0.1", "9443"},
		{"percent-kh", filepath.Join(tmpDir, "bad%uknown"), "user@127.0.0.1", "9443"},
		{"bad-host", validKH, "-oProxyCommand=bad", "9443"},
		{"quote-host", validKH, "user@\"127.0.0.1\"", "9443"},
		{"bad-port", validKH, "user@127.0.0.1", "99999"},
		{"newline-kh", validKH + "\nExecStart=/bin/sh", "", "9443"},
		{"space-kh-no-host", "/tmp/bad path", "", "9443"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := runScript(tc.kh, tc.host, tc.port); err == nil {
				t.Fatalf("expected ensure-core-ha.sh to fail closed for %s", tc.name)
			}
		})
	}
	newlineDataCmd := exec.Command("bash", scriptPath)
	newlineDataCmd.Env = []string{
		"HOME=" + fakeHome,
		"PATH=" + fakeBin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"SYNAPSE_DATA_DIR=" + tmpDir + "\nExecStart=/bin/sh",
	}
	if err := newlineDataCmd.Run(); err == nil {
		t.Fatalf("expected ensure-core-ha.sh to reject newline in SYNAPSE_DATA_DIR")
	}
	if err := runScript(validKH, "user@127.0.0.1", "9443"); err != nil {
		t.Fatalf("expected ensure-core-ha.sh to succeed with valid known_hosts: %v", err)
	}
	unitBytes, err := os.ReadFile(filepath.Join(fakeHome, ".config", "systemd", "user", "synapse-reverse-tunnel.service"))
	if err != nil {
		t.Fatalf("read generated unit: %v", err)
	}
	unit := string(unitBytes)
	if strings.Contains(unit, "StrictHostKeyChecking=no") {
		t.Fatalf("unexpected StrictHostKeyChecking=no in generated unit:\n%s", unit)
	}
	for _, want := range []string{
		"StrictHostKeyChecking=yes",
		"UserKnownHostsFile=" + validKH,
		"GlobalKnownHostsFile=/dev/null",
		"UpdateHostKeys=no",
		"VerifyHostKeyDNS=no",
		" -- user@127.0.0.1",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("expected %q in generated unit:\n%s", want, unit)
		}
	}
}
