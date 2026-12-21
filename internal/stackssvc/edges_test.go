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

type failingSecretStore struct {
	listErr error
	getErr  error
	setErr  error
	delErr  error
	data    map[string][]byte
}

func (f *failingSecretStore) Set(_ context.Context, _, scope, key string, plaintext []byte) error {
	if f.setErr != nil {
		return f.setErr
	}
	if f.data == nil {
		f.data = map[string][]byte{}
	}
	f.data[scope+"/"+key] = append([]byte{}, plaintext...)
	return nil
}

func (f *failingSecretStore) Get(_ context.Context, _, scope, key string) ([]byte, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	v, ok := f.data[scope+"/"+key]
	if !ok {
		return nil, store.ErrNotFound
	}
	return append([]byte{}, v...), nil
}

func (f *failingSecretStore) Delete(_ context.Context, scope, key string) error {
	if f.delErr != nil {
		return f.delErr
	}
	delete(f.data, scope+"/"+key)
	return nil
}

func (f *failingSecretStore) ListKeys(_ context.Context, scope string) ([]string, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := []string{}
	prefix := scope + "/"
	for k := range f.data {
		if strings.HasPrefix(k, prefix) {
			out = append(out, strings.TrimPrefix(k, prefix))
		}
	}
	return out, nil
}

type failingModuleCaller struct {
	err error
}

func (f *failingModuleCaller) GetModule(_ context.Context, name string) (store.ModuleStateRecord, error) {
	return store.ModuleStateRecord{Name: name, Status: "healthy", CircuitState: "closed"}, nil
}

func (f *failingModuleCaller) CallJSONWithTimeout(_ context.Context, _, _, _ string, _, _ any, _ time.Duration) error {
	return f.err
}

