package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestStage6BlueprintsCRUDCapsAndPublishRollback(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ts := "2026-12-25T12:00:00Z"

	// Empty list returns non-nil slice.
	empty, err := st.ListBlueprintDeployments(ctx, "p1", "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v err=%v", empty, err)
	}

	// PublishTx rollback leaves zero row.
	sentinel := errors.New("publish failed")
	_, err = st.CommitBlueprintDeploymentTx(ctx, BlueprintDeploymentRecord{
		ID: "bp-rb", ProjectID: "p1", NodeID: "n1", BlueprintID: "health-beacon-4060",
		Port: 4060, AutonomyTier: "TIER_2_WORKSPACE_JAIL", CurrentStatus: "deployed",
		CreatedAt: ts, UpdatedAt: ts,
	}, func(*sql.Tx) error { return sentinel })
	if !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}
	if _, err := st.GetBlueprintDeployment(ctx, "bp-rb"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected rollback to leave no row, got %v", err)
	}

	// Insert and upsert preserving ID and CreatedAt.
	rec, err := st.CommitBlueprintDeploymentTx(ctx, BlueprintDeploymentRecord{
		ID: "bp-1", ProjectID: "p1", NodeID: "n1", BlueprintID: "health-beacon-4060",
		Port: 4060, BindAddress: "127.0.0.1", CORSPolicy: "same-origin",
		AutonomyTier: "TIER_2_WORKSPACE_JAIL", CheckpointID: "chk-1", CurrentStatus: "deployed",
		CreatedAt: ts, UpdatedAt: ts,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts2 := "2026-12-25T13:00:00Z"
	upd, err := st.CommitBlueprintDeploymentTx(ctx, BlueprintDeploymentRecord{
		ID: "bp-other-id", ProjectID: "p1", NodeID: "n1", BlueprintID: "health-beacon-4060",
		Port: 4061, AutonomyTier: "TIER_2_WORKSPACE_JAIL", CurrentStatus: "undeployed",
		CreatedAt: ts2, UpdatedAt: ts2,
	}, nil)
	if err != nil || upd.ID != rec.ID || upd.CreatedAt != ts || upd.Port != 4061 || upd.CurrentStatus != "undeployed" {
		t.Fatalf("upsert mismatch: %+v err=%v", upd, err)
	}
	byTuple, err := st.GetBlueprintDeploymentByTuple(ctx, "p1", "n1", "health-beacon-4060")
	if err != nil || byTuple.ID != rec.ID {
		t.Fatalf("GetBlueprintDeploymentByTuple: %+v err=%v", byTuple, err)
	}
	if _, err := st.GetBlueprintDeploymentByTuple(ctx, "p1", "n1", "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	listed, err := st.ListBlueprintDeployments(ctx, "p1", "n1", 9999)
	if err != nil || len(listed) != 1 {
		t.Fatalf("list mismatch: len=%d err=%v", len(listed), err)
	}
	if _, err := st.CommitBlueprintDeploymentDeleteTx(ctx, "bp-1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitBlueprintDeploymentDeleteTx(ctx, "bp-1", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second delete, got %v", err)
	}

	// Capacity cap MaxBlueprintDeployments.
	for i := 0; i < MaxBlueprintDeployments; i++ {
		if _, err := st.CommitBlueprintDeploymentTx(ctx, BlueprintDeploymentRecord{
			ID: fmt.Sprintf("bp-%03d", i), ProjectID: "p1", NodeID: "n1", BlueprintID: fmt.Sprintf("item-%03d", i),
			Port: 4060, AutonomyTier: "TIER_2_WORKSPACE_JAIL", CurrentStatus: "deployed", CreatedAt: ts, UpdatedAt: ts,
		}, nil); err != nil {
			t.Fatalf("insert %d: %v", i, err)
		}
	}
	if _, err := st.CommitBlueprintDeploymentTx(ctx, BlueprintDeploymentRecord{
		ID: "bp-over", ProjectID: "p1", NodeID: "n1", BlueprintID: "item-over",
		Port: 4060, AutonomyTier: "TIER_2_WORKSPACE_JAIL", CurrentStatus: "deployed", CreatedAt: ts, UpdatedAt: ts,
	}, nil); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}
}

