package gatewayembed

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func TestValidateControlListenAddr(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		wantErr bool
	}{
		{name: "ipv4 loopback fixed port", addr: "127.0.0.1:8082"},
		{name: "ipv4 loopback ephemeral port", addr: "127.0.0.1:0"},
		{name: "ipv4 loopback alternate", addr: "127.0.0.2:9000"},
		{name: "ipv6 loopback", addr: "[::1]:8082"},
		{name: "ipv6 loopback with zone rejected", addr: "[::1%lo]:8082", wantErr: true},
		{name: "wildcard empty host", addr: ":8082", wantErr: true},
		{name: "wildcard ipv4", addr: "0.0.0.0:8082", wantErr: true},
		{name: "wildcard ipv6", addr: "[::]:8082", wantErr: true},
		{name: "ipv4-mapped ipv6 loopback", addr: "[::ffff:127.0.0.1]:8082", wantErr: true},
		{name: "non-loopback ipv4", addr: "192.0.2.10:8082", wantErr: true},
		{name: "dns name localhost rejected", addr: "localhost:8082", wantErr: true},
		{name: "missing port", addr: "127.0.0.1:", wantErr: true},
		{name: "malformed addr", addr: "not-an-addr", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateControlListenAddr(tc.addr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateControlListenAddr(%q) err=%v, wantErr=%v", tc.addr, err, tc.wantErr)
			}
		})
	}
}

func TestFormatLocalHTTPURLAndValidators(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:18082":        "http://127.0.0.1:18082",
		"[::]:18081":             "http://[::1]:18081",
		"0.0.0.0:18081":          "http://127.0.0.1:18081",
		"[::1]:18082":            "http://[::1]:18082",
		"[::ffff:127.0.0.1]:999": "http://127.0.0.1:999",
		":8081":                  "http://127.0.0.1:8081",
		"localhost:8081":         "http://localhost:8081",
		"bad":                    "",
	}
	for in, want := range cases {
		if got := formatLocalHTTPURL(in); got != want {
			t.Fatalf("formatLocalHTTPURL(%q) = %q, want %q", in, got, want)
		}
	}

	if !validNodeID("edge-node_01.local") || validNodeID("../escape") || validNodeID("") {
		t.Fatal("validNodeID mismatch")
	}
	if !validProjectID("proj_01.demo") || validProjectID("a/../b") || validProjectID("a/b") || validProjectID("") {
		t.Fatal("validProjectID mismatch")
	}
	if !validAutonomyTier(tunnelv1.Tier1Unleashed) || !validAutonomyTier(tunnelv1.Tier2WorkspaceJail) || !validAutonomyTier(tunnelv1.Tier3Supervised) {
		t.Fatal("expected full tier enums to validate")
	}
	if validAutonomyTier("TIER_1") || validAutonomyTier("") {
		t.Fatal("shorthand or empty tier must be rejected")
	}

	norm, err := normalizeSerialHex("0000AbCd")
	if err != nil || norm != "abcd" {
		t.Fatalf("normalizeSerialHex = (%q, %v), want (abcd, nil)", norm, err)
	}
	for _, bad := range []string{"0xabcd", "0000", "zzzz", strings.Repeat("a", 65)} {
		if _, err := normalizeSerialHex(bad); err == nil {
			t.Fatalf("expected normalizeSerialHex(%q) to fail", bad)
		}
	}
	if empty, err := normalizeSerialHex("  "); err != nil || empty != "" {
		t.Fatalf("expected blank serial_hex to return empty without error, got (%q, %v)", empty, err)
	}
	if _, err := validateReason("bad\nreason"); err == nil {
		t.Fatal("expected control char reason rejection")
	}
	if _, err := validateReason(strings.Repeat("x", maxReasonLen+1)); err == nil {
		t.Fatal("expected overly long reason rejection")
	}
	if got, err := validateReason("  compromised key  "); err != nil || got != "compromised key" {
		t.Fatalf("validateReason valid = (%q, %v)", got, err)
	}
}

