package main

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/gatewayembed"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

func clearEmbedGatewayTestEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		EmbedGatewayEnvVar,
		EnrollListenEnvVar,
		GatewayControlListenEnvVar,
		LegacyGatewayHTTPEnvVar,
		TunnelListenEnvVar,
		GatewayEnrollURLEnvVar,
		projects.CoreGatewayURLEnvVar,
		gatewayembed.InternalTokenEnvVar,
		gatewayembed.MetricsTokenEnvVar,
	} {
		t.Setenv(key, "")
	}
}

func parseTestEmbedFlags(t *testing.T, args []string) (*flag.FlagSet, *frontDoorCLIFlags, *gatewayEmbedCLIFlags, error) {
	t.Helper()
	fs := flag.NewFlagSet("synapse-test", flag.ContinueOnError)
	fd := registerFrontDoorFlags(fs)
	gw := registerGatewayEmbedFlags(fs)
	if err := fs.Parse(args); err != nil {
		return fs, fd, gw, err
	}
	err := resolveGatewayEmbedAndAliasFlags(fs, gw, fd)
	return fs, fd, gw, err
}

func TestGatewayEmbedDefaultOffCreatesNoListenersOrFiles(t *testing.T) {
	clearEmbedGatewayTestEnv(t)
	for _, rawEnv := range []string{"", "0", "false"} {
		t.Setenv(EmbedGatewayEnvVar, rawEnv)
		dataDir := t.TempDir()
		_, fd, gw, err := parseTestEmbedFlags(t, nil)
		if err != nil {
			t.Fatalf("unexpected error for %s=%q: %v", EmbedGatewayEnvVar, rawEnv, err)
		}
		if gw.embedGateway {
			t.Fatalf("expected default embedGateway=false for %q", rawEnv)
		}
		rt, stop, err := startEmbeddedGatewayIfEnabled(gw, fd, dataDir, "v2.5.1", nil)
		if err != nil || rt != nil {
			t.Fatalf("expected nil embedded server when disabled, got rt=%v err=%v", rt, err)
		}
		stop()
		if _, statErr := os.Stat(filepath.Join(dataDir, "pki")); !os.IsNotExist(statErr) {
			t.Fatalf("expected no pki dir when disabled, statErr=%v", statErr)
		}
		if _, statErr := os.Stat(filepath.Join(dataDir, gatewayembed.InternalTokenFilename)); !os.IsNotExist(statErr) {
			t.Fatalf("expected no internal token file when disabled, statErr=%v", statErr)
		}
		h := resolveCoreNodeHub(nil, dataDir)
		if h == nil {
			t.Fatal("expected standalone hub when embedGW is nil")
		}
		_ = h.Close()
	}
}