func TestStage6PlaybooksAndRunsFIFOAndRollback(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ts := "2026-12-25T12:00:00Z"

	if empty, err := st.ListPlaybooks(ctx, "p1", -5); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty playbooks, got %#v err=%v", empty, err)
	}
	if empty, err := st.ListPlaybookRuns(ctx, "pb-none", 0); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty runs, got %#v err=%v", empty, err)
	}

	pb := PlaybookRecord{
		ID: "pb-1", ProjectID: "p1", Name: "Smoke", CronExpr: "0 * * * *",
		Enabled: true, StepsJSON: `[{"id":"s1","action":"audit_note"}]`, CreatedAt: ts, UpdatedAt: ts,
	}
	if _, err := st.CommitPlaybookTx(ctx, pb, nil); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPlaybookWebhookConfigured(ctx, "pb-1", true, ts); err != nil {
		t.Fatal(err)
	}
	if err := st.SetPlaybookWebhookConfigured(ctx, "missing", true, ts); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	gotPB, err := st.GetPlaybook(ctx, "pb-1")
	if err != nil || !gotPB.WebhookConfigured {
		t.Fatalf("expected webhook configured, got %+v err=%v", gotPB, err)
	}

	// Update preserves created_at.
	pb.Name = "Smoke v2"
	pb.CreatedAt = "2026-12-25T14:00:00Z"
	pb.UpdatedAt = "2026-12-25T14:00:00Z"
	updPB, err := st.CommitPlaybookTx(ctx, pb, nil)
	if err != nil || updPB.CreatedAt != ts || updPB.Name != "Smoke v2" {
		t.Fatalf("playbook update mismatch: %+v err=%v", updPB, err)
	}

	// Rollback on publishTx error during run commit.
	sentinel := errors.New("run publish error")
	if _, err := st.CommitPlaybookRunTx(ctx, PlaybookRunRecord{
		ID: "run-rb", PlaybookID: "pb-1", ProjectID: "p1", TriggerKind: "manual",
		Status: "succeeded", StartedAt: ts, FinishedAt: ts, CreatedAt: ts,
	}, func(*sql.Tx) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	if _, err := st.GetPlaybookRun(ctx, "run-rb"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected no run after rollback, got %v", err)
	}

	// FIFO eviction past MaxPlaybookRunsPerPlaybook.
	for i := 0; i < MaxPlaybookRunsPerPlaybook+5; i++ {
		rts := fmt.Sprintf("2026-12-25T12:%02d:%02dZ", i/60, i%60)
		if _, err := st.CommitPlaybookRunTx(ctx, PlaybookRunRecord{
			ID: fmt.Sprintf("run-%03d", i), PlaybookID: "pb-1", ProjectID: "p1",
			TriggerKind: "manual", Status: "succeeded", Summary: "ok", StepsExecuted: 1,
			StartedAt: rts, FinishedAt: rts, CreatedAt: rts,
		}, nil); err != nil {
			t.Fatalf("insert run %d: %v", i, err)
		}
	}
	runs, err := st.ListPlaybookRuns(ctx, "pb-1", 500)
	if err != nil || len(runs) != MaxPlaybookRunsPerPlaybook {
		t.Fatalf("expected %d runs after FIFO, got %d err=%v", MaxPlaybookRunsPerPlaybook, len(runs), err)
	}
	if _, err := st.GetPlaybookRun(ctx, "run-000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest run evicted, got %v", err)
	}
	if _, err := st.ListPlaybooks(ctx, "p1", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitPlaybookDeleteTx(ctx, "pb-1", nil); err != nil {
		t.Fatal(err)
	}
}

func TestStage6PlaybooksCapacityCap(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ts := "2026-12-25T12:00:00Z"
	for i := 0; i < MaxPlaybooks; i++ {
		if _, err := st.CommitPlaybookTx(ctx, PlaybookRecord{
			ID: fmt.Sprintf("pb-%03d", i), ProjectID: "p1", Name: "PB",
			StepsJSON: `[]`, CreatedAt: ts, UpdatedAt: ts,
		}, nil); err != nil {
			t.Fatalf("insert playbook %d: %v", i, err)
		}
	}
	if _, err := st.CommitPlaybookTx(ctx, PlaybookRecord{
		ID: "pb-over", ProjectID: "p1", Name: "PB",
		StepsJSON: `[]`, CreatedAt: ts, UpdatedAt: ts,
	}, nil); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}
}

