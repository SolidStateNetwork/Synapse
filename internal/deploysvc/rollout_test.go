package deploysvc_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
)

func createTestPipeline(t *testing.T, h *testHarness, id, env, strategy, probeURL string, nodes, canary []string, autoRB, reqTopo bool) {
	t.Helper()
	if _, err := h.svc.CreatePipeline(context.Background(), "user:admin", deploysvc.CreatePipelineInput{
		ID:                    id,
		ProjectID:             "proj-1",
		Name:                  "Pipeline " + id,
		Environment:           env,
		Strategy:              strategy,
		TargetNodes:           nodes,
		CanaryNodes:           canary,
		CanaryProbe:           deploysvc.CanaryProbeSpec{URL: probeURL, Method: "GET", ExpectedStatus: 200, ExpectedBodyContains: "ok"},
		AutoRollback:          &autoRB,
		RequireTopologyVerify: reqTopo,
	}); err != nil {
		t.Fatalf("createTestPipeline(%s): %v", id, err)
	}
}

func TestExecuteRolloutCanaryPassAutoRollbackAndManualRollback(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	// Store a project secret to verify zero leaks across SQLite/outbox/audit.
	const projSecret = "super-sensitive-project-db-pass-9876"
	if err := h.vault.Set(ctx, deploysvc.PurposeProjectSecrets, "proj-1", "DB_PASS", []byte(projSecret)); err != nil {
		t.Fatal(err)
	}
	rawKey, err := h.vault.DeriveSubkey(deploysvc.PurposeTopologyKeyPrefix + "proj-1")
	if err != nil {
		t.Fatal(err)
	}
	b64Key := base64.StdEncoding.EncodeToString(rawKey)
	defer clear(rawKey)

	var canaryStatus atomic.Int32
	canaryStatus.Store(http.StatusOK)
	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := int(canaryStatus.Load())
		w.WriteHeader(code)
		if code == http.StatusOK {
			_, _ = w.Write([]byte("ok"))
		} else {
			_, _ = w.Write([]byte("boom " + projSecret))
		}
	}))
	defer canarySrv.Close()

	createTestPipeline(t, h, "pipe-main", "prod", "canary", canarySrv.URL, []string{"node-1", "node-2", "node-3"}, []string{"node-1"}, true, true)
	signedTopo, err := h.svc.SignTopologyBundle(ctx, "proj-1", sampleTopologyBundle("proj-1"))
	if err != nil {
		t.Fatal(err)
	}
	shaV1 := strings.Repeat("1", 64)
	shaV2 := strings.Repeat("2", 64)
	shaV3 := strings.Repeat("3", 64)

	// 1. Canary pass -> full promotion updates both active and last_known_good.
	res1, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-main",
		Actor:           "user:admin",
		AutonomyTier:    deploysvc.AutonomyTier3Supervised,
		ApprovalID:      "apr-001",
		ArtifactRef:     "oci://registry.example/web:v1.0.0",
		ArtifactSHA256:  shaV1,
		DesiredTopology: &signedTopo,
		Summary:         "initial release with " + projSecret,
	})
	if err != nil {
		t.Fatalf("ExecuteRollout v1: %v", err)
	}
	if res1.Release == nil || res1.Release.Status != "promoted" || res1.Release.ReleaseNumber != 1 {
		t.Fatalf("unexpected v1 release: %+v", res1.Release)
	}
	if res1.Pipeline.ActiveReleaseID != res1.Release.ID || res1.Pipeline.LastKnownGoodReleaseID != res1.Release.ID || res1.Pipeline.CurrentStatus != "healthy" {
		t.Fatalf("unexpected v1 pipeline state: %+v", res1.Pipeline)
	}
	if res1.CanaryCheck == nil || !res1.CanaryCheck.Passed {
		t.Fatalf("expected passed canary check: %+v", res1.CanaryCheck)
	}
	if !strings.Contains(res1.Release.Summary, deploysvc.RedactedPlaceholder) || strings.Contains(res1.Release.Summary, projSecret) {
		t.Fatalf("expected project secret scrubbed in summary, got %q", res1.Release.Summary)
	}
	if h.checkpoint.callCount.Load() != 1 {
		t.Fatalf("checkpoint calls = %d, want 1", h.checkpoint.callCount.Load())
	}

	// 2. Canary returns 500 -> automatic rollback preserves LKG v1 and emits deploy.rolled_back.
	canaryStatus.Store(http.StatusInternalServerError)
	res2, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-main",
		Actor:           "user:admin",
		AutonomyTier:    deploysvc.AutonomyTier3Supervised,
		ApprovalID:      "apr-002",
		ArtifactRef:     "oci://registry.example/web:v2.0.0",
		ArtifactSHA256:  shaV2,
		DesiredTopology: &signedTopo,
	})
	if err != nil {
		t.Fatalf("ExecuteRollout v2 auto-rollback: %v", err)
	}
	if res2.Release.Status != "rolled_back" || res2.Rollback == nil || res2.Rollback.TriggerKind != "auto_canary" || res2.Rollback.Status != "succeeded" {
		t.Fatalf("unexpected v2 rollback outcome: rel=%+v rb=%+v", res2.Release, res2.Rollback)
	}
	if res2.Pipeline.ActiveReleaseID != res1.Release.ID || res2.Pipeline.LastKnownGoodReleaseID != res1.Release.ID || res2.Pipeline.CurrentStatus != "rolled_back" {
		t.Fatalf("LKG v1 was not preserved on auto-rollback: %+v", res2.Pipeline)
	}

	// 3. Fleet-promote failure on v3 -> automatic rollback (auto_stage_error) to v1.
	canaryStatus.Store(http.StatusOK)
	h.applier.failStages["fleet_promote"] = errors.New("fleet node unreachable " + projSecret)
	res3, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-main",
		Actor:           "user:admin",
		AutonomyTier:    deploysvc.AutonomyTier3Supervised,
		ApprovalID:      "apr-003",
		ArtifactRef:     "oci://registry.example/web:v3.0.0",
		ArtifactSHA256:  shaV3,
		DesiredTopology: &signedTopo,
	})
	delete(h.applier.failStages, "fleet_promote")
	if err != nil {
		t.Fatalf("ExecuteRollout v3 fleet-promote auto-rollback: %v", err)
	}
	if res3.Release.Status != "rolled_back" || res3.Rollback == nil || res3.Rollback.TriggerKind != "auto_stage_error" {
		t.Fatalf("unexpected v3 rollback outcome: rel=%+v rb=%+v", res3.Release, res3.Rollback)
	}

	// 4. Promote v3 cleanly, then execute 1-click ManualRollback back to v1 with VerifyCanary.
	res3ok, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-main",
		Actor:           "user:admin",
		AutonomyTier:    deploysvc.AutonomyTier3Supervised,
		ApprovalID:      "apr-004",
		ArtifactRef:     "oci://registry.example/web:v3.0.0",
		ArtifactSHA256:  shaV3,
		DesiredTopology: &signedTopo,
	})
	if err != nil || res3ok.Release.Status != "promoted" {
		t.Fatalf("ExecuteRollout v3 ok = %+v err=%v", res3ok, err)
	}
	rbRes, err := h.svc.ManualRollback(ctx, deploysvc.ManualRollbackInput{
		PipelineID:      "pipe-main",
		TargetReleaseID: res1.Release.ID,
		Actor:           "user:admin",
		AutonomyTier:    deploysvc.AutonomyTier3Supervised,
		ApprovalID:      "apr-005",
		Reason:          "operator revert " + projSecret,
		VerifyCanary:    true,
	})
	if err != nil {
		t.Fatalf("ManualRollback: %v", err)
	}
	if rbRes.Rollback == nil || rbRes.Rollback.TriggerKind != "manual" || rbRes.Rollback.ToReleaseID != res1.Release.ID || rbRes.Pipeline.ActiveReleaseID != res1.Release.ID {
		t.Fatalf("unexpected manual rollback: %+v", rbRes)
	}
	if rbRes.CanaryCheck == nil || !rbRes.CanaryCheck.Passed {
		t.Fatalf("expected manual rollback canary check to pass: %+v", rbRes.CanaryCheck)
	}
	if strings.Contains(rbRes.Rollback.Reason, projSecret) {
		t.Fatalf("secret leaked in rollback reason: %q", rbRes.Rollback.Reason)
	}

	topics := h.outboxTopics(t)
	for _, want := range []string{deploysvc.TopicDeployStarted, deploysvc.TopicDeployCanaryPassed, deploysvc.TopicDeployRolledBack} {
		if !slices.Contains(topics, want) {
			t.Fatalf("missing outbox topic %q in %v", want, topics)
		}
	}
	h.assertNoLeaksInDB(t, projSecret, b64Key)
}

