package edgesvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestImportLegacyDomainsMapBackupSymlinkAndIdempotency(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	projDir := filepath.Join(env.dataDir, "projects", "proj-leg")
	if err := os.MkdirAll(projDir, 0o700); err != nil {
		t.Fatal(err)
	}
	domainsContent := `{
		"web": {"service_id": "web", "port": 8080, "domain": "WEB.EXAMPLE.TEST", "auto_tls": true},
		"ssh-bad": {"service_id": "ssh-bad", "port": 22, "domain": "ssh.example.test", "auto_tls": false},
		"int-svc": {"port": 3000, "domain": "int.example.test", "tls_status": "ISSUED_AUTO_TLS"}
	}`
	domainsPath := filepath.Join(projDir, "Domains.json")
	if err := os.WriteFile(domainsPath, []byte(domainsContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Offline module fails closed.
	env.caller.setOffline(true)
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-leg", "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("offline import = %v, want ErrModuleUnavailable", err)
	}
	env.caller.setOffline(false)

	res, err := env.svc.ImportLegacyDomains(ctx, "proj-leg", "admin")
	if err != nil {
		t.Fatalf("ImportLegacyDomains: %v", err)
	}
	if res.Imported != 2 || res.Skipped != 1 || res.SourceFile != "Domains.json" {
		t.Fatalf("unexpected import result: %+v", res)
	}
	routes, err := env.svc.ListRoutes(ctx, "proj-leg", 20)
	if err != nil || len(routes) != 2 {
		t.Fatalf("imported routes = %+v %v", routes, err)
	}
	for _, r := range routes {
		if r.Source != "legacy_import" || r.CurrentStatus != "disabled" || r.StatusReason != "imported_shadow_only" {
			t.Fatalf("unexpected shadow route: %+v", r)
		}
	}
	// Idempotent re-import skips all existing rows.
	res2, err := env.svc.ImportLegacyDomains(ctx, "proj-leg", "admin")
	if err != nil || res2.Imported != 0 || res2.Skipped != 3 {
		t.Fatalf("re-import = %+v %v", res2, err)
	}
	// Original file untouched.
	afterBytes, err := os.ReadFile(domainsPath)
	if err != nil || string(afterBytes) != domainsContent {
		t.Fatalf("Domains.json was modified or unreadable: %v", err)
	}
	if len(env.applier.appliedRoutes) != 0 {
		t.Fatalf("shadow import must not invoke applier: %v", env.applier.appliedRoutes)
	}

	// Backup fallback with JSON array format.
	bakDir := filepath.Join(env.dataDir, "projects", "proj-bak")
	if err := os.MkdirAll(bakDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bakDir, "Domains.json"), []byte(`{corrupt`), 0o600); err != nil {
		t.Fatal(err)
	}
	bakJSON := `[{"service_id":"edge-api","port":9000,"domain":"edge-api.example.test","auto_tls":false}]`
	if err := os.WriteFile(filepath.Join(bakDir, "Domains.json.bak"), []byte(bakJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	bakRes, err := env.svc.ImportLegacyDomains(ctx, "proj-bak", "admin")
	if err != nil || bakRes.Imported != 1 || bakRes.SourceFile != "Domains.json.bak" {
		t.Fatalf("bak import = %+v %v", bakRes, err)
	}

	// Symlink escape must be rejected.
	outside := filepath.Join(t.TempDir(), "Domains.json")
	if err := os.WriteFile(outside, []byte(bakJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	symDir := filepath.Join(env.dataDir, "projects", "proj-sym")
	if err := os.MkdirAll(symDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(symDir, "Domains.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-sym", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("symlink import = %v, want ErrInvalidInput", err)
	}

	rep, err := env.audit.Verify(ctx)
	if err != nil || !rep.Valid {
		t.Fatalf("audit verify failed: %+v %v", rep, err)
	}
}

func TestImportLegacyDomainsErrorPaths(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	if _, err := env.svc.ImportLegacyDomains(ctx, "bad id", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad project = %v", err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-x", "a\nb"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad actor = %v", err)
	}
	noDir, _ := New(Config{Store: env.store, Audit: env.audit, Outbox: env.outbox, ModuleCaller: env.caller})
	if _, err := noDir.ImportLegacyDomains(ctx, "proj-x", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty dataDir = %v", err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-none", "admin"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing files = %v, want ErrNotFound", err)
	}

	// Corrupt backup file returns ErrInvalidInput.
	badDir := filepath.Join(env.dataDir, "projects", "proj-badbak")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badDir, "Domains.json.bak"), []byte(`not-json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-badbak", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("corrupt bak = %v, want ErrInvalidInput", err)
	}

	// Duplicate domain with different service_id skips on ErrConflict.
	dupDir := filepath.Join(env.dataDir, "projects", "proj-dup")
	if err := os.MkdirAll(dupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	dupJSON := `[{"service_id":"svc-a","port":8080,"domain":"dup.example.test","auto_tls":false},{"service_id":"svc-b","port":8081,"domain":"dup.example.test","auto_tls":false}]`
	if err := os.WriteFile(filepath.Join(dupDir, "Domains.json"), []byte(dupJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := env.svc.ImportLegacyDomains(ctx, "proj-dup", "admin")
	if err != nil || res.Imported != 1 || res.Skipped != 1 {
		t.Fatalf("dup domain import = %+v %v", res, err)
	}

	// Symlinked project directory rejected.
	outsideDir := t.TempDir()
	symProj := filepath.Join(env.dataDir, "projects", "proj-symdir")
	if err := os.Symlink(outsideDir, symProj); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-symdir", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("symlink dir = %v, want ErrInvalidInput", err)
	}

	// Empty primary file rejected.
	emptyDir := filepath.Join(env.dataDir, "projects", "proj-empty")
	if err := os.MkdirAll(emptyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, "Domains.json"), []byte{}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-empty", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty file = %v, want ErrInvalidInput", err)
	}
}

func TestImportLegacyDomainsGoldfishRegressions(t *testing.T) {
	env := newTestEnv(t)
	ctx := context.Background()

	// Explicit tls_status="LOCAL_PROXY" overrides auto_tls=true -> internal_only.
	tlsDir := filepath.Join(env.dataDir, "projects", "proj-tls")
	if err := os.MkdirAll(tlsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	content := `[{"service_id":"app","port":8080,"domain":"tls.example.test","auto_tls":true,"tls_status":"LOCAL_PROXY","updated_at":"2026-12-01T00:00:00Z"}]`
	if err := os.WriteFile(filepath.Join(tlsDir, "Domains.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := env.svc.ImportLegacyDomains(ctx, "proj-tls", "admin")
	if err != nil || res.Imported != 1 {
		t.Fatalf("tls import = %+v %v", res, err)
	}
	rts, err := env.svc.ListRoutes(ctx, "proj-tls", 5)
	if err != nil || len(rts) != 1 || rts[0].TLSMode != "internal_only" {
		t.Fatalf("expected internal_only overriding auto_tls, got %+v %v", rts, err)
	}

	// Oversized primary file (> 2 MiB) rejected.
	bigDir := filepath.Join(env.dataDir, "projects", "proj-big")
	if err := os.MkdirAll(bigDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bigDir, "Domains.json"), make([]byte, maxLegacyDomainsBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-big", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("oversized import = %v, want ErrInvalidInput", err)
	}

	// Symlinked .bak file rejected.
	outside := filepath.Join(t.TempDir(), "Domains.json.bak")
	if err := os.WriteFile(outside, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	symBakDir := filepath.Join(env.dataDir, "projects", "proj-symbak")
	if err := os.MkdirAll(symBakDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(symBakDir, "Domains.json.bak")); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-symbak", "admin"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("symlink bak = %v, want ErrInvalidInput", err)
	}

	// Mid-loop callModule failure emits error audit entry.
	midDir := filepath.Join(env.dataDir, "projects", "proj-mid")
	if err := os.MkdirAll(midDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(midDir, "Domains.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	env.caller.callErr = errors.New("module crash")
	if _, err := env.svc.ImportLegacyDomains(ctx, "proj-mid", "admin"); !errors.Is(err, ErrModuleUnavailable) {
		t.Fatalf("mid-loop err = %v, want ErrModuleUnavailable", err)
	}
	env.caller.callErr = nil
	var auditErrs int
	if err := env.store.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM audit_logs WHERE action='edge.legacy_domains.imported' AND target='proj-mid' AND status='error'`).Scan(&auditErrs); err != nil || auditErrs != 1 {
		t.Fatalf("expected 1 mid-loop error audit entry, got %d (%v)", auditErrs, err)
	}
}