func TestGatewayEmbedEnvValidationAndAliasPrecedence(t *testing.T) {
	clearEmbedGatewayTestEnv(t)

	// Invalid SYNAPSE_EMBED_GATEWAY fails closed without echoing raw value via parse and run().
	t.Setenv(EmbedGatewayEnvVar, "secret-must-not-echo")
	if _, _, _, err := parseTestEmbedFlags(t, nil); err == nil || strings.Contains(err.Error(), "secret-must-not-echo") {
		t.Fatalf("expected redacted invalid SYNAPSE_EMBED_GATEWAY error, got %v", err)
	}
	var out, errBuf safeBuffer
	if err := run(context.Background(), []string{"--listen", "127.0.0.1:0", "--data-dir", t.TempDir()}, &out, &errBuf); err == nil {
		t.Fatal("expected run() to fail closed on invalid SYNAPSE_EMBED_GATEWAY")
	}
	t.Setenv(EmbedGatewayEnvVar, "")

	// Nil helper safety.
	if err := resolveGatewayEmbedAndAliasFlags(nil, nil, nil); err != nil {
		t.Fatalf("nil resolve error: %v", err)
	}

	// Explicitly empty control/listener flags fail closed when --embed-gateway is enabled.
	for _, badArgs := range [][]string{
		{"--embed-gateway", "--gateway-control-url", ""},
		{"--embed-gateway", "--gateway-url", "   "},
		{"--embed-gateway", "--enroll-listen", ""},
		{"--embed-gateway", "--gateway-control-listen", ""},
		{"--embed-gateway", "--tunnel-listen", ""},
	} {
		if _, _, _, err := parseTestEmbedFlags(t, badArgs); err == nil {
			t.Fatalf("expected error for %v", badArgs)
		}
	}

	// Whitespace-only env vars do not suppress auto-wiring.
	t.Setenv(projects.CoreGatewayURLEnvVar, "   ")
	t.Setenv(GatewayEnrollURLEnvVar, "   ")
	_, _, gwWS, err := parseTestEmbedFlags(t, []string{"--embed-gateway"})
	if err != nil || gwWS.explicitControlURL || gwWS.explicitEnrollURL {
		t.Fatalf("whitespace-only env should not count as explicit: gw=%+v err=%v", gwWS, err)
	}
	t.Setenv(projects.CoreGatewayURLEnvVar, "")
	t.Setenv(GatewayEnrollURLEnvVar, "")

	// Conflicting --gateway-url and --gateway-control-url fails closed.
	if _, _, _, err := parseTestEmbedFlags(t, []string{
		"--gateway-url", "http://127.0.0.1:18082",
		"--gateway-control-url", "http://127.0.0.1:19082",
	}); err == nil {
		t.Fatal("expected conflict error for differing --gateway-url and --gateway-control-url")
	}

	// Identical --gateway-url and --gateway-control-url succeeds and marks explicitControlURL.
	_, fdSame, gwSame, err := parseTestEmbedFlags(t, []string{
		"--gateway-url", "http://127.0.0.1:18082",
		"--gateway-control-url", "http://127.0.0.1:18082",
	})
	if err != nil || !gwSame.explicitControlURL || fdSame.gatewayControlURL != "http://127.0.0.1:18082" {
		t.Fatalf("expected identical alias to succeed: fd=%+v gw=%+v err=%v", fdSame, gwSame, err)
	}

	// Standalone --gateway-url sets gatewayControlURL when --embed-gateway=false.
	_, fdAlias, gwAlias, err := parseTestEmbedFlags(t, []string{"--gateway-url", "http://127.0.0.1:17082"})
	if err != nil || !gwAlias.explicitControlURL || fdAlias.gatewayControlURL != "http://127.0.0.1:17082" {
		t.Fatalf("expected alias assignment: fd=%+v gw=%+v err=%v", fdAlias, gwAlias, err)
	}

	// SYNAPSE_GATEWAY_HTTP_ADDR fallback when SYNAPSE_GATEWAY_CONTROL_ADDR is empty.
	t.Setenv(EmbedGatewayEnvVar, "true")
	t.Setenv(EnrollListenEnvVar, "127.0.0.1:18081")
	t.Setenv(LegacyGatewayHTTPEnvVar, "127.0.0.1:18082")
	t.Setenv(TunnelListenEnvVar, "127.0.0.1:18443")
	_, _, gwFallback, err := parseTestEmbedFlags(t, nil)
	if err != nil || !gwFallback.embedGateway || gwFallback.enrollListen != "127.0.0.1:18081" || gwFallback.controlListen != "127.0.0.1:18082" || gwFallback.tunnelListen != "127.0.0.1:18443" {
		t.Fatalf("unexpected env fallback result: %+v err=%v", gwFallback, err)
	}
	t.Setenv(GatewayControlListenEnvVar, "127.0.0.1:19082")
	_, _, gwPrimary, err := parseTestEmbedFlags(t, nil)
	if err != nil || gwPrimary.controlListen != "127.0.0.1:19082" {
		t.Fatalf("expected SYNAPSE_GATEWAY_CONTROL_ADDR precedence, got %+v err=%v", gwPrimary, err)
	}
	if isLoopbackListenAddr(":8081") || isLoopbackListenAddr("0.0.0.0:8081") || !isLoopbackListenAddr("127.0.0.1:8081") || !isLoopbackListenAddr("[::1]:8081") {
		t.Fatal("unexpected isLoopbackListenAddr behavior")
	}
}

