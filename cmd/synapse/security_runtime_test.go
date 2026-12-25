package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
)

func resetSecurityTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		ListenAddrEnvVar,
		EnabledModulesEnvVar,
		SecurityAllowLoopbackHTTPEnvVar,
		SecurityFakeRuntimeURLEnvVar,
		SecurityLocalManifestDirEnvVar,
	} {
		t.Setenv(k, "")
	}
}

func sampleBlocklistEntry() securitysvc.NormalizedBlocklistEntry {
	return securitysvc.NormalizedBlocklistEntry{
		EntryID:   "bl-smoke-1",
		ProjectID: "proj-1",
		NodeID:    "local-node",
		CIDROrIP:  "203.0.113.45",
		Protocol:  "tcp",
		Port:      443,
		Reason:    "repeated probe",
	}
}

func TestClosedByDefaultSecurityApplierAndConflict(t *testing.T) {
	resetSecurityTestEnv(t)
	ctx := context.Background()
	dataDir := t.TempDir()

	applier := newSecurityApplier(dataDir)
	if applier.ApplierAvailable(ctx, "local-node") {
		t.Fatal("default security applier must report unavailable")
	}
	if err := applier.ApplyBlocklistEntry(ctx, "local-node", sampleBlocklistEntry()); !errors.Is(err, securitysvc.ErrApplierUnavailable) {
		t.Fatalf("default ApplyBlocklistEntry = %v, want ErrApplierUnavailable", err)
	}
	if err := applier.RemoveBlocklistEntry(ctx, "local-node", sampleBlocklistEntry()); !errors.Is(err, securitysvc.ErrApplierUnavailable) {
		t.Fatalf("default RemoveBlocklistEntry = %v, want ErrApplierUnavailable", err)
	}

	// Setting both fake runtime URL and local manifest dir must fail closed and error without leaking values.
	const conflictURL = "http://127.0.0.1:49999"
	const conflictPath = "/custom/conflict/path"
	t.Setenv(SecurityFakeRuntimeURLEnvVar, conflictURL)
	t.Setenv(SecurityLocalManifestDirEnvVar, conflictPath)
	if got := newSecurityApplier(dataDir); got.ApplierAvailable(ctx, "local-node") {
		t.Fatal("conflict between fake URL and local manifest dir must fail closed")
	}
	h := newEdgeRuntimeTestDeps(t)
	_, err := initSecurityService(domainServicesConfig{
		rawEnabled: "echo",
		dataDir:    h.dataDir,
		store:      h.store,
		audit:      h.audit,
		outbox:     h.outbox,
	}, map[string]bool{"echo": true}, nil)
	if err == nil || !errors.Is(err, errSecurityRuntimeConflict) ||
		strings.Contains(err.Error(), conflictURL) || strings.Contains(err.Error(), conflictPath) {
		t.Fatalf("initSecurityService conflict = %v, want static conflict error without URL/path leak", err)
	}

	// Malformed or non-loopback fake runtime URLs fail closed with no fallback.
	t.Setenv(SecurityLocalManifestDirEnvVar, "")
	for _, bad := range []string{
		"   ",
		"http://192.0.2.5:8080",
		"http://user:pass@127.0.0.1:8080",
		"http://127.0.0.1:8080?x=1",
		"http://127.0.0.1:99999",
		"https://127.0.0.1:8080",
		"http://127.0.0.1:8080/subpath",
	} {
		t.Setenv(SecurityFakeRuntimeURLEnvVar, bad)
		got := newSecurityApplier(dataDir)
		if got.ApplierAvailable(ctx, "local-node") {
			t.Fatalf("bad fake runtime URL %q must fail closed", bad)
		}
		if err := got.ApplyBlocklistEntry(ctx, "local-node", sampleBlocklistEntry()); !errors.Is(err, securitysvc.ErrApplierUnavailable) {
			t.Fatalf("bad fake runtime URL %q Apply = %v, want ErrApplierUnavailable", bad, err)
		}
	}

	// Invalid local manifest dirs fail closed.
	t.Setenv(SecurityFakeRuntimeURLEnvVar, "")
	for _, badDir := range []string{"relative/path", "/", "/etc/security", "/tmp", "/var/lib", "   ", "/a/../b"} {
		t.Setenv(SecurityLocalManifestDirEnvVar, badDir)
		if got := newSecurityApplier(dataDir); got.ApplierAvailable(ctx, "local-node") {
			t.Fatalf("rejected local manifest dir %q must fail closed", badDir)
		}
	}
	if _, err := resolveSecurityLocalManifestDir(dataDir, "/bad\x00dir"); err == nil {
		t.Fatal("expected control-byte manifest dir to be rejected")
	}
	t.Setenv(SecurityLocalManifestDirEnvVar, "1")
	if got := newSecurityApplier(""); got.ApplierAvailable(ctx, "local-node") {
		t.Fatal("local manifest dir '1' with empty dataDir must fail closed")
	}
}

