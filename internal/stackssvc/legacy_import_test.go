package stackssvc_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func TestImportLegacyGitStacksStripsSecretsAndValidatesJail(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	// Store a known project secret in Vault so scrubbing catches it in last_output
	const vaultSecret = "LegacyProjectVaultSecret-42!"
	if err := h.vault.Set(ctx, stackssvc.PurposeProjectSecrets, "proj-leg", "API_KEY", []byte(vaultSecret)); err != nil {
		t.Fatal(err)
	}

	const legacyHash = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	const legacyCmd = "rm -rf /tmp && docker compose up -d"
	legacyJSON := `[
  {
    "stack_id": "stack-demo-8080",
    "name": "Demo Legacy",
    "repo_url": "https://deploy:` + "ghp_" + `SuperSecretToken123456@github.com/example/demo.git?token=xyz",
    "branch": "release",
    "node_id": "node-alpha",
    "port": 8080,
    "category": "backend",
    "compose_path": "docker-compose.yml",
    "start_command": "` + legacyCmd + `",
    "injected_secret_keys": ["API_KEY", "BAD KEY=1"],
    "webhook_token_sha256": "` + legacyHash + `",
    "webhook_token_preview": "syn_git_abc...",
    "last_deployed_at": "2026-12-01T10:00:00Z",
    "status": "deployed",
    "last_output": "deployed with ` + vaultSecret + ` and Bearer secretBearerVal99"
  }
]`
	legacyPath := filepath.Join(h.dataDir, "projects", "proj-leg", "GitStacks.json")
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := h.svc.ImportLegacyGitStacks(ctx, "proj-leg", legacyPath)
	if err != nil {
		t.Fatalf("ImportLegacyGitStacks: %v", err)
	}
	if res.Imported != 1 || res.Skipped != 0 {
		t.Fatalf("unexpected import result: %+v", res)
	}
	def, err := h.svc.GetStack(ctx, "stack-demo-8080")
	if err != nil {
		t.Fatal(err)
	}
	if def.Source != "legacy_import" || def.WebhookEnabled || def.WebhookKeyPrefix != "" || def.WebhookKeyHashSHA256 != "" {
		t.Fatalf("legacy webhook fields not stripped: %+v", def)
	}
	if def.RepoURL != "https://github.com/example/demo.git" {
		t.Fatalf("repo_url userinfo/query not stripped: %q", def.RepoURL)
	}
	if len(def.SecretKeys) != 1 || def.SecretKeys[0] != "API_KEY" {
		t.Fatalf("expected sanitized injected_secret_keys=[API_KEY], got %+v", def.SecretKeys)
	}
	h.assertZeroLeakInDB(t, legacyCmd, legacyHash, "syn_git_abc", "ghp_"+"SuperSecretToken123456", vaultSecret, "secretBearerVal99")

	// Idempotent second run skips already-imported stack
	res2, err := h.svc.ImportLegacyGitStacks(ctx, "proj-leg", legacyPath)
	if err != nil || res2.Imported != 0 || res2.Skipped != 1 {
		t.Fatalf("second import not idempotent: %+v err=%v", res2, err)
	}

	// Corrupt primary falls back to .bak
	if err := os.WriteFile(legacyPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	bakJSON := `[{"stack_id":"stack-bak-9090","name":"Bak Stack","repo_url":"https://github.com/example/bak.git","branch":"main","node_id":"node-alpha","compose_path":"compose.yaml","status":"deployed"}]`
	if err := os.WriteFile(legacyPath+".bak", []byte(bakJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	resBak, err := h.svc.ImportLegacyGitStacks(ctx, "proj-leg", legacyPath)
	if err != nil || resBak.Imported != 1 {
		t.Fatalf(".bak fallback failed: %+v err=%v", resBak, err)
	}

	// Symlink file rejected
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte("[]"), 0o600); err != nil {
		t.Fatal(err)
	}
	symPath := filepath.Join(h.dataDir, "projects", "proj-leg", "symlink.json")
	if err := os.Symlink(outside, symPath); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-leg", symPath); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink import = %v, want ErrPathViolation", err)
	}

	// Symlink parent directory rejected
	symDir := filepath.Join(h.dataDir, "projects", "sym-dir")
	if err := os.Symlink(t.TempDir(), symDir); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-leg", filepath.Join(symDir, "GitStacks.json")); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink parent import = %v, want ErrPathViolation", err)
	}

	// > 2 MiB file rejected
	hugePath := filepath.Join(h.dataDir, "projects", "proj-leg", "huge.json")
	huge := make([]byte, (2<<20)+16)
	for i := range huge {
		huge[i] = ' '
	}
	if err := os.WriteFile(hugePath, huge, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-leg", hugePath); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("oversized import = %v, want ErrInvalidInput", err)
	}

	// Confirm scrubbed summary persisted on legacy_import deployment
	deps, err := h.svc.ListDeployments(ctx, "stack-demo-8080", 10)
	if err != nil || len(deps) != 1 || deps[0].Action != "legacy_import" {
		t.Fatalf("unexpected legacy_import deployment: %+v err=%v", deps, err)
	}
	if !strings.Contains(deps[0].Summary, stackssvc.RedactedPlaceholder) {
		t.Fatalf("expected scrubbed placeholder in legacy_import summary, got %q", deps[0].Summary)
	}
}

