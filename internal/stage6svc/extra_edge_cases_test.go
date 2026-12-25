package stage6svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

func TestEdgeCasesProjectsLexiconCartridgesAndUpdates(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	noDirSvc, _ := New(Config{Store: h.st, Audit: h.aud, Outbox: h.outbox})

	// Projects & node assignments error branches.
	for _, fn := range []func() error{
		func() error { _, err := h.svc.ListProjectNodes(ctx, "../bad", 10); return err },
		func() error {
			_, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{ProjectID: "../bad", NodeID: "n1"})
			return err
		},
		func() error {
			_, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{ProjectID: "p1", NodeID: "../bad"})
			return err
		},
		func() error {
			_, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{ProjectID: "p1", NodeID: "n1", AutonomyTier: "BAD"})
			return err
		},
		func() error { return h.svc.UnassignProjectNode(ctx, "admin", "../bad", "n1") },
		func() error { return h.svc.UnassignProjectNode(ctx, "admin", "p1", "../bad") },
		func() error { _, err := h.svc.GetProjectVisibility(ctx, "../bad"); return err },
		func() error { _, err := h.svc.SetProjectVisibility(ctx, "admin", "../bad", "public"); return err },
		func() error { _, err := h.svc.SetProjectVisibility(ctx, "admin", "p1", "secret"); return err },
		func() error { _, err := h.svc.GetLexiconDocs(ctx, "../bad"); return err },
		func() error { _, err := h.svc.GetLexiconDoc(ctx, "../bad", "Memory.md"); return err },
		func() error { _, err := h.svc.GetLexiconDoc(ctx, "p1", "Bad.md"); return err },
		func() error {
			_, err := noDirSvc.UpdateLexiconDoc(ctx, "admin", "p1", "Memory.md", LexiconUpdateInput{Mode: "overwrite", Content: "x"})
			return err
		},
		func() error {
			_, err := h.svc.UpdateLexiconDoc(ctx, "admin", "../bad", "Memory.md", LexiconUpdateInput{Mode: "overwrite", Content: "x"})
			return err
		},
		func() error {
			_, err := h.svc.UpdateLexiconDoc(ctx, "admin", "p1", "Memory.md", LexiconUpdateInput{Mode: "replace_section", StartMarker: "", EndMarker: "E", Content: "x"})
			return err
		},
		func() error {
			_, err := h.svc.UpdateLexiconDoc(ctx, "admin", "p1", "Memory.md", LexiconUpdateInput{Mode: "bogus", Content: "x"})
			return err
		},
		func() error { _, err := h.svc.ListCartridges(ctx, "../bad"); return err },
		func() error {
			_, err := h.svc.ToggleProjectCartridge(ctx, "admin", "../bad", "docker-first", true)
			return err
		},
		func() error { _, err := h.svc.ToggleProjectCartridge(ctx, "admin", "p1", "BAD", true); return err },
		func() error {
			_, err := noDirSvc.ToggleProjectCartridge(ctx, "admin", "p1", "custom-missing", true)
			return err
		},
		func() error {
			_, err := h.svc.ToggleProjectCartridge(ctx, "admin", "p1", "custom-missing", true)
			return err
		},
		func() error {
			_, err := noDirSvc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "c1", Content: "x"})
			return err
		},
		func() error {
			_, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "BAD", Content: "x"})
			return err
		},
		func() error {
			_, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "c1", Content: strings.Repeat("x", MaxDocBytes+1)})
			return err
		},
		func() error { return noDirSvc.DeleteCustomCartridge(ctx, "admin", "c1") },
		func() error { return h.svc.DeleteCustomCartridge(ctx, "admin", "BAD") },
		func() error { return h.svc.DeleteCustomCartridge(ctx, "admin", "missing-custom") },
	} {
		if err := fn(); err == nil {
			t.Error("expected error from invalid project/lexicon/cartridge call")
		}
	}
	if doc, err := noDirSvc.GetLexiconDoc(ctx, "p1", "Memory.md"); err != nil || doc.Exists {
		t.Fatalf("expected non-existent doc with empty dataDir, got %+v err=%v", doc, err)
	}
	if carts, err := noDirSvc.ListCartridges(ctx, "p1"); err != nil || len(carts) != 7 {
		t.Fatalf("expected 7 built-in cartridges with empty dataDir, got %d err=%v", len(carts), err)
	}
	if _, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{ProjectID: "p-b", NodeID: "n1", AutonomyTier: AutonomyTier1}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "p-b", "AGENTS.md", LexiconUpdateInput{Mode: "overwrite", Content: "# Existing"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SetProjectVisibility(ctx, "admin", "p-b", "public"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "upd-cc", Content: "v1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "upd-cc", Content: "v2"}); err != nil {
		t.Fatal(err)
	}

	// System update validation & failure paths.
	updPayload := []byte("update-bin-bytes")
	updSum := sha256.Sum256(updPayload)
	validSHA := hex.EncodeToString(updSum[:])
	validSig := "untrusted comment: t\nRWRabc\ntrusted comment: ok\nDEF"
	goodURL := "https://rel.example.test/bin"
	for _, fn := range []func() error{
		func() error { _, err := h.svc.GetUpdateStatus(ctx, "../bad", 10); return err },
		func() error {
			_, err := noDirSvc.CheckSystemUpdate(ctx, UpdateCheckInput{ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: updPayload})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "../bad"})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "../bad"})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "p", TargetKind: "bad"})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "p", TargetKind: "core", TargetVersion: ""})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "p", TargetKind: "core", TargetVersion: "1.0", ArtifactURL: "http://rel.example.test/a"})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "p", TargetKind: "core", TargetVersion: "1.0", ArtifactURL: goodURL, ArtifactSHA256: "bad"})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "p", TargetKind: "fleet", TargetVersion: "1.0", ArtifactURL: goodURL, ArtifactSHA256: validSHA})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "p", TargetKind: "core", TargetVersion: "1.0", TargetNodes: []string{"../bad"}, ArtifactURL: goodURL, ArtifactSHA256: validSHA})
			return err
		},
		func() error {
			_, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{ID: "p1", ProjectID: "p", TargetKind: "core", TargetVersion: "1.0", TargetNodes: []string{"n1"}, CanaryNodeID: "../bad", ArtifactURL: goodURL, ArtifactSHA256: validSHA})
			return err
		},
		func() error {
			_, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "../bad", Stage: "canary"})
			return err
		},
		func() error {
			_, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "p1", Stage: "bad"})
			return err
		},
		func() error {
			_, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "missing", Stage: "canary"})
			return err
		},
	} {
		if err := fn(); err == nil {
			t.Error("expected error from invalid system update call")
		}
	}
	h.verifier.err = errors.New("bad sig")
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "p-sigerr", ProjectID: "p", TargetKind: "core", TargetVersion: "1.0",
		TargetNodes: []string{"n1"}, ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: updPayload,
	}); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid, got %v", err)
	}
	h.verifier.err = nil
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "p-app", ProjectID: "p", TargetKind: "core", TargetVersion: "1.0",
		TargetNodes: []string{"n1"}, CanaryNodeID: "n1", ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: updPayload,
	}); err != nil {
		t.Fatal(err)
	}
	noAppSvc, _ := New(Config{Store: h.st, Audit: h.aud, Outbox: h.outbox, Approvals: h.approvals, Checkpoints: h.checkpoints})
	if _, err := noAppSvc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "p-app", Stage: "canary", ApprovalID: "a1"}); !errors.Is(err, ErrApplierUnavailable) {
		t.Fatalf("expected ErrApplierUnavailable, got %v", err)
	}
	h.checkpoints.err = errors.New("chk err")
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "p-app", Stage: "canary", ApprovalID: "a1"}); !errors.Is(err, ErrCheckpointUnavailable) {
		t.Fatalf("expected ErrCheckpointUnavailable, got %v", err)
	}
	h.checkpoints.err = nil
	h.applier.applyUpdErr = errors.New("apply err")
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "p-app", Stage: "canary", ApprovalID: "a1"}); err == nil {
		t.Fatal("expected apply update error")
	}
	h.applier.applyUpdErr = nil
	if _, err := h.st.WriterDB().ExecContext(ctx, `UPDATE system_update_plans SET plan_sha256=? WHERE id='p-app'`, strings.Repeat("0", 64)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "p-app", Stage: "canary", ApprovalID: "a1"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for tampered PlanSHA256, got %v", err)
	}

	// Non-canary-gated single-node core plan transitions directly planned -> applied; canary stage rejected.
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "p-direct", ProjectID: "p", TargetKind: "core", TargetVersion: "1.1",
		TargetNodes: []string{"n1"}, ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: updPayload,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "p-direct", Stage: "canary", ApprovalID: "a1"}); !errors.Is(err, ErrCanaryRequired) {
		t.Fatalf("expected ErrCanaryRequired for canary stage without canary_node_id, got %v", err)
	}
	if res, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{PlanID: "p-direct", Stage: "fleet", ApprovalID: "a2"}); err != nil || res.CurrentStatus != "applied" {
		t.Fatalf("expected direct apply success, got %+v err=%v", res, err)
	}

	// UndeployBlueprint on Tier-3 assigned node escalates even for Tier-2 blueprint.
	if _, err := h.svc.DeployBlueprint(ctx, "admin", BlueprintDeployInput{ProjectID: "p-u3", NodeID: "n1", BlueprintID: "health-beacon-4060"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{ProjectID: "p-u3", NodeID: "n1", AutonomyTier: AutonomyTier3}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.UndeployBlueprint(ctx, "admin", "p-u3", "n1", "health-beacon-4060", ""); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired undeploying on tier3 node, got %v", err)
	}

	// Helper branch coverage checks.
	if isNonCanonicalIPv4("") || isNonCanonicalIPv4("rel.example.test") || isNonCanonicalIPv4("127.0.0.1") || !isNonCanonicalIPv4("0x7f000001") {
		t.Fatal("unexpected isNonCanonicalIPv4 result")
	}
	if payloadMatchesArtifactSHA(nil, validSHA) || payloadMatchesArtifactSHA([]byte(validSHA+" Xfile"), validSHA) {
		t.Fatal("unexpected payloadMatchesArtifactSHA match")
	}
	if err := checkCleanRoomContent("host 192.0.2.1/32 and ::1/128"); err != nil {
		t.Fatalf("expected /32 doc IP and ::1/128 allowed, got %v", err)
	}
}