func TestStage6ProjectsNodesGovernanceAndUpdates(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ts := "2026-12-25T12:00:00Z"
	hexDigest := strings.Repeat("a", 64)

	if empty, err := st.ListProjectNodeAssignments(ctx, "p1", "", 0); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty nodes, got %#v err=%v", empty, err)
	}
	if empty, err := st.ListSystemUpdatePlans(ctx, "p1", 0); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty plans, got %#v err=%v", empty, err)
	}
	if empty, err := st.ListProjectGovernance(ctx, "public", 0); err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty gov, got %#v err=%v", empty, err)
	}

	// Node assignment upsert & cap.
	a, err := st.CommitProjectNodeAssignmentTx(ctx, ProjectNodeAssignmentRecord{
		ProjectID: "p1", NodeID: "n1", AutonomyTier: "TIER_3_SUPERVISED", AssignedBy: "admin",
		CreatedAt: ts, UpdatedAt: ts,
	}, nil)
	if err != nil || a.AutonomyTier != "TIER_3_SUPERVISED" {
		t.Fatalf("assign mismatch: %+v err=%v", a, err)
	}
	aUpd, err := st.CommitProjectNodeAssignmentTx(ctx, ProjectNodeAssignmentRecord{
		ProjectID: "p1", NodeID: "n1", AutonomyTier: "TIER_2_WORKSPACE_JAIL", AssignedBy: "admin",
		CreatedAt: "2026-12-25T13:00:00Z", UpdatedAt: "2026-12-25T13:00:00Z",
	}, nil)
	if err != nil || aUpd.CreatedAt != ts || aUpd.AutonomyTier != "TIER_2_WORKSPACE_JAIL" {
		t.Fatalf("assign update mismatch: %+v err=%v", aUpd, err)
	}
	if got, err := st.GetProjectNodeAssignment(ctx, "p1", "n1"); err != nil || got.NodeID != "n1" {
		t.Fatalf("get node mismatch: %+v err=%v", got, err)
	}
	if nodes, err := st.ListProjectNodeAssignments(ctx, "p1", "n1", 10); err != nil || len(nodes) != 1 {
		t.Fatalf("list nodes mismatch: len=%d err=%v", len(nodes), err)
	}
	if _, err := st.CommitProjectNodeUnassignTx(ctx, "p1", "n1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitProjectNodeUnassignTx(ctx, "p1", "n1", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound on second unassign, got %v", err)
	}
	for i := 0; i < MaxNodeAssignmentsPerProject; i++ {
		if _, err := st.CommitProjectNodeAssignmentTx(ctx, ProjectNodeAssignmentRecord{
			ProjectID: "pcap", NodeID: fmt.Sprintf("n-%03d", i), AutonomyTier: "TIER_2_WORKSPACE_JAIL",
			CreatedAt: ts, UpdatedAt: ts,
		}, nil); err != nil {
			t.Fatalf("assign %d: %v", i, err)
		}
	}
	if _, err := st.CommitProjectNodeAssignmentTx(ctx, ProjectNodeAssignmentRecord{
		ProjectID: "pcap", NodeID: "n-over", AutonomyTier: "TIER_2_WORKSPACE_JAIL",
		CreatedAt: ts, UpdatedAt: ts,
	}, nil); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded, got %v", err)
	}

	// Governance upsert.
	gov, err := st.CommitProjectGovernanceTx(ctx, ProjectGovernanceRecord{
		ProjectID: "p1", Visibility: "private", ActiveCartridgesJSON: `["docker-first"]`,
		UpdatedBy: "admin", CreatedAt: ts, UpdatedAt: ts,
	}, nil)
	if err != nil || gov.Visibility != "private" {
		t.Fatalf("gov mismatch: %+v err=%v", gov, err)
	}
	gov2, err := st.CommitProjectGovernanceTx(ctx, ProjectGovernanceRecord{
		ProjectID: "p1", Visibility: "public", ActiveCartridgesJSON: `["docker-first"]`,
		UpdatedBy: "admin", CreatedAt: "2026-12-25T13:00:00Z", UpdatedAt: "2026-12-25T13:00:00Z",
	}, nil)
	if err != nil || gov2.CreatedAt != ts || gov2.Visibility != "public" {
		t.Fatalf("gov update mismatch: %+v err=%v", gov2, err)
	}
	if got, err := st.GetProjectGovernance(ctx, "p1"); err != nil || got.Visibility != "public" {
		t.Fatalf("get gov mismatch: %+v err=%v", got, err)
	}
	if pubs, err := st.ListProjectGovernance(ctx, "public", 10); err != nil || len(pubs) != 1 {
		t.Fatalf("list gov mismatch: len=%d err=%v", len(pubs), err)
	}

	// System update plans FIFO eviction and delete.
	sentinel := errors.New("upd publish failed")
	if _, err := st.CommitSystemUpdatePlanTx(ctx, SystemUpdatePlanRecord{
		ID: "upd-rb", ProjectID: "p1", TargetKind: "core", TargetVersion: "2.6.0",
		ArtifactSHA256: hexDigest, PlanSHA256: hexDigest, CreatedAt: ts, UpdatedAt: ts,
	}, func(*sql.Tx) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel, got %v", err)
	}
	for i := 0; i < MaxSystemUpdatePlans+3; i++ {
		uts := fmt.Sprintf("2026-12-25T12:%02d:%02dZ", i/60, i%60)
		if _, err := st.CommitSystemUpdatePlanTx(ctx, SystemUpdatePlanRecord{
			ID: fmt.Sprintf("upd-%03d", i), ProjectID: "p1", TargetKind: "core", TargetVersion: "2.6.0",
			TargetNodesJSON: `["n1"]`, ArtifactSHA256: hexDigest, PlanSHA256: hexDigest,
			SignatureAlg: "Ed", AutonomyTier: "TIER_3_SUPERVISED", CurrentStatus: "planned",
			CreatedAt: uts, UpdatedAt: uts,
		}, nil); err != nil {
			t.Fatalf("plan %d: %v", i, err)
		}
	}
	plans, err := st.ListSystemUpdatePlans(ctx, "p1", 500)
	if err != nil || len(plans) != MaxSystemUpdatePlans {
		t.Fatalf("expected %d plans after FIFO, got %d err=%v", MaxSystemUpdatePlans, len(plans), err)
	}
	if _, err := st.GetSystemUpdatePlan(ctx, "upd-000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected oldest plan evicted, got %v", err)
	}
	if _, err := st.CommitSystemUpdatePlanDeleteTx(ctx, "upd-202", nil); err != nil {
		t.Fatal(err)
	}

	// Verify ListAll helpers return rows cleanly.
	if allGov, err := st.ListAllProjectGovernance(ctx); err != nil || len(allGov) != 1 {
		t.Fatalf("ListAllProjectGovernance: len=%d err=%v", len(allGov), err)
	}
	if allAssign, err := st.ListAllProjectNodeAssignments(ctx); err != nil || len(allAssign) != MaxNodeAssignmentsPerProject {
		t.Fatalf("ListAllProjectNodeAssignments: len=%d err=%v", len(allAssign), err)
	}

	// Verify canary_applied plans are exempt from FIFO eviction and cap fails with ErrCapacityExceeded.
	for i := 0; i < MaxSystemUpdatePlans; i++ {
		if _, err := st.CommitSystemUpdatePlanTx(ctx, SystemUpdatePlanRecord{
			ID: fmt.Sprintf("can-%03d", i), ProjectID: "p1", TargetKind: "fleet", TargetVersion: "2.6.1",
			TargetNodesJSON: `["n1"]`, CanaryNodeID: "n1", CanaryVerified: true,
			ArtifactSHA256: hexDigest, PlanSHA256: hexDigest, SignatureAlg: "Ed",
			AutonomyTier: "TIER_3_SUPERVISED", CurrentStatus: "canary_applied",
			CreatedAt: ts, UpdatedAt: ts,
		}, nil); err != nil {
			t.Fatalf("insert canary %d: %v", i, err)
		}
	}
	if _, err := st.CommitSystemUpdatePlanTx(ctx, SystemUpdatePlanRecord{
		ID: "can-overflow", ProjectID: "p1", TargetKind: "fleet", TargetVersion: "2.6.1",
		TargetNodesJSON: `["n1"]`, CanaryNodeID: "n1", CanaryVerified: true,
		ArtifactSHA256: hexDigest, PlanSHA256: hexDigest, SignatureAlg: "Ed",
		AutonomyTier: "TIER_3_SUPERVISED", CurrentStatus: "canary_applied",
		CreatedAt: ts, UpdatedAt: ts,
	}, nil); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded when all slots are canary_applied, got %v", err)
	}
}