func TestCRUDEdgesAndVaultFailures(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	// Invalid filters and actors
	if _, err := h.svc.ListStacks(ctx, "BAD", "", 10); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad project filter = %v", err)
	}
	if _, err := h.svc.ListStacks(ctx, "", "BAD", 10); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad node filter = %v", err)
	}
	if _, err := h.svc.GetStack(ctx, "BAD"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad GetStack id = %v", err)
	}
	if _, err := h.svc.ListRevisions(ctx, "BAD", 10); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad ListRevisions id = %v", err)
	}
	if _, err := h.svc.ListDeployments(ctx, "BAD", 10); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad ListDeployments id = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "bad\nactor", stackssvc.CreateStackInput{
		ID: "ok-1", ProjectID: "proj-1", NodeID: "node-1", Name: "OK",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad actor CreateStack = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "ok-1", ProjectID: "BAD", NodeID: "node-1", Name: "OK",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad project CreateStack = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "ok-1", ProjectID: "proj-1", NodeID: "BAD", Name: "OK",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad node CreateStack = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "ok-1", ProjectID: "proj-1", NodeID: "node-1", Name: "OK", Filename: "../escape.yaml",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("traversal filename CreateStack = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "ok-1", ProjectID: "proj-1", NodeID: "node-1", Name: "OK", ComposePath: "/abs.yaml",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("abs compose_path CreateStack = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "ok-1", ProjectID: "proj-1", NodeID: "node-1", Name: "OK", NonSecretEnv: map[string]string{"badkey": "v"},
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("lowercase env key CreateStack = %v", err)
	}

	// Create valid stack with SSH repo_url and policy
	_, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "edge-stack", ProjectID: "proj-1", NodeID: "node-1", Name: "Edge",
		RepoURL: "git@github.com:example/repo.git",
		Policy:  &stackssvc.ValidationPolicy{AllowUnpinnedImages: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Duplicate CreateStack -> ErrConflict
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "edge-stack", ProjectID: "proj-1", NodeID: "node-1", Name: "Edge",
	}); !errors.Is(err, stackssvc.ErrConflict) {
		t.Fatalf("duplicate CreateStack = %v", err)
	}

	// UpdateStack all optional fields + error paths
	newFile := "docker/compose.yaml"
	newPath := "docker/compose.yaml"
	newRepo := "https://user:pass@github.com/example/other.git"
	newBranch := "develop"
	badBranch := "bad\nbranch"
	badName := ""
	badFile := "../bad.yaml"
	badRepo := "bad\nrepo"
	if _, err := h.svc.UpdateStack(ctx, "bad\n", "edge-stack", stackssvc.UpdateStackInput{}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad actor UpdateStack = %v", err)
	}
	if _, err := h.svc.UpdateStack(ctx, "admin", "BAD", stackssvc.UpdateStackInput{}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad id UpdateStack = %v", err)
	}
	if _, err := h.svc.UpdateStack(ctx, "admin", "missing", stackssvc.UpdateStackInput{}); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing UpdateStack = %v", err)
	}
	for name, in := range map[string]stackssvc.UpdateStackInput{
		"empty-name": {Name: &badName},
		"bad-file":   {Filename: &badFile},
		"bad-path":   {ComposePath: &badFile},
		"bad-repo":   {RepoURL: &badRepo},
		"bad-branch": {Branch: &badBranch},
		"bad-env":    {NonSecretEnv: map[string]string{"DB_PASSWORD": "x"}},
	} {
		if _, err := h.svc.UpdateStack(ctx, "admin", "edge-stack", in); !errors.Is(err, stackssvc.ErrInvalidInput) {
			t.Fatalf("UpdateStack %s = %v, want ErrInvalidInput", name, err)
		}
	}
	updated, err := h.svc.UpdateStack(ctx, "admin", "edge-stack", stackssvc.UpdateStackInput{
		Filename:    &newFile,
		ComposePath: &newPath,
		RepoURL:     &newRepo,
		Branch:      &newBranch,
		Policy:      &stackssvc.ValidationPolicy{AllowUnpinnedImages: false},
	})
	if err != nil || updated.Branch != "develop" || updated.RepoURL != "https://github.com/example/other.git" {
		t.Fatalf("UpdateStack full = %+v err=%v", updated, err)
	}

	// DeleteStack error paths
	if err := h.svc.DeleteStack(ctx, "bad\n", "edge-stack"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad actor DeleteStack = %v", err)
	}
	if err := h.svc.DeleteStack(ctx, "admin", "BAD"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad id DeleteStack = %v", err)
	}
	if err := h.svc.DeleteStack(ctx, "admin", "missing"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing DeleteStack = %v", err)
	}

	// Secret validation & failingSecretStore paths
	if err := h.svc.SetStackSecret(ctx, "bad\n", "edge-stack", "KEY", []byte("val")); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad actor SetStackSecret = %v", err)
	}
	if err := h.svc.SetStackSecret(ctx, "admin", "BAD", "KEY", []byte("val")); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad id SetStackSecret = %v", err)
	}
	if err := h.svc.SetStackSecret(ctx, "admin", "edge-stack", "badkey", []byte("val")); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad key SetStackSecret = %v", err)
	}
	if err := h.svc.SetStackSecret(ctx, "admin", "missing", "MY_SECRET", []byte("val")); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing SetStackSecret = %v", err)
	}
	if err := h.svc.DeleteStackSecret(ctx, "bad\n", "edge-stack", "KEY"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad actor DeleteStackSecret = %v", err)
	}
	if err := h.svc.DeleteStackSecret(ctx, "admin", "BAD", "KEY"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad id DeleteStackSecret = %v", err)
	}
	if err := h.svc.DeleteStackSecret(ctx, "admin", "edge-stack", "badkey"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad key DeleteStackSecret = %v", err)
	}
	if err := h.svc.DeleteStackSecret(ctx, "admin", "missing", "MY_SECRET"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing DeleteStackSecret = %v", err)
	}

	failSec := &failingSecretStore{setErr: errors.New("boom"), delErr: errors.New("boom"), listErr: errors.New("boom")}
	failSvc, err := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox,
		ModuleCaller: h.caller, Secrets: failSec, Checkpoints: h.checkpoint, Runtime: h.runtime, DataDir: h.dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := failSvc.SetStackSecret(ctx, "admin", "edge-stack", "MY_SECRET", []byte("val123456")); !errors.Is(err, stackssvc.ErrSecretsUnavailable) {
		t.Fatalf("failing SetStackSecret = %v", err)
	}
	if err := failSvc.DeleteStackSecret(ctx, "admin", "edge-stack", "MY_SECRET"); !errors.Is(err, stackssvc.ErrSecretsUnavailable) {
		t.Fatalf("failing DeleteStackSecret = %v", err)
	}
	if _, err := failSvc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "edge-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrSecretsUnavailable) {
		t.Fatalf("failing resolveMergedEnv = %v", err)
	}
	// DeleteStackSecret when Secrets is nil
	noSecSvc, _ := stackssvc.New(stackssvc.Config{Store: h.store, Audit: h.audit, Outbox: h.outbox, DataDir: h.dataDir})
	if err := noSecSvc.DeleteStackSecret(ctx, "admin", "edge-stack", "MY_SECRET"); !errors.Is(err, stackssvc.ErrSecretsUnavailable) {
		t.Fatalf("nil Secrets DeleteStackSecret = %v", err)
	}
}

