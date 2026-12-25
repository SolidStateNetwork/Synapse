package stage6svc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestEdgeCasesScrubServiceAndHelpers(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// scrubDetailValue handles []string, []any, map[string]any, and non-string values.
	sec := "detailSecretVal99"
	res := scrubDetailValue(map[string]any{
		"s":  sec,
		"sl": []string{sec, "clean"},
		"an": []any{sec, 42},
		"mp": map[string]any{"k": sec},
		"n":  123,
	}, []string{sec}).(map[string]any)
	if strings.Contains(res["s"].(string), sec) || strings.Contains(res["sl"].([]string)[0], sec) ||
		strings.Contains(res["an"].([]any)[0].(string), sec) || strings.Contains(res["mp"].(map[string]any)["k"].(string), sec) {
		t.Fatalf("scrubDetailValue leaked secret: %#v", res)
	}
	if res["n"].(int) != 123 {
		t.Fatalf("expected int preserved, got %#v", res["n"])
	}

	// collectKnownSecrets with list error returns cleanly.
	h.secrets.listErr = errors.New("vault list err")
	if vals, cleanup := h.svc.collectKnownSecrets(ctx, "p1"); len(vals) != 0 {
		cleanup()
		t.Fatalf("expected empty secrets on list err, got %v", vals)
	} else {
		cleanup()
	}
	h.secrets.listErr = nil

	// isPrivateOrReservedExternalIP rejects malformed IP slices.
	if !isPrivateOrReservedExternalIP([]byte{1, 2}) {
		t.Fatal("expected malformed IP rejected")
	}

	// verifyTier3Approval propagates ApprovalVerifier errors.
	h.approvals.err = errors.New("denied")
	if err := h.svc.verifyTier3Approval(ctx, "p1", "act", "t1", "sha", "appr-x"); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired, got %v", err)
	}
	h.approvals.err = nil

	// Helpers: validateActor, validateSlugID, validateCartridgeID, truncateRunes, derivedID, atomicWriteFile.
	if got := validateActor("  "); got != "system" {
		t.Fatalf("expected system actor, got %q", got)
	}
	if got := validateActor("bad\x00actor"); got != "system" {
		t.Fatalf("expected system on control char, got %q", got)
	}
	if _, err := validateSlugID("bad\x00id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if _, err := validateCartridgeID("BAD/ID"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if _, err := validateCartridgeID("bad\x00id"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if got := truncateRunes("abc", 0); got != "" {
		t.Fatalf("expected empty truncate, got %q", got)
	}
	longID := derivedID("pref", strings.Repeat("a", 80), "end")
	if len(longID) > 64 {
		t.Fatalf("derivedID exceeded 64 chars: %d", len(longID))
	}
	if err := atomicWriteFile(filepath.Join(t.TempDir(), "missing", "f.txt"), []byte("x"), 0o600); err == nil {
		t.Fatal("expected error writing into missing dir")
	}
	// Empty dataDir syncStateJSON is a no-op.
	noDirSvc, _ := New(Config{Store: h.st, Audit: h.aud, Outbox: h.outbox})
	if err := noDirSvc.syncStateJSON(ctx); err != nil {
		t.Fatalf("expected nil syncStateJSON with empty dataDir, got %v", err)
	}
	// Base dir symlink / regular file rejected.
	fileAsDir := filepath.Join(t.TempDir(), "notadir")
	_ = os.WriteFile(fileAsDir, []byte("x"), 0o600)
	if _, err := ensureSafeDir(fileAsDir); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for file-as-dir, got %v", err)
	}
}

