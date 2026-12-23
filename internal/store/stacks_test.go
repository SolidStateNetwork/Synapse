package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func sampleStackDef(id, projectID, nodeID string) StackDefinitionRecord {
	return StackDefinitionRecord{
		ID:             id,
		ProjectID:      projectID,
		NodeID:         nodeID,
		Name:           "Stack " + id,
		Filename:       "compose.yaml",
		RepoURL:        "https://github.com/example/app.git",
		Branch:         "main",
		ComposePath:    "compose.yaml",
		CurrentStatus:  "pending",
		StatusReason:   "",
		PolicyJSON:     `{}`,
		NonSecretEnv:   map[string]string{"APP_ENV": "prod"},
		SecretKeys:     []string{"DB_PASSWORD"},
		WebhookEnabled: false,
		Source:         "core",
		CreatedAt:      "2026-12-21T10:00:00Z",
		UpdatedAt:      "2026-12-21T10:00:00Z",
	}
}

func TestMigration0013FreshUpgradeChecksumsAndForbiddenColumns(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v13-schema-and-secret-free-columns", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v13 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 13 {
			t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 13", len(applied), LatestSchemaVersion)
		}
		if applied[12].Version != 13 || applied[12].Name != "p7_stacks" {
			t.Fatalf("unexpected v13 migration metadata: %+v", applied[12])
		}

		forbidden := map[string]bool{
			"secret": true, "secrets": true, "rendered_env": true,
			"start_command": true, "rollback_cmd": true, "webhook_token": true,
			"webhook_token_sha256": true, "password": true, "token": true, "raw_key": true,
		}
		for _, tbl := range []string{"stacks_definitions", "stacks_revisions", "stacks_deployments"} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`,
				tbl,
			).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, cnt, err)
			}
			rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
			if err != nil {
				t.Fatalf("PRAGMA table_info(%s): %v", tbl, err)
			}
			for rows.Next() {
				var cid, notnull, pk int
				var name, colType string
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err != nil {
					_ = rows.Close()
					t.Fatal(err)
				}
				if forbidden[strings.ToLower(name)] {
					_ = rows.Close()
					t.Fatalf("forbidden column %q found in %s", name, tbl)
				}
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				t.Fatal(err)
			}
			_ = rows.Close()
		}

		for _, idx := range []string{
			"idx_stacks_defs_project_node",
			"idx_stacks_revs_stack_num",
			"idx_stacks_deploys_stack_created",
		} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(
				ctx,
				`SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`,
				idx,
			).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
			}
		}
	})

	t.Run("upgrade-v12-to-v13-and-checksum-immutability", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, DefaultDBFilename)
		all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		var upToV12 []Migration
		for _, m := range all {
			if m.Version <= 12 {
				upToV12 = append(upToV12, m)
			}
		}
		if len(upToV12) != 12 {
			t.Fatalf("expected 12 migrations up to v12, got %d", len(upToV12))
		}
		raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplyMigrations(ctx, raw, upToV12); err != nil {
			_ = raw.Close()
			t.Fatalf("apply 0001..0012: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `INSERT INTO projects (id, name, description, source, created_at, updated_at) VALUES ('proj-keep', 'Keep', '', 'native', '2026-12-20T00:00:00Z', '2026-12-20T00:00:00Z')`); err != nil {
			_ = raw.Close()
			t.Fatalf("seed project row: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `INSERT INTO panic_states (node_id, current_level, updated_at) VALUES ('node-keep', 'DEFCON_5', '2026-12-20T00:00:00Z')`); err != nil {
			_ = raw.Close()
			t.Fatalf("seed panic_states row: %v", err)
		}
		_ = raw.Close()
		st, err := OpenDataDir(ctx, dir)
		if err != nil {
			t.Fatalf("upgrade v12->v13: %v", err)
		}
		applied, err := st.AppliedMigrations(ctx)
		if err != nil || len(applied) != LatestSchemaVersion || applied[12].Version != 13 {
			t.Fatalf("expected %d migrations after upgrade (including v13), got len=%d err=%v", LatestSchemaVersion, len(applied), err)
		}
		var projCnt, panicCnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id='proj-keep'`).Scan(&projCnt); err != nil || projCnt != 1 {
			t.Fatalf("projects row lost after upgrade: cnt=%d err=%v", projCnt, err)
		}
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM panic_states WHERE node_id='node-keep'`).Scan(&panicCnt); err != nil || panicCnt != 1 {
			t.Fatalf("panic_states row lost after upgrade: cnt=%d err=%v", panicCnt, err)
		}
		if _, err := st.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=13`); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
		if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v13 checksum, got %v", err)
		}
	})
}