func TestResolveOrCreateInternalToken(t *testing.T) {
	t.Setenv(InternalTokenEnvVar, "")

	// 1. Fresh generation creates 0600 file and is stable across subsequent calls.
	dir := t.TempDir()
	tok1, err := ResolveOrCreateInternalToken(dir)
	if err != nil {
		t.Fatalf("first resolve failed: %v", err)
	}
	if len(tok1) < MinInternalTokenLength {
		t.Fatalf("generated token too short: %d", len(tok1))
	}
	info, err := os.Stat(filepath.Join(dir, InternalTokenFilename))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 mode on token file, got %o", info.Mode().Perm())
	}
	tok2, err := ResolveOrCreateInternalToken(dir)
	if err != nil || tok2 != tok1 {
		t.Fatalf("second resolve mismatch: %q %v", tok2, err)
	}

	// 2. Concurrent bootstrap races converge cleanly on one persisted token without leftover temp files.
	raceDir := t.TempDir()
	const racers = 16
	var wg sync.WaitGroup
	var ready sync.WaitGroup
	start := make(chan struct{})
	results := make(chan string, racers)
	errs := make(chan error, racers)
	ready.Add(racers)
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ready.Done()
			<-start
			tok, rErr := ResolveOrCreateInternalToken(raceDir)
			if rErr != nil {
				errs <- rErr
				return
			}
			results <- tok
		}()
	}
	ready.Wait()
	close(start)
	wg.Wait()
	close(results)
	close(errs)
	for rErr := range errs {
		t.Fatalf("concurrent ResolveOrCreateInternalToken error: %v", rErr)
	}
	var first string
	count := 0
	for tok := range results {
		count++
		if len(tok) < MinInternalTokenLength {
			t.Fatalf("concurrent token too short: %d", len(tok))
		}
		if first == "" {
			first = tok
		} else if tok != first {
			t.Fatalf("concurrent token mismatch: %q vs %q", tok, first)
		}
	}
	if count != racers || first == "" {
		t.Fatalf("expected %d concurrent token results, got %d (first len=%d)", racers, count, len(first))
	}
	raceTokPath := filepath.Join(raceDir, InternalTokenFilename)
	raceInfo, err := os.Lstat(raceTokPath)
	if err != nil {
		t.Fatalf("lstat concurrent token file: %v", err)
	}
	if raceInfo.Mode()&os.ModeSymlink != 0 || !raceInfo.Mode().IsRegular() || raceInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected regular 0600 token file after race, got mode %v", raceInfo.Mode())
	}
	rawRaceTok, err := os.ReadFile(raceTokPath)
	if err != nil || strings.TrimRight(string(rawRaceTok), "\r\n") != first {
		t.Fatalf("persisted token mismatch after race: err=%v got=%q want=%q", err, strings.TrimRight(string(rawRaceTok), "\r\n"), first)
	}
	entries, err := os.ReadDir(raceDir)
	if err != nil {
		t.Fatalf("readdir raceDir: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp.") {
			t.Fatalf("leftover temporary token file found: %s", entry.Name())
		}
	}
	if len(entries) != 1 || entries[0].Name() != InternalTokenFilename {
		t.Fatalf("unexpected files in raceDir: %v", entries)
	}

	// 3. Env precedence and fail-closed validation (short, whitespace-only, > MaxTokenBytes).
	validEnv := strings.Repeat("A", 40)
	t.Setenv(InternalTokenEnvVar, validEnv)
	gotEnv, err := ResolveOrCreateInternalToken(t.TempDir())
	if err != nil || gotEnv != validEnv {
		t.Fatalf("expected valid env token, got %q %v", gotEnv, err)
	}
	for _, badEnv := range []string{"short", "   ", "syn_mcp_" + strings.Repeat("M", 36), strings.Repeat("B", 36) + " space", strings.Repeat("C", MaxTokenBytes+1)} {
		t.Setenv(InternalTokenEnvVar, badEnv)
		if _, err := ResolveOrCreateInternalToken(dir); err == nil {
			t.Fatalf("expected error for invalid env token %q", badEnv)
		}
	}
	t.Setenv(InternalTokenEnvVar, "")

	// 4. Empty dataDir, symlink token/dataDir rejection, and 0644 -> 0600 permission tightening.
	if _, err := ResolveOrCreateInternalToken(""); err == nil {
		t.Fatal("expected error for empty dataDir")
	}
	symDir := filepath.Join(t.TempDir(), "sym-data")
	if err := os.Symlink(dir, symDir); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveOrCreateInternalToken(symDir); err == nil {
		t.Fatal("expected symlink dataDir rejection")
	}
	tokSymDir := t.TempDir()
	realTarget := filepath.Join(t.TempDir(), "real-tok")
	_ = os.WriteFile(realTarget, []byte(validEnv), 0o600)
	if err := os.Symlink(realTarget, filepath.Join(tokSymDir, InternalTokenFilename)); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveOrCreateInternalToken(tokSymDir); err == nil {
		t.Fatal("expected symlink token file rejection")
	}
	shortFileDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(shortFileDir, InternalTokenFilename), []byte("too-short"), 0o600)
	if _, err := ResolveOrCreateInternalToken(shortFileDir); err == nil {
		t.Fatal("expected short token file rejection")
	}
	looseDir := t.TempDir()
	loosePath := filepath.Join(looseDir, InternalTokenFilename)
	if err := os.WriteFile(loosePath, []byte(validEnv+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotLoose, err := ResolveOrCreateInternalToken(looseDir)
	if err != nil || gotLoose != validEnv {
		t.Fatalf("expected valid token after tightening 0644->0600, got %q %v", gotLoose, err)
	}
	looseInfo, err := os.Stat(loosePath)
	if err != nil || looseInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected tightened 0600 mode, got info=%v err=%v", looseInfo, err)
	}
}

