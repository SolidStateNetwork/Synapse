package stage6svc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBlueprintCatalogDeployAndUndeploy(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	cat := h.svc.ListBlueprintCatalog()
	if len(cat) != 7 {
		t.Fatalf("expected 7 catalog entries, got %d", len(cat))
	}
	for _, entry := range cat {
		if entry.CORSPolicy != "same-origin" {
			t.Fatalf("expected same-origin cors on %s, got %s", entry.ID, entry.CORSPolicy)
		}
	}

	// Reject wildcard CORS and reserved ports (22, 8090, 51820, 8443, 1023).
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "health-beacon-4060", CORSPolicy: "*",
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for cors=*, got %v", err)
	}
	for _, port := range []int{22, 8090, 51820, 8443, 1023, 70000} {
		if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
			ProjectID: "proj-1", NodeID: "n1", BlueprintID: "health-beacon-4060", Port: port,
		}); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for port %d, got %v", port, err)
		}
	}
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "does-not-exist",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for unknown blueprint, got %v", err)
	}

	// Pre-Vault TIER_3 gate for bp-postgres-redis and 0.0.0.0 bind.
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "bp-postgres-redis",
	}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired for tier3 blueprint, got %v", err)
	}
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "health-beacon-4060", BindAddress: "0.0.0.0",
	}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired for 0.0.0.0 bind, got %v", err)
	}

	// Verify checkpoint failure cleans up newly provisioned secret.
	h.checkpoints.err = errors.New("chk down")
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "health-beacon-4060",
	}); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
	if _, err := h.secrets.Get(ctx, VaultPurposeProjectSecrets, "proj-1", blueprintVaultKey("health-beacon-4060", "n1")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected newly created secret rolled back on checkpoint failure, got %v", err)
	}
	h.checkpoints.err = nil

	// Verify applier failure cleans up newly provisioned secret.
	h.applier.applyBPErr = errors.New("boom")
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "health-beacon-4060",
	}); err == nil {
		t.Fatal("expected applier failure")
	}
	if _, err := h.secrets.Get(ctx, VaultPurposeProjectSecrets, "proj-1", blueprintVaultKey("health-beacon-4060", "n1")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected secret cleaned up on applier error, got %v", err)
	}
	h.applier.applyBPErr = nil

	// Happy-path deploy.
	dep, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "health-beacon-4060",
	})
	if err != nil || dep.CurrentStatus != "deployed" || dep.CheckpointID == "" {
		t.Fatalf("deploy failed: %+v err=%v", dep, err)
	}
	secret, err := h.secrets.Get(ctx, VaultPurposeProjectSecrets, "proj-1", blueprintVaultKey("health-beacon-4060", "n1"))
	if err != nil || !strings.HasPrefix(string(secret), "syn_"+"bp_") {
		t.Fatalf("expected provisioned bp secret, got err=%v len=%d", err, len(secret))
	}
	// Re-deploy reuses existing Vault secret.
	dep2, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "health-beacon-4060",
	})
	if err != nil || dep2.ID != dep.ID {
		t.Fatalf("re-deploy failed: %+v err=%v", dep2, err)
	}
	listed, err := h.svc.ListBlueprintDeployments(ctx, "proj-1", "n1", 10)
	if err != nil || len(listed) != 1 {
		t.Fatalf("expected 1 deployment, got %d err=%v", len(listed), err)
	}

	// Deploy Tier-3 blueprint with approval.
	depT3, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n1", BlueprintID: "bp-postgres-redis", ApprovalID: "appr-1",
	})
	if err != nil || depT3.AutonomyTier != AutonomyTier3 {
		t.Fatalf("tier3 deploy failed: %+v err=%v", depT3, err)
	}
	// Undeploy Tier-3 requires approval.
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "proj-1", "n1", "bp-postgres-redis", ""); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired on tier3 undeploy, got %v", err)
	}
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "proj-1", "n1", "bp-postgres-redis", "appr-2"); err != nil {
		t.Fatalf("tier3 undeploy failed: %v", err)
	}

	// Undeploy when applier is nil fails closed on deployed rows.
	noAppSvc, err := New(Config{
		Store: h.st, Audit: h.aud, Outbox: h.outbox, Secrets: h.secrets, Checkpoints: h.checkpoints,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noAppSvc.UndeployBlueprint(ctx, "admin", "proj-1", "n1", "health-beacon-4060", ""); !errors.Is(err, ErrApplierUnavailable) {
		t.Fatalf("expected ErrApplierUnavailable, got %v", err)
	}
	// Deploy with nil applier stores disabled status.
	disDep, err := noAppSvc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-1", NodeID: "n2", BlueprintID: "webhook-sink-4065",
	})
	if err != nil || disDep.CurrentStatus != "disabled" {
		t.Fatalf("expected disabled status with nil applier, got %+v err=%v", disDep, err)
	}
	// Undeploy with active applier works.
	undep, err := h.svc.UndeployBlueprint(ctx, "admin", "proj-1", "n1", "health-beacon-4060", "")
	if err != nil || undep.CurrentStatus != "undeployed" {
		t.Fatalf("undeploy failed: %+v err=%v", undep, err)
	}
}

