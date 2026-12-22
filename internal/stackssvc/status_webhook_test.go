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
)

func TestRefreshStackStatusDockerAbsentAndTransitionOnlyDegraded(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	_, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID:           "stat-stack",
		ProjectID:    "proj-1",
		NodeID:       "node-1",
		Name:         "Status Stack",
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetStackSecret(ctx, "admin", "stat-stack", "DB_PASSWORD", []byte("status-secret-123456")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "stat-stack", Actor: "admin", Compose: safeComposeV1,
	}); err != nil {
		t.Fatal(err)
	}

	// Docker absent -> disabled / docker_engine_unavailable, zero stacks.degraded events
	h.runtime.dockerAvailable = false
	eval, err := h.svc.RefreshStackStatus(ctx, "stat-stack")
	if err != nil {
		t.Fatalf("RefreshStackStatus docker absent: %v", err)
	}
	if eval.Status != "disabled" || eval.Reason != "docker_engine_unavailable" || eval.Degraded {
		t.Fatalf("unexpected docker-absent evaluation: %+v", eval)
	}
	def, _ := h.svc.GetStack(ctx, "stat-stack")
	if def.CurrentStatus != "disabled" || def.StatusReason != "docker_engine_unavailable" {
		t.Fatalf("expected persisted disabled status, got %+v", def)
	}

	// Docker available + healthy container -> deployed
	h.runtime.dockerAvailable = true
	h.runtime.containers["stat-stack"] = []stackssvc.ContainerStatus{
		{Service: "web", Image: "nginx:1.27.3", State: "running", Health: "healthy"},
	}
	h.advance(10 * time.Second)
	eval, err = h.svc.RefreshStackStatus(ctx, "stat-stack")
	if err != nil || eval.Status != "deployed" {
		t.Fatalf("RefreshStackStatus healthy = %+v err=%v", eval, err)
	}

	// Transition deployed -> degraded emits 1 stacks.degraded event
	h.runtime.containers["stat-stack"] = []stackssvc.ContainerStatus{
		{Service: "web", Image: "nginx:1.27.3", State: "running", Health: "unhealthy"},
	}
	h.advance(10 * time.Second)
	eval, err = h.svc.RefreshStackStatus(ctx, "stat-stack")
	if err != nil || eval.Status != "degraded" || !eval.Degraded {
		t.Fatalf("RefreshStackStatus degraded = %+v err=%v", eval, err)
	}

	// Repeated poll while already degraded must NOT emit duplicate stacks.degraded
	h.advance(10 * time.Second)
	if _, err := h.svc.RefreshStackStatus(ctx, "stat-stack"); err != nil {
		t.Fatal(err)
	}

	// Recovery -> deployed, then second degradation -> emits second stacks.degraded
	h.runtime.containers["stat-stack"] = []stackssvc.ContainerStatus{
		{Service: "web", Image: "nginx:1.27.3", State: "running", Health: "healthy"},
	}
	h.advance(10 * time.Second)
	if _, err := h.svc.RefreshStackStatus(ctx, "stat-stack"); err != nil {
		t.Fatal(err)
	}
	h.runtime.containers["stat-stack"] = []stackssvc.ContainerStatus{
		{Service: "web", Image: "nginx:1.27.3", State: "exited", ExitCode: 1},
	}
	h.advance(10 * time.Second)
	if _, err := h.svc.RefreshStackStatus(ctx, "stat-stack"); err != nil {
		t.Fatal(err)
	}

	rows, err := h.store.ReaderDB().QueryContext(ctx, `SELECT topic FROM events WHERE topic=?`, stackssvc.TopicStackDegraded)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	degradedCount := 0
	for rows.Next() {
		var topic string
		if err := rows.Scan(&topic); err != nil {
			t.Fatal(err)
		}
		degradedCount++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if degradedCount != 2 {
		t.Fatalf("expected exactly 2 transition-only stacks.degraded events, got %d", degradedCount)
	}
}