func TestHTTPFakeSecurityApplier(t *testing.T) {
	ctx := context.Background()
	var mode, lastQuery, lastPath string
	var lastBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		lastQuery = r.URL.RawQuery
		if r.URL.Path == "/applier-available" {
			switch mode {
			case "alt":
				_, _ = w.Write([]byte(`{"applier_available":true}`))
			case "false":
				_, _ = w.Write([]byte(`{"available":false}`))
			case "redirect":
				http.Redirect(w, r, "/other", http.StatusFound)
			case "huge":
				_, _ = w.Write([]byte(strings.Repeat("x", securityMaxRespBytes+64)))
			case "bad":
				w.WriteHeader(http.StatusInternalServerError)
			case "badjson":
				_, _ = w.Write([]byte(`{not-json`))
			default:
				_, _ = w.Write([]byte(`{"available":true}`))
			}
			return
		}
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &lastBody)
		switch mode {
		case "bad":
			http.Error(w, "raw runtime leak token", http.StatusInternalServerError)
		case "redirect":
			http.Redirect(w, r, "/other", http.StatusFound)
		case "huge":
			_, _ = w.Write([]byte(strings.Repeat("x", securityMaxRespBytes+64)))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	resetSecurityTestEnv(t)
	t.Setenv(SecurityFakeRuntimeURLEnvVar, srv.URL)
	applier := newSecurityApplier(t.TempDir())

	if !applier.ApplierAvailable(ctx, "node-1") || !strings.Contains(lastQuery, "node=node-1") {
		t.Fatalf("ApplierAvailable failed, query=%q", lastQuery)
	}
	mode = "alt"
	if !applier.ApplierAvailable(ctx, "node-2") {
		t.Fatal("ApplierAvailable must accept applier_available:true")
	}
	for _, m := range []string{"false", "redirect", "huge", "bad", "badjson"} {
		mode = m
		if applier.ApplierAvailable(ctx, "node-1") {
			t.Fatalf("ApplierAvailable mode %q must return false", m)
		}
	}
	if applier.ApplierAvailable(ctx, "../bad") {
		t.Fatal("ApplierAvailable must reject invalid node id")
	}

	mode = ""
	if err := applier.ApplyBlocklistEntry(ctx, "node-1", sampleBlocklistEntry()); err != nil || lastPath != "/blocklist/apply" || lastBody["node_id"] != "node-1" {
		t.Fatalf("ApplyBlocklistEntry = %v path=%q body=%v", err, lastPath, lastBody)
	}
	if err := applier.RemoveBlocklistEntry(ctx, "node-1", sampleBlocklistEntry()); err != nil || lastPath != "/blocklist/remove" {
		t.Fatalf("RemoveBlocklistEntry = %v path=%q", err, lastPath)
	}

	for _, m := range []string{"bad", "redirect", "huge"} {
		mode = m
		err := applier.ApplyBlocklistEntry(ctx, "node-1", sampleBlocklistEntry())
		if err == nil || strings.Contains(err.Error(), "raw runtime leak token") || strings.Contains(err.Error(), srv.URL) {
			t.Fatalf("ApplyBlocklistEntry mode %q = %v, want sanitized error", m, err)
		}
		err = applier.RemoveBlocklistEntry(ctx, "node-1", sampleBlocklistEntry())
		if err == nil || strings.Contains(err.Error(), "raw runtime leak token") || strings.Contains(err.Error(), srv.URL) {
			t.Fatalf("RemoveBlocklistEntry mode %q = %v, want sanitized error", m, err)
		}
	}

	// Input validation before HTTP call.
	mode = ""
	badEntry := sampleBlocklistEntry()
	badEntry.EntryID = "../escape"
	if err := applier.ApplyBlocklistEntry(ctx, "node-1", badEntry); !errors.Is(err, securitysvc.ErrInvalidInput) {
		t.Fatalf("Apply invalid entry_id = %v, want ErrInvalidInput", err)
	}
	if err := applier.RemoveBlocklistEntry(ctx, "bad/node", sampleBlocklistEntry()); !errors.Is(err, securitysvc.ErrInvalidInput) {
		t.Fatalf("Remove invalid node_id = %v, want ErrInvalidInput", err)
	}
}

