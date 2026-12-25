package stage6svc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectsNodesVisibilityLexiconAndCartridges(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Assign node at TIER_3, relaxing to TIER_2 requires approval.
	if _, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{
		ProjectID: "proj-1", NodeID: "node-a", AutonomyTier: AutonomyTier3,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{
		ProjectID: "proj-1", NodeID: "node-a", AutonomyTier: AutonomyTier2,
	}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired when relaxing tier, got %v", err)
	}
	if _, err := h.svc.AssignProjectNode(ctx, "admin", ProjectNodeInput{
		ProjectID: "proj-1", NodeID: "node-a", AutonomyTier: AutonomyTier2, ApprovalID: "appr-relax",
	}); err != nil {
		t.Fatalf("relax with approval failed: %v", err)
	}
	nodes, err := h.svc.ListProjectNodes(ctx, "proj-1", 10)
	if err != nil || len(nodes) != 1 {
		t.Fatalf("ListProjectNodes mismatch: %+v err=%v", nodes, err)
	}
	// Verify State.json exists with 0600 permissions.
	stInfo, err := os.Stat(filepath.Join(h.dataDir, "State.json"))
	if err != nil || stInfo.Mode().Perm() != 0o600 {
		t.Fatalf("expected State.json mode 0600, info=%v err=%v", stInfo, err)
	}

	// Lexicon docs overwrite, append auto-numbering BB-001/BB-002, replace_section, scrub.
	privSecret := "myLexiconVaultSecret42"
	_ = h.secrets.Set(ctx, VaultPurposeProjectSecrets, "proj-1", "lex", []byte(privSecret))
	doc, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Memory.md", LexiconUpdateInput{
		Mode: "append", Content: "First note " + privSecret,
	})
	if err != nil || !strings.Contains(doc.Content, "[BB-001]") || strings.Contains(doc.Content, privSecret) {
		t.Fatalf("Memory append BB-001 or scrub failed: %q err=%v", doc.Content, err)
	}
	doc2, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Memory.md", LexiconUpdateInput{
		Mode: "append", Content: "Second note",
	})
	if err != nil || !strings.Contains(doc2.Content, "[BB-002]") {
		t.Fatalf("Memory append BB-002 failed: %q err=%v", doc2.Content, err)
	}
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Architecture.md", LexiconUpdateInput{
		Mode: "overwrite", Content: "<!--S-->old<!--E-->",
	}); err != nil {
		t.Fatal(err)
	}
	rep, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Architecture.md", LexiconUpdateInput{
		Mode: "replace_section", StartMarker: "<!--S-->", EndMarker: "<!--E-->", Content: "new",
	})
	if err != nil || rep.Content != "<!--S-->new<!--E-->" {
		t.Fatalf("replace_section failed: %q err=%v", rep.Content, err)
	}
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Architecture.md", LexiconUpdateInput{
		Mode: "replace_section", StartMarker: "MISSING", EndMarker: "<!--E-->", Content: "x",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing marker, got %v", err)
	}
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Evil.md", LexiconUpdateInput{Mode: "overwrite", Content: "x"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for disallowed doc name, got %v", err)
	}
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Architecture.md", LexiconUpdateInput{
		Mode: "overwrite", Content: strings.Repeat("a", MaxDocBytes+1),
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for oversized doc, got %v", err)
	}

	// Visibility switch to public fails if lexicon contains RFC1918 IP.
	badIP := "192" + ".168.10.20"
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Milestones.md", LexiconUpdateInput{
		Mode: "overwrite", Content: "host " + badIP,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.SetProjectVisibility(ctx, "admin", "proj-1", "public"); !errors.Is(err, ErrCleanRoomViolation) {
		t.Fatalf("expected ErrCleanRoomViolation switching to public, got %v", err)
	}
	// Clean the doc and switch to public.
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Milestones.md", LexiconUpdateInput{
		Mode: "overwrite", Content: "doc 192.0.2.10",
	}); err != nil {
		t.Fatal(err)
	}
	vis, err := h.svc.SetProjectVisibility(ctx, "admin", "proj-1", "public")
	if err != nil || vis.Visibility != "public" {
		t.Fatalf("SetProjectVisibility public failed: %+v err=%v", vis, err)
	}
	agentsDoc, err := h.svc.GetLexiconDoc(ctx, "proj-1", "AGENTS.md")
	if err != nil || !strings.Contains(agentsDoc.Content, publicBannerLine) {
		t.Fatalf("expected public banner in AGENTS.md, got %q err=%v", agentsDoc.Content, err)
	}
	// Writing RFC1918 into a public project doc is rejected.
	if _, err := h.svc.UpdateLexiconDoc(ctx, "admin", "proj-1", "Milestones.md", LexiconUpdateInput{
		Mode: "overwrite", Content: "bad " + badIP,
	}); !errors.Is(err, ErrCleanRoomViolation) {
		t.Fatalf("expected ErrCleanRoomViolation on public write, got %v", err)
	}
	if docs, err := h.svc.GetLexiconDocs(ctx, "proj-1"); err != nil || len(docs) != 4 {
		t.Fatalf("GetLexiconDocs mismatch: len=%d err=%v", len(docs), err)
	}
	if gotVis, err := h.svc.GetProjectVisibility(ctx, "proj-1"); err != nil || gotVis.Visibility != "public" {
		t.Fatalf("GetProjectVisibility mismatch: %+v err=%v", gotVis, err)
	}
	if _, err := h.svc.SetProjectVisibility(ctx, "admin", "proj-1", "private"); err != nil {
		t.Fatal(err)
	}

	// Cartridges: built-in read-only, custom CRUD, toggle.
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "docker-first", Content: "x"}); !errors.Is(err, ErrProtectedCartridge) {
		t.Fatalf("expected ErrProtectedCartridge on overwrite, got %v", err)
	}
	if err := h.svc.DeleteCustomCartridge(ctx, "admin", "docker-first"); !errors.Is(err, ErrProtectedCartridge) {
		t.Fatalf("expected ErrProtectedCartridge on delete, got %v", err)
	}
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "my-custom-rule", Content: "# Custom"}); err != nil {
		t.Fatal(err)
	}
	active, err := h.svc.ToggleProjectCartridge(ctx, "admin", "proj-1", "my-custom-rule", true)
	if err != nil || len(active) != 1 || active[0] != "my-custom-rule" {
		t.Fatalf("toggle on failed: %+v err=%v", active, err)
	}
	carts, err := h.svc.ListCartridges(ctx, "proj-1")
	if err != nil || len(carts) != 8 {
		t.Fatalf("expected 7 builtin + 1 custom cartridge, got %d err=%v", len(carts), err)
	}
	active, err = h.svc.ToggleProjectCartridge(ctx, "admin", "proj-1", "my-custom-rule", false)
	if err != nil || len(active) != 0 {
		t.Fatalf("toggle off failed: %+v err=%v", active, err)
	}
	if err := h.svc.DeleteCustomCartridge(ctx, "admin", "my-custom-rule"); err != nil {
		t.Fatal(err)
	}
	// L-10: deactivating a stale custom cartridge whose .md file was already deleted succeeds.
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{ID: "stale-cart", Content: "# Stale"}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ToggleProjectCartridge(ctx, "admin", "proj-1", "stale-cart", true); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.DeleteCustomCartridge(ctx, "admin", "stale-cart"); err != nil {
		t.Fatal(err)
	}
	if act, err := h.svc.ToggleProjectCartridge(ctx, "admin", "proj-1", "stale-cart", false); err != nil || len(act) != 0 {
		t.Fatalf("expected stale custom cartridge deactivation to succeed, got %v err=%v", act, err)
	}
	if err := h.svc.UnassignProjectNode(ctx, "admin", "proj-1", "node-a"); err != nil {
		t.Fatal(err)
	}
	// Verify MaxCustomCartridges cap.
	for i := 0; i < MaxCustomCartridges; i++ {
		if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{
			ID: fmt.Sprintf("cc-%03d", i), Content: "ok",
		}); err != nil {
			t.Fatalf("create custom %d: %v", i, err)
		}
	}
	if _, err := h.svc.CreateCustomCartridge(ctx, "admin", CustomCartridgeInput{
		ID: "cc-overflow", Content: "no",
	}); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}
}