func TestWebhookRotateDisableAndConstantTimeTrigger(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	_, err := h.svc.CreateStack(ctx, "admin", stackssvc.CreateStackInput{
		ID:           "wh-stack",
		ProjectID:    "proj-1",
		NodeID:       "node-1",
		Name:         "Webhook Stack",
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SetStackSecret(ctx, "admin", "wh-stack", "DB_PASSWORD", []byte("wh-secret-12345678")); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "wh-stack", Actor: "admin", Compose: safeComposeV1,
	}); err != nil {
		t.Fatal(err)
	}

	tok1, err := h.svc.RotateWebhookToken(ctx, "wh-stack")
	if err != nil {
		t.Fatalf("RotateWebhookToken: %v", err)
	}
	if !strings.HasPrefix(tok1, stackssvc.WebhookTokenPrefix) || len(tok1) != len(stackssvc.WebhookTokenPrefix)+48 {
		t.Fatalf("unexpected webhook token format: len=%d", len(tok1))
	}
	h.assertZeroLeakInDB(t, tok1)

	// Invalid/empty tokens rejected
	for _, bad := range []string{"", "wrong", stackssvc.WebhookTokenPrefix + strings.Repeat("0", 48)} {
		if _, err := h.svc.TriggerWebhookRedeploy(ctx, bad); !errors.Is(err, stackssvc.ErrWebhookUnauthorized) {
			t.Fatalf("TriggerWebhookRedeploy(bad) = %v, want ErrWebhookUnauthorized", err)
		}
	}

	// Valid token triggers webhook_redeploy
	res, err := h.svc.TriggerWebhookRedeploy(ctx, tok1)
	if err != nil {
		t.Fatalf("TriggerWebhookRedeploy valid: %v", err)
	}
	if res.Deployment.Action != "webhook_redeploy" || res.Deployment.Status != "succeeded" {
		t.Fatalf("unexpected webhook redeploy result: %+v", res)
	}

	// Rotate invalidates old token
	tok2, err := h.svc.RotateWebhookToken(ctx, "wh-stack")
	if err != nil || tok2 == tok1 {
		t.Fatalf("second RotateWebhookToken failed: err=%v", err)
	}
	if _, err := h.svc.TriggerWebhookRedeploy(ctx, tok1); !errors.Is(err, stackssvc.ErrWebhookUnauthorized) {
		t.Fatalf("old rotated token = %v, want ErrWebhookUnauthorized", err)
	}
	if _, err := h.svc.TriggerWebhookRedeploy(ctx, tok2); err != nil {
		t.Fatalf("new rotated token failed: %v", err)
	}

	// DisableWebhook revokes tok2
	if err := h.svc.DisableWebhook(ctx, "wh-stack"); err != nil {
		t.Fatalf("DisableWebhook: %v", err)
	}
	if _, err := h.svc.TriggerWebhookRedeploy(ctx, tok2); !errors.Is(err, stackssvc.ErrWebhookUnauthorized) {
		t.Fatalf("disabled webhook trigger = %v, want ErrWebhookUnauthorized", err)
	}
	h.assertZeroLeakInDB(t, tok1, tok2)
}