func TestExecuteRolloutGuardsPreSubkeyTier3BadTopoAndDisabledTargets(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer canarySrv.Close()

	createTestPipeline(t, h, "pipe-prod", "prod", "canary", canarySrv.URL, []string{"node-1", "node-2"}, []string{"node-1"}, true, true)
	sha1 := strings.Repeat("a", 64)

	// 1. Pre-subkey / pre-checkpoint ADR-002 block when ApprovalID missing on prod.
	beforeSubkeys := h.subkeys.calls.Load()
	beforeCheckpoints := h.checkpoint.callCount.Load()
	resBlocked, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:     "pipe-prod",
		Actor:          "user:admin",
		ArtifactRef:    "oci://registry.example/app:v1",
		ArtifactSHA256: sha1,
	})
	if !errors.Is(err, deploysvc.ErrApprovalRequired) {
		t.Fatalf("missing approval = %v, want ErrApprovalRequired", err)
	}
	if resBlocked.Release == nil || resBlocked.Release.Status != "blocked" || resBlocked.Release.AutonomyTier != deploysvc.AutonomyTier3Supervised {
		t.Fatalf("expected blocked TIER_3 release recorded, got %+v", resBlocked.Release)
	}
	if h.subkeys.calls.Load() != beforeSubkeys || h.checkpoint.callCount.Load() != beforeCheckpoints {
		t.Fatal("subkey or checkpoint was invoked before TIER_3 approval gate")
	}

	// 2. RequireTopologyVerify with missing bundle fails closed before targets/checkpoints.
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:     "pipe-prod",
		Actor:          "user:admin",
		ApprovalID:     "apr-1",
		ArtifactRef:    "oci://registry.example/app:v1",
		ArtifactSHA256: sha1,
	}); !errors.Is(err, deploysvc.ErrTopologySignatureInvalid) {
		t.Fatalf("missing topology bundle = %v, want ErrTopologySignatureInvalid", err)
	}

	// 3. Bad topology signature fails closed before touching targets or checkpoints.
	badTopo := sampleTopologyBundle("proj-1")
	badTopo.BundleSignature = strings.Repeat("0", 64)
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-prod",
		Actor:           "user:admin",
		ApprovalID:      "apr-1",
		ArtifactRef:     "oci://registry.example/app:v1",
		ArtifactSHA256:  sha1,
		DesiredTopology: &badTopo,
	}); !errors.Is(err, deploysvc.ErrTopologySignatureInvalid) {
		t.Fatalf("bad topology signature = %v, want ErrTopologySignatureInvalid", err)
	}
	if len(h.applier.snapshot()) != 0 || h.checkpoint.callCount.Load() != 0 {
		t.Fatal("targets or checkpoint touched on invalid topology signature")
	}

	// 4. TargetsAvailable=false records disabled release and pipeline status.
	signedTopo, err := h.svc.SignTopologyBundle(ctx, "proj-1", sampleTopologyBundle("proj-1"))
	if err != nil {
		t.Fatal(err)
	}
	h.applier.available = false
	resDis, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-prod",
		Actor:           "user:admin",
		ApprovalID:      "apr-1",
		ArtifactRef:     "oci://registry.example/app:v1",
		ArtifactSHA256:  sha1,
		DesiredTopology: &signedTopo,
	})
	if !errors.Is(err, deploysvc.ErrTargetsUnavailable) {
		t.Fatalf("unavailable targets = %v, want ErrTargetsUnavailable", err)
	}
	if resDis.Pipeline.CurrentStatus != "disabled" || resDis.Pipeline.StatusReason != "targets_unavailable" || resDis.Release.Status != "disabled" {
		t.Fatalf("unexpected disabled outcome: %+v", resDis)
	}
}