func TestValidatePKIPathsAndAuthHelpers(t *testing.T) {
	dir := t.TempDir()
	if err := validatePKIPaths(dir); err != nil {
		t.Fatalf("clean dir should pass validatePKIPaths: %v", err)
	}
	pkiDir := filepath.Join(dir, "pki")
	_ = os.MkdirAll(pkiDir, 0o700)
	dummy := filepath.Join(t.TempDir(), "dummy")
	_ = os.WriteFile(dummy, []byte("x"), 0o600)
	_ = os.Symlink(dummy, filepath.Join(pkiDir, "ca.crt"))
	if err := validatePKIPaths(dir); err == nil {
		t.Fatal("expected symlink ca.crt rejection")
	}
	_ = os.Remove(filepath.Join(pkiDir, "ca.crt"))
	_ = os.Remove(pkiDir)
	_ = os.Symlink(t.TempDir(), pkiDir)
	if err := validatePKIPaths(dir); err == nil {
		t.Fatal("expected symlink pki dir rejection")
	}

	expected := strings.Repeat("z", 40)
	if constantTimeTokenEqual("", "x") || constantTimeTokenEqual(expected, "") {
		t.Fatal("empty tokens must never match")
	}
	if constantTimeTokenEqual(expected, strings.Repeat("z", MaxTokenBytes+1)) {
		t.Fatal("oversized candidate must never match")
	}
	if !constantTimeTokenEqual(expected, expected) || constantTimeTokenEqual(expected, strings.Repeat("y", 40)) {
		t.Fatal("constantTimeTokenEqual mismatch")
	}

	h := requireInternalAuth(expected, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	for _, tc := range []struct {
		name   string
		header string
		value  string
		want   int
	}{
		{name: "missing", want: http.StatusUnauthorized},
		{name: "x-header valid", header: internalTokenHeader, value: expected, want: http.StatusOK},
		{name: "bearer valid", header: "Authorization", value: "Bearer " + expected, want: http.StatusOK},
		{name: "foreign syn_sess_", header: internalTokenHeader, value: "syn_sess_" + expected, want: http.StatusUnauthorized},
		{name: "foreign syn_mcp_", header: internalTokenHeader, value: "syn_mcp_" + expected, want: http.StatusUnauthorized},
		{name: "foreign syn_join_", header: internalTokenHeader, value: "syn_join_" + expected, want: http.StatusUnauthorized},
		{name: "foreign syn_setup_", header: internalTokenHeader, value: "syn_setup_" + expected, want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/nodes", nil)
			if tc.header != "" {
				req.Header.Set(tc.header, tc.value)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d", rec.Code, tc.want)
			}
		})
	}

	// Panic recovery middleware returns 500 JSON without leaking panic text.
	panicHandler := securityHeadersMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("secret-boom")
	}))
	rec := httptest.NewRecorder()
	panicHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "secret-boom") {
		t.Fatalf("unexpected panic middleware response: %d %s", rec.Code, rec.Body.String())
	}
}
