package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func sampleDeployPipeline(id, projectID, env string) DeployPipelineRecord {
	return DeployPipelineRecord{
		ID:                    id,
		ProjectID:             projectID,
		Name:                  "Pipeline " + id,
		Environment:           env,
		Strategy:              "canary",
		TargetNodes:           []string{"node-1", "node-2"},
		CanaryNodes:           []string{"node-1"},
		CanaryCount:           1,
		CanaryProbeJSON:       `{"url":"http://127.0.0.1:8080/healthz","method":"GET","expected_status":200}`,
		AutoRollback:          true,
		RequireTopologyVerify: false,
		CurrentStatus:         "idle",
		CreatedAt:             "2026-12-22T10:00:00Z",
		UpdatedAt:             "2026-12-22T10:00:00Z",
	}
}

func TestMigration0014FreshUpgradeChecksumsAndForbiddenColumns(t *testing.T) {
	ctx := context.Background()

	t.Run("fresh-v14-schema-and-secret-free-columns", func(t *testing.T) {
		st, err := OpenDataDir(ctx, t.TempDir())
		if err != nil {
			t.Fatalf("open fresh v14 store: %v", err)
		}
		defer st.Close()

		applied, err := st.AppliedMigrations(ctx)
		if err != nil {
			t.Fatalf("AppliedMigrations: %v", err)
		}
		if len(applied) != LatestSchemaVersion || LatestSchemaVersion < 14 {
			t.Fatalf("applied=%d LatestSchemaVersion=%d, want >= 14", len(applied), LatestSchemaVersion)
		}
		if applied[13].Version != 14 || applied[13].Name != "p7_deploy" {
			t.Fatalf("unexpected v14 migration metadata: %+v", applied[13])
		}

		forbidden := map[string]bool{
			"secret": true, "secrets": true, "signing_key": true, "signing_key_b64": true,
			"bundle_signature": true, "rollback_cmd": true, "raw_key": true,
			"password": true, "token": true, "api_key": true, "rendered_env": true,
		}
		for _, tbl := range []string{"deploy_pipelines", "deploy_releases", "deploy_canary_checks", "deploy_rollbacks"} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected table %s, count=%d err=%v", tbl, cnt, err)
			}
			rows, err := st.ReaderDB().QueryContext(ctx, `PRAGMA table_info(`+tbl+`)`)
			if err != nil {
				t.Fatal(err)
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
			_ = rows.Close()
		}

		for _, idx := range []string{
			"idx_deploy_pipelines_project_env",
			"idx_deploy_releases_pipeline_num",
			"idx_deploy_canary_pipeline_time",
			"idx_deploy_rollbacks_pipeline_time",
		} {
			var cnt int
			if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='index' AND name=?`, idx).Scan(&cnt); err != nil || cnt != 1 {
				t.Fatalf("expected index %s, count=%d err=%v", idx, cnt, err)
			}
		}
	})

	t.Run("upgrade-v13-to-v14-and-checksum-immutability", func(t *testing.T) {
		dir := t.TempDir()
		dbPath := filepath.Join(dir, DefaultDBFilename)
		all, err := LoadMigrationsFromFS(embeddedMigrationsFS, "migrations")
		if err != nil {
			t.Fatal(err)
		}
		var upToV13 []Migration
		for _, m := range all {
			if m.Version <= 13 {
				upToV13 = append(upToV13, m)
			}
		}
		if len(upToV13) != 13 {
			t.Fatalf("expected 13 migrations up to v13, got %d", len(upToV13))
		}
		raw, err := sql.Open("sqlite", buildFileSQLiteDSN(dbPath, true))
		if err != nil {
			t.Fatal(err)
		}
		if err := ApplyMigrations(ctx, raw, upToV13); err != nil {
			_ = raw.Close()
			t.Fatalf("apply 0001..0013: %v", err)
		}
		if _, err := raw.ExecContext(ctx, `INSERT INTO projects (id, name, description, source, created_at, updated_at) VALUES ('proj-keep', 'Keep', '', 'native', '2026-12-22T00:00:00Z', '2026-12-22T00:00:00Z')`); err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
		if _, err := raw.ExecContext(ctx, `INSERT INTO stacks_definitions (id, project_id, node_id, name, created_at, updated_at) VALUES ('stack-keep', 'proj-keep', 'node-1', 'Keep', '2026-12-22T00:00:00Z', '2026-12-22T00:00:00Z')`); err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
		_ = raw.Close()

		st, err := OpenDataDir(ctx, dir)
		if err != nil {
			t.Fatalf("upgrade v13->v14: %v", err)
		}
		applied, err := st.AppliedMigrations(ctx)
		if err != nil || len(applied) != LatestSchemaVersion || applied[13].Version != 14 {
			t.Fatalf("expected %d migrations after upgrade, got len=%d err=%v", LatestSchemaVersion, len(applied), err)
		}
		var projCnt, stackCnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE id='proj-keep'`).Scan(&projCnt); err != nil || projCnt != 1 {
			t.Fatalf("projects row lost after upgrade: cnt=%d err=%v", projCnt, err)
		}
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM stacks_definitions WHERE id='stack-keep'`).Scan(&stackCnt); err != nil || stackCnt != 1 {
			t.Fatalf("stacks_definitions row lost after upgrade: cnt=%d err=%v", stackCnt, err)
		}
		if _, err := st.WriterDB().ExecContext(ctx, `UPDATE schema_migrations SET checksum='0000000000000000000000000000000000000000000000000000000000000000' WHERE version=14`); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
		if _, err := OpenDataDir(ctx, dir); !errors.Is(err, ErrMigrationChecksumMismatch) {
			t.Fatalf("expected ErrMigrationChecksumMismatch on tampered v14 checksum, got %v", err)
		}
	})
}

func TestDeployPipelinesCRUDFiltersAndCap(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	empty, err := st.ListDeployPipelines(ctx, "", "", 0)
	if err != nil || empty == nil || len(empty) != 0 {
		t.Fatalf("expected non-nil empty list, got %#v err=%v", empty, err)
	}
	p1 := sampleDeployPipeline("pipe-a", "proj-1", "staging")
	if err := st.CreateDeployPipeline(ctx, p1); err != nil {
		t.Fatalf("CreateDeployPipeline: %v", err)
	}
	if err := st.CreateDeployPipeline(ctx, p1); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate CreateDeployPipeline = %v, want ErrConflict", err)
	}
	got, err := st.GetDeployPipeline(ctx, "pipe-a")
	if err != nil || got.Name != p1.Name || len(got.TargetNodes) != 2 || len(got.CanaryNodes) != 1 || !got.AutoRollback {
		t.Fatalf("GetDeployPipeline = %+v err=%v", got, err)
	}
	if _, err := st.GetDeployPipeline(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing GetDeployPipeline = %v, want ErrNotFound", err)
	}
	got.Name = "Updated"
	got.Environment = "prod"
	got.RequireTopologyVerify = true
	got.UpdatedAt = "2026-12-22T10:05:00Z"
	if err := st.UpdateDeployPipeline(ctx, got); err != nil {
		t.Fatalf("UpdateDeployPipeline: %v", err)
	}
	if err := st.UpdateDeployPipelineStatus(ctx, "pipe-a", "healthy", "canary_healthy", "2026-12-22T10:06:00Z"); err != nil {
		t.Fatalf("UpdateDeployPipelineStatus: %v", err)
	}
	if err := st.UpdateDeployPipelineStatus(ctx, "missing", "failed", "x", "2026-12-22T10:06:00Z"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing UpdateDeployPipelineStatus = %v, want ErrNotFound", err)
	}

	p2 := sampleDeployPipeline("pipe-b", "proj-2", "dev")
	if err := st.CreateDeployPipeline(ctx, p2); err != nil {
		t.Fatal(err)
	}
	if items, err := st.ListDeployPipelines(ctx, "proj-1", "", 10); err != nil || len(items) != 1 || items[0].ID != "pipe-a" {
		t.Fatalf("filter project = %+v err=%v", items, err)
	}
	if items, err := st.ListDeployPipelines(ctx, "", "dev", 10); err != nil || len(items) != 1 || items[0].ID != "pipe-b" {
		t.Fatalf("filter env = %+v err=%v", items, err)
	}
	if items, err := st.ListDeployPipelines(ctx, "proj-1", "prod", 999); err != nil || len(items) != 1 || items[0].CurrentStatus != "healthy" {
		t.Fatalf("filter project+env = %+v err=%v", items, err)
	}

	for i := 2; i < MaxDeployPipelines; i++ {
		if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline(fmt.Sprintf("cap-%03d", i), "proj-cap", "dev")); err != nil {
			t.Fatalf("insert cap-%03d: %v", i, err)
		}
	}
	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("cap-overflow", "proj-cap", "dev")); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("201st pipeline = %v, want ErrCapacityExceeded", err)
	}
	if err := st.DeleteDeployPipeline(ctx, "cap-002"); err != nil {
		t.Fatalf("DeleteDeployPipeline: %v", err)
	}
	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("cap-replacement", "proj-cap", "dev")); err != nil {
		t.Fatalf("insert after delete failed: %v", err)
	}
}

func TestDeployCommitMonotonicDualPinPruningAndCascade(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("keep-pipe", "proj-1", "staging")); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("drop-pipe", "proj-1", "staging")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{PipelineID: "missing"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing pipeline commit = %v, want ErrNotFound", err)
	}
	if rels, err := st.ListDeployReleases(ctx, "keep-pipe", 0); err != nil || rels == nil || len(rels) != 0 {
		t.Fatalf("expected non-nil empty releases, got %#v err=%v", rels, err)
	}
	if checks, err := st.ListDeployCanaryChecks(ctx, "keep-pipe", 0); err != nil || checks == nil || len(checks) != 0 {
		t.Fatalf("expected non-nil empty checks, got %#v err=%v", checks, err)
	}
	if rbs, err := st.ListDeployRollbacks(ctx, "keep-pipe", 0); err != nil || rbs == nil || len(rbs) != 0 {
		t.Fatalf("expected non-nil empty rollbacks, got %#v err=%v", rbs, err)
	}

	shaA := strings.Repeat("a", 64)
	shaB := strings.Repeat("b", 64)
	rel1ID, rel2ID := "rel-001", "rel-002"
	statusHealthy, reasonOK := "healthy", "ok"
	res1, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID:             "keep-pipe",
		ActiveReleaseID:        &rel1ID,
		LastKnownGoodReleaseID: &rel1ID,
		CurrentStatus:          &statusHealthy,
		StatusReason:           &reasonOK,
		InsertRelease: &DeployReleaseRecord{
			ID: rel1ID, ArtifactRef: "oci://registry.example/app:v1", ArtifactSHA256: shaA,
			Status: "promoted", AutonomyTier: "TIER_2_WORKSPACE_JAIL", Actor: "admin",
			CreatedAt: "2026-12-22T10:00:00Z", UpdatedAt: "2026-12-22T10:00:00Z",
		},
		InsertCanaryCheck: &DeployCanaryCheckRecord{
			ID: "chk-001", Passed: true, SamplesAttempted: 1, SamplesPassed: 1,
			LastStatusCode: 200, CheckedAt: "2026-12-22T10:00:00Z",
		},
		UpdatedAt: "2026-12-22T10:00:00Z",
	})
	if err != nil || res1.Release == nil || res1.Release.ReleaseNumber != 1 || res1.CanaryCheck == nil || res1.CanaryCheck.ReleaseID != rel1ID {
		t.Fatalf("commit rel-001 = %+v err=%v", res1, err)
	}

	// Pin rel-002 as active while keeping rel-001 as last_known_good_release_id.
	res2, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID:      "keep-pipe",
		ActiveReleaseID: &rel2ID,
		InsertRelease: &DeployReleaseRecord{
			ID: rel2ID, ArtifactRef: "oci://registry.example/app:v2", ArtifactSHA256: shaB,
			Status: "rolled_back", AutonomyTier: "TIER_2_WORKSPACE_JAIL", Actor: "admin",
			CreatedAt: "2026-12-22T10:01:00Z", UpdatedAt: "2026-12-22T10:01:00Z",
		},
		InsertRollback: &DeployRollbackRecord{
			ID: "rb-001", ToReleaseID: rel1ID, ToArtifactSHA256: shaA,
			TriggerKind: "auto_canary", Reason: "unexpected_status", Actor: "admin",
			Status: "succeeded", CreatedAt: "2026-12-22T10:01:00Z",
		},
		UpdatedAt: "2026-12-22T10:01:00Z",
	})
	if err != nil || res2.Release.ReleaseNumber != 2 || res2.Rollback == nil || res2.Rollback.FromReleaseID != rel2ID {
		t.Fatalf("commit rel-002 = %+v err=%v", res2, err)
	}

	for i := 3; i <= 106; i++ {
		ts := fmt.Sprintf("2026-12-22T10:%02d:%02dZ", (i/60)%60, i%60)
		res, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
			PipelineID: "keep-pipe",
			InsertRelease: &DeployReleaseRecord{
				ID: fmt.Sprintf("rel-%03d", i), ArtifactRef: fmt.Sprintf("oci://registry.example/app:v%d", i),
				ArtifactSHA256: shaB, Status: "failed", Actor: "admin", CreatedAt: ts, UpdatedAt: ts,
			},
			UpdatedAt: ts,
		})
		if err != nil || res.Release.ReleaseNumber != i {
			t.Fatalf("commit rel-%03d = %+v err=%v", i, res, err)
		}
	}
	rels, err := st.ListDeployReleases(ctx, "keep-pipe", 500)
	if err != nil || len(rels) != MaxReleasesPerPipeline {
		t.Fatalf("retained releases = %d err=%v, want %d", len(rels), err, MaxReleasesPerPipeline)
	}
	if _, err := st.GetDeployRelease(ctx, "keep-pipe", rel1ID); err != nil {
		t.Fatalf("last_known_good_release_id %s was pruned: %v", rel1ID, err)
	}
	if _, err := st.GetDeployRelease(ctx, "keep-pipe", rel2ID); err != nil {
		t.Fatalf("active_release_id %s was pruned: %v", rel2ID, err)
	}
	if rels[0].ReleaseNumber != 106 {
		t.Fatalf("newest release_number = %d, want 106", rels[0].ReleaseNumber)
	}
	res107, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID: "keep-pipe",
		InsertRelease: &DeployReleaseRecord{
			ID: "rel-107", ArtifactRef: "oci://registry.example/app:v107", ArtifactSHA256: shaB,
			Status: "failed", Actor: "admin", CreatedAt: "2026-12-22T12:00:00Z", UpdatedAt: "2026-12-22T12:00:00Z",
		},
		UpdatedAt: "2026-12-22T12:00:00Z",
	})
	if err != nil || res107.Release.ReleaseNumber != 107 {
		t.Fatalf("expected monotonic release 107, got %+v err=%v", res107.Release, err)
	}

	// FIFO pruning for canary checks and rollbacks (205 -> 200).
	for i := 2; i <= 205; i++ {
		ts := fmt.Sprintf("2026-12-22T13:%02d:%02dZ", (i/60)%60, i%60)
		if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
			PipelineID: "keep-pipe",
			InsertCanaryCheck: &DeployCanaryCheckRecord{
				ID: fmt.Sprintf("chk-%03d", i), Passed: true, SamplesAttempted: 1, SamplesPassed: 1,
				LastStatusCode: 200, CheckedAt: ts,
			},
			InsertRollback: &DeployRollbackRecord{
				ID: fmt.Sprintf("rb-%03d", i), ToReleaseID: rel1ID, ToArtifactSHA256: shaA,
				TriggerKind: "manual", Actor: "admin", Status: "succeeded", CreatedAt: ts,
			},
			UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("fifo insert %d: %v", i, err)
		}
	}
	checks, err := st.ListDeployCanaryChecks(ctx, "keep-pipe", 500)
	if err != nil || len(checks) != MaxCanaryChecksPerPipeline || checks[0].ID != "chk-205" {
		t.Fatalf("canary checks len=%d top=%v err=%v", len(checks), checks, err)
	}
	rbs, err := st.ListDeployRollbacks(ctx, "keep-pipe", 500)
	if err != nil || len(rbs) != MaxRollbacksPerPipeline || rbs[0].ID != "rb-205" {
		t.Fatalf("rollbacks len=%d top=%v err=%v", len(rbs), rbs, err)
	}

	// Cascade delete on drop-pipe leaves keep-pipe intact.
	if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID: "drop-pipe",
		InsertRelease: &DeployReleaseRecord{
			ID: "rel-drop-1", ArtifactRef: "oci://registry.example/drop:v1", ArtifactSHA256: shaA,
			Status: "promoted", Actor: "admin", CreatedAt: "2026-12-22T14:00:00Z", UpdatedAt: "2026-12-22T14:00:00Z",
		},
		InsertCanaryCheck: &DeployCanaryCheckRecord{
			ID: "chk-drop-1", Passed: true, LastStatusCode: 200, CheckedAt: "2026-12-22T14:00:00Z",
		},
		InsertRollback: &DeployRollbackRecord{
			ID: "rb-drop-1", ToReleaseID: "rel-drop-1", ToArtifactSHA256: shaA,
			TriggerKind: "manual", Actor: "admin", Status: "succeeded", CreatedAt: "2026-12-22T14:00:00Z",
		},
		UpdatedAt: "2026-12-22T14:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteDeployPipeline(ctx, "drop-pipe"); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"deploy_releases", "deploy_canary_checks", "deploy_rollbacks"} {
		var cnt int
		if err := st.ReaderDB().QueryRowContext(ctx, `SELECT count(*) FROM `+tbl+` WHERE pipeline_id='drop-pipe'`).Scan(&cnt); err != nil || cnt != 0 {
			t.Fatalf("expected 0 cascaded rows in %s, got %d err=%v", tbl, cnt, err)
		}
	}
}

func TestDeployCheckConstraintsAndClosedDBErrors(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("chk-pipe", "proj-1", "dev")); err != nil {
		t.Fatal(err)
	}
	shaA := strings.Repeat("a", 64)
	badSQLs := []string{
		`INSERT INTO deploy_pipelines (id,project_id,name,environment,strategy,created_at,updated_at) VALUES ('bad-env','p','n','qa','canary','t','t')`,
		`INSERT INTO deploy_pipelines (id,project_id,name,environment,strategy,created_at,updated_at) VALUES ('bad-strat','p','n','dev','bluegreen','t','t')`,
		`INSERT INTO deploy_pipelines (id,project_id,name,environment,strategy,canary_count,created_at,updated_at) VALUES ('bad-cnt','p','n','dev','canary',-1,'t','t')`,
		`INSERT INTO deploy_pipelines (id,project_id,name,environment,strategy,current_status,created_at,updated_at) VALUES ('bad-st','p','n','dev','canary','unknown','t','t')`,
		`INSERT INTO deploy_releases (id,pipeline_id,release_number,artifact_ref,artifact_sha256,status,actor,created_at,updated_at) VALUES ('br1','chk-pipe',0,'ref','` + shaA + `','planned','a','t','t')`,
		`INSERT INTO deploy_releases (id,pipeline_id,release_number,artifact_ref,artifact_sha256,status,actor,created_at,updated_at) VALUES ('br2','chk-pipe',1,'ref','UPPER` + shaA[5:] + `','planned','a','t','t')`,
		`INSERT INTO deploy_releases (id,pipeline_id,release_number,artifact_ref,artifact_sha256,status,autonomy_tier,actor,created_at,updated_at) VALUES ('br3','chk-pipe',1,'ref','` + shaA + `','planned','TIER_1_UNLEASHED','a','t','t')`,
		`INSERT INTO deploy_canary_checks (id,pipeline_id,passed,last_status_code,recommend_rollback,checked_at) VALUES ('bc1','chk-pipe',1,600,0,'t')`,
		`INSERT INTO deploy_canary_checks (id,pipeline_id,passed,max_observed_latency_ms,recommend_rollback,checked_at) VALUES ('bc2','chk-pipe',1,-5,0,'t')`,
		`INSERT INTO deploy_rollbacks (id,pipeline_id,to_release_id,to_artifact_sha256,trigger_kind,actor,status,created_at) VALUES ('bk1','chk-pipe','r1','badsha','manual','a','succeeded','t')`,
		`INSERT INTO deploy_rollbacks (id,pipeline_id,to_release_id,to_artifact_sha256,trigger_kind,actor,status,created_at) VALUES ('bk2','chk-pipe','r1','` + shaA + `','invalid','a','succeeded','t')`,
		`INSERT INTO deploy_rollbacks (id,pipeline_id,to_release_id,to_artifact_sha256,trigger_kind,actor,status,created_at) VALUES ('bk3','chk-pipe','r1','` + shaA + `','manual','a','pending','t')`,
	}
	for i, q := range badSQLs {
		if _, err := st.WriterDB().ExecContext(ctx, q); err == nil {
			t.Fatalf("constraint query %d unexpectedly succeeded: %s", i, q)
		}
	}
	_ = st.Close()
	if _, err := st.GetDeployPipeline(ctx, "chk-pipe"); err == nil {
		t.Fatal("expected closed DB error on GetDeployPipeline")
	}
	if _, err := st.ListDeployPipelines(ctx, "", "", 10); err == nil {
		t.Fatal("expected closed DB error on ListDeployPipelines")
	}
	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("closed-p", "proj-1", "dev")); err == nil {
		t.Fatal("expected closed DB error on CreateDeployPipeline")
	}
	if err := st.UpdateDeployPipeline(ctx, sampleDeployPipeline("chk-pipe", "proj-1", "dev")); err == nil {
		t.Fatal("expected closed DB error on UpdateDeployPipeline")
	}
	if err := st.UpdateDeployPipelineStatus(ctx, "chk-pipe", "failed", "x", "t"); err == nil {
		t.Fatal("expected closed DB error on UpdateDeployPipelineStatus")
	}
	if err := st.DeleteDeployPipeline(ctx, "chk-pipe"); err == nil {
		t.Fatal("expected closed DB error on DeleteDeployPipeline")
	}
	if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{PipelineID: "chk-pipe"}); err == nil {
		t.Fatal("expected closed DB error on CommitDeployOutcomeTx")
	}
	if _, err := st.GetDeployRelease(ctx, "chk-pipe", "r1"); err == nil {
		t.Fatal("expected closed DB error on GetDeployRelease")
	}
	if _, err := st.ListDeployReleases(ctx, "chk-pipe", 10); err == nil {
		t.Fatal("expected closed DB error on ListDeployReleases")
	}
	if _, err := st.ListDeployCanaryChecks(ctx, "chk-pipe", 10); err == nil {
		t.Fatal("expected closed DB error on ListDeployCanaryChecks")
	}
	if _, err := st.ListDeployRollbacks(ctx, "chk-pipe", 10); err == nil {
		t.Fatal("expected closed DB error on ListDeployRollbacks")
	}
}