func TestGatewayEmbedAutoWiringExplicitOverridesAndLoopbackRefusal(t *testing.T) {
	clearEmbedGatewayTestEnv(t)
	t.Setenv(vault.MasterKeyEnvVar, "cmd-embed-wiring-test-master-key-2026-aes256")

	// 1. Non-loopback --gateway-control-listen refuses startup cleanly in run().
	var out, errBuf safeBuffer
	err := run(context.Background(), []string{
		"--listen", "127.0.0.1:0",
		"--data-dir", t.TempDir(),
		"--modules", "none",
		"--embed-gateway",
		"--enroll-listen", "127.0.0.1:0",
		"--gateway-control-listen", "0.0.0.0:0",
		"--tunnel-listen", "127.0.0.1:0",
	}, &out, &errBuf)
	if err == nil || !strings.Contains(err.Error(), "start embedded gateway") {
		t.Fatalf("expected non-loopback control refusal, got %v", err)
	}

	// 2. Auto-wiring populates gatewayControlURL & gatewayEnrollURL and shares live Hub.
	t.Setenv(EmbedGatewayEnvVar, "1")
	dataDir := t.TempDir()
	_, fd, gw, err := parseTestEmbedFlags(t, []string{
		"--enroll-listen", "127.0.0.1:0",
		"--gateway-control-listen", "127.0.0.1:0",
		"--tunnel-listen", "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	errBuf = safeBuffer{}
	rt, stop, err := startEmbeddedGatewayIfEnabled(gw, fd, dataDir, "v2.5.1", &errBuf)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if fd.gatewayControlURL != rt.ControlHTTPURL() || fd.gatewayEnrollURL != rt.LocalEnrollHTTPURL() {
		t.Fatalf("expected auto-wired URLs, got control=%q (want %q) enroll=%q (want %q)", fd.gatewayControlURL, rt.ControlHTTPURL(), fd.gatewayEnrollURL, rt.LocalEnrollHTTPURL())
	}
	if resolveCoreNodeHub(rt, dataDir) != rt.Hub() {
		t.Fatal("expected resolveCoreNodeHub to return live embedded hub")
	}
	if !strings.Contains(errBuf.String(), "embedded gateway listening") {
		t.Fatalf("expected startup log on stderr, got %q", errBuf.String())
	}

	// 3. Explicit CLI --gateway-control-url and --gateway-enroll-url=off are preserved.
	_, fdExp, gwExp, err := parseTestEmbedFlags(t, []string{
		"--embed-gateway",
		"--enroll-listen", "127.0.0.1:0",
		"--gateway-control-listen", "127.0.0.1:0",
		"--tunnel-listen", "127.0.0.1:0",
		"--gateway-control-url", "http://127.0.0.1:28082",
		"--gateway-enroll-url", "off",
	})
	if err != nil {
		t.Fatal(err)
	}
	rt2, stop2, err := startEmbeddedGatewayIfEnabled(gwExp, fdExp, t.TempDir(), "v2.5.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop2()
	if fdExp.gatewayControlURL != "http://127.0.0.1:28082" || fdExp.resolvedGatewayEnrollURL() != "" || rt2 == nil {
		t.Fatalf("explicit CLI overrides lost: control=%q enroll=%q", fdExp.gatewayControlURL, fdExp.gatewayEnrollURL)
	}

	// 4. Explicit non-empty env CORE_GATEWAY_URL and SYNAPSE_GATEWAY_ENROLL_URL are preserved.
	t.Setenv(projects.CoreGatewayURLEnvVar, "http://127.0.0.1:28092")
	t.Setenv(GatewayEnrollURLEnvVar, "http://127.0.0.1:28091")
	_, fdEnv, gwEnv, err := parseTestEmbedFlags(t, []string{
		"--embed-gateway",
		"--enroll-listen", "127.0.0.1:0",
		"--gateway-control-listen", "127.0.0.1:0",
		"--tunnel-listen", "127.0.0.1:0",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, stop3, err := startEmbeddedGatewayIfEnabled(gwEnv, fdEnv, t.TempDir(), "v2.5.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop3()
	if fdEnv.gatewayControlURL != "http://127.0.0.1:28092" || fdEnv.gatewayEnrollURL != "http://127.0.0.1:28091" {
		t.Fatalf("explicit env overrides lost: control=%q enroll=%q", fdEnv.gatewayControlURL, fdEnv.gatewayEnrollURL)
	}
}
