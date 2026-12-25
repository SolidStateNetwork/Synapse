package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
)

func resetEdgeTestEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		ListenAddrEnvVar,
		EnabledModulesEnvVar,
		EdgeAllowLoopbackHTTPEnvVar,
		EdgeFakeRuntimeURLEnvVar,
		EdgeLocalManifestDirEnvVar,
	} {
		t.Setenv(k, "")
	}
}

func sampleEdgeRoute() edgesvc.NormalizedRoute {
	return edgesvc.NormalizedRoute{
		RouteID:         "rt-web",
		ProjectID:       "proj-1",
		Domain:          "app.example.test",
		PathPrefix:      "/",
		UpstreamService: "web",
		UpstreamPort:    8080,
		TLSMode:         "auto_tls",
		StripPrefix:     false,
	}
}

func sampleEdgeDNSRecord() edgesvc.NormalizedDNSRecord {
	return edgesvc.NormalizedDNSRecord{
		RecordID:   "dns-web",
		ProjectID:  "proj-1",
		Zone:       "example.test",
		Name:       "app",
		RecordType: "A",
		Value:      "192.0.2.10",
		TTLSeconds: 300,
		Proxied:    false,
	}
}

func TestClosedByDefaultEdgeApplierAndFailClosedEnv(t *testing.T) {
	resetEdgeTestEnv(t)
	ctx := context.Background()
	dataDir := t.TempDir()

	applier := newEdgeApplier(dataDir)
	if applier.ApplierAvailable(ctx, "local-node") {
		t.Fatal("default edge applier must report unavailable")
	}
	if err := applier.ApplyRoute(ctx, "local-node", sampleEdgeRoute()); !errors.Is(err, edgesvc.ErrApplierUnavailable) {
		t.Fatalf("default ApplyRoute = %v, want ErrApplierUnavailable", err)
	}
	if err := applier.RemoveRoute(ctx, "local-node", sampleEdgeRoute()); !errors.Is(err, edgesvc.ErrApplierUnavailable) {
		t.Fatalf("default RemoveRoute = %v, want ErrApplierUnavailable", err)
	}
	if err := applier.ApplyDNSRecord(ctx, sampleEdgeDNSRecord()); !errors.Is(err, edgesvc.ErrApplierUnavailable) {
		t.Fatalf("default ApplyDNSRecord = %v, want ErrApplierUnavailable", err)
	}
	if err := applier.RemoveDNSRecord(ctx, sampleEdgeDNSRecord()); !errors.Is(err, edgesvc.ErrApplierUnavailable) {
		t.Fatalf("default RemoveDNSRecord = %v, want ErrApplierUnavailable", err)
	}

	// Malformed or non-loopback fake runtime URLs must fail closed with NO fallback to local manifest dir.
	t.Setenv(EdgeLocalManifestDirEnvVar, "1")
	for _, bad := range []string{
		"   ",
		"http://10.0.0.5:8080",
		"http://user:pass@127.0.0.1:8080",
		"http://127.0.0.1:8080?x=1",
		"http://127.0.0.1:99999",
		"https://127.0.0.1:8080",
		"http://127.0.0.1:8080/subpath",
	} {
		t.Setenv(EdgeFakeRuntimeURLEnvVar, bad)
		got := newEdgeApplier(dataDir)
		if got.ApplierAvailable(ctx, "local-node") {
			t.Fatalf("bad fake runtime URL %q must fail closed", bad)
		}
		if err := got.ApplyRoute(ctx, "local-node", sampleEdgeRoute()); !errors.Is(err, edgesvc.ErrApplierUnavailable) {
			t.Fatalf("bad fake runtime URL %q ApplyRoute = %v, want ErrApplierUnavailable", bad, err)
		}
	}

	// Invalid local manifest dirs fail closed.
	t.Setenv(EdgeFakeRuntimeURLEnvVar, "")
	for _, badDir := range []string{"relative/path", "/", "/etc/edge", "/tmp", "/var/lib"} {
		t.Setenv(EdgeLocalManifestDirEnvVar, badDir)
		if got := newEdgeApplier(dataDir); got.ApplierAvailable(ctx, "local-node") {
			t.Fatalf("rejected local manifest dir %q must fail closed", badDir)
		}
	}
	// "1" with empty dataDir fails closed.
	t.Setenv(EdgeLocalManifestDirEnvVar, "1")
	if got := newEdgeApplier(""); got.ApplierAvailable(ctx, "local-node") {
		t.Fatal("local manifest dir '1' with empty dataDir must fail closed")
	}
}