func TestDeployStatusWebhookAndLegacyEdges(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	// Project-level Vault secret fallback works during DeployStack
	if err := h.vault.Set(ctx, stackssvc.PurposeProjectSecrets, "proj-fb", "DB_PASSWORD", []byte("proj-level-db-secret-99")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "fb-stack", ProjectID: "proj-fb", NodeID: "node-1", Name: "Fallback",
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "fb-stack", Actor: "admin", AutonomyTier: "INVALID", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("invalid tier = %v", err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "fb-stack", Actor: "bad\n", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad actor deploy = %v", err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "fb-stack", Actor: "admin", Compose: " ",
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("empty compose deploy = %v", err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "missing", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing stack deploy = %v", err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "fb-stack", Actor: "admin", Compose: safeComposeV1,
	}); err != nil {
		t.Fatalf("project-level Vault fallback deploy failed: %v", err)
	}
	h.assertZeroLeakInDB(t, "proj-level-db-secret-99")

	// Redeploy/Rollback/Remove error paths
	if _, err := h.svc.RedeployStack(ctx, "BAD", "admin", "", ""); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RedeployStack id = %v", err)
	}
	if _, err := h.svc.RedeployStack(ctx, "missing", "admin", "", ""); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing RedeployStack = %v", err)
	}
	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "norev-stack", ProjectID: "proj-fb", NodeID: "node-1", Name: "NoRev",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RedeployStack(ctx, "norev-stack", "admin", "", ""); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("no-active-rev RedeployStack = %v", err)
	}
	if _, err := h.svc.RollbackStack(ctx, "BAD", "rev-1", "admin", "", ""); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RollbackStack stackID = %v", err)
	}
	if _, err := h.svc.RollbackStack(ctx, "fb-stack", "BAD", "admin", "", ""); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RollbackStack revID = %v", err)
	}
	if _, err := h.svc.RollbackStack(ctx, "fb-stack", "missing-rev", "admin", "", ""); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing RollbackStack rev = %v", err)
	}

	// RemoveStack error paths
	if _, err := h.svc.RemoveStack(ctx, "BAD", "admin", "", "apr-1"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RemoveStack id = %v", err)
	}
	if _, err := h.svc.RemoveStack(ctx, "fb-stack", "bad\n", "", "apr-1"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RemoveStack actor = %v", err)
	}
	if _, err := h.svc.RemoveStack(ctx, "fb-stack", "admin", "BAD", "apr-1"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RemoveStack tier = %v", err)
	}
	if _, err := h.svc.RemoveStack(ctx, "fb-stack", "admin", "", "bad\n"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RemoveStack approval = %v", err)
	}
	if _, err := h.svc.RemoveStack(ctx, "missing", "admin", "", "apr-1"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing RemoveStack = %v", err)
	}
	h.caller.status.Store("stopped")
	if _, err := h.svc.RemoveStack(ctx, "fb-stack", "admin", "", "apr-1"); !errors.Is(err, stackssvc.ErrModuleUnavailable) {
		t.Fatalf("stopped module RemoveStack = %v", err)
	}
	h.caller.status.Store("healthy")
	h.runtime.dockerAvailable = false
	if _, err := h.svc.RemoveStack(ctx, "fb-stack", "admin", "", "apr-1"); !errors.Is(err, stackssvc.ErrDockerUnavailable) {
		t.Fatalf("docker absent RemoveStack = %v", err)
	}
	h.runtime.dockerAvailable = true
	h.checkpoint.failErr = errors.New("cp down")
	if _, err := h.svc.RemoveStack(ctx, "fb-stack", "admin", "", "apr-1"); !errors.Is(err, stackssvc.ErrCheckpointFailed) {
		t.Fatalf("checkpoint err RemoveStack = %v", err)
	}
	h.checkpoint.failErr = nil
	h.runtime.removeErr = errors.New("docker rm err")
	if _, err := h.svc.RemoveStack(ctx, "fb-stack", "admin", "", "apr-1"); err == nil {
		t.Fatal("expected error on runtime remove failure")
	}
	h.runtime.removeErr = nil

	// Status & webhook error paths
	if _, err := h.svc.RefreshStackStatus(ctx, "BAD"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RefreshStackStatus id = %v", err)
	}
	if _, err := h.svc.RefreshStackStatus(ctx, "missing"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing RefreshStackStatus = %v", err)
	}
	h.runtime.inspectErr = errors.New("inspect err")
	if _, err := h.svc.RefreshStackStatus(ctx, "fb-stack"); err == nil {
		t.Fatal("expected InspectContainers error")
	}
	h.runtime.inspectErr = nil
	h.caller.status.Store("stopped")
	if _, err := h.svc.RefreshStackStatus(ctx, "fb-stack"); !errors.Is(err, stackssvc.ErrModuleUnavailable) {
		t.Fatalf("module stopped RefreshStackStatus = %v", err)
	}
	h.caller.status.Store("healthy")
	if _, err := h.svc.RotateWebhookToken(ctx, "BAD"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad RotateWebhookToken = %v", err)
	}
	if _, err := h.svc.RotateWebhookToken(ctx, "missing"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing RotateWebhookToken = %v", err)
	}
	if err := h.svc.DisableWebhook(ctx, "BAD"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad DisableWebhook = %v", err)
	}
	if err := h.svc.DisableWebhook(ctx, "missing"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("missing DisableWebhook = %v", err)
	}
	if _, err := h.svc.TriggerWebhookRedeploy(ctx, stackssvc.WebhookTokenPrefix+strings.Repeat("A", 48)); !errors.Is(err, stackssvc.ErrWebhookUnauthorized) {
		t.Fatalf("uppercase webhook token = %v", err)
	}

	// Failing module caller RPC path
	rpcFailSvc, _ := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox,
		ModuleCaller: &failingModuleCaller{err: errors.New("rpc down")},
		Secrets:      h.vault, Checkpoints: h.checkpoint, Runtime: h.runtime, DataDir: h.dataDir,
	})
	if _, err := rpcFailSvc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "fb-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrModuleUnavailable) {
		t.Fatalf("rpc fail deploy = %v", err)
	}
	if _, err := rpcFailSvc.RefreshStackStatus(ctx, "fb-stack"); !errors.Is(err, stackssvc.ErrModuleUnavailable) {
		t.Fatalf("rpc fail status = %v", err)
	}

	// Legacy import edge cases
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "BAD", "/tmp/x"); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("bad project ImportLegacyGitStacks = %v", err)
	}
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-1", ""); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("empty path ImportLegacyGitStacks = %v", err)
	}
	missingFile := filepath.Join(h.dataDir, "nope.json")
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-1", missingFile); err == nil {
		t.Fatal("expected error for missing legacy file")
	}
	emptyFile := filepath.Join(h.dataDir, "empty.json")
	_ = os.WriteFile(emptyFile, []byte("  "), 0o600)
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-1", emptyFile); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("empty legacy file = %v", err)
	}
	longName := strings.Repeat("n", 140)
	edgeJSON := `[{"stack_id":"BAD ID"},{"stack_id":"leg-edge-1","name":"` + longName + `","repo_url":"https://u:p@bad host","node_id":"BAD NODE","compose_path":"../bad.yaml","status":"error","last_output":"password=\"quoted\" secret='single' token=unquoted Bearer [REDACTED_SECRET] flag=true"}]`
	edgeFile := filepath.Join(h.dataDir, "edge.json")
	_ = os.WriteFile(edgeFile, []byte(edgeJSON), 0o600)
	res, err := h.svc.ImportLegacyGitStacks(ctx, "proj-1", edgeFile)
	if err != nil || res.Imported != 1 || res.Skipped != 1 {
		t.Fatalf("edge legacy import = %+v err=%v", res, err)
	}
	def, _ := h.svc.GetStack(ctx, "leg-edge-1")
	if def.CurrentStatus != "error" || def.NodeID != "local-node" || def.ComposePath != "compose.yaml" {
		t.Fatalf("unexpected edge imported def: %+v", def)
	}

	// Corrupt primary + corrupt/symlink .bak
	badBak := filepath.Join(h.dataDir, "badbak.json")
	_ = os.WriteFile(badBak, []byte("{bad"), 0o600)
	_ = os.WriteFile(badBak+".bak", []byte("{stillbad"), 0o600)
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-1", badBak); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("corrupt .bak = %v, want ErrInvalidInput", err)
	}
	symBak := filepath.Join(h.dataDir, "symbak.json")
	_ = os.WriteFile(symBak, []byte("{bad"), 0o600)
	_ = os.Symlink(edgeFile, symBak+".bak")
	if _, err := h.svc.ImportLegacyGitStacks(ctx, "proj-1", symBak); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink .bak = %v, want ErrPathViolation", err)
	}
}