func TestStackDefinitionsCRUDWebhookAndCap(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	empty, err := st.ListStackDefinitions(ctx, "", "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty list, got %#v err=%v", empty, err)
	}

	const hashA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const hashB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	rec := sampleStackDef("alpha", "proj-1", "node-1")
	rec.WebhookEnabled = true
	rec.WebhookKeyHashSHA256 = hashA
	rec.WebhookKeyPrefix = "syn_whk_aaaa"

	if err := st.CreateStackDefinition(ctx, rec); err != nil {
		t.Fatalf("CreateStackDefinition: %v", err)
	}
	if err := st.CreateStackDefinition(ctx, rec); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateStackDefinition = %v, want ErrConflict", err)
	}

	got, err := st.GetStackDefinition(ctx, "alpha")
	if err != nil {
		t.Fatalf("GetStackDefinition: %v", err)
	}
	if got.WebhookKeyHashSHA256 != hashA || !got.WebhookEnabled || got.NonSecretEnv["APP_ENV"] != "prod" {
		t.Fatalf("unexpected fetched stack: %+v", got)
	}
	rawJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawJSON), hashA) || strings.Contains(string(rawJSON), "webhook_key_hash") {
		t.Fatalf("WebhookKeyHashSHA256 leaked into JSON: %s", string(rawJSON))
	}

	// Lookup webhook hash cases
	found, err := st.LookupStackByWebhookHash(ctx, hashA)
	if err != nil || found.ID != "alpha" {
		t.Fatalf("LookupStackByWebhookHash = %+v err=%v, want alpha", found, err)
	}
	for _, bad := range []string{"", "short", strings.ToUpper(hashA), hashB} {
		if _, err := st.LookupStackByWebhookHash(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Fatalf("LookupStackByWebhookHash(%q) = %v, want ErrNotFound", bad, err)
		}
	}

	// Disable webhook and verify lookup returns ErrNotFound
	got.WebhookEnabled = false
	got.WebhookKeyHashSHA256 = ""
	got.WebhookKeyPrefix = ""
	got.CurrentStatus = "deployed"
	got.StatusReason = "ok"
	got.UpdatedAt = "2026-12-21T10:05:00Z"
	if err := st.UpdateStackDefinition(ctx, got); err != nil {
		t.Fatalf("UpdateStackDefinition: %v", err)
	}
	if _, err := st.LookupStackByWebhookHash(ctx, hashA); !errors.Is(err, ErrNotFound) {
		t.Fatalf("disabled webhook lookup = %v, want ErrNotFound", err)
	}

	// Verify filters and UpdateStackStatus
	if err := st.UpdateStackStatus(ctx, "alpha", "degraded", "unhealthy", "2026-12-21T10:06:00Z"); err != nil {
		t.Fatalf("UpdateStackStatus: %v", err)
	}
	if err := st.UpdateStackStatus(ctx, "missing", "degraded", "x", "2026-12-21T10:06:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("UpdateStackStatus missing = %v, want ErrNotFound", err)
	}

	second := sampleStackDef("beta", "proj-2", "node-2")
	second.WebhookEnabled = true
	second.WebhookKeyHashSHA256 = hashB
	if err := st.CreateStackDefinition(ctx, second); err != nil {
		t.Fatal(err)
	}
	if items, err := st.ListStackDefinitions(ctx, "proj-1", "", 10); err != nil || len(items) != 1 || items[0].ID != "alpha" {
		t.Fatalf("filter by project = %+v err=%v", items, err)
	}
	if items, err := st.ListStackDefinitions(ctx, "", "node-2", 10); err != nil || len(items) != 1 || items[0].ID != "beta" {
		t.Fatalf("filter by node = %+v err=%v", items, err)
	}
	if items, err := st.ListStackDefinitions(ctx, "proj-1", "node-1", 999); err != nil || len(items) != 1 || items[0].CurrentStatus != "degraded" {
		t.Fatalf("filter by project+node = %+v err=%v", items, err)
	}
	// Duplicate webhook hash on update returns ErrConflict
	got.WebhookEnabled = true
	got.WebhookKeyHashSHA256 = hashB
	if err := st.UpdateStackDefinition(ctx, got); !errors.Is(err, ErrConflict) {
		t.Fatalf("UpdateStackDefinition duplicate hash = %v, want ErrConflict", err)
	}

	// Enforce MaxStackDefinitions = 200 (already have 2)
	for i := 2; i < MaxStackDefinitions; i++ {
		if err := st.CreateStackDefinition(ctx, sampleStackDef(fmt.Sprintf("cap-%03d", i), "proj-cap", "node-1")); err != nil {
			t.Fatalf("insert cap-%03d: %v", i, err)
		}
	}
	if err := st.CreateStackDefinition(ctx, sampleStackDef("cap-overflow", "proj-cap", "node-1")); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("201st stack definition = %v, want ErrCapacityExceeded", err)
	}
	if err := st.DeleteStackDefinition(ctx, "cap-002"); err != nil {
		t.Fatalf("DeleteStackDefinition: %v", err)
	}
	if err := st.CreateStackDefinition(ctx, sampleStackDef("cap-replacement", "proj-cap", "node-1")); err != nil {
		t.Fatalf("insert after delete failed: %v", err)
	}
}

