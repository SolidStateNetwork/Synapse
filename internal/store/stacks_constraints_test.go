package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestStackCheckConstraints(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.CreateStackDefinition(ctx, sampleStackDef("chk-stack", "proj-1", "node-1")); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		sql  string
	}{
		{"bad-status", `INSERT INTO stacks_definitions (id,project_id,node_id,name,current_status,created_at,updated_at) VALUES ('s1','p','n','x','running','t','t')`},
		{"bad-webhook-enabled", `INSERT INTO stacks_definitions (id,project_id,node_id,name,webhook_enabled,created_at,updated_at) VALUES ('s2','p','n','x',2,'t','t')`},
		{"bad-webhook-hash-upper", `INSERT INTO stacks_definitions (id,project_id,node_id,name,webhook_key_hash_sha256,created_at,updated_at) VALUES ('s3','p','n','x','` + strings.Repeat("A", 64) + `','t','t')`},
		{"bad-webhook-hash-short", `INSERT INTO stacks_definitions (id,project_id,node_id,name,webhook_key_hash_sha256,created_at,updated_at) VALUES ('s4','p','n','x','deadbeef','t','t')`},
		{"bad-source", `INSERT INTO stacks_definitions (id,project_id,node_id,name,source,created_at,updated_at) VALUES ('s5','p','n','x','unknown','t','t')`},
		{"bad-rev-number", `INSERT INTO stacks_revisions (id,stack_id,revision_number,compose_text,required_autonomy_tier,created_by,created_at) VALUES ('r1','chk-stack',0,'x','TIER_2_WORKSPACE_JAIL','a','t')`},
		{"bad-rev-tier", `INSERT INTO stacks_revisions (id,stack_id,revision_number,compose_text,required_autonomy_tier,created_by,created_at) VALUES ('r2','chk-stack',1,'x','TIER_1_UNLEASHED','a','t')`},
		{"bad-deploy-action", `INSERT INTO stacks_deployments (id,stack_id,action,status,actor,created_at) VALUES ('d1','chk-stack','boom','succeeded','a','t')`},
		{"bad-deploy-status", `INSERT INTO stacks_deployments (id,stack_id,action,status,actor,created_at) VALUES ('d2','chk-stack','create','pending','a','t')`},
		{"bad-deploy-tier", `INSERT INTO stacks_deployments (id,stack_id,action,status,actor,autonomy_tier,created_at) VALUES ('d3','chk-stack','create','succeeded','a','INVALID','t')`},
		{"bad-deploy-env-changed", `INSERT INTO stacks_deployments (id,stack_id,action,status,actor,env_changed,created_at) VALUES ('d4','chk-stack','create','succeeded','a',2,'t')`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := st.WriterDB().ExecContext(ctx, tc.sql); err == nil {
				t.Fatalf("expected CHECK constraint failure for %s", tc.name)
			}
		})
	}
}