func TestJailAndScrubBranches(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	if _, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID: "jail-stack", ProjectID: "proj-j", NodeID: "node-1", Name: "Jail",
		RepoURL:      "https://example.com/" + strings.Repeat("a", 310),
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	}); err != nil {
		t.Fatal(err)
	}
	// failingSecretStore Get error on stack scope and project fallback
	getFail := &failingSecretStore{
		getErr: errors.New("decrypt failed"),
		data:   map[string][]byte{"stacks:jail-stack/DB_PASSWORD": []byte("secret123456")},
	}
	gfSvc, _ := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox,
		ModuleCaller: h.caller, Secrets: getFail, Checkpoints: h.checkpoint, Runtime: h.runtime, DataDir: h.dataDir,
	})
	if _, err := gfSvc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "jail-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrSecretsUnavailable) {
		t.Fatalf("stack Get error = %v, want ErrSecretsUnavailable", err)
	}
	// Resolve project fallback getErr via ImportLegacyGitStacks (skips undecryptable secret)
	legFile := filepath.Join(h.dataDir, "leg-gf.json")
	_ = os.WriteFile(legFile, []byte(`[{"stack_id":"gf-imp","name":"GF","last_output":"ok"}]`), 0o600)
	if _, err := gfSvc.ImportLegacyGitStacks(ctx, "proj-j", legFile); err != nil {
		t.Fatalf("legacy import with getErr should skip secret cleanly: %v", err)
	}
	// Ensure symlinked dataDir/stacks rejects staging
	symStacks := filepath.Join(h.dataDir, "stacks")
	_ = os.RemoveAll(symStacks)
	_ = os.Symlink(t.TempDir(), symStacks)
	if err := h.svc.SetStackSecret(ctx, "admin", "jail-stack", "DB_PASSWORD", []byte("jail-secret-12345")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "jail-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlinked stacks root = %v, want ErrPathViolation", err)
	}
	// Real dir then RemoveStack with missing .env succeeds cleanly
	_ = os.Remove(symStacks)
	if _, err := h.svc.RemoveStack(ctx, "jail-stack", "admin", stackssvc.AutonomyTier3Supervised, "apr-jail"); err != nil {
		t.Fatalf("RemoveStack with absent .env: %v", err)
	}
}