func TestEdgeCasesBlueprintsPlaybooksWebhooks(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Blueprint invalid inputs, vault unavailable, vault set err, node tier3 escalation, undeploy errors.
	badInputs := []BlueprintDeployInput{
		{ProjectID: "../bad", NodeID: "n1", BlueprintID: "health-beacon-4060"},
		{ProjectID: "p1", NodeID: "../bad", BlueprintID: "health-beacon-4060"},
		{ProjectID: "p1", NodeID: "n1", BlueprintID: "../bad"},
		{ProjectID: "p1", NodeID: "n1", BlueprintID: "health-beacon-4060", BindAddress: "192.0.2.10"},
	}
	for _, bi := range badInputs {
		if _, err := h.svc.DeployBlueprint(ctx, "admin", bi); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("expected ErrInvalidInput for %+v, got %v", bi, err)
		}
	}
	if _, err := h.svc.ListBlueprintDeployments(ctx, "../bad", "", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if _, err := h.svc.ListBlueprintDeployments(ctx, "p1", "../bad", 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	noDepsSvc, _ := New(Config{Store: h.st, Audit: h.aud, Outbox: h.outbox, Now: func() time.Time { return h.now }})
	if _, err := noDepsSvc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "p1", NodeID: "n1", BlueprintID: "health-beacon-4060",
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable, got %v", err)
	}
	h.secrets.setErr = errors.New("write failed")
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "p1", NodeID: "n1", BlueprintID: "health-beacon-4060",
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on Set error, got %v", err)
	}
	h.secrets.setErr = nil
	if _, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{
		ProjectID: "p-t3", NodeID: "n-t3", AutonomyTier: AutonomyTier3,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "p-t3", NodeID: "n-t3", BlueprintID: "health-beacon-4060",
	}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired on tier3 node, got %v", err)
	}
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "../bad", "n1", "bp", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "p1", "../bad", "bp", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "p1", "n1", "../bad", ""); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "p1", "n1", "missing-bp", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	// Undeploy applier error.
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "p-ue", NodeID: "n1", BlueprintID: "health-beacon-4060",
	}); err != nil {
		t.Fatal(err)
	}
	h.applier.undeployBPErr = errors.New("undeploy fail")
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "p-ue", "n1", "health-beacon-4060", ""); err == nil {
		t.Fatal("expected undeploy error")
	}
	h.applier.undeployBPErr = nil

	// Playbooks validation and errors.
	if err := validateCronExpr("bad\x00cron"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if err := validateCronField("", 0, 59); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if err := validateCronField("1,,2", 0, 59); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput, got %v", err)
	}
	if err := validatePlaybookDAG(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for empty DAG, got %v", err)
	}
	if err := validatePlaybookDAG([]PlaybookStep{{ID: "../bad", Action: "audit_note"}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad step id, got %v", err)
	}
	if err := validatePlaybookDAG([]PlaybookStep{
		{ID: "s1", Action: "audit_note"},
		{ID: "s1", Action: "audit_note"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for dup step id, got %v", err)
	}
	if err := validatePlaybookDAG([]PlaybookStep{{ID: "s1", Action: "audit_note", Note: "bad\x00"}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for control note, got %v", err)
	}
	for _, fn := range []func() error{
		func() error { _, err := h.svc.ListPlaybooks(ctx, "../bad", 10); return err },
		func() error { _, err := h.svc.GetPlaybook(ctx, "../bad"); return err },
		func() error { _, err := h.svc.GetPlaybook(ctx, "missing"); return err },
		func() error { return h.svc.DeletePlaybook(ctx, "admin", "../bad") },
		func() error { _, err := h.svc.ListPlaybookRuns(ctx, "../bad", 10); return err },
		func() error {
			_, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{ID: "../bad", ProjectID: "p1", Name: "x", Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}}})
			return err
		},
		func() error {
			_, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{ID: "pb1", ProjectID: "../bad", Name: "x", Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}}})
			return err
		},
		func() error {
			_, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{ID: "pb1", ProjectID: "p1", Name: "", Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}}})
			return err
		},
		func() error {
			_, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{ID: "pb1", ProjectID: "p1", Name: "x", CronExpr: "99 * * * *", Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}}})
			return err
		},
		func() error {
			_, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{ID: "pb1", ProjectID: "p1", Name: "x", Steps: nil})
			return err
		},
		func() error { _, err := h.svc.RunPlaybook(ctx, "admin", "../bad", "manual"); return err },
		func() error { _, err := h.svc.RunPlaybook(ctx, "admin", "pb1", "bogus"); return err },
		func() error { _, err := h.svc.RunPlaybook(ctx, "admin", "missing", "manual"); return err },
		func() error { _, err := h.svc.RotatePlaybookWebhook(ctx, "admin", "../bad"); return err },
		func() error { _, err := h.svc.RotatePlaybookWebhook(ctx, "admin", "missing"); return err },
		func() error {
			_, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{PlaybookID: "../bad"})
			return err
		},
		func() error {
			_, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{PlaybookID: "pb-w", Timestamp: "abc"})
			return err
		},
		func() error {
			_, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{PlaybookID: "pb-w", Timestamp: strconv.FormatInt(h.now.Unix(), 10), Signature: "short"})
			return err
		},
	} {
		if err := fn(); err == nil {
			t.Error("expected error from invalid playbook/webhook call")
		}
	}
	// Checkpoint unavailable on RunPlaybook and Vault unavailable on Rotate/Trigger.
	if _, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{
		ID: "pb-chk", ProjectID: "p1", Name: "Chk", Enabled: true, Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := noDepsSvc.RunPlaybook(ctx, "admin", "pb-chk", "manual"); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
	if _, err := noDepsSvc.RotatePlaybookWebhook(ctx, "admin", "pb-chk"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable, got %v", err)
	}
	if _, err := noDepsSvc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-chk", Timestamp: strconv.FormatInt(h.now.Unix(), 10), Signature: strings.Repeat("a", 64), RawBody: []byte(`{"items":[{"webhook_secret":"x"}]}`),
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable before JSON parsing when vault nil, got %v", err)
	}
	// M-05: non-ErrNotFound Vault Get error fails closed instead of overwriting key.
	h.secrets.getErr = errors.New("decrypt failed")
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "p-vfail", NodeID: "n1", BlueprintID: "health-beacon-4060",
	}); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on Vault Get error, got %v", err)
	}
	h.secrets.getErr = nil
	// M-06: UndeployBlueprint logs warning instead of failing when secret delete errors.
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "p-dfail", NodeID: "n1", BlueprintID: "health-beacon-4060",
	}); err != nil {
		t.Fatal(err)
	}
	h.secrets.delErr = errors.New("delete failed")
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "p-dfail", "n1", "health-beacon-4060", ""); err != nil {
		t.Fatalf("expected undeploy success with cleanup audit warning, got %v", err)
	}
	h.secrets.delErr = nil
	if !containsForbiddenJSONKey(map[string]any{"items": []any{map[string]any{"webhook_secret": "x"}}}, "webhook_secret") {
		t.Fatal("expected nested webhook_secret detected")
	}
	bigPath := filepath.Join(t.TempDir(), "big.md")
	_ = os.WriteFile(bigPath, []byte(strings.Repeat("z", 20)), 0o600)
	if _, err := readFileCapped(bigPath, 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for oversized file read, got %v", err)
	}
}
