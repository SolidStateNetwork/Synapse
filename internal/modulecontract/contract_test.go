package modulecontract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type stubTB struct {
	failed bool
	msg    string
}

func (s *stubTB) Helper() {}
func (s *stubTB) Fatalf(format string, args ...any) {
	s.failed = true
	s.msg = fmt.Sprintf(format, args...)
}

func TestVersionCompatibilityAndManifestValidation(t *testing.T) {
	if _, err := ParseContractVersion("v1"); !errors.Is(err, ErrInvalidContractVersion) {
		t.Fatalf("expected ErrInvalidContractVersion, got %v", err)
	}
	if _, err := ParseContractVersion("module.v"); !errors.Is(err, ErrInvalidContractVersion) {
		t.Fatalf("expected ErrInvalidContractVersion for empty number, got %v", err)
	}
	if _, err := ParseContractVersion("module.v0"); !errors.Is(err, ErrInvalidContractVersion) {
		t.Fatalf("expected ErrInvalidContractVersion for v0, got %v", err)
	}
	if _, err := ParseContractVersion("module.vabc"); !errors.Is(err, ErrInvalidContractVersion) {
		t.Fatalf("expected ErrInvalidContractVersion for non-int, got %v", err)
	}

	if IsCompatibleVersion(0, "module.v1") {
		t.Fatal("coreMajor=0 must be incompatible")
	}
	if !IsCompatibleVersion(1, "module.v1") || IsCompatibleVersion(1, "module.v2") || IsCompatibleVersion(1, "bad") {
		t.Fatal("unexpected N=1 compatibility matrix")
	}
	// N / N-1 compatibility when Core moves to module.v2 or module.v3:
	if !IsCompatibleVersion(2, "module.v2") || !IsCompatibleVersion(2, "module.v1") || IsCompatibleVersion(2, "module.v3") {
		t.Fatal("unexpected N=2 (N/N-1) compatibility matrix")
	}
	if !IsCompatibleVersion(3, "module.v3") || !IsCompatibleVersion(3, "module.v2") || IsCompatibleVersion(3, "module.v1") {
		t.Fatal("unexpected N=3 (N/N-1) compatibility matrix")
	}

	good := Manifest{
		Name:            "echo",
		Version:         "v2.5.1",
		ContractVersion: ContractV1,
		Rights:          []string{RightEventsConsume, "vault:subkey:echo", "store:namespace:echo"},
		UIEntries:       []UIEntry{{ID: "echo", Title: "Echo", Route: "/modules/echo", Category: "system"}},
	}
	if err := ValidateManifest(good, "echo", 1); err != nil {
		t.Fatalf("valid manifest failed: %v", err)
	}
	if err := ValidateManifest(good, "other", 1); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected name mismatch error, got %v", err)
	}
	badName := good
	badName.Name = "UPPERCASE"
	if err := ValidateManifest(badName, "", 1); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected invalid module name error, got %v", err)
	}
	noVer := good
	noVer.Version = " "
	if err := ValidateManifest(noVer, "echo", 1); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected missing version error, got %v", err)
	}
	badContract := good
	badContract.ContractVersion = "module.v9"
	if err := ValidateManifest(badContract, "echo", 1); !errors.Is(err, ErrIncompatibleContract) {
		t.Fatalf("expected ErrIncompatibleContract, got %v", err)
	}
	badInvalidContract := good
	badInvalidContract.ContractVersion = "invalid"
	if err := ValidateManifest(badInvalidContract, "echo", 1); !errors.Is(err, ErrInvalidContractVersion) {
		t.Fatalf("expected ErrInvalidContractVersion, got %v", err)
	}
	badUI := good
	badUI.UIEntries = []UIEntry{{ID: "x", Title: "X", Route: "relative"}}
	if err := ValidateManifest(badUI, "echo", 1); !errors.Is(err, ErrInvalidManifest) {
		t.Fatalf("expected bad ui_entry error, got %v", err)
	}
}