func TestDockerAvailableHelper(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	noRtSvc, err := stackssvc.New(stackssvc.Config{
		Store: h.store, Audit: h.audit, Outbox: h.outbox, DataDir: h.dataDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	if noRtSvc.DockerAvailable(ctx, "node-1") {
		t.Fatal("expected false when runtime is nil")
	}
	for _, bad := range []string{"", "BAD", "node\n", "../escape"} {
		if h.svc.DockerAvailable(ctx, bad) {
			t.Fatalf("expected false for invalid nodeID %q", bad)
		}
	}
	h.runtime.dockerAvailable = false
	if h.svc.DockerAvailable(ctx, "node-1") {
		t.Fatal("expected false when runtime reports unavailable")
	}
	h.runtime.dockerAvailable = true
	if !h.svc.DockerAvailable(ctx, "node-1") {
		t.Fatal("expected true when runtime reports available")
	}
}

func TestDeleteStackActiveGuardAndCleanup(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	_, err := h.svc.CreateStack(ctx, "user:admin", stackssvc.CreateStackInput{
		ID:           "del-guard",
		ProjectID:    "proj-1",
		NodeID:       "node-1",
		Name:         "Delete Guard Stack",
		NonSecretEnv: map[string]string{"APP_ENV": "prod"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const secVal = "del-guard-secret-value-2026"
	if err := h.svc.SetStackSecret(ctx, "user:admin", "del-guard", "DB_PASSWORD", []byte(secVal)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DeployStack(ctx, stackssvc.DeployStackInput{
		StackID: "del-guard", Actor: "user:admin", Compose: safeComposeV1,
	}); err != nil {
		t.Fatal(err)
	}

	envPath := filepath.Join(h.dataDir, "stacks", "del-guard", ".env")
	if _, err := os.Lstat(envPath); err != nil {
		t.Fatalf("expected staged .env at %s: %v", envPath, err)
	}

	for _, status := range []string{"deployed", "starting", "degraded"} {
		if err := h.store.UpdateStackStatus(ctx, "del-guard", status, "active", "2026-12-21T12:00:00Z"); err != nil {
			t.Fatal(err)
		}
		if err := h.svc.DeleteStack(ctx, "user:admin", "del-guard"); !errors.Is(err, stackssvc.ErrConflict) {
			t.Fatalf("DeleteStack(status=%s) = %v, want ErrConflict", status, err)
		}
		if _, gerr := h.svc.GetStack(ctx, "del-guard"); gerr != nil {
			t.Fatalf("active stack %s must stay in SQLite: %v", status, gerr)
		}
	}

	// Transition to inactive ("stopped") with a staged .env and Vault secret still present.
	if err := h.store.UpdateStackStatus(ctx, "del-guard", "stopped", "stopped", "2026-12-21T12:01:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.DeleteStack(ctx, "user:admin", "del-guard"); err != nil {
		t.Fatalf("DeleteStack(stopped) failed: %v", err)
	}
	if _, err := h.svc.GetStack(ctx, "del-guard"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
	if _, err := os.Lstat(envPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected staged .env unlinked, err=%v", err)
	}
	keys, err := h.vault.ListKeys(ctx, "stacks:del-guard")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 0 {
		t.Fatalf("expected Vault keys cleaned up after delete, got %v", keys)
	}
}

func TestWebhookActorAttribution(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	_, err := h.svc.CreateStack(ctx, "user:admin", stackssvc.CreateStackInput{
		ID: "actor-wh", ProjectID: "proj-1", NodeID: "node-1", Name: "Actor Webhook",
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "bad\n"} {
		if _, err := h.svc.RotateWebhookTokenBy(ctx, bad, "actor-wh"); !errors.Is(err, stackssvc.ErrInvalidInput) {
			t.Fatalf("RotateWebhookTokenBy(%q) = %v, want ErrInvalidInput", bad, err)
		}
		if err := h.svc.DisableWebhookBy(ctx, bad, "actor-wh"); !errors.Is(err, stackssvc.ErrInvalidInput) {
			t.Fatalf("DisableWebhookBy(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}
	if _, err := h.svc.RotateWebhookTokenBy(ctx, "user:admin", "missing"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("RotateWebhookTokenBy(missing) = %v, want ErrNotFound", err)
	}
	if err := h.svc.DisableWebhookBy(ctx, "user:admin", "missing"); !errors.Is(err, stackssvc.ErrNotFound) {
		t.Fatalf("DisableWebhookBy(missing) = %v, want ErrNotFound", err)
	}

	tok, err := h.svc.RotateWebhookTokenBy(ctx, "user:admin", "actor-wh")
	if err != nil || !strings.HasPrefix(tok, stackssvc.WebhookTokenPrefix) {
		t.Fatalf("RotateWebhookTokenBy failed: err=%v", err)
	}
	if err := h.svc.DisableWebhookBy(ctx, "user:admin", "actor-wh"); err != nil {
		t.Fatalf("DisableWebhookBy failed: %v", err)
	}

	entries, err := h.audit.List(ctx, 20)
	if err != nil {
		t.Fatal(err)
	}
	sawRotate, sawDisable := false, false
	for _, e := range entries {
		if e.Action == "stacks.webhook.rotated" && e.Target == "actor-wh" && e.Actor == "user:admin" {
			sawRotate = true
		}
		if e.Action == "stacks.webhook.disabled" && e.Target == "actor-wh" && e.Actor == "user:admin" {
			sawDisable = true
		}
	}
	if !sawRotate || !sawDisable {
		t.Fatalf("expected user:admin audit entries for rotate (%t) and disable (%t), got %+v", sawRotate, sawDisable, entries)
	}
	h.assertZeroLeakInDB(t, tok)
}