func TestSystemUpdateCheckPlanAndCanaryGatedApply(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	payload := []byte("synapse-release-binary-bytes")
	sum := sha256.Sum256(payload)
	validSHA := hex.EncodeToString(sum[:])
	manifestPayload := []byte(validSHA + "  synapse-2.6.0.tar.gz\n")
	validSig := "untrusted comment: test\nRWRabcd\ntrusted comment: ok\nEFGH"
	goodURL := "https://releases.example.test/synapse-2.6.0.tar.gz"

	// URL rejections: http, userinfo, localhost (and trailing dot), loopback, RFC1918, CGNAT, link-local, non-canonical IPv4 (M-11).
	badURLs := []string{
		"http://releases.example.test/a",
		"https://user:pass@releases.example.test/a",
		"https://localhost/a",
		"https://localhost./a",
		"https://sub.localhost./a",
		"https://127.0.0.1/a",
		"https://" + "10" + ".0.0.1/a",
		"https://" + "192" + ".168.1.1/a",
		"https://" + "100" + ".64.0.1/a",
		"https://" + "169" + ".254.169.254/latest",
		"https://[fe80::1]/a",
		"https://[fd00::1]/a",
		"https://0177.0.0.1/a",
		"https://0x7f.0.0.1/a",
		"https://127.1/a",
		"https://2130706433/a",
	}
	for _, u := range badURLs {
		if _, err := h.svc.CheckSystemUpdate(ctx, UpdateCheckInput{ArtifactURL: u, ArtifactSHA256: validSHA}); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("expected ErrInvalidInput for URL %q, got %v", u, err)
		}
	}
	if _, err := h.svc.CheckSystemUpdate(ctx, UpdateCheckInput{
		ArtifactURL: goodURL, ArtifactSHA256: strings.Repeat("A", 64),
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for uppercase SHA, got %v", err)
	}
	if _, err := h.svc.CheckSystemUpdate(ctx, UpdateCheckInput{
		ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: "not-4-lines",
	}); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for malformed sig, got %v", err)
	}
	// H-01: detached signature over unrelated payload MUST be rejected.
	if _, err := h.svc.CheckSystemUpdate(ctx, UpdateCheckInput{
		ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: []byte("unrelated"),
	}); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid for unbound payload, got %v", err)
	}
	// Direct SHA256(payload) match succeeds.
	res, err := h.svc.CheckSystemUpdate(ctx, UpdateCheckInput{
		ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: payload,
	})
	if err != nil || !res.Valid || res.SignatureAlg != "Ed" {
		t.Fatalf("CheckSystemUpdate failed: %+v err=%v", res, err)
	}
	// Manifest line match succeeds.
	resM, err := h.svc.CheckSystemUpdate(ctx, UpdateCheckInput{
		ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: manifestPayload,
	})
	if err != nil || !resM.Valid || resM.SignatureAlg != "Ed" {
		t.Fatalf("CheckSystemUpdate manifest failed: %+v err=%v", resM, err)
	}

	// Fleet plan requires canary_node_id in target_nodes; L-01 checks core/axon too.
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "plan-bad", ProjectID: "proj-1", TargetKind: "fleet", TargetVersion: "2.6.0",
		TargetNodes: []string{"n1", "n2"}, CanaryNodeID: "n9", ArtifactURL: goodURL, ArtifactSHA256: validSHA,
	}); !errors.Is(err, ErrCanaryRequired) {
		t.Fatalf("expected ErrCanaryRequired, got %v", err)
	}
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "plan-bad-core", ProjectID: "proj-1", TargetKind: "core", TargetVersion: "2.6.0",
		TargetNodes: []string{"n1"}, CanaryNodeID: "n9", ArtifactURL: goodURL, ArtifactSHA256: validSHA,
	}); !errors.Is(err, ErrCanaryRequired) {
		t.Fatalf("expected ErrCanaryRequired for core canary not in target_nodes, got %v", err)
	}

	// Unsigned dry-run plan can be created but cannot be applied.
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "plan-unsigned", ProjectID: "proj-1", TargetKind: "core", TargetVersion: "2.6.0",
		TargetNodes: []string{"n1"}, ArtifactURL: goodURL, ArtifactSHA256: validSHA,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-unsigned", Stage: "canary", ApprovalID: "appr-1",
	}); !errors.Is(err, ErrSignatureInvalid) {
		t.Fatalf("expected ErrSignatureInvalid applying unsigned plan, got %v", err)
	}

	// Signed fleet plan: fleet blocked before canary, succeeds after canary.
	plan, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "plan-fleet", ProjectID: "proj-1", TargetKind: "fleet", TargetVersion: "2.6.0",
		TargetNodes: []string{"n1", "n2"}, CanaryNodeID: "n1",
		ArtifactURL: goodURL, ArtifactSHA256: validSHA, Signature: validSig, Payload: payload,
	})
	if err != nil || plan.SignatureAlg != "Ed" || plan.CurrentStatus != "planned" {
		t.Fatalf("PlanSystemUpdate failed: %+v err=%v", plan, err)
	}
	// Cross-project overwrite rejected (M-08).
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "plan-fleet", ProjectID: "proj-other", TargetKind: "fleet", TargetVersion: "2.6.0",
		TargetNodes: []string{"n1"}, CanaryNodeID: "n1", ArtifactURL: goodURL, ArtifactSHA256: validSHA,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on cross-project plan overwrite, got %v", err)
	}
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-fleet", Stage: "fleet",
	}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired, got %v", err)
	}
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-fleet", Stage: "fleet", ApprovalID: "appr-1",
	}); !errors.Is(err, ErrCanaryRequired) {
		t.Fatalf("expected ErrCanaryRequired before canary stage, got %v", err)
	}
	canary, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-fleet", Stage: "canary", ApprovalID: "appr-1",
	})
	if err != nil || !canary.CanaryVerified || canary.CurrentStatus != "canary_applied" {
		t.Fatalf("canary apply failed: %+v err=%v", canary, err)
	}
	// Overwriting canary_applied plan rejected (M-08).
	if _, err := h.svc.PlanSystemUpdate(ctx, "admin", UpdatePlanInput{
		ID: "plan-fleet", ProjectID: "proj-1", TargetKind: "fleet", TargetVersion: "2.6.1",
		TargetNodes: []string{"n1"}, CanaryNodeID: "n1", ArtifactURL: goodURL, ArtifactSHA256: validSHA,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict overwriting canary_applied plan, got %v", err)
	}
	applied, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-fleet", Stage: "fleet", ApprovalID: "appr-2",
	})
	if err != nil || applied.CurrentStatus != "applied" {
		t.Fatalf("fleet apply failed: %+v err=%v", applied, err)
	}
	// Re-applying already applied plan rejected (M-07).
	if _, err := h.svc.ApplySystemUpdate(ctx, "admin", UpdateApplyInput{
		PlanID: "plan-fleet", Stage: "fleet", ApprovalID: "appr-3",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict re-applying applied plan, got %v", err)
	}
	st, err := h.svc.GetUpdateStatus(ctx, "proj-1", 10)
	if err != nil || st.PlanCount != 2 || st.LatestPlan == nil {
		t.Fatalf("GetUpdateStatus failed: %+v err=%v", st, err)
	}
}