func TestValidateGrantedRightsSection8(t *testing.T) {
	allowed := []string{RightEventsConsume, "vault:subkey:echo", "store:namespace:echo"}
	if err := ValidateGrantedRights("echo", []string{RightEventsConsume, "vault:subkey:echo", "store:namespace:echo"}, allowed); err != nil {
		t.Fatalf("expected granted rights to succeed: %v", err)
	}
	if err := ValidateGrantedRights("echo", []string{""}, allowed); !errors.Is(err, ErrUnauthorizedRight) {
		t.Fatalf("expected empty right rejection, got %v", err)
	}
	if err := ValidateGrantedRights("echo", []string{"vault:subkey:panic"}, append(allowed, "vault:subkey:panic")); !errors.Is(err, ErrUnauthorizedRight) {
		t.Fatalf("expected cross-module vault subkey rejection, got %v", err)
	}
	if err := ValidateGrantedRights("echo", []string{"store:namespace:panic"}, append(allowed, "store:namespace:panic")); !errors.Is(err, ErrUnauthorizedRight) {
		t.Fatalf("expected cross-module store namespace rejection, got %v", err)
	}
	if err := ValidateGrantedRights("echo", []string{RightNodesRead}, allowed); !errors.Is(err, ErrUnauthorizedRight) {
		t.Fatalf("expected ungranted right rejection, got %v", err)
	}
}

func TestListenEndpointHTTPClientAndContractSuite(t *testing.T) {
	// Reject non-loopback HTTP bindings and invalid client configs.
	if _, _, _, _, err := ListenEndpoint("", ""); err == nil {
		t.Fatal("expected error when both socket and listenAddr are empty")
	}
	if _, _, _, _, err := ListenEndpoint("", "0.0.0.0:0"); err == nil {
		t.Fatal("expected error for non-loopback bind 0.0.0.0")
	}
	if _, _, _, _, err := ListenEndpoint("", "invalid-addr"); err == nil {
		t.Fatal("expected error for invalid listenAddr")
	}
	if _, _, err := NewHTTPClient(TransportHTTP, "", 0); err == nil {
		t.Fatal("expected error for empty endpoint")
	}
	if _, _, err := NewHTTPClient(TransportHTTP, "0.0.0.0:8080", 0); err == nil {
		t.Fatal("expected error for non-loopback client endpoint")
	}
	if _, _, err := NewHTTPClient(TransportHTTP, "bad-hostport", 0); err == nil {
		t.Fatal("expected error for malformed host:port")
	}
	if _, _, err := NewHTTPClient("gopher", "127.0.0.1:1234", 0); err == nil {
		t.Fatal("expected error for unsupported transport")
	}

	// Test fallback from unusable Unix socket path to 127.0.0.1:0 HTTP.
	lnFallback, trFallback, epFallback, cleanFallback, err := ListenEndpoint("/dev/null/impossible/echo.sock", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("expected loopback HTTP fallback to succeed, got %v", err)
	}
	if trFallback != TransportHTTP || epFallback == "" || lnFallback == nil {
		t.Fatalf("unexpected fallback result tr=%q ep=%q", trFallback, epFallback)
	}
	cleanFallback()

	// Without fallback, bad Unix socket fails cleanly.
	if _, _, _, _, err := ListenEndpoint("/dev/null/impossible/echo.sock", ""); err == nil {
		t.Fatal("expected unix listen error without HTTP fallback")
	}

	// Spin up an in-process compliant server over a short Unix socket and run RunTestSuite.
	shortDir, err := os.MkdirTemp("", "syn-mc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(shortDir)
	sockPath := filepath.Join(shortDir, "echo.sock")

	var mu sync.Mutex
	seen := map[string]bool{}
	var uniqueCount int64

	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Manifest{
			Name:            "echo",
			Version:         "v2.5.1",
			ContractVersion: ContractV1,
			Rights:          []string{RightEventsConsume},
			UIEntries:       []UIEntry{{ID: "echo", Title: "Echo", Route: "/modules/echo"}},
		})
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(HealthResponse{
			Status:          "ok",
			Name:            "echo",
			Version:         "v2.5.1",
			ContractVersion: ContractV1,
		})
	})
	mux.HandleFunc("/v1/events", func(w http.ResponseWriter, r *http.Request) {
		var env EventEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		mu.Lock()
		dup := seen[env.IdempotencyKey]
		if !dup {
			seen[env.IdempotencyKey] = true
			uniqueCount++
		}
		total := uniqueCount
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(EventAckResponse{
			OK:             true,
			Acked:          true,
			Deduplicated:   dup,
			EventID:        env.EventID,
			IdempotencyKey: env.IdempotencyKey,
			TotalUnique:    total,
		})
	})

	ln, tr, ep, cleanup, err := ListenEndpoint(sockPath, "")
	if err != nil {
		t.Fatalf("ListenEndpoint unix: %v", err)
	}
	defer cleanup()

	srv := &http.Server{
		Handler:           RequireModuleToken("secret-tok-123", mux),
		ReadHeaderTimeout: 2 * time.Second,
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Shutdown(context.Background()) }()

	// RequireModuleToken passthrough when token is empty
	_ = RequireModuleToken("", mux)

	rep := RunTestSuite(t, SuiteConfig{
		ExpectedName:  "echo",
		Transport:     tr,
		Endpoint:      ep,
		ModuleToken:   "secret-tok-123",
		AllowedRights: []string{RightEventsConsume},
	})
	if !rep.TokenEnforced || !rep.EventAckFirst.Acked || !rep.EventAckDuplicate.Deduplicated {
		t.Fatalf("unexpected suite report: %+v", rep)
	}

	// Verify RunTestSuite marks failure on wrong expected name.
	st := &stubTB{}
	_ = RunTestSuite(st, SuiteConfig{
		ExpectedName: "wrong-name",
		Transport:    tr,
		Endpoint:     ep,
		ModuleToken:  "secret-tok-123",
	})
	if !st.failed {
		t.Fatal("expected stubTB failure on mismatched module name")
	}
}

