package deploysvc_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
)

func TestRolloutAndRollbackEdgePathsAndValidation(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer canarySrv.Close()

	// Single-node staging pipeline with nil CanaryNodes tests auto-selection without empty_canary_nodes error.
	createTestPipeline(t, h, "pipe-single", "staging", "canary", canarySrv.URL, []string{"node-1"}, nil, true, false)
	sha1 := strings.Repeat("c", 64)
	sha2 := strings.Repeat("d", 64)

	badInputs := []deploysvc.ExecuteRolloutInput{
		{PipelineID: "bad\n", Actor: "user:admin", ArtifactRef: "oci://r/a:v1", ArtifactSHA256: sha1},
		{PipelineID: "pipe-single", Actor: "admin\x00", ArtifactRef: "oci://r/a:v1", ArtifactSHA256: sha1},
		{PipelineID: "pipe-single", Actor: "user:admin", AutonomyTier: "TIER_99", ArtifactRef: "oci://r/a:v1", ArtifactSHA256: sha1},
		{PipelineID: "pipe-single", Actor: "user:admin", ApprovalID: "apr\n1", ArtifactRef: "oci://r/a:v1", ArtifactSHA256: sha1},
		{PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: " ", ArtifactSHA256: sha1},
		{PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://r/a:v1", ArtifactSHA256: "short"},
		{PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://r/a:v1", ArtifactSHA256: sha1, Summary: "bad\x07"},
	}
	for i, bi := range badInputs {
		if _, err := h.svc.ExecuteRollout(ctx, bi); !errors.Is(err, deploysvc.ErrInvalidInput) {
			t.Fatalf("badInput %d = %v, want ErrInvalidInput", i, err)
		}
	}

	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:latest", ArtifactSHA256: sha1,
	}); !errors.Is(err, deploysvc.ErrValidationFailed) {
		t.Fatalf("floating latest = %v, want ErrValidationFailed", err)
	}

	h.checkpoint.failErr = errors.New("checkpoint boom")
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v1", ArtifactSHA256: sha1,
	}); !errors.Is(err, deploysvc.ErrCheckpointFailed) {
		t.Fatalf("checkpoint error = %v, want ErrCheckpointFailed", err)
	}
	h.checkpoint.failErr = nil

	res1, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v1", ArtifactSHA256: sha1,
	})
	if err != nil || res1.Release.Status != "promoted" || res1.Release.AutonomyTier != deploysvc.AutonomyTier2WorkspaceJail {
		t.Fatalf("single-node TIER_2 rollout = %+v err=%v", res1, err)
	}
	if relGot, err := h.svc.GetRelease(ctx, "pipe-single", res1.Release.ID); err != nil || relGot.ID != res1.Release.ID {
		t.Fatalf("GetRelease = %+v err=%v", relGot, err)
	}
	if _, err := h.svc.GetRelease(ctx, "bad!", res1.Release.ID); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("GetRelease bad pipe = %v", err)
	}
	if _, err := h.svc.GetRelease(ctx, "pipe-single", "bad!"); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("GetRelease bad rel = %v", err)
	}

	// Plan RPC failure -> ErrModuleUnavailable.
	h.caller.failURL.Store(deploysvc.EndpointPlanRollout)
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: sha2,
	}); !errors.Is(err, deploysvc.ErrModuleUnavailable) {
		t.Fatalf("plan RPC failure = %v, want ErrModuleUnavailable", err)
	}
	h.caller.failURL.Store("")

	// Canary apply failure with auto-rollback succeeds (auto_stage_error).
	h.applier.failStages["canary_deploy"] = errors.New("canary apply failed")
	resCanaryErr, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: sha2,
	})
	if err != nil || resCanaryErr.Rollback == nil || resCanaryErr.Rollback.TriggerKind != "auto_stage_error" {
		t.Fatalf("canary apply auto-rollback = %+v err=%v", resCanaryErr, err)
	}

	// Probe RPC failure mid-rollout triggers auto-rollback fallback.
	delete(h.applier.failStages, "canary_deploy")
	h.caller.failURL.Store(deploysvc.EndpointProbeCanary)
	resProbeErr, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: sha2,
	})
	h.caller.failURL.Store("")
	if err != nil || resProbeErr.Rollback == nil {
		t.Fatalf("probe RPC failure rollback = %+v err=%v", resProbeErr, err)
	}

	// Double failure -> ErrRollbackFailed.
	h.applier.failStages["canary_deploy"] = errors.New("canary apply failed")
	h.applier.failStages["rollback"] = errors.New("rollback broken")
	resRBFail, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: sha2,
	})
	delete(h.applier.failStages, "canary_deploy")
	delete(h.applier.failStages, "rollback")
	if !errors.Is(err, deploysvc.ErrRollbackFailed) || resRBFail.Pipeline.CurrentStatus != "failed" {
		t.Fatalf("double failure = %+v err=%v, want ErrRollbackFailed", resRBFail, err)
	}

	// AutoRollback disabled -> fail_no_rollback emits deploy.failed.
	createTestPipeline(t, h, "pipe-norb", "staging", "canary", canarySrv.URL, []string{"node-1"}, nil, false, false)
	h.applier.failStages["canary_deploy"] = errors.New("boom")
	resNoRB, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-norb", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v1", ArtifactSHA256: sha1,
	})
	delete(h.applier.failStages, "canary_deploy")
	if err != nil || resNoRB.Release.Status != "failed" || resNoRB.Rollback != nil {
		t.Fatalf("no auto-rollback = %+v err=%v", resNoRB, err)
	}

	// ManualRollback edge cases.
	for i, bad := range []deploysvc.ManualRollbackInput{
		{PipelineID: "bad!", Actor: "user:admin"},
		{PipelineID: "pipe-norb", Actor: "a\x00"},
		{PipelineID: "pipe-norb", Actor: "user:admin", AutonomyTier: "BAD"},
		{PipelineID: "pipe-norb", Actor: "user:admin", ApprovalID: "x\n"},
		{PipelineID: "pipe-norb", Actor: "user:admin", TargetReleaseID: "bad!"},
	} {
		if _, err := h.svc.ManualRollback(ctx, bad); !errors.Is(err, deploysvc.ErrInvalidInput) {
			t.Fatalf("bad manual rb %d = %v, want ErrInvalidInput", i, err)
		}
	}
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-norb", Actor: "user:admin"}); !errors.Is(err, deploysvc.ErrNoRollbackBaseline) {
		t.Fatalf("manual rollback no baseline = %v", err)
	}
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-single", Actor: "user:admin", TargetReleaseID: "missing-rel"}); !errors.Is(err, deploysvc.ErrNotFound) {
		t.Fatalf("manual rollback missing target = %v", err)
	}
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-single", Actor: "user:admin", AutonomyTier: deploysvc.AutonomyTier3Supervised}); !errors.Is(err, deploysvc.ErrApprovalRequired) {
		t.Fatalf("manual rollback missing TIER_3 approval = %v", err)
	}
	h.applier.available = false
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-single", Actor: "user:admin"}); !errors.Is(err, deploysvc.ErrTargetsUnavailable) {
		t.Fatalf("manual rollback unavailable targets = %v", err)
	}
	h.applier.available = true
	h.checkpoint.failErr = errors.New("chk fail")
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-single", Actor: "user:admin"}); !errors.Is(err, deploysvc.ErrCheckpointFailed) {
		t.Fatalf("manual rollback checkpoint fail = %v", err)
	}
	h.checkpoint.failErr = nil
	h.applier.failStages["rollback"] = errors.New("manual rollback apply failed")
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-single", Actor: "user:admin"}); !errors.Is(err, deploysvc.ErrRollbackFailed) {
		t.Fatalf("manual rollback apply fail = %v", err)
	}
	delete(h.applier.failStages, "rollback")

	badCanary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer badCanary.Close()
	createTestPipeline(t, h, "pipe-badchk", "staging", "canary", canarySrv.URL, []string{"node-1"}, nil, true, false)
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-badchk", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v1", ArtifactSHA256: sha1,
	}); err != nil {
		t.Fatal(err)
	}
	badProbe := deploysvc.CanaryProbeSpec{URL: badCanary.URL, Method: "GET", ExpectedStatus: 200}
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-badchk", deploysvc.UpdatePipelineInput{CanaryProbe: &badProbe}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-badchk", Actor: "user:admin", VerifyCanary: true}); !errors.Is(err, deploysvc.ErrRollbackFailed) {
		t.Fatalf("manual rollback failing canary = %v", err)
	}

	// Evaluate RPC failure fallback (promote + rollback + fail_no_rollback).
	h.caller.failURL.Store(deploysvc.EndpointEvaluateRollback)
	resEvalErr, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-badchk", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: sha2,
	})
	h.caller.failURL.Store("")
	if err != nil || resEvalErr.Rollback == nil {
		t.Fatalf("evaluate RPC fallback rollback = %+v err=%v", resEvalErr, err)
	}
	h.caller.failURL.Store(deploysvc.EndpointEvaluateRollback)
	if resEvalOK, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: sha2,
	}); err != nil || resEvalOK.Release.Status != "promoted" {
		t.Fatalf("evaluate RPC fallback promote = %+v err=%v", resEvalOK, err)
	}
	h.caller.failURL.Store("")

	// Offline module blocks ExecuteRollout and ManualRollback immediately.
	h.caller.status.Store("stopped")
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://r/a:v3", ArtifactSHA256: sha2}); !errors.Is(err, deploysvc.ErrModuleUnavailable) {
		t.Fatalf("offline ExecuteRollout = %v", err)
	}
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-single", Actor: "user:admin"}); !errors.Is(err, deploysvc.ErrModuleUnavailable) {
		t.Fatalf("offline ManualRollback = %v", err)
	}
	h.caller.status.Store("healthy")

	// Scrubbing: split synthetic markers + quoted/unquoted KV + Bearer.
	synthGH := "gh" + "p_" + "1234567890abcdef12345678"
	synthSK := "s" + "k-" + "proj-1234567890abcdef1234"
	resScrub, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://registry.example/app:v3", ArtifactSHA256: sha2,
		AllowSameDigest: true,
		Summary:         `token="` + synthGH + `" api_key='` + synthSK + `' Bearer abcdefghij1234 password=none`,
	})
	if err != nil {
		t.Fatalf("scrubbed rollout = %v", err)
	}
	h.assertNoLeaksInDB(t, synthGH, synthSK, "abcdefghij1234")
	if !strings.Contains(resScrub.Release.Summary, deploysvc.RedactedPlaceholder) {
		t.Fatalf("expected redacted summary, got %q", resScrub.Release.Summary)
	}

	// Deploying status blocks ExecuteRollout and ManualRollback with ErrConflict.
	_ = h.store.UpdateDeployPipelineStatus(ctx, "pipe-single", "deploying", "busy", "2026-12-22T12:00:00Z")
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{PipelineID: "pipe-single", Actor: "user:admin", ArtifactRef: "oci://r/a:v4", ArtifactSHA256: sha1}); !errors.Is(err, deploysvc.ErrConflict) {
		t.Fatalf("busy ExecuteRollout = %v", err)
	}
	if _, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{PipelineID: "pipe-single", Actor: "user:admin"}); !errors.Is(err, deploysvc.ErrConflict) {
		t.Fatalf("busy ManualRollback = %v", err)
	}
	_ = h.store.UpdateDeployPipelineStatus(ctx, "pipe-single", "idle", "", "2026-12-22T12:01:00Z")

	// UpdatePipeline validation + node/strategy/canary/autoRollback updates.
	badStr := "bad"
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-single", deploysvc.UpdatePipelineInput{Environment: &badStr}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("bad env update = %v", err)
	}
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-single", deploysvc.UpdatePipelineInput{Strategy: &badStr}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("bad strategy update = %v", err)
	}
	emptyName := " "
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-single", deploysvc.UpdatePipelineInput{Name: &emptyName}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("empty name update = %v", err)
	}
	strat := "rolling"
	cc := 1
	arb := false
	upd, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-single", deploysvc.UpdatePipelineInput{
		Strategy: &strat, TargetNodes: []string{"node-1", "node-2"}, CanaryNodes: []string{"node-1"}, CanaryCount: &cc, AutoRollback: &arb,
	})
	if err != nil || upd.Strategy != "rolling" || upd.AutoRollback || len(upd.TargetNodes) != 2 {
		t.Fatalf("valid UpdatePipeline = %+v err=%v", upd, err)
	}
	if _, err := h.svc.ListPipelines(ctx, "bad!", "", 10); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("ListPipelines bad proj = %v", err)
	}
	if _, err := h.svc.ListPipelines(ctx, "", "qa", 10); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("ListPipelines bad env = %v", err)
	}
	if _, err := h.svc.GetPipeline(ctx, "bad!"); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("GetPipeline bad id = %v", err)
	}
	if _, err := h.svc.ListReleases(ctx, "bad!", 10); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("ListReleases bad id = %v", err)
	}
	if _, err := h.svc.ListCanaryChecks(ctx, "bad!", 10); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("ListCanaryChecks bad id = %v", err)
	}
	if _, err := h.svc.ListRollbacks(ctx, "bad!", 10); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("ListRollbacks bad id = %v", err)
	}
	if err := h.svc.DeletePipeline(ctx, "user:admin", "missing-pipe"); !errors.Is(err, deploysvc.ErrNotFound) {
		t.Fatalf("DeletePipeline missing = %v", err)
	}

	// CreatePipeline validation matrix.
	badCreates := []deploysvc.CreatePipelineInput{
		{ID: "bad!", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj!", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x\n", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "qa", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "bluegreen", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: nil, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1", "n2"}, CanaryNodes: []string{"n1", "n2"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryNodes: []string{"n9"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryNodes: []string{"n1"}, CanaryCount: 2, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryCount: 3, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: "http://169.254.169.254/latest"}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL, Method: "POST"}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL, ExpectedStatus: 99}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL, TimeoutMS: 100}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL, SampleCount: 9}},
		{ID: "bad", ProjectID: "proj-1", Name: "x", Environment: "dev", Strategy: "canary", TargetNodes: []string{"n1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL, ExpectedBodyContains: synthGH}},
	}
	for i, bc := range badCreates {
		if _, err := h.svc.CreatePipeline(ctx, "user:admin", bc); !errors.Is(err, deploysvc.ErrInvalidInput) {
			t.Fatalf("badCreate %d = %v, want ErrInvalidInput", i, err)
		}
	}

	// Topology canonicalization validation checks.
	dupSvc := sampleTopologyBundle("proj-1")
	dupSvc.Services = append(dupSvc.Services, dupSvc.Services[0])
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-1", dupSvc); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("dup svc = %v", err)
	}
	dupCart := sampleTopologyBundle("proj-1")
	dupCart.ActiveCartridges = []string{"a", "a"}
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-1", dupCart); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("dup cart = %v", err)
	}
	badCart := sampleTopologyBundle("proj-1")
	badCart.ActiveCartridges = []string{"bad!"}
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-1", badCart); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("bad cart = %v", err)
	}
	badRtSvc := sampleTopologyBundle("proj-1")
	badRtSvc.Routes = []deploysvc.TopologyRoute{{RouteID: "r1", ServiceID: "bad!", Path: "/"}}
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-1", badRtSvc); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("bad route svc = %v", err)
	}
	if _, err := h.svc.VerifyTopologyDrift(ctx, "bad!", deploysvc.VerifyTopologyDriftInput{DesiredBundle: sampleTopologyBundle("bad!")}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("verify bad project = %v", err)
	}
	if _, err := h.svc.VerifyTopologyDrift(ctx, "proj-1", deploysvc.VerifyTopologyDriftInput{DesiredBundle: sampleTopologyBundle("proj-1"), CurrentServices: dupSvc.Services}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("verify bad current services = %v", err)
	}
}