func TestServiceTargetsAvailable(t *testing.T) {
	ctx := context.Background()
	var nilSvc *deploysvc.Service
	if nilSvc.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("nil service must report targets unavailable")
	}

	h := newTestHarness(t)
	offlineSvc, err := deploysvc.New(deploysvc.Config{Store: h.store, Audit: h.audit, Outbox: h.outbox})
	if err != nil {
		t.Fatal(err)
	}
	if offlineSvc.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("nil applier must report targets unavailable")
	}
	if h.svc.TargetsAvailable(ctx, nil) || h.svc.TargetsAvailable(ctx, []string{}) {
		t.Fatal("empty nodes must report targets unavailable")
	}
	for _, bad := range []string{"", "bad node", "../escape", "node\n1", " node-1"} {
		if h.svc.TargetsAvailable(ctx, []string{"node-1", bad}) {
			t.Fatalf("invalid slug %q must report targets unavailable", bad)
		}
	}
	if !h.svc.TargetsAvailable(ctx, []string{"node-1", "node-2"}) {
		t.Fatal("expected valid nodes with available applier to return true")
	}
	h.applier.available = false
	if h.svc.TargetsAvailable(ctx, []string{"node-1"}) {
		t.Fatal("expected unavailable applier to return false")
	}
}

func TestExecuteRolloutForwardsCurrentTopologyInventory(t *testing.T) {
	ctx := context.Background()
	h := newTestHarness(t)

	canarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer canarySrv.Close()

	createTestPipeline(t, h, "pipe-inv", "prod", "canary", canarySrv.URL, []string{"node-1", "node-2"}, []string{"node-1"}, true, true)
	signedTopo, err := h.svc.SignTopologyBundle(ctx, "proj-1", sampleTopologyBundle("proj-1"))
	if err != nil {
		t.Fatal(err)
	}
	sha1 := strings.Repeat("c", 64)

	// Invalid current inventory fails closed before touching targets or checkpoints.
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:        "pipe-inv",
		Actor:             "user:admin",
		ApprovalID:        "apr-inv-bad-route",
		ArtifactRef:       "oci://registry.example/app:v1",
		ArtifactSHA256:    sha1,
		DesiredTopology:   &signedTopo,
		CurrentRoutes:     []deploysvc.TopologyRoute{{RouteID: "rt-bad", ServiceID: "svc-api", Path: "missing-leading-slash"}},
		CurrentCartridges: []string{"docker-first"},
	}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("invalid current route = %v, want ErrInvalidInput", err)
	}
	if _, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-inv",
		Actor:           "user:admin",
		ApprovalID:      "apr-inv-bad-svc",
		ArtifactRef:     "oci://registry.example/app:v1",
		ArtifactSHA256:  sha1,
		DesiredTopology: &signedTopo,
		CurrentServices: []deploysvc.TopologyService{{ServiceID: "../bad", Name: "bad", Port: 80}},
	}); !errors.Is(err, deploysvc.ErrInvalidInput) {
		t.Fatalf("invalid current service = %v, want ErrInvalidInput", err)
	}
	if len(h.applier.snapshot()) != 0 || h.checkpoint.callCount.Load() != 0 {
		t.Fatal("targets or checkpoints touched on invalid current topology inventory")
	}

	// Valid current inventory is forwarded cleanly and rollout promotes.
	res, err := h.svc.ExecuteRollout(ctx, deploysvc.ExecuteRolloutInput{
		PipelineID:      "pipe-inv",
		Actor:           "user:admin",
		ApprovalID:      "apr-inv-ok",
		ArtifactRef:     "oci://registry.example/app:v1",
		ArtifactSHA256:  sha1,
		DesiredTopology: &signedTopo,
		CurrentServices: []deploysvc.TopologyService{
			{ServiceID: "svc-web", Name: "web", Port: 8080, Protocol: "http"},
			{ServiceID: "svc-api", Name: "api", Port: 9000, Protocol: "http"},
		},
		CurrentCartridges: []string{"zero-trust-networking", "docker-first"},
		CurrentRoutes: []deploysvc.TopologyRoute{
			{RouteID: "rt-root", ServiceID: "svc-web", Path: "/"},
			{RouteID: "rt-api", ServiceID: "svc-api", Path: "/api"},
		},
	})
	if err != nil {
		t.Fatalf("ExecuteRollout with valid current inventory: %v", err)
	}
	if res.Release == nil || res.Release.Status != "promoted" {
		t.Fatalf("expected promoted release, got %+v", res.Release)
	}
}