func TestLocalManifestSecurityApplierAtomicAndSymlinkJail(t *testing.T) {
	resetSecurityTestEnv(t)
	ctx := context.Background()
	dataDir := t.TempDir()

	t.Setenv(SecurityLocalManifestDirEnvVar, "1")
	applier := newSecurityApplier(dataDir)
	if !applier.ApplierAvailable(ctx, "node-1") {
		t.Fatal("local manifest applier '1' should be available")
	}

	entry := sampleBlocklistEntry()
	if err := applier.ApplyBlocklistEntry(ctx, "node-1", entry); err != nil {
		t.Fatalf("ApplyBlocklistEntry: %v", err)
	}
	manifestPath := filepath.Join(dataDir, "security-manifests", "blocklist", "node-1", "bl-smoke-1.blocklist.json")
	info, err := os.Stat(manifestPath)
	if err != nil {
		t.Fatalf("stat blocklist manifest: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("blocklist manifest perm = %o, want 0600", info.Mode().Perm())
	}

	// Remove succeeds and is idempotent on absent files.
	if err := applier.RemoveBlocklistEntry(ctx, "node-1", entry); err != nil {
		t.Fatalf("RemoveBlocklistEntry: %v", err)
	}
	if err := applier.RemoveBlocklistEntry(ctx, "node-1", entry); err != nil {
		t.Fatalf("RemoveBlocklistEntry idempotent: %v", err)
	}

	// Invalid IDs fail before filesystem access.
	badEntry := entry
	badEntry.EntryID = "bad/id"
	if err := applier.ApplyBlocklistEntry(ctx, "node-1", badEntry); !errors.Is(err, securitysvc.ErrInvalidInput) {
		t.Fatalf("Apply bad entry_id = %v, want ErrInvalidInput", err)
	}
	if err := applier.RemoveBlocklistEntry(ctx, "node-1", badEntry); !errors.Is(err, securitysvc.ErrInvalidInput) {
		t.Fatalf("Remove bad entry_id = %v, want ErrInvalidInput", err)
	}

	// Explicit absolute directory and read-only ApplierAvailable on missing rootDir.
	explicitDir := filepath.Join(t.TempDir(), "custom-sec-out")
	t.Setenv(SecurityLocalManifestDirEnvVar, explicitDir)
	expApplier := newSecurityApplier("")
	if !expApplier.ApplierAvailable(ctx, "node-a") {
		t.Fatal("explicit local manifest dir should be available")
	}
	missingRoot := filepath.Join(t.TempDir(), "not-created-yet")
	roApplier := &localManifestSecurityApplier{rootDir: missingRoot}
	if roApplier.ApplierAvailable(ctx, "node-a") {
		t.Fatal("ApplierAvailable must return false when rootDir does not exist")
	}
	if _, statErr := os.Lstat(missingRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("ApplierAvailable must be read-only and not create rootDir; stat err=%v", statErr)
	}
	if err := expApplier.ApplyBlocklistEntry(ctx, "node-a", entry); err != nil {
		t.Fatalf("explicit ApplyBlocklistEntry: %v", err)
	}

	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		symDir := filepath.Join(explicitDir, "blocklist", "sym-node")
		if err := os.Symlink(outside, symDir); err != nil {
			t.Fatal(err)
		}
		if expApplier.ApplierAvailable(ctx, "sym-node") {
			t.Fatal("symlink node dir must report unavailable")
		}
		if err := expApplier.ApplyBlocklistEntry(ctx, "sym-node", entry); err == nil {
			t.Fatal("ApplyBlocklistEntry into symlink node dir must fail")
		}
		if err := expApplier.RemoveBlocklistEntry(ctx, "sym-node", entry); err == nil {
			t.Fatal("RemoveBlocklistEntry in symlink node dir must fail")
		}

		targetLink := filepath.Join(explicitDir, "blocklist", "node-a", "sym-bl.blocklist.json")
		outsideFile := filepath.Join(outside, "target.json")
		if err := os.WriteFile(outsideFile, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, targetLink); err != nil {
			t.Fatal(err)
		}
		symEntry := entry
		symEntry.EntryID = "sym-bl"
		if err := expApplier.ApplyBlocklistEntry(ctx, "node-a", symEntry); err == nil {
			t.Fatal("ApplyBlocklistEntry overwriting symlink must fail")
		}
		if err := expApplier.RemoveBlocklistEntry(ctx, "node-a", symEntry); err == nil {
			t.Fatal("RemoveBlocklistEntry removing symlink must fail")
		}
	}
}