func TestAdditionalScrubAndJailPaths(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	// Symlinked dataDir rejects atomic .env staging
	symData := filepath.Join(t.TempDir(), "sym-data")
	if err := os.Symlink(h.dataDir, symData); err != nil {
		t.Fatal(err)
	}
	symSvc, err := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox,
		ModuleCaller: h.caller, Secrets: h.vault, Checkpoints: h.checkpoint, Runtime: h.runtime, DataDir: symData,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := symSvc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "sym-dd", ProjectID: "proj-1", NodeID: "node-1", Name: "SymDD",
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := symSvc.SetStackSecret(ctx, "admin", "sym-dd", "DB_PASSWORD", []byte("sym-dd-secret-1234")); err != nil {
		t.Fatal(err)
	}
	if _, err := symSvc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "sym-dd", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink dataDir staging = %v, want ErrPathViolation", err)
	}

	// Duplicate secret in Vault + control-char legacy path + bad webhook length
	_ = h.vault.Set(ctx, stackssvc.PurposeProjectSecrets, "proj-s", "SEC_A", []byte("SameLongSecretValue123"))
	_ = h.vault.Set(ctx, stackssvc.PurposeProjectSecrets, "proj-s", "SEC_B", []byte("SameLongSecretValue123"))
	_ = h.vault.Set(ctx, stackssvc.PurposeProjectSecrets, "proj-s", "SEC_SHORT", []byte("abc"))
	dupFile := filepath.Join(h.dataDir, "dup-scrub.json")
	_ = os.WriteFile(dupFile, []byte(`[{"stack_id":"dup-sc","repo_url":"https://user:pass@invalid host","last_output":"SameLongSecretValue123 `+"ghp_"+`abcdef1234567890 password=\"x\" secret='y' token=z"}]`), 0o600)
	if res, err := h.svc.ImportLegacyGitStacks(ctx, "proj-s", dupFile); err != nil || res.Imported != 1 {
		t.Fatalf("dup-scrub import = %+v err=%v", res, err)
	}
	h.assertZeroLeakInDB(t, "SameLongSecretValue123", "ghp_"+"abcdef1234567890")
	if _, err := h.svc.TriggerWebhookRedeploy(ctx, stackssvc.WebhookTokenPrefix+"short"); !errors.Is(err, stackssvc.ErrWebhookUnauthorized) {
		t.Fatalf("short webhook token = %v, want ErrWebhookUnauthorized", err)
	}
	// CreateStack with bad name/policy/control chars + UpdateStack empty branch preserved
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "bad-n", ProjectID: "proj-1", NodeID: "node-1", Name: "bad\nname",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad name = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "bad-l", ProjectID: "proj-1", NodeID: "node-1", Name: strings.Repeat("x", 130),
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("too long name = %v", err)
	}
	// RemoveStack with symlinked .env still succeeds cleanly after runtime removal
	envDir := filepath.Join(h.dataDir, "stacks", "sym-dd")
	_ = os.MkdirAll(envDir, 0o700)
	_ = os.Symlink(dupFile, filepath.Join(envDir, ".env"))
	if _, err := h.svc.RemoveStack(ctx, "sym-dd", "admin", stackssvc.AutonomyTier3Supervised, "apr-sym"); err != nil {
		t.Fatalf("RemoveStack with symlink .env: %v", err)
	}

	// Reject forbiddenEnvKeys (LD_PRELOAD, SYNAPSE_STACK_ID) in CreateStack and SetStackSecret
	for _, fk := range []string{"LD_PRELOAD", "SYNAPSE_STACK_ID"} {
		if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
			ID: "forb-" + strings.ToLower(strings.ReplaceAll(fk, "_", "-")), ProjectID: "proj-1", NodeID: "node-1", Name: "Forb",
			NonSecretEnv: map[string]string{fk: "/tmp/evil.so"},
		}); !errors.Is(err, stackssvc.ErrInvalidInput) {
			t.Fatalf("CreateStack forbidden key %s = %v, want ErrInvalidInput", fk, err)
		}
		if err := h.svc.SetStackSecret(ctx, "admin", "sym-dd", fk, []byte("val123456")); !errors.Is(err, stackssvc.ErrInvalidInput) {
			t.Fatalf("SetStackSecret forbidden key %s = %v, want ErrInvalidInput", fk, err)
		}
	}

	// Nil Checkpoints fails closed with ErrCheckpointFailed on DeployStack and RemoveStack
	noCPSvc, _ := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox,
		ModuleCaller: h.caller, Secrets: h.vault, Checkpoints: nil, Runtime: h.runtime, DataDir: h.dataDir,
	})
	if _, err := noCPSvc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "sym-dd", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrCheckpointFailed) {
		t.Fatalf("nil Checkpoints DeployStack = %v, want ErrCheckpointFailed", err)
	}
	if _, err := noCPSvc.RemoveStack(ctx, "sym-dd", "admin", stackssvc.AutonomyTier3Supervised, "apr-ncp"); !errors.Is(err, stackssvc.ErrCheckpointFailed) {
		t.Fatalf("nil Checkpoints RemoveStack = %v, want ErrCheckpointFailed", err)
	}

	// Atomic RollbackStack sets both Definition.ActiveRevisionID and Deployment.RevisionID inside Tx
	_ = os.Remove(filepath.Join(envDir, ".env"))
	r1, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "sym-dd", Actor: "admin", Compose: safeComposeV1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "sym-dd", Actor: "admin", Compose: safeComposeV2,
	}); err != nil {
		t.Fatal(err)
	}
	rb, err := h.svc.RollbackStack(ctx, "sym-dd", r1.Revision.ID, "admin", "", "")
	if err != nil || rb.Definition.ActiveRevisionID != r1.Revision.ID || rb.Deployment.RevisionID != r1.Revision.ID {
		t.Fatalf("atomic RollbackStack mismatch: %+v err=%v", rb, err)
	}
	if _, err := h.svc.UpdateStack(ctx, "admin", "sym-dd", stackssvc.UpdateStackInput{
		Policy: &stackssvc.ValidationPolicy{AllowUnpinnedImages: false},
	}); err != nil {
		t.Fatalf("UpdateStack policy: %v", err)
	}

	// Pre-Vault ADR-002 approval gate blocks host-port deploy BEFORE calling SecretStore.ListKeys/Get
	preVaultFail := &failingSecretStore{listErr: errors.New("must not be called")}
	pvSvc, _ := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox,
		ModuleCaller: h.caller, Secrets: preVaultFail, Checkpoints: h.checkpoint, Runtime: h.runtime, DataDir: h.dataDir,
	})
	if _, err := pvSvc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "sym-dd", Actor: "admin", Compose: hostPortCompose,
	}); !errors.Is(err, stackssvc.ErrApprovalRequired) {
		t.Fatalf("pre-Vault approval gate = %v, want ErrApprovalRequired (must not touch Vault)", err)
	}

	// Empty actor, empty policy_json, and RPC failures at pre-plan / render-env / final-plan stages
	if _, err := h.svc.CreateStack(ctx, "   ", stackssvc.CreateStackInput{
		ID: "ea", ProjectID: "proj-1", NodeID: "node-1", Name: "EA",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("empty actor = %v, want ErrInvalidInput", err)
	}
	if err := h.store.CreateStackDefinition(ctx, store.StackDefinitionRecord{
		ID: "empty-pol", ProjectID: "proj-1", NodeID: "node-1", Name: "EP",
		PolicyJSON: "", NonSecretEnvJSON: `{"APP_ENV":"prod"}`,
		CreatedAt: "2026-12-21T12:00:00Z", UpdatedAt: "2026-12-21T12:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetStackSecret(ctx, "admin", "empty-pol", "DB_PASSWORD", []byte("ep-secret-123456")); err != nil {
		t.Fatal(err)
	}
	for _, failAt := range []int{2, 3, 4} {
		stepCaller := &nthFailCaller{delegate: h.caller, failAt: failAt}
		stepSvc, _ := stackssvc.New(stackssvc.Config{
			Store: h.store, Audit: h.audit, Outbox: h.outbox,
			ModuleCaller: stepCaller, Secrets: h.vault, Checkpoints: h.checkpoint, Runtime: h.runtime, DataDir: h.dataDir,
		})
		if _, err := stepSvc.DeployStack(ctx, stackssvc.DeployStackInput{
			StackID: "empty-pol", Actor: "admin", Compose: safeComposeV1,
		}); !errors.Is(err, stackssvc.ErrModuleUnavailable) {
			t.Fatalf("failAt=%d got %v, want ErrModuleUnavailable", failAt, err)
		}
	}
	// Trigger read-only resolveKnownScopeSecrets with ListKeys error
	listErrSvc, _ := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox,
		ModuleCaller: h.caller, Secrets: &failingSecretStore{listErr: errors.New("list err")},
		Checkpoints: h.checkpoint, Runtime: h.runtime, DataDir: h.dataDir,
	})
	dupFile2 := filepath.Join(h.dataDir, "list-err.json")
	_ = os.WriteFile(dupFile2, []byte(`[{"stack_id":"le-1","name":"LE","last_output":"ok"}]`), 0o600)
	if _, err := listErrSvc.ImportLegacyGitStacks(ctx, "proj-le", dupFile2); err != nil {
		t.Fatalf("legacy import with listErr failed: %v", err)
	}
}

type nthFailCaller struct {
	delegate stackssvc.ModuleCaller
	calls    int
	failAt   int
}

func (n *nthFailCaller) GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error) {
	return n.delegate.GetModule(ctx, name)
}

func (n *nthFailCaller) CallJSONWithTimeout(ctx context.Context, mod, method, path string, req, resp any, timeout time.Duration) error {
	n.calls++
	if n.calls == n.failAt {
		return errors.New("injected rpc failure")
	}
	return n.delegate.CallJSONWithTimeout(ctx, mod, method, path, req, resp, timeout)
}
