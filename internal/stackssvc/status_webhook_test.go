package stackssvc_test

import (
	"context"
	"errors"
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