func TestHTTPFakeEdgeApplier(t *testing.T) {
	ctx := context.Background()
	var mode string
	var lastQuery string
	var lastPath string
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
				_, _ = w.Write([]byte(strings.Repeat("x", edgeMaxRespBytes+64)))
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
			_, _ = w.Write([]byte(strings.Repeat("x", edgeMaxRespBytes+64)))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()

	resetEdgeTestEnv(t)
	t.Setenv(EdgeFakeRuntimeURLEnvVar, srv.URL)
	applier := newEdgeApplier(t.TempDir())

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
	if err := applier.ApplyRoute(ctx, "node-1", sampleEdgeRoute()); err != nil || lastPath != "/routes/apply" || lastBody["node_id"] != "node-1" {
		t.Fatalf("ApplyRoute = %v path=%q body=%v", err, lastPath, lastBody)
	}
	if err := applier.RemoveRoute(ctx, "node-1", sampleEdgeRoute()); err != nil || lastPath != "/routes/remove" {
		t.Fatalf("RemoveRoute = %v path=%q", err, lastPath)
	}
	if err := applier.ApplyDNSRecord(ctx, sampleEdgeDNSRecord()); err != nil || lastPath != "/dns/apply" {
		t.Fatalf("ApplyDNSRecord = %v path=%q", err, lastPath)
	}
	if err := applier.RemoveDNSRecord(ctx, sampleEdgeDNSRecord()); err != nil || lastPath != "/dns/remove" {
		t.Fatalf("RemoveDNSRecord = %v path=%q", err, lastPath)
	}

	for _, m := range []string{"bad", "redirect", "huge"} {
		mode = m
		err := applier.ApplyRoute(ctx, "node-1", sampleEdgeRoute())
		if err == nil || strings.Contains(err.Error(), "raw runtime leak token") {
			t.Fatalf("ApplyRoute mode %q = %v, want sanitized error", m, err)
		}
		if err := applier.ApplyDNSRecord(ctx, sampleEdgeDNSRecord()); err == nil || strings.Contains(err.Error(), "raw runtime leak token") {
			t.Fatalf("ApplyDNSRecord mode %q = %v, want sanitized error", m, err)
		}
	}

	// Input validation before HTTP call.
	mode = ""
	badRoute := sampleEdgeRoute()
	badRoute.RouteID = "../escape"
	if err := applier.ApplyRoute(ctx, "node-1", badRoute); !errors.Is(err, edgesvc.ErrInvalidInput) {
		t.Fatalf("ApplyRoute invalid route_id = %v, want ErrInvalidInput", err)
	}
	badDNS := sampleEdgeDNSRecord()
	badDNS.Zone = "bad/zone"
	if err := applier.ApplyDNSRecord(ctx, badDNS); !errors.Is(err, edgesvc.ErrInvalidInput) {
		t.Fatalf("ApplyDNSRecord invalid zone = %v, want ErrInvalidInput", err)
	}
	if err := applier.RemoveDNSRecord(ctx, badDNS); !errors.Is(err, edgesvc.ErrInvalidInput) {
		t.Fatalf("RemoveDNSRecord invalid zone = %v, want ErrInvalidInput", err)
	}
}