func TestStackCascadeCommitMonotonicAndPruning(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.CreateStackDefinition(ctx, sampleStackDef("keep-stack", "proj-1", "node-1")); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateStackDefinition(ctx, sampleStackDef("drop-stack", "proj-1", "node-1")); err != nil {
		t.Fatal(err)
	}

	// Missing stack returns ErrNotFound
	if _, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
		StackID: "does-not-exist",
		Deployment: StackDeploymentRecord{
			ID: "dep-missing", StackID: "does-not-exist", Action: "create",
			Status: "succeeded", Actor: "admin", CreatedAt: "2026-12-21T10:00:00Z",
		},
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("CommitStackDeploymentTx missing stack = %v, want ErrNotFound", err)
	}

	// Empty lists are non-nil
	revsEmpty, err := st.ListStackRevisions(ctx, "keep-stack", 0)
	if err != nil || revsEmpty == nil || len(revsEmpty) != 0 {
		t.Fatalf("expected non-nil empty revisions, got %#v err=%v", revsEmpty, err)
	}
	depsEmpty, err := st.ListStackDeployments(ctx, "keep-stack", 0)
	if err != nil || depsEmpty == nil || len(depsEmpty) != 0 {
		t.Fatalf("expected non-nil empty deployments, got %#v err=%v", depsEmpty, err)
	}

	// Insert rev-1 and pin it as active_revision_id
	rev1ID := "rev-keep-001"
	statusDeployed := "deployed"
	reasonOK := "ok"
	res1, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
		StackID: "keep-stack",
		InsertRevision: &StackRevisionRecord{
			ID: rev1ID, ComposeText: "services:\n  web:\n    image: nginx:1.27\n",
			NormalizedSHA256: strings.Repeat("1", 64), EnvSHA256: strings.Repeat("2", 64),
			EnvScrubbedPreview: "APP_ENV=\"prod\"\n", InjectedSecretKeys: []string{"DB_PASSWORD"},
			RequiredAutonomyTier: "TIER_2_WORKSPACE_JAIL", CreatedBy: "admin", CreatedAt: "2026-12-21T10:00:00Z",
		},
		ActiveRevisionID: &rev1ID, CurrentStatus: &statusDeployed, StatusReason: &reasonOK,
		Deployment: StackDeploymentRecord{
			ID: "dep-keep-001", Action: "create", Status: "succeeded", Actor: "admin",
			AutonomyTier: "TIER_2_WORKSPACE_JAIL", CheckpointID: "chk-001",
			Summary: "initial deploy", CreatedAt: "2026-12-21T10:00:00Z",
		},
		UpdatedAt: "2026-12-21T10:00:00Z",
	})
	if err != nil {
		t.Fatalf("commit rev 1: %v", err)
	}
	if res1.Revision == nil || res1.Revision.RevisionNumber != 1 || res1.Definition.ActiveRevisionID != rev1ID {
		t.Fatalf("unexpected rev1 result: %+v", res1)
	}

	// Push 54 more revisions while keeping rev-1 pinned as active_revision_id
	for i := 2; i <= 55; i++ {
		revID := fmt.Sprintf("rev-keep-%03d", i)
		ts := fmt.Sprintf("2026-12-21T10:%02d:00Z", i%60)
		res, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
			StackID: "keep-stack",
			InsertRevision: &StackRevisionRecord{
				ID:                   revID,
				ComposeText:          fmt.Sprintf("services:\n  web:\n    image: nginx:1.%d\n", i),
				RequiredAutonomyTier: "TIER_2_WORKSPACE_JAIL",
				CreatedBy:            "admin",
				CreatedAt:            ts,
			},
			Deployment: StackDeploymentRecord{
				ID:           fmt.Sprintf("dep-keep-%03d", i),
				Action:       "update",
				Status:       "succeeded",
				Actor:        "admin",
				AutonomyTier: "TIER_2_WORKSPACE_JAIL",
				CreatedAt:    ts,
			},
			UpdatedAt: ts,
		})
		if err != nil {
			t.Fatalf("commit rev %d: %v", i, err)
		}
		if res.Revision.RevisionNumber != i {
			t.Fatalf("rev %d got RevisionNumber=%d", i, res.Revision.RevisionNumber)
		}
	}

	revs, err := st.ListStackRevisions(ctx, "keep-stack", 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != MaxRevisionsPerStack {
		t.Fatalf("retained revisions = %d, want %d", len(revs), MaxRevisionsPerStack)
	}
	if _, err := st.GetStackRevision(ctx, "keep-stack", rev1ID); err != nil {
		t.Fatalf("active_revision_id %s was pruned: %v", rev1ID, err)
	}
	if revs[0].RevisionNumber != 55 {
		t.Fatalf("highest retained revision_number = %d, want 55", revs[0].RevisionNumber)
	}

	// Push 150 more deployment-only rows (total 205 -> pruned to 200)
	for i := 56; i <= 205; i++ {
		ts := fmt.Sprintf("2026-12-21T11:%02d:%02dZ", (i/60)%60, i%60)
		if _, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
			StackID: "keep-stack",
			Deployment: StackDeploymentRecord{
				ID:           fmt.Sprintf("dep-keep-%03d", i),
				Action:       "redeploy",
				Status:       "succeeded",
				Actor:        "admin",
				AutonomyTier: "TIER_2_WORKSPACE_JAIL",
				CreatedAt:    ts,
			},
			UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("commit deploy %d: %v", i, err)
		}
	}
	deps, err := st.ListStackDeployments(ctx, "keep-stack", 500)
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != MaxDeploymentsPerStack {
		t.Fatalf("retained deployments = %d, want %d", len(deps), MaxDeploymentsPerStack)
	}
	if deps[0].ID != "dep-keep-205" {
		t.Fatalf("newest deployment = %s, want dep-keep-205", deps[0].ID)
	}

	// Next revision after pruning still gets revision_number 56
	res56, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
		StackID: "keep-stack",
		InsertRevision: &StackRevisionRecord{
			ID:                   "rev-keep-056",
			ComposeText:          "services:\n  web:\n    image: nginx:1.27\n",
			RequiredAutonomyTier: "TIER_2_WORKSPACE_JAIL",
			CreatedBy:            "admin",
			CreatedAt:            "2026-12-21T12:00:00Z",
		},
		Deployment: StackDeploymentRecord{
			ID:        "dep-keep-206",
			Action:    "update",
			Status:    "succeeded",
			Actor:     "admin",
			CreatedAt: "2026-12-21T12:00:00Z",
		},
		UpdatedAt: "2026-12-21T12:00:00Z",
	})
	if err != nil || res56.Revision.RevisionNumber != 56 {
		t.Fatalf("expected monotonic revision 56, got %+v err=%v", res56.Revision, err)
	}

	// FK cascade delete test on drop-stack
	if _, err := st.CommitStackDeploymentTx(ctx, CommitStackDeploymentInput{
		StackID: "drop-stack",
		InsertRevision: &StackRevisionRecord{
			ID:                   "rev-drop-001",
			ComposeText:          "services:\n  api:\n    image: alpine:3.20\n",
			RequiredAutonomyTier: "TIER_2_WORKSPACE_JAIL",
			CreatedBy:            "admin",
			CreatedAt:            "2026-12-21T12:01:00Z",
		},
		Deployment: StackDeploymentRecord{
			ID:        "dep-drop-001",
			Action:    "create",
			Status:    "succeeded",
			Actor:     "admin",
			CreatedAt: "2026-12-21T12:01:00Z",
		},
		UpdatedAt: "2026-12-21T12:01:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteStackDefinition(ctx, "drop-stack"); err != nil {
		t.Fatal(err)
	}
	var dropRevs, dropDeps int
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM stacks_revisions WHERE stack_id='drop-stack'`).Scan(&dropRevs); err != nil || dropRevs != 0 {
		t.Fatalf("expected 0 cascaded revisions, got %d err=%v", dropRevs, err)
	}
	if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM stacks_deployments WHERE stack_id='drop-stack'`).Scan(&dropDeps); err != nil || dropDeps != 0 {
		t.Fatalf("expected 0 cascaded deployments, got %d err=%v", dropDeps, err)
	}
	keepRevs, err := st.ListStackRevisions(ctx, "keep-stack", 500)
	if err != nil || len(keepRevs) != MaxRevisionsPerStack {
		t.Fatalf("keep-stack revisions unexpectedly altered: len=%d err=%v", len(keepRevs), err)
	}
}
