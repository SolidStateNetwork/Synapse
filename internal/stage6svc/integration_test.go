package stage6svc

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestIntegrationZeroSecretOrURLLeaksAcrossSQLiteOutboxAndAudit(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// 1. Deploy blueprint (creates Vault secret).
	dep, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{
		ProjectID: "proj-e2e", NodeID: "node-1", BlueprintID: "health-beacon-4060",
	})
	if err != nil {
		t.Fatal(err)
	}
	bpSecret, err := h.secrets.Get(ctx, VaultPurposeProjectSecrets, "proj-e2e", blueprintVaultKey("health-beacon-4060", "node-1"))
	if err != nil {
		t.Fatal(err)
	}

	// 2. Save playbook, rotate webhook secret, trigger via HMAC webhook.
	if _, err := h.svc.SavePlaybook(ctx, "admin", PlaybookInput{
		ID: "pb-e2e", ProjectID: "proj-e2e", Name: "E2E", Enabled: true,
		Steps: []PlaybookStep{{ID: "s1", Action: "audit_note"}},
	}); err != nil {
		t.Fatal(err)
	}
	rot, err := h.svc.RotatePlaybookWebhook(ctx, "admin", "pb-e2e")
	if err != nil {
		t.Fatal(err)
	}
	ts := strconv.FormatInt(h.now.Unix(), 10)
	body := []byte(`{"ref":"main"}`)
	mac := hmac.New(sha256.New, []byte(rot.Secret))
	mac.Write([]byte(ts + "."))
	mac.Write(body)
	sig := hex.EncodeToString(mac.Sum(nil))
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-e2e", Timestamp: ts, Signature: sig, RawBody: body,
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Plan & apply signed update with external URL (must not persist in SQLite, outbox, or audit).
	externalURL := "https://artifacts.example.test/release/synapse-2.6.0.tar.gz"
	pkgPayload := []byte("pkg")
	pkgSum := sha256.Sum256(pkgPayload)
	validSHA := hex.EncodeToString(pkgSum[:])
	validSig := "untrusted comment: e2e\nRWRabcd\ntrusted comment: ok\nEFGH"
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "plan-e2e", ProjectID: "proj-e2e", TargetKind: "fleet", TargetVersion: "2.6.0",
		TargetNodes: []string{"node-1", "node-2"}, CanaryNodeID: "node-1",
		ArtifactURL: externalURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: pkgPayload,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-e2e", Stage: "canary", ApprovalID: "appr-e2e-1",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-e2e", Stage: "fleet", ApprovalID: "appr-e2e-2",
	}); err != nil {
		t.Fatal(err)
	}

	// 4. Verify zero secret/URL leaks in SQLite tables, outbox events, and audit logs.
	forbidden := []string{string(bpSecret), rot.Secret, externalURL, "artifacts.example.test"}
	tableQueries := []string{
		`SELECT coalesce(id,'')||' '||coalesce(status_reason,'')||' '||coalesce(approval_id,'') FROM blueprint_deployments`,
		`SELECT coalesce(id,'')||' '||coalesce(name,'')||' '||coalesce(steps_json,'') FROM playbooks`,
		`SELECT coalesce(id,'')||' '||coalesce(summary,'') FROM playbook_runs`,
		`SELECT coalesce(id,'')||' '||coalesce(status_reason,'')||' '||coalesce(target_nodes_json,'') FROM system_update_plans`,
		`SELECT coalesce(topic,'')||' '||coalesce(payload_json,'') FROM events`,
		`SELECT coalesce(action,'')||' '||coalesce(summary,'')||' '||coalesce(details_json,'') FROM audit_logs`,
	}
	for _, q := range tableQueries {
		rows, err := h.st.ReaderDB().QueryContext(ctx, q)
		if err != nil {
			t.Fatalf("query %s: %v", q, err)
		}
		for rows.Next() {
			var blob string
			if err := rows.Scan(&blob); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			for _, f := range forbidden {
				if strings.Contains(blob, f) {
					_ = rows.Close()
					t.Fatalf("leak detected for %q in query %s: %s", f, q, blob)
				}
			}
		}
		_ = rows.Close()
	}

	st, err := h.svc.Status(ctx, "proj-e2e", "node-1")
	if err != nil {
		t.Fatal(err)
	}
	if st.BlueprintCount != 1 || st.PlaybookCount != 1 || st.UpdatePlanCount != 1 || dep.ID == "" {
		t.Fatalf("unexpected status summary: %+v", st)
	}

	// Extra branch checks: vault write failure on webhook rotate, delete missing playbook,
	// missing vault secret on webhook trigger, and empty lexicon/cartridge symlink guard.
	h.secrets.setErr = errors.New("set err")
	if _, err := h.svc.RotatePlaybookWebhook(ctx, "admin", "pb-e2e"); !errors.Is(err, ErrVaultUnavailable) {
		t.Fatalf("expected ErrVaultUnavailable on rotate set err, got %v", err)
	}
	h.secrets.setErr = nil
	if err := h.svc.DeletePlaybook(ctx, "admin", "does-not-exist"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound deleting missing playbook, got %v", err)
	}
	if _, err := h.svc.TriggerPlaybookWebhook(ctx, WebhookTriggerInput{
		PlaybookID: "pb-no-hook", Timestamp: ts, Signature: strings.Repeat("a", 64), RawBody: body,
	}); !errors.Is(err, ErrWebhookUnauthorized) {
		t.Fatalf("expected ErrWebhookUnauthorized for missing hook secret, got %v", err)
	}
	// ListBlueprintDeployments without filters and ListPlaybooks/ListPlaybookRuns without filters.
	if bps, err := h.svc.ListBlueprintDeployments(ctx, "", "", 10); err != nil || len(bps) != 1 {
		t.Fatalf("ListBlueprintDeployments unfiltered: %d %v", len(bps), err)
	}
	if pbs, err := h.svc.ListPlaybooks(ctx, "", 10); err != nil || len(pbs) != 1 {
		t.Fatalf("ListPlaybooks unfiltered: %d %v", len(pbs), err)
	}
	if runs, err := h.svc.ListPlaybookRuns(ctx, "", 10); err != nil || len(runs) != 1 {
		t.Fatalf("ListPlaybookRuns unfiltered: %d %v", len(runs), err)
	}
	// Delete custom cartridge rejects symlinked file.
	cDir, err := ensureSafeDir(h.dataDir, "cartridges")
	if err != nil {
		t.Fatal(err)
	}
	realF := filepath.Join(t.TempDir(), "real.md")
	_ = os.WriteFile(realF, []byte("x"), 0o600)
	symF := filepath.Join(cDir, "sym-cart.md")
	if err := os.Symlink(realF, symF); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.DeleteCustomCartridge(ctx, "admin", "sym-cart"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput deleting symlink cartridge, got %v", err)
	}
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "sym-cart", Content: "x"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput overwriting symlink cartridge, got %v", err)
	}
	if _, err := h.svc.ToggleProjectCartridge(ctx, "admin", "proj-e2e", "sym-cart", true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput toggling symlink cartridge, got %v", err)
	}
}