func TestVerifyEndpointFailureModes(t *testing.T) {
	ctx := context.Background()
	if _, err := VerifyEndpoint(ctx, SuiteConfig{Transport: "bad", Endpoint: "x"}); err == nil {
		t.Fatal("expected transport error")
	}

	// Server that fails to enforce token, or returns bad healthz, or violates idempotency.
	mode := "open_token"
	mux := http.NewServeMux()
	mux.HandleFunc("/manifest", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Manifest{
			Name:            "probe",
			Version:         "1.0.0",
			ContractVersion: ContractV1,
			Rights:          []string{RightEventsConsume},
		})
	})
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		st := "ok"
		name := "probe"
		if mode == "bad_status" {
			st = "broken"
		}
		if mode == "mismatch_health" {
			name = "other"
		}
		_ = json.NewEncoder(w).Encode(HealthResponse{Status: st, Name: name, Version: "1.0.0", ContractVersion: ContractV1})
	})
	mux.HandleFunc("/v1/events", func(w http.ResponseWriter, r *http.Request) {
		if mode == "event_500" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		var env EventEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		// Deliberately broken idempotency: always increments TotalUnique and sets Deduplicated=false
		_ = json.NewEncoder(w).Encode(EventAckResponse{
			OK:             true,
			Acked:          true,
			Deduplicated:   false,
			EventID:        env.EventID,
			IdempotencyKey: env.IdempotencyKey,
			TotalUnique:    time.Now().UnixNano(),
		})
	})

	ln, _, ep, cleanup, err := ListenEndpoint("", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Shutdown(ctx) }()

	// 1. Token not enforced -> error
	if _, err := VerifyEndpoint(ctx, SuiteConfig{Transport: TransportHTTP, Endpoint: ep, ModuleToken: "tok"}); err == nil {
		t.Fatal("expected failure when server fails to enforce X-Synapse-Module-Token")
	}
	// 2. Unauthorized right -> error
	if _, err := VerifyEndpoint(ctx, SuiteConfig{Transport: TransportHTTP, Endpoint: ep, AllowedRights: []string{RightNodesRead}}); err == nil {
		t.Fatal("expected failure on ungranted right")
	}
	// 3. Invalid health status -> error
	mode = "bad_status"
	if _, err := VerifyEndpoint(ctx, SuiteConfig{Transport: TransportHTTP, Endpoint: ep}); err == nil {
		t.Fatal("expected failure on bad health status")
	}
	// 4. Mismatched health metadata -> error
	mode = "mismatch_health"
	if _, err := VerifyEndpoint(ctx, SuiteConfig{Transport: TransportHTTP, Endpoint: ep}); err == nil {
		t.Fatal("expected failure on mismatched health metadata")
	}
	// 5. Event endpoint HTTP 500 -> error
	mode = "event_500"
	if _, err := VerifyEndpoint(ctx, SuiteConfig{Transport: TransportHTTP, Endpoint: ep}); err == nil {
		t.Fatal("expected failure on /v1/events HTTP 500")
	}
	// 6. Broken idempotency on duplicate delivery -> error
	mode = "broken_idem"
	if _, err := VerifyEndpoint(ctx, SuiteConfig{Transport: TransportHTTP, Endpoint: ep}); err == nil {
		t.Fatal("expected failure when module violates duplicate idempotency")
	}
}