func TestStackStoreEdgeAndClosedDBPaths(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	const hashDup = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	a := sampleStackDef("dup-a", "p", "n")
	a.WebhookEnabled = true
	a.WebhookKeyHashSHA256 = hashDup
	if err := st.CreateStackDefinition(ctx, a); err != nil {
		t.Fatal(err)
	}
	b := sampleStackDef("dup-b", "p", "n")
	b.WebhookEnabled = true
	b.WebhookKeyHashSHA256 = hashDup
	if err := st.CreateStackDefinition(ctx, b); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate webhook hash on create = %v, want ErrConflict", err)
	}
	if _, err := st.GetStackRevision(ctx, "dup-a", "missing-rev"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing GetStackRevision = %v, want ErrNotFound", err)
	}
	if _, err := st.GetStackDefinition(ctx, "missing-stack"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing GetStackDefinition = %v, want ErrNotFound", err)
	}
	// Trigger revision pruning without active_revision_id pinned
	for i := 1; i <= MaxRevisionsPerStack+2; i++ {
		revID := "unpin-rev-" + strings.Repeat("a", 1) + string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/10))) + string(rune('0'+(i%10)))
		if _, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
			StackID: "dup-a",
			InsertRevision: &StackRevisionRecord{
				ID: revID, ComposeText: "services:\n  web:\n    image: nginx:1.27\n",
				RequiredAutonomyTier: "TIER_2_WORKSPACE_JAIL", CreatedBy: "admin", CreatedAt: "2026-12-21T10:00:00Z",
			},
			Deployment: StackDeploymentRecord{
				ID: "dep-" + revID, Action: "update", Status: "succeeded", Actor: "admin", CreatedAt: "2026-12-21T10:00:00Z",
			},
			UpdatedAt: "2026-12-21T10:00:00Z",
		}); err != nil {
			t.Fatal(err)
		}
	}
	revs, err := st.ListStackRevisions(ctx, "dup-a", 500)
	if err != nil || len(revs) != MaxRevisionsPerStack {
		t.Fatalf("unpinned pruning = %d err=%v, want %d", len(revs), err, MaxRevisionsPerStack)
	}

	// Duplicate revision ID & deployment ID conflict paths
	if _, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
		StackID: "dup-a",
		InsertRevision: &StackRevisionRecord{
			ID: revs[0].ID, ComposeText: "x", RequiredAutonomyTier: "TIER_2_WORKSPACE_JAIL", CreatedBy: "a", CreatedAt: "t",
		},
		Deployment: StackDeploymentRecord{ID: "dep-conflict-rev", Action: "update", Status: "succeeded", Actor: "a", CreatedAt: "t"},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate revision ID = %v, want ErrConflict", err)
	}
	if _, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
		StackID:    "dup-a",
		Deployment: StackDeploymentRecord{ID: "dep-" + revs[0].ID, Action: "redeploy", Status: "succeeded", Actor: "a", CreatedAt: "t"},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate deployment ID = %v, want ErrConflict", err)
	}

	// Minimal defaults path (exercises defaultIfEmpty and nil map/slice encoding)
	minRec := StackDefinitionRecord{ID: "min-defaults", ProjectID: "p", NodeID: "n", Name: "M", CreatedAt: "t", UpdatedAt: "t"}
	if err := st.CreateStackDefinition(ctx, minRec); err != nil {
		t.Fatalf("minimal CreateStackDefinition: %v", err)
	}
	gotMin, err := st.GetStackDefinition(ctx, "min-defaults")
	if err != nil || gotMin.Filename != "compose.yaml" || gotMin.Branch != "main" || gotMin.CurrentStatus != "pending" || gotMin.Source != "core" {
		t.Fatalf("unexpected defaults: %+v err=%v", gotMin, err)
	}
	if err := st.UpdateStackDefinition(ctx, StackDefinitionRecord{ID: "missing-upd", ProjectID: "p", NodeID: "n", Name: "X", UpdatedAt: "t"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateStackDefinition missing = %v, want ErrNotFound", err)
	}
	if err := st.DeleteStackDefinition(ctx, "missing-del"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("DeleteStackDefinition missing = %v, want ErrNotFound", err)
	}

	// Closed DB error handling across all store helpers
	_ = st.Close()
	if err := st.CreateStackDefinition(ctx, sampleStackDef("closed", "p", "n")); err == nil {
		t.Fatal("expected error on closed CreateStackDefinition")
	}
	if _, err := st.GetStackDefinition(ctx, "dup-a"); err == nil {
		t.Fatal("expected error on closed GetStackDefinition")
	}
	if err := st.UpdateStackDefinition(ctx, a); err == nil {
		t.Fatal("expected error on closed UpdateStackDefinition")
	}
	if err := st.UpdateStackStatus(ctx, "dup-a", "deployed", "ok", "t"); err == nil {
		t.Fatal("expected error on closed UpdateStackStatus")
	}
	if err := st.DeleteStackDefinition(ctx, "dup-a"); err == nil {
		t.Fatal("expected error on closed DeleteStackDefinition")
	}
	if _, err := st.ListStackDefinitions(ctx, "p", "n", 10); err == nil {
		t.Fatal("expected error on closed ListStackDefinitions")
	}
	if _, err := st.LookupStackByWebhookHash(ctx, hashDup); err == nil {
		t.Fatal("expected error on closed LookupStackByWebhookHash")
	}
	if _, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{StackID: "dup-a"}); err == nil {
		t.Fatal("expected error on closed CommitStackDeploymentTx")
	}
	if _, err := st.GetStackRevision(ctx, "dup-a", "r"); err == nil {
		t.Fatal("expected error on closed GetStackRevision")
	}
	if _, err := st.ListStackRevisions(ctx, "dup-a", 10); err == nil {
		t.Fatal("expected error on closed ListStackRevisions")
	}
	if _, err := st.ListStackDeployments(ctx, "dup-a", 10); err == nil {
		t.Fatal("expected error on closed ListStackDeployments")
	}
}