func TestLocalManifestEdgeApplierAtomicAndSymlinkJail(t *testing.T) {
	resetEdgeTestEnv(t)
	ctx := context.Background()
	dataDir := t.TempDir()

	// Opt-in "1" creates <dataDir>/edge-manifests (0700).
	t.Setenv(EdgeLocalManifestDirEnvVar, "1")
	applier := newEdgeApplier(dataDir)
	if !applier.ApplierAvailable(ctx, "node-1") {
		t.Fatal("local manifest applier '1' should be available")
	}

	route := sampleEdgeRoute()
	if err := applier.ApplyRoute(ctx, "node-1", route); err != nil {
		t.Fatalf("ApplyRoute: %v", err)
	}
	routePath := filepath.Join(dataDir, "edge-manifests", "routes", "node-1", "rt-web.route.json")
	info, err := os.Stat(routePath)
	if err != nil {
		t.Fatalf("stat route manifest: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("route manifest perm = %o, want 0600", info.Mode().Perm())
	}

	rec := sampleEdgeDNSRecord()
	if err := applier.ApplyDNSRecord(ctx, rec); err != nil {
		t.Fatalf("ApplyDNSRecord: %v", err)
	}
	dnsPath := filepath.Join(dataDir, "edge-manifests", "dns", "example.test", "dns-web.dns.json")
	if _, err := os.Stat(dnsPath); err != nil {
		t.Fatalf("stat dns manifest: %v", err)
	}

	// Remove succeeds, and repeating Remove ignores ErrNotExist.
	if err := applier.RemoveRoute(ctx, "node-1", route); err != nil {
		t.Fatalf("RemoveRoute: %v", err)
	}
	if err := applier.RemoveRoute(ctx, "node-1", route); err != nil {
		t.Fatalf("RemoveRoute idempotent: %v", err)
	}
	if err := applier.RemoveDNSRecord(ctx, rec); err != nil {
		t.Fatalf("RemoveDNSRecord: %v", err)
	}
	if err := applier.RemoveDNSRecord(ctx, rec); err != nil {
		t.Fatalf("RemoveDNSRecord idempotent: %v", err)
	}

	// Explicit absolute directory outside system paths.
	explicitDir := filepath.Join(t.TempDir(), "custom-edge-out")
	t.Setenv(EdgeLocalManifestDirEnvVar, explicitDir)
	expApplier := newEdgeApplier("")
	if !expApplier.ApplierAvailable(ctx, "node-a") {
		t.Fatal("explicit local manifest dir should be available")
	}
	missingRoot := filepath.Join(t.TempDir(), "not-created-yet")
	roApplier := &localManifestEdgeApplier{rootDir: missingRoot}
	if roApplier.ApplierAvailable(ctx, "node-a") {
		t.Fatal("ApplierAvailable must return false when rootDir does not exist")
	}
	if _, statErr := os.Lstat(missingRoot); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("ApplierAvailable must be read-only and not create rootDir; stat err=%v", statErr)
	}
	if err := expApplier.ApplyRoute(ctx, "node-a", route); err != nil {
		t.Fatalf("explicit ApplyRoute: %v", err)
	}

	// Symlink-jail rejection for directory and target file.
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		symDir := filepath.Join(explicitDir, "routes", "sym-node")
		if err := os.Symlink(outside, symDir); err != nil {
			t.Fatal(err)
		}
		if expApplier.ApplierAvailable(ctx, "sym-node") {
			t.Fatal("symlink node dir must report unavailable")
		}
		if err := expApplier.ApplyRoute(ctx, "sym-node", route); err == nil {
			t.Fatal("ApplyRoute into symlink node dir must fail")
		}
		if err := expApplier.RemoveRoute(ctx, "sym-node", route); err == nil {
			t.Fatal("RemoveRoute in symlink node dir must fail")
		}

		targetLink := filepath.Join(explicitDir, "dns", "example.test", "sym-rec.dns.json")
		if err := os.MkdirAll(filepath.Dir(targetLink), 0o700); err != nil {
			t.Fatal(err)
		}
		outsideFile := filepath.Join(outside, "target.json")
		if err := os.WriteFile(outsideFile, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, targetLink); err != nil {
			t.Fatal(err)
		}
		symRec := sampleEdgeDNSRecord()
		symRec.RecordID = "sym-rec"
		if err := expApplier.ApplyDNSRecord(ctx, symRec); err == nil {
			t.Fatal("ApplyDNSRecord overwriting symlink must fail")
		}
		if err := expApplier.RemoveDNSRecord(ctx, symRec); err == nil {
			t.Fatal("RemoveDNSRecord removing symlink must fail")
		}
	}
}

func TestInitEdgeServiceTypedNilSafety(t *testing.T) {
	resetEdgeTestEnv(t)
	h := newEdgeRuntimeTestDeps(t)
	svc, err := initEdgeService(domainServicesConfig{
		rawEnabled: "echo",
		dataDir:    h.dataDir,
		sup:        nil,
		store:      h.store,
		vault:      nil,
		audit:      h.audit,
		outbox:     h.outbox,
	}, map[string]bool{"echo": true}, nil)
	if err != nil {
		t.Fatalf("initEdgeService with typed-nil deps: %v", err)
	}
	if svc.ModuleAvailable(context.Background()) {
		t.Fatal("expected module unavailable when edge disabled and sup is nil")
	}
	if svc.ApplierAvailable(context.Background(), "local-node") {
		t.Fatal("expected applier unavailable by default")
	}
	// Route upsert must return ErrModuleUnavailable, never panic on typed-nil interfaces.
	if _, err := svc.UpsertRoute(context.Background(), edgesvc.RouteUpsertInput{
		RouteID: "rt-1", ProjectID: "proj-1", Domain: "a.example.test", UpstreamService: "web", UpstreamPort: 8080,
	}); !errors.Is(err, edgesvc.ErrModuleUnavailable) {
		t.Fatalf("UpsertRoute = %v, want ErrModuleUnavailable", err)
	}
	// Adapter create with nil vault must return ErrVaultUnavailable.
	if _, err := svc.CreateAdapterTarget(context.Background(), edgesvc.AdapterTargetInput{
		ID: "ad-1", Name: "Traefik", Kind: "traefik", BaseURL: "https://traefik.example.test", AuthScheme: "none", Enabled: true,
	}); !errors.Is(err, edgesvc.ErrVaultUnavailable) {
		t.Fatalf("CreateAdapterTarget with nil vault = %v, want ErrVaultUnavailable", err)
	}
}