func TestInitSecurityServiceTypedNilSafety(t *testing.T) {
	resetSecurityTestEnv(t)
	h := newEdgeRuntimeTestDeps(t)
	svc, err := initSecurityService(domainServicesConfig{
		rawEnabled: "echo",
		dataDir:    h.dataDir,
		sup:        nil,
		store:      h.store,
		vault:      nil,
		audit:      h.audit,
		outbox:     h.outbox,
	}, map[string]bool{"echo": true}, nil)
	if err != nil {
		t.Fatalf("initSecurityService with typed-nil deps: %v", err)
	}
	if svc.ModuleAvailable(context.Background()) {
		t.Fatal("expected module unavailable when security disabled and sup is nil")
	}
	if svc.ApplierAvailable(context.Background(), "local-node") {
		t.Fatal("expected applier unavailable by default")
	}
	if _, err := svc.UpsertBlocklistEntry(context.Background(), sampleBlocklistUpsertInput()); !errors.Is(err, securitysvc.ErrModuleUnavailable) {
		t.Fatalf("UpsertBlocklistEntry = %v, want ErrModuleUnavailable", err)
	}
	if _, err := svc.CreateLAPITarget(context.Background(), securitysvc.LAPITargetInput{
		ID: "lapi-1", Name: "LAPI", BaseURL: "https://lapi.example.test", AuthScheme: "none", Enabled: true,
	}); !errors.Is(err, securitysvc.ErrVaultUnavailable) {
		t.Fatalf("CreateLAPITarget with nil vault = %v, want ErrVaultUnavailable", err)
	}
}

func sampleBlocklistUpsertInput() securitysvc.BlocklistUpsertInput {
	return securitysvc.BlocklistUpsertInput{
		EntryID: "bl-1", ProjectID: "proj-1", NodeID: "local-node",
		CIDROrIP: "203.0.113.45", Protocol: "tcp", Port: 443,
	}
}

func TestLoopbackPinnedTransportChecks(t *testing.T) {
	ctx := context.Background()
	tr := newLoopbackPinnedTransport(func(_ context.Context, host string) ([]net.IP, error) {
		if host == "evil.local" {
			return []net.IP{net.ParseIP("192.0.2.55")}, nil
		}
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	})
	if tr.Proxy != nil || !tr.DisableKeepAlives {
		t.Fatal("expected Proxy: nil and DisableKeepAlives: true")
	}
	if _, err := tr.DialContext(ctx, "tcp", "192.0.2.10:80"); !errors.Is(err, errSecurityRuntimeOp) {
		t.Fatalf("non-loopback literal dial = %v, want errSecurityRuntimeOp", err)
	}
	if _, err := tr.DialContext(ctx, "tcp", "evil.local:80"); !errors.Is(err, errSecurityRuntimeOp) {
		t.Fatalf("non-loopback DNS dial = %v, want errSecurityRuntimeOp", err)
	}
	if _, err := tr.DialContext(ctx, "tcp", "bad-addr-no-port"); !errors.Is(err, errSecurityRuntimeOp) {
		t.Fatalf("malformed addr dial = %v, want errSecurityRuntimeOp", err)
	}
	if !isStrictLoopbackIP(net.ParseIP("::ffff:127.0.0.1")) || isStrictLoopbackIP(net.ParseIP("::ffff:192.0.2.1")) {
		t.Fatal("unexpected isStrictLoopbackIP result")
	}
	for _, raw := range []string{"http://[::1]:18080", "http://localhost:18080"} {
		if _, err := parseLoopbackFakeRuntimeURL(raw); err != nil {
			t.Fatalf("expected loopback URL %q accepted, got %v", raw, err)
		}
	}
}