func TestPlaybookCronDAGRunAndWebhook(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Cron validation.
	for _, good := range []string{"", "0 * * * *", "*/15 9-17 1,15 * 1-5"} {
		if err := validateCronExpr(good); err != nil {
			t.Errorf("expected valid cron %q, got %v", good, err)
		}
	}
	for _, bad := range []string{"* * *", "60 * * * *", "* 25 * * *", "* * 0 * *", "* * * 13 *", "* * * * 9", "*/0 * * * *", "5-2 * * * *", "+5 * * * *"} {
		if err := validateCronExpr(bad); err == nil {
			t.Errorf("expected invalid cron %q", bad)
		}
	}

	// DAG cycle, self-edge, missing ref, unsupported action.
	if err := validatePlaybookDAG([]PlaybookStep{
		{ID: "a", Action: "audit_note", OnSuccess: "b"},
		{ID: "b", Action: "noop_gate", OnSuccess: "a"},
	}); !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected, got %v", err)
	}
	if err := validatePlaybookDAG([]PlaybookStep{
		{ID: "a", Action: "audit_note", OnSuccess: "a"},
	}); !errors.Is(err, ErrCycleDetected) {
		t.Fatalf("expected ErrCycleDetected on self-edge, got %v", err)
	}
	if err := validatePlaybookDAG([]PlaybookStep{
		{ID: "a", Action: "audit_note", OnSuccess: "missing"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on missing target, got %v", err)
	}
	if err := validatePlaybookDAG([]PlaybookStep{
		{ID: "a", Action: "exec_shell"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on disallowed action, got %v", err)
	}

	// Save & run succeeding playbook.
	pb, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{
		ID: "pb-ok", ProjectID: "proj-1", Name: "Checks", CronExpr: "*/30 * * * *", Enabled: true,
		Steps: []PlaybookStep{
			{ID: "s1", Action: "audit_note", OnSuccess: "s2"},
			{ID: "s2", Action: "verify_lexicon"},
		},
	})
	if err != nil || pb.ID != "pb-ok" {
		t.Fatalf("SavePlaybook failed: %+v err=%v", pb, err)
	}
	if got, err := h.svc.GetPlaybook(ctx, "pb-ok"); err != nil || got.Name != "Checks" {
		t.Fatalf("GetPlaybook failed: %+v err=%v", got, err)
	}
	if list, err := h.svc.ListPlaybooks(ctx, "proj-1", 10); err != nil || len(list) != 1 {
		t.Fatalf("ListPlaybooks failed: len=%d err=%v", len(list), err)
	}
	run, err := h.svc.RunPlaybook(ctx, "admin", "pb-ok", "manual")
	if err != nil || run.Status != "succeeded" || run.StepsExecuted != 2 {
		t.Fatalf("RunPlaybook failed: %+v err=%v", run, err)
	}

	// Failing playbook with OnFailure recovery step MUST stay rolled_back (sticky hadFailure, M-13).
	if _, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{
		ID: "pb-fail", ProjectID: "proj-1", Name: "Fail", Enabled: true,
		Steps: []PlaybookStep{
			{ID: "f1", Action: "fail_gate", OnFailure: "recover"},
			{ID: "recover", Action: "audit_note"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	frun, err := h.svc.RunPlaybook(ctx, "admin", "pb-fail", "manual")
	if err != nil || frun.Status != "rolled_back" || frun.StepsExecuted != 2 {
		t.Fatalf("expected sticky rolled_back after recovery step, got %+v err=%v", frun, err)
	}
	// Disabled playbook cannot run (M-02).
	if _, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{
		ID: "pb-dis", ProjectID: "proj-1", Name: "Disabled", Enabled: false,
		Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.RunPlaybook(ctx, "admin", "pb-dis", "manual"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for disabled playbook, got %v", err)
	}
	// Cross-project overwrite rejected (M-08).
	if _, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{
		ID: "pb-ok", ProjectID: "proj-other", Name: "Steal", Enabled: true,
		Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on cross-project playbook overwrite, got %v", err)
	}
	if runs, err := h.svc.ListPlaybookRuns(ctx, "pb-ok", 10); err != nil || len(runs) != 1 {
		t.Fatalf("ListPlaybookRuns failed: len=%d err=%v", len(runs), err)
	}

	// Rotate webhook secret & test HMAC + skew + dual header conflict + R16 + replay.
	rot, err := h.svc.RotatePlaybookWebhook(ctx, "admin", "pb-ok")
	if err != nil || !strings.HasPrefix(rot.Secret, "syn_"+"pwh_") {
		t.Fatalf("RotatePlaybookWebhook failed: err=%v", err)
	}
	body := []byte(`{"event":"push"}`)
	ts := strconv.FormatInt(h.now.Unix(), 10)
	sign := func(sec, tsVal string, raw []byte) string {
		mac := hmac.New(sha256.New, []byte(sec))
		mac.Write([]byte(tsVal + "."))
		mac.Write(raw)
		return hex.EncodeToString(mac.Sum(nil))
	}
	sig := sign(rot.Secret, ts, body)

	// Inline webhook_secret with VALID HMAC rejected (R16, verified after HMAC per M-03).
	secretBody := []byte(`{"webhook_secret":"x"}`)
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, Signature: sign(rot.Secret, ts, secretBody), RawBody: secretBody,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for inline webhook_secret, got %v", err)
	}
	// Inline webhook_secret with INVALID HMAC fails with ErrWebhookUnauthorized (M-03).
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, Signature: sig, RawBody: secretBody,
	}); !errors.Is(err, ErrWebhookUnauthorized) {
		t.Fatalf("expected ErrWebhookUnauthorized before JSON parsing, got %v", err)
	}
	// Skew > 300s rejected.
	staleTS := strconv.FormatInt(h.now.Add(-301*time.Second).Unix(), 10)
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: staleTS, Signature: sign(rot.Secret, staleTS, body), RawBody: body,
	}); !errors.Is(err, ErrWebhookUnauthorized) {
		t.Fatalf("expected ErrWebhookUnauthorized for stale timestamp, got %v", err)
	}
	// Conflicting dual headers (including bare "sha256=") rejected.
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, Signature: sig, HubSignature: "sha256=", RawBody: body,
	}); !errors.Is(err, ErrWebhookUnauthorized) {
		t.Fatalf("expected ErrWebhookUnauthorized for bare sha256= dual header, got %v", err)
	}
	// Wrong signature rejected.
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, Signature: strings.Repeat("f", 64), RawBody: body,
	}); !errors.Is(err, ErrWebhookUnauthorized) {
		t.Fatalf("expected ErrWebhookUnauthorized for bad signature, got %v", err)
	}
	// Valid webhook succeeds with sha256= prefix on HubSignature.
	wrun, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, HubSignature: "sha256=" + sig, RawBody: body,
	})
	if err != nil || wrun.TriggerKind != "webhook" || wrun.Status != "succeeded" {
		t.Fatalf("valid webhook failed: %+v err=%v", wrun, err)
	}
	// Replay rejected even after 301s (2*skew retention window = 600s).
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, Signature: sig, RawBody: body,
	}); !errors.Is(err, ErrWebhookReplay) {
		t.Fatalf("expected ErrWebhookReplay, got %v", err)
	}
	// Pre-exec RunPlaybook failure releases replay reservation (L-05).
	h.checkpoints.err = errors.New("chk down")
	body2 := []byte(`{"event":"retry"}`)
	sig2 := sign(rot.Secret, ts, body2)
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, Signature: sig2, RawBody: body2,
	}); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
	h.checkpoints.err = nil
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-ok", Timestamp: ts, Signature: sig2, RawBody: body2,
	}); err != nil {
		t.Fatalf("expected retry allowed after replay release, got %v", err)
	}
	// Delete playbook cascades runs and deletes webhook secret.
	if err := h.svc.DeletePlaybook(ctx, "admin", "pb-ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.secrets.Get(ctx, VaultPurposePlaybookWebhooks, VaultScopeStage6, "webhook:pb-ok"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected webhook secret deleted, got %v", err)
	}
	// Unexpired full replay cache rejects with ErrWebhookReplay without evicting (M-01).
	for i := 0; i < MaxWebhookReplayEntries; i++ {
		if err := h.svc.reserveWebhookReplay(fmt.Sprintf("k-%d", i), h.now); err != nil {
			if !errors.Is(err, ErrWebhookReplay) {
				t.Fatalf("unexpected err at %d: %v", i, err)
			}
			break
		}
	}
	if err := h.svc.reserveWebhookReplay("overflow-key", h.now); !errors.Is(err, ErrWebhookReplay) {
		t.Fatalf("expected ErrWebhookReplay on full unexpired cache, got %v", err)
	}
	// After 2*WebhookMaxSkewSeconds, old entries expire cleanly.
	later := h.now.Add(time.Duration(2*WebhookMaxSkewSeconds+1) * time.Second)
	if err := h.svc.reserveWebhookReplay("after-expiry", later); err != nil {
		t.Fatalf("expected entry accepted after expiry, got %v", err)
	}
}
