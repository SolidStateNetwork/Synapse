package stackssvc_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
)

func jsonMarshal(v any) ([]byte, error) {
	return json.Marshal(v)
}

func jsonDecode(r interface{ Read([]byte) (int, error) }, out any) error {
	return json.NewDecoder(r).Decode(out)
}

const safeComposeV1 = `services:
  web:
    image: nginx:1.27.3
    restart: unless-stopped
    environment:
      APP_ENV: "${APP_ENV}"
      DB_PASSWORD: "${DB_PASSWORD}"
`

const safeComposeV2 = `services:
  web:
    image: nginx:1.27.4
    restart: unless-stopped
    environment:
      APP_ENV: "${APP_ENV}"
      DB_PASSWORD: "${DB_PASSWORD}"
`

const hostPortCompose = `services:
  web:
    image: nginx:1.27.3
    restart: unless-stopped
    ports:
      - "8080:80"
    environment:
      APP_ENV: "${APP_ENV}"
      DB_PASSWORD: "${DB_PASSWORD}"
`

func TestDeployGuardOrderInfo01AndLifecycle(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	_, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID:           "app-stack",
		ProjectID:    "proj-1",
		NodeID:       "node-1",
		Name:         "App Stack",
		NonSecretEnv: map[string]string{"APP_ENV": "production"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Control chars rejected before trim
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack\n", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrInvalidInput) {
		t.Fatalf("control char stack_id = %v, want ErrInvalidInput", err)
	}

	// 2. Module unavailable (Z5)
	h.caller.status.Store("stopped")
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrModuleUnavailable) {
		t.Fatalf("module stopped = %v, want ErrModuleUnavailable", err)
	}
	h.caller.status.Store("healthy")

	// 3. Invalid compose with inline secret must NOT echo secret
	const leakedToken = "ghp_" + "secretInlineValueShouldNeverEcho99"
	_, err = h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack",
		Actor:   "admin",
		Compose: "services:\n  web:\n    image: nginx:1.27.3\n    environment:\n      API_TOKEN: \"" + leakedToken + "\"\n",
	})
	if !errors.Is(err, stackssvc.ErrValidationFailed) {
		t.Fatalf("inline secret compose = %v, want ErrValidationFailed", err)
	}
	if strings.Contains(err.Error(), leakedToken) {
		t.Fatalf("inline secret echoed in error: %v", err)
	}

	// 4. Missing referenced env var fails closed with ErrMissingEnvVar
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrMissingEnvVar) {
		t.Fatalf("missing DB_PASSWORD = %v, want ErrMissingEnvVar", err)
	}

	// Seed Vault secret (INFO-01: must never hit SQLite)
	const dbSecret = "SuperVaultSecret-Info01-Check!"
	if err := h.svc.SetStackSecret(ctx, "admin", "app-stack", "DB_PASSWORD", []byte(dbSecret)); err != nil {
		t.Fatal(err)
	}

	// 5. Caller TIER_3_SUPERVISED without ApprovalID -> ErrApprovalRequired
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID:      "app-stack",
		Actor:        "admin",
		AutonomyTier: stackssvc.AutonomyTier3Supervised,
		Compose:      safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrApprovalRequired) {
		t.Fatalf("TIER_3 without approval = %v, want ErrApprovalRequired", err)
	}

	// Host port plan escalates to TIER_3_SUPERVISED even for TIER_1_UNLEASHED caller
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID:      "app-stack",
		Actor:        "admin",
		AutonomyTier: stackssvc.AutonomyTier1Unleashed,
		Compose:      hostPortCompose,
	}); !errors.Is(err, stackssvc.ErrApprovalRequired) {
		t.Fatalf("host ports TIER_1 without approval = %v, want ErrApprovalRequired", err)
	}

	// 6. Docker unavailable -> status "disabled" / "docker_engine_unavailable" (ADR-010, N7)
	h.runtime.dockerAvailable = false
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrDockerUnavailable) {
		t.Fatalf("docker unavailable = %v, want ErrDockerUnavailable", err)
	}
	def, _ := h.svc.GetStack(ctx, "app-stack")
	if def.CurrentStatus != "disabled" || def.StatusReason != "docker_engine_unavailable" {
		t.Fatalf("unexpected disabled status: %+v", def)
	}
	h.runtime.dockerAvailable = true

	// 7. Checkpoint failure fails closed BEFORE .env write or runtime apply
	h.checkpoint.failErr = errors.New("disk full")
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrCheckpointFailed) {
		t.Fatalf("checkpoint failure = %v, want ErrCheckpointFailed", err)
	}
	envPath := filepath.Join(h.dataDir, "stacks", "app-stack", ".env")
	if _, statErr := os.Stat(envPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected no .env file after checkpoint failure, statErr=%v", statErr)
	}
	h.checkpoint.failErr = nil

	// 8. Successful deploy (even TIER_1_UNLEASHED still creates Pre-Flight Checkpoint!)
	cpBefore := h.checkpoint.callCount.Load()
	res, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID:      "app-stack",
		Actor:        "admin",
		AutonomyTier: stackssvc.AutonomyTier1Unleashed,
		Compose:      safeComposeV1,
	})
	if err != nil {
		t.Fatalf("DeployStack v1: %v", err)
	}
	if h.checkpoint.callCount.Load() <= cpBefore {
		t.Fatal("TIER_1_UNLEASHED bypassed Pre-Flight Checkpoint")
	}
	if res.Definition.CurrentStatus != "deployed" || res.Revision == nil || res.Revision.RevisionNumber != 1 {
		t.Fatalf("unexpected deploy result: %+v", res)
	}
	if !strings.Contains(res.Revision.EnvScrubbedPreview, stackssvc.RedactedPlaceholder) {
		t.Fatalf("expected redacted preview, got %q", res.Revision.EnvScrubbedPreview)
	}
	// Verify .env permissions (0600) and parent dir (0700)
	dirInfo, err := os.Lstat(filepath.Dir(envPath))
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("stack dir perms = %v err=%v, want 0700", dirInfo, err)
	}
	envInfo, err := os.Lstat(envPath)
	if err != nil || envInfo.Mode().Perm() != 0o600 {
		t.Fatalf(".env perms = %v err=%v, want 0600", envInfo, err)
	}
	envBytes, err := os.ReadFile(envPath)
	if err != nil || !strings.Contains(string(envBytes), `DB_PASSWORD="`+dbSecret+`"`) {
		t.Fatalf(".env missing rendered DB_PASSWORD: err=%v", err)
	}
	// INFO-01: Zero secret or rendered_env in SQLite tables
	h.assertZeroLeakInDB(t, dbSecret, leakedToken, `DB_PASSWORD="`+dbSecret+`"`)

	// Runtime error records fixed error_class with zero secret/stdout echo
	const rtErrSecret = "raw-runtime-secret-stdout-777"
	h.runtime.applyErr = errors.New("docker failed: " + rtErrSecret)
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack", Actor: "admin", Compose: safeComposeV2,
	}); err == nil || strings.Contains(err.Error(), rtErrSecret) {
		t.Fatalf("runtime error leaked raw stdout: %v", err)
	}
	h.assertZeroLeakInDB(t, dbSecret, rtErrSecret)
	h.runtime.applyErr = nil

	// Deploy v2 then rollback to v1
	resV2, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack", Actor: "admin", Compose: safeComposeV2,
	})
	if err != nil || resV2.Revision.RevisionNumber != 2 {
		t.Fatalf("DeployStack v2: %+v err=%v", resV2, err)
	}

	// Host ports deploy with ApprovalID succeeds, then .env-only secret rotation escalates to TIER_3
	resHP, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "app-stack", Actor: "admin", ApprovalID: "apr-001", Compose: hostPortCompose,
	})
	if err != nil || resHP.Revision.RequiredAutonomyTier != stackssvc.AutonomyTier3Supervised {
		t.Fatalf("host ports deploy with approval: %+v err=%v", resHP, err)
	}
	const rotatedSecret = "RotatedVaultSecret-Info01-2026!"
	if err := h.svc.SetStackSecret(ctx, "admin", "app-stack", "DB_PASSWORD", []byte(rotatedSecret)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RedeployStack(ctx, "app-stack", "admin", "", ""); !errors.Is(err, stackssvc.ErrApprovalRequired) {
		t.Fatalf("redeploy host-port stack with rotated secret without approval = %v, want ErrApprovalRequired", err)
	}
	if _, err := h.svc.RedeployStack(ctx, "app-stack", "admin", "", "apr-002"); err != nil {
		t.Fatalf("RedeployStack with approval: %v", err)
	}

	// Rollback to rev 1
	rolled, err := h.svc.RollbackStack(ctx, "app-stack", res.Revision.ID, "admin", "", "apr-003")
	if err != nil || rolled.Definition.ActiveRevisionID != res.Revision.ID {
		t.Fatalf("RollbackStack: %+v err=%v", rolled, err)
	}

	// RemoveStack requires TIER_3 approval and unlinks .env
	if _, err := h.svc.RemoveStack(ctx, "app-stack", "admin", stackssvc.AutonomyTier2WorkspaceJail, ""); !errors.Is(err, stackssvc.ErrApprovalRequired) {
		t.Fatalf("RemoveStack without approval = %v, want ErrApprovalRequired", err)
	}
	removed, err := h.svc.RemoveStack(ctx, "app-stack", "admin", stackssvc.AutonomyTier3Supervised, "apr-004")
	if err != nil || removed.Definition.CurrentStatus != "removed" || removed.Definition.ActiveRevisionID != "" {
		t.Fatalf("RemoveStack: %+v err=%v", removed, err)
	}
	if _, statErr := os.Stat(envPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected .env unlinked on RemoveStack, statErr=%v", statErr)
	}
	h.assertZeroLeakInDB(t, dbSecret, rotatedSecret, leakedToken, rtErrSecret)

	// Verify outbox topics emitted
	rows, err := h.store.ReaderDB().QueryContext(ctx, `SELECT topic FROM events ORDER BY id ASC`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	topics := map[string]int{}
	for rows.Next() {
		var topic string
		if err := rows.Scan(&topic); err != nil {
			t.Fatal(err)
		}
		topics[topic]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		stackssvc.TopicStackDeployed,
		stackssvc.TopicStackRedeployed,
		stackssvc.TopicStackRemoved,
	} {
		if topics[want] == 0 {
			t.Fatalf("expected outbox event %q, got topics=%+v", want, topics)
		}
	}
}

func TestEnvStagingRejectsSymlink(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	_, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID:           "sym-stack",
		ProjectID:    "proj-1",
		NodeID:       "node-1",
		Name:         "Sym",
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetStackSecret(ctx, "admin", "sym-stack", "DB_PASSWORD", []byte("secret-val-123456")); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(t.TempDir(), "escape.env")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	stackDir := filepath.Join(h.dataDir, "stacks", "sym-stack")
	if err := os.MkdirAll(stackDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(stackDir, ".env")); err != nil {
		t.Fatal(err)
	}

	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "sym-stack", Actor: "admin", Compose: safeComposeV1,
	}); !errors.Is(err, stackssvc.ErrPathViolation) {
		t.Fatalf("symlink .env deploy = %v, want ErrPathViolation", err)
	}
}