func TestDeploysvcAdditionalCoverageBranches(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	// Minimal Config exercises nil-interface guards, SubkeyDeriver auto-detection, default Clock & CallTimeout.
	var nilCaller *httpModuleCaller
	var nilApplier *fakeTargetApplier
	minimal, err := deploysvc.New(deploysvc.Config{
		Store:        h.store,
		Audit:        h.audit,
		Outbox:       h.outbox,
		ModuleCaller: nilCaller,
		Secrets:      h.vault,
		Applier:      nilApplier,
	})
	if err != nil {
		t.Fatalf("minimal New: %v", err)
	}
	if minimal.ModuleAvailable(ctx) {
		t.Fatal("expected nil caller ModuleAvailable=false")
	}
	if minimal.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("expected nil applier TargetsAvailable=false")
	}
	if _, err := minimal.SignTopologyBundle(ctx, "proj-1", sampleTopologyBundle("proj-1")); err != nil {
		t.Fatalf("auto-detected SubkeyDeriver failed: %v", err)
	}
	// No Subkeys and no Secrets -> ErrSubkeyUnavailable.
	noKeys, err := deploysvc.New(deploysvc.Config{Store: h.store, Audit: h.audit, Outbox: h.outbox})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noKeys.SignTopologyBundle(ctx, "proj-1", sampleTopologyBundle("proj-1")); !errors.Is(err, deploysvc.ErrSubkeyUnavailable) {
		t.Fatalf("expected ErrSubkeyUnavailable, got %v", err)
	}

	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer canarySrv.Close()

	// Create duplicate pipeline, bad actor, and probe with invalid URL control char.
	createTestPipeline(t, h, "pipe-dup", "staging", "canary", canarySrv.URL, []string{"node-1"}, nil, true, false)
	if _, err := h.svc.CreatePipeline(ctx, "user:admin", deploysvc.CreatePipelineInput{
		ID: "pipe-dup", ProjectID: "proj-1", Name: "Dup", Environment: "staging", Strategy: "canary",
		TargetNodes: []string{"node-1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: canarySrv.URL},
	}); !errors.Is(err, deploysvc.ErrConflict) {
		t.Fatalf("dup CreatePipeline = %v, want ErrConflict", err)
	}
	if _, err := h.svc.CreatePipeline(ctx, "bad\n", deploysvc.CreatePipelineInput{ID: "p"}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("bad actor CreatePipeline = %v", err)
	}
	if _, err := h.svc.CreatePipeline(ctx, "user:admin", deploysvc.CreatePipelineInput{
		ID: "pipe-badp", ProjectID: "proj-1", Name: "Bad", Environment: "staging", Strategy: "canary",
		TargetNodes: []string{"node-1"}, CanaryProbe: deploysvc.CanaryProbeSpec{URL: "http://127.0.0.1/\n"},
	}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("control url probe = %v", err)
	}

	// Update/Delete validation errors.
	if _, err := h.svc.UpdatePipeline(ctx, "bad\n", "pipe-dup", deploysvc.UpdatePipelineInput{}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("UpdatePipeline bad actor = %v", err)
	}
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "bad!", deploysvc.UpdatePipelineInput{}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("UpdatePipeline bad id = %v", err)
	}
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "missing-pipe", deploysvc.UpdatePipelineInput{}); !errors.Is(err, deploysvc.ErrNotFound) {
		t.Fatalf("UpdatePipeline missing = %v", err)
	}
	badURL := deploysvc.CanaryProbeSpec{URL: "ftp://invalid"}
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-dup", deploysvc.UpdatePipelineInput{CanaryProbe: &badURL}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("UpdatePipeline bad probe = %v", err)
	}
	if _, err := h.svc.UpdatePipeline(ctx, "user:admin", "pipe-dup", deploysvc.UpdatePipelineInput{TargetNodes: []string{"bad!"}}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("UpdatePipeline bad nodes = %v", err)
	}
	if err := h.svc.DeletePipeline(ctx, "bad\n", "pipe-dup"); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("DeletePipeline bad actor = %v", err)
	}
	if err := h.svc.DeletePipeline(ctx, "user:admin", "bad!"); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("DeletePipeline bad id = %v", err)
	}

	// Fleet promote fail with AutoRollback=false records failed release without rollback.
	createTestPipeline(t, h, "pipe-fp-norb", "prod", "canary", canarySrv.URL, []string{"node-1", "node-2"}, []string{"node-1"}, false, false)
	h.applier.failStages["fleet_promote"] = errors.New("fleet down")
	resFP, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-fp-norb", Actor: "user:admin", ApprovalID: "apr-fp",
		ArtifactRef: "oci://registry.example/app:v1", ArtifactSHA256: strings.Repeat("e", 64),
	})
	delete(h.applier.failStages, "fleet_promote")
	if err != nil || resFP.Release.Status != "failed" || resFP.Rollback != nil {
		t.Fatalf("fleet promote no rollback = %+v err=%v", resFP, err)
	}

	// Evaluate RPC fallback with AutoRollback=false returns fail_no_rollback.
	h.caller.failURL.Store(deploysvc.EndpointEvaluateRollback)
	h.applier.failStages["canary_deploy"] = errors.New("canary down")
	resEvalFail, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-fp-norb", Actor: "user:admin", ApprovalID: "apr-fp2",
		ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: strings.Repeat("f", 64),
	})
	h.caller.failURL.Store("")
	delete(h.applier.failStages, "canary_deploy")
	if err != nil || resEvalFail.Release.Status != "failed" {
		t.Fatalf("eval fallback fail_no_rollback = %+v err=%v", resEvalFail, err)
	}

	// Secret scrubbing for unquoted KV, PEM marker (split via concat), and duplicate Vault secret.
	const projSec = "vault-secret-value-99999"
	if err := h.vault.Set(ctx, deploysvc.PurposeProjectSecrets, "proj-1", "DUP_SEC", []byte(projSec)); err != nil {
		t.Fatal(err)
	}
	pemHeader := "-----BE" + "GIN PRIVATE " + "KEY-----"
	resKV, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID: "pipe-dup", Actor: "user:admin",
		ArtifactRef: "oci://registry.example/app:v1", ArtifactSHA256: strings.Repeat("1", 64),
		Summary: "password=unquotedsecret123 " + projSec + " " + pemHeader,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.assertNoLeaksInDB(t, "unquotedsecret123", projSec, pemHeader)
	if !strings.Contains(resKV.Release.Summary, deploysvc.RedactedPlaceholder) {
		t.Fatalf("expected scrubbed summary, got %q", resKV.Release.Summary)
	}

	// VerifyTopologyDrift RPC failure & invalid current slices & bad service fields.
	signed, err := h.svc.SignTopologyBundle(ctx, "proj-1", sampleTopologyBundle("proj-1"))
	if err != nil {
		t.Fatal(err)
	}
	h.caller.failURL.Store(deploysvc.EndpointVerifyTopologyDrift)
	if _, err := h.svc.VerifyTopologyDrift(ctx, "proj-1", deploysvc.VerifyTopologyDriftInput{DesiredBundle: signed}); !errors.Is(err, deploysvc.ErrModuleUnavailable) {
		t.Fatalf("verify RPC fail = %v, want ErrModuleUnavailable", err)
	}
	h.caller.failURL.Store("")
	if _, err := h.svc.VerifyTopologyDrift(ctx, "proj-1", deploysvc.VerifyTopologyDriftInput{DesiredBundle: signed, CurrentCartridges: []string{"bad!"}}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("verify bad current cartridges = %v", err)
	}
	if _, err := h.svc.VerifyTopologyDrift(ctx, "proj-1", deploysvc.VerifyTopologyDriftInput{DesiredBundle: signed, CurrentRoutes: []deploysvc.TopologyRoute{{RouteID: "r1", ServiceID: "s1", Path: "no-slash"}}}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("verify bad current routes = %v", err)
	}
	badSvcName := sampleTopologyBundle("proj-1")
	badSvcName.Services = []deploysvc.TopologyService{{ServiceID: "s1", Name: "bad\n", Port: 80}}
	if _, err := h.svc.SignTopologyBundle(ctx, "proj-1", badSvcName); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("bad service name = %v", err)
	}
}
