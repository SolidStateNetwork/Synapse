package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func openTestProjectsEnv(t *testing.T) (*store.Store, *audit.Logger, *Service, string) {
	t.Helper()
	dataDir := t.TempDir()
	st, err := store.OpenDataDir(context.Background(), dataDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	aud, err := audit.New(st)
	if err != nil {
		t.Fatalf("init audit: %v", err)
	}
	svc, err := NewService(st, aud)
	if err != nil {
		t.Fatalf("init projects service: %v", err)
	}
	return st, aud, svc, dataDir
}

func TestProjectServiceLegacyImportCRUDAndAuditChain(t *testing.T) {
	ctx := context.Background()
	if _, err := NewService(nil, nil); err == nil {
		t.Fatal("expected error when Store/Audit are nil")
	}

	_, aud, svc, dataDir := openTestProjectsEnv(t)

	// Empty dataDir / absent projects directory is a clean no-op.
	repEmpty, err := svc.ImportLegacyStateFiles(ctx, "")
	if err != nil || repEmpty.Imported != 0 || repEmpty.Skipped != 0 {
		t.Fatalf("expected zero report on empty dir, got %+v (%v)", repEmpty, err)
	}
	repNoDir, err := svc.ImportLegacyStateFiles(ctx, dataDir)
	if err != nil || repNoDir.Imported != 0 || repNoDir.Skipped != 0 {
		t.Fatalf("expected zero report when projects/ absent, got %+v (%v)", repNoDir, err)
	}

	// Populate legacy projects directory: 2 valid State.json, 1 broken JSON, 1 missing project_id, 1 directory named State.json, 1 dir without State.json, 1 plain file.
	projRoot := filepath.Join(dataDir, "projects")
	_ = os.MkdirAll(filepath.Join(projRoot, "alpha"), 0o700)
	_ = os.WriteFile(filepath.Join(projRoot, "alpha", "State.json"), []byte(`{"project_id":"alpha","name":"Alpha Fleet","description":"Legacy alpha state","extra_secret":"ignored"}`), 0o600)

	_ = os.MkdirAll(filepath.Join(projRoot, "beta_legacy"), 0o700)
	_ = os.WriteFile(filepath.Join(projRoot, "beta_legacy", "State.json"), []byte(`{"project_id":"beta_legacy","name":"","description":"`+strings.Repeat("x", 1100)+`"}`), 0o600)

	_ = os.MkdirAll(filepath.Join(projRoot, "long-name"), 0o700)
	_ = os.WriteFile(filepath.Join(projRoot, "long-name", "State.json"), []byte(`{"project_id":"long-name","name":"`+strings.Repeat("n", 150)+`","description":"ok"}`), 0o600)

	_ = os.MkdirAll(filepath.Join(projRoot, "broken-json"), 0o700)
	_ = os.WriteFile(filepath.Join(projRoot, "broken-json", "State.json"), []byte(`{not valid json`), 0o600)

	_ = os.MkdirAll(filepath.Join(projRoot, "missing-id"), 0o700)
	_ = os.WriteFile(filepath.Join(projRoot, "missing-id", "State.json"), []byte(`{"name":"No ID","project_id":"../bad"}`), 0o600)

	_ = os.MkdirAll(filepath.Join(projRoot, "dir-as-state", "State.json"), 0o700)
	_ = os.MkdirAll(filepath.Join(projRoot, "no-state-file"), 0o700)
	_ = os.WriteFile(filepath.Join(projRoot, "stray.txt"), []byte("ignore"), 0o600)

	alphaBefore, _ := os.ReadFile(filepath.Join(projRoot, "alpha", "State.json"))

	rep1, err := svc.ImportLegacyStateFiles(ctx, dataDir)
	if err != nil {
		t.Fatalf("ImportLegacyStateFiles failed: %v", err)
	}
	if rep1.Imported != 3 || rep1.Existing != 0 || rep1.Skipped != 3 {
		t.Fatalf("expected Imported=3 Existing=0 Skipped=3, got %+v", rep1)
	}

	// Verify legacy State.json was never modified on disk.
	alphaAfter, _ := os.ReadFile(filepath.Join(projRoot, "alpha", "State.json"))
	if string(alphaBefore) != string(alphaAfter) {
		t.Fatal("ImportLegacyStateFiles modified State.json on disk")
	}

	// Rename imported project in SQLite, then re-run import: must be idempotent and preserve SQLite rename.
	newName := "Alpha Renamed"
	newDesc := "Updated in Go SQLite"
	updatedAlpha, err := svc.Update(ctx, "user:admin", "alpha", UpdateInput{Name: &newName, Description: &newDesc})
	if err != nil || updatedAlpha.Name != newName || updatedAlpha.Source != SourceLegacy {
		t.Fatalf("Update legacy project failed: %+v (%v)", updatedAlpha, err)
	}

	rep2, err := svc.ImportLegacyStateFiles(ctx, dataDir)
	if err != nil || rep2.Imported != 0 || rep2.Existing != 3 || rep2.Skipped != 3 {
		t.Fatalf("expected idempotent second import Imported=0 Existing=3 Skipped=3, got %+v (%v)", rep2, err)
	}
	gotAlpha, err := svc.Get(ctx, "alpha")
	if err != nil || gotAlpha.Name != newName {
		t.Fatalf("expected rename preserved across re-import, got %+v (%v)", gotAlpha, err)
	}

	// Native Create validation & duplicate rejection (409 / ErrProjectExists).
	for _, badID := range []string{"", "ab", "-abc", "UPPER-case", "has_underscore", strings.Repeat("a", 65)} {
		if _, cErr := svc.Create(ctx, "user:admin", CreateInput{ID: badID, Name: "Valid"}); !errors.Is(cErr, ErrInvalidProjectID) {
			t.Fatalf("expected ErrInvalidProjectID for %q, got %v", badID, cErr)
		}
	}
	if _, cErr := svc.Create(ctx, "user:admin", CreateInput{ID: "gamma-prod", Name: "   "}); !errors.Is(cErr, ErrInvalidProjectName) {
		t.Fatalf("expected ErrInvalidProjectName, got %v", cErr)
	}
	if _, cErr := svc.Create(ctx, "user:admin", CreateInput{ID: "gamma-prod", Name: "Gamma", Description: strings.Repeat("d", 1025)}); !errors.Is(cErr, ErrInvalidProjectDescription) {
		t.Fatalf("expected ErrInvalidProjectDescription, got %v", cErr)
	}

	created, err := svc.Create(ctx, "", CreateInput{
		ID:          "gamma-prod",
		Name:        "Gamma Production",
		Description: "Native Go Core project",
	})
	if err != nil || created.Source != SourceNative {
		t.Fatalf("Create gamma-prod failed: %+v (%v)", created, err)
	}
	// Native projects intentionally do NOT write State.json on disk (ADR-024).
	if _, statErr := os.Stat(filepath.Join(projRoot, "gamma-prod")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("native project creation must not create legacy State.json directory")
	}

	if _, dupErr := svc.Create(ctx, "user:admin", CreateInput{ID: "gamma-prod", Name: "Duplicate"}); !errors.Is(dupErr, ErrProjectExists) {
		t.Fatalf("expected ErrProjectExists, got %v", dupErr)
	}
	if _, dupLegacy := svc.Create(ctx, "user:admin", CreateInput{ID: "alpha", Name: "Duplicate Legacy"}); !errors.Is(dupLegacy, ErrProjectExists) {
		t.Fatalf("expected ErrProjectExists on legacy ID collision, got %v", dupLegacy)
	}

	// Update edge cases & List / Get.
	if _, uErr := svc.Update(ctx, "user:admin", "gamma-prod", UpdateInput{}); !errors.Is(uErr, ErrInvalidProjectDescription) {
		t.Fatalf("expected empty patch error, got %v", uErr)
	}
	emptyStr := " "
	if _, uErr := svc.Update(ctx, "user:admin", "gamma-prod", UpdateInput{Name: &emptyStr}); !errors.Is(uErr, ErrInvalidProjectName) {
		t.Fatalf("expected empty name patch error, got %v", uErr)
	}
	overlongDesc := strings.Repeat("z", 1025)
	if _, uErr := svc.Update(ctx, "user:admin", "gamma-prod", UpdateInput{Description: &overlongDesc}); !errors.Is(uErr, ErrInvalidProjectDescription) {
		t.Fatalf("expected overlong description patch error, got %v", uErr)
	}
	if _, uErr := svc.Update(ctx, "user:admin", "", UpdateInput{Description: &newDesc}); !errors.Is(uErr, ErrProjectNotFound) {
		t.Fatalf("expected empty id update error, got %v", uErr)
	}
	if _, uErr := svc.Update(ctx, "user:admin", "does-not-exist", UpdateInput{Description: &newDesc}); !errors.Is(uErr, ErrProjectNotFound) {
		t.Fatalf("expected ErrProjectNotFound, got %v", uErr)
	}
	if _, gErr := svc.Get(ctx, ""); !errors.Is(gErr, ErrProjectNotFound) {
		t.Fatalf("expected ErrProjectNotFound on empty ID, got %v", gErr)
	}

	all, err := svc.List(ctx)
	if err != nil || len(all) != 4 {
		t.Fatalf("expected 4 total projects, got %d (%v)", len(all), err)
	}

	integrity, err := aud.Verify(ctx)
	if err != nil || !integrity.Valid || integrity.TotalEntries < 3 {
		t.Fatalf("expected valid audit chain with >=3 entries, got %+v (%v)", integrity, err)
	}
}

func TestTokenIssuerGatewayDelegationNoFallbackAndZeroSecretLeak(t *testing.T) {
	ctx := context.Background()
	_, aud, _, dataDir := openTestProjectsEnv(t)

	if _, err := NewTokenIssuer(TokenIssuerConfig{}); err == nil {
		t.Fatal("expected error when Audit is nil")
	}
	if _, err := NewTokenIssuer(TokenIssuerConfig{Audit: aud, GatewayControlURL: "://bad"}); err == nil {
		t.Fatal("expected error for invalid GatewayControlURL")
	}
	defaultUrlIssuer, err := NewTokenIssuer(TokenIssuerConfig{Audit: aud})
	if err != nil {
		t.Fatalf("expected default URL issuer, got %v", err)
	}
	if _, err := defaultUrlIssuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(err, ErrGatewayTokenFailed) {
		t.Fatalf("expected missing dataDir error, got %v", err)
	}

	const expectedInternalTok = "syn_internal_test_token_projects_p2c_2026_abcdef123456"
	const issuedSecretToken = "syn_join_TOP_SECRET_NEVER_LOG_OR_AUDIT_99887766"

	var gatewayMode = "ok"
	fakeGw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/tokens" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get(InternalTokenHeader) != expectedInternalTok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"error":"unauthorized"}`))
			return
		}
		switch gatewayMode {
		case "http500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"pki unavailable"}`))
		case "badjson":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{broken`))
		case "emptytoken":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"","expires_at":""}`))
		default:
			var reqBody map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token":      issuedSecretToken,
				"project_id": reqBody["project_id"],
				"tier":       reqBody["tier"],
				"expires_at": "2026-12-11T12:00:00Z",
			})
		}
	}))
	defer fakeGw.Close()

	issuer, err := NewTokenIssuer(TokenIssuerConfig{
		GatewayControlURL: fakeGw.URL,
		DataDir:           dataDir,
		Audit:             aud,
	})
	if err != nil {
		t.Fatalf("NewTokenIssuer failed: %v", err)
	}

	// 1. Validation failures (invalid tier / TTL).
	if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{Tier: "TIER_99_INVALID"}); !errors.Is(err, ErrInvalidTokenTier) {
		t.Fatalf("expected ErrInvalidTokenTier, got %v", err)
	}
	if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{TTLMinutes: 5000}); !errors.Is(err, ErrInvalidTokenTTL) {
		t.Fatalf("expected ErrInvalidTokenTTL, got %v", err)
	}

	// 2. Missing .synapse-internal.token -> ErrGatewayTokenFailed, ZERO fallback token, file NOT created!
	tokPath := filepath.Join(dataDir, InternalTokenFilename)
	if out, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(err, ErrGatewayTokenFailed) || out.Token != "" {
		t.Fatalf("expected ErrGatewayTokenFailed without fallback token, got %+v (%v)", out, err)
	}
	if _, statErr := os.Stat(tokPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("TokenIssuer must never auto-create .synapse-internal.token")
	}

	// 2b. Short file token and short/valid SYNAPSE_INTERNAL_TOKEN env branches.
	_ = os.WriteFile(tokPath, []byte("short\n"), 0o600)
	if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(err, ErrGatewayTokenFailed) {
		t.Fatalf("expected short file token failure, got %v", err)
	}
	t.Setenv(InternalTokenEnvVar, "too-short")
	if _, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(err, ErrGatewayTokenFailed) {
		t.Fatalf("expected short env token failure, got %v", err)
	}
	t.Setenv(InternalTokenEnvVar, expectedInternalTok)
	if envIssued, envErr := issuer.Issue(ctx, "user:admin", IssueTokenRequest{}); envErr != nil || envIssued.ProjectID != "default" {
		t.Fatalf("expected env token issuance with default project/tier, got %+v (%v)", envIssued, envErr)
	}
	t.Setenv(InternalTokenEnvVar, "")

	// 3. Provision read-only .synapse-internal.token and issue valid token.
	_ = os.WriteFile(tokPath, []byte(expectedInternalTok+"\n"), 0o600)
	issued, err := issuer.Issue(ctx, "user:admin", IssueTokenRequest{
		ProjectID: "gamma-prod",
		Tier:      "TIER_3_SUPERVISED",
	})
	if err != nil {
		t.Fatalf("Issue failed: %v", err)
	}
	if issued.Token != issuedSecretToken || issued.Tier != "TIER_3_SUPERVISED" || issued.ExpiresAt != "2026-12-11T12:00:00Z" || !strings.Contains(issued.EnrollmentNotice, "https://") {
		t.Fatalf("unexpected IssuedJoinToken: %+v", issued)
	}

	// 4. Verify gateway failures (500, malformed JSON, incomplete payload, closed server) all fail closed without fallback token!
	for _, mode := range []string{"http500", "badjson", "emptytoken"} {
		gatewayMode = mode
		if out, fErr := issuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(fErr, ErrGatewayTokenFailed) || out.Token != "" {
			t.Fatalf("mode %s: expected ErrGatewayTokenFailed with empty token, got %+v (%v)", mode, out, fErr)
		}
	}
	fakeGw.Close()
	if out, fErr := issuer.Issue(ctx, "user:admin", IssueTokenRequest{}); !errors.Is(fErr, ErrGatewayTokenFailed) || out.Token != "" {
		t.Fatalf("closed gateway: expected ErrGatewayTokenFailed with empty token, got %+v (%v)", out, fErr)
	}

	// 5. Verify audit chain integrity AND confirm plaintext token never appears anywhere in audit_logs!
	rep, err := aud.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit verify failed: %+v (%v)", rep, err)
	}
	entries, err := aud.List(ctx, 50)
	if err != nil || len(entries) == 0 {
		t.Fatalf("audit list failed: %v", err)
	}
	for _, e := range entries {
		blob, _ := json.Marshal(e)
		if strings.Contains(string(blob), issuedSecretToken) || strings.Contains(string(blob), expectedInternalTok) {
			t.Fatalf("SECURITY VIOLATION: secret token leaked into audit entry: %s", string(blob))
		}
	}
}
