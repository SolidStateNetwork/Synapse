package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestDeployConflictAndPruningSingleAndZeroPins(t *testing.T) {
	ctx := context.Background()
	st, err := OpenDataDir(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("pin-zero", "proj-1", "dev")); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateDeployPipeline(ctx, sampleDeployPipeline("pin-one", "proj-1", "dev")); err != nil {
		t.Fatal(err)
	}
	shaA := strings.Repeat("a", 64)

	// Zero pins: push 102 releases and confirm retention caps at 100.
	for i := 1; i <= 102; i++ {
		ts := fmt.Sprintf("2026-12-22T15:%02d:%02dZ", (i/60)%60, i%60)
		if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
			PipelineID: "pin-zero",
			InsertRelease: &DeployReleaseRecord{
				ID: fmt.Sprintf("zrel-%03d", i), ArtifactRef: "oci://r/a:v1", ArtifactSHA256: shaA,
				Status: "failed", Actor: "admin", CreatedAt: ts, UpdatedAt: ts,
			},
			UpdatedAt: ts,
		}); err != nil {
			t.Fatalf("pin-zero %d: %v", i, err)
		}
	}
	if rels, err := st.ListDeployReleases(ctx, "pin-zero", 200); err != nil || len(rels) != MaxReleasesPerPipeline {
		t.Fatalf("pin-zero len=%d err=%v, want %d", len(rels), err, MaxReleasesPerPipeline)
	}

	// Single pin: active == last_known_good stays pinned after 102 inserts.
	pin1 := "orel-001"
	if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID:             "pin-one",
		ActiveReleaseID:        &pin1,
		LastKnownGoodReleaseID: &pin1,
		InsertRelease: &DeployReleaseRecord{
			ID: pin1, ArtifactRef: "oci://r/a:v1", ArtifactSHA256: shaA,
			Status: "promoted", Actor: "admin", CreatedAt: "2026-12-22T15:00:00Z", UpdatedAt: "2026-12-22T15:00:00Z",
		},
		InsertCanaryCheck: &DeployCanaryCheckRecord{
			ID: "ochk-dup", Passed: true, LastStatusCode: 200, CheckedAt: "2026-12-22T15:00:00Z",
		},
		InsertRollback: &DeployRollbackRecord{
			ID: "orb-dup", ToReleaseID: pin1, ToArtifactSHA256: shaA,
			TriggerKind: "manual", Actor: "admin", Status: "succeeded", CreatedAt: "2026-12-22T15:00:00Z",
		},
		UpdatedAt: "2026-12-22T15:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 102; i++ {
		ts := fmt.Sprintf("2026-12-22T16:%02d:%02dZ", (i/60)%60, i%60)
		if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
			PipelineID: "pin-one",
			InsertRelease: &DeployReleaseRecord{
				ID: fmt.Sprintf("orel-%03d", i), ArtifactRef: "oci://r/a:v1", ArtifactSHA256: shaA,
				Status: "failed", Actor: "admin", CreatedAt: ts, UpdatedAt: ts,
			},
			UpdatedAt: ts,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GetDeployRelease(ctx, "pin-one", pin1); err != nil {
		t.Fatalf("single-pinned release lost: %v", err)
	}
	if _, err := st.GetDeployRelease(ctx, "pin-one", "missing-rel"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing GetDeployRelease = %v, want ErrNotFound", err)
	}

	// Duplicate release, canary check, and rollback IDs map to ErrConflict.
	if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID: "pin-one",
		InsertRelease: &DeployReleaseRecord{
			ID: pin1, ArtifactRef: "oci://r/a:v1", ArtifactSHA256: shaA,
			Status: "failed", Actor: "admin", CreatedAt: "2026-12-22T17:00:00Z",
		},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup release = %v, want ErrConflict", err)
	}
	if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID: "pin-one",
		InsertCanaryCheck: &DeployCanaryCheckRecord{
			ID: "ochk-dup", Passed: true, LastStatusCode: 200, CheckedAt: "2026-12-22T17:00:00Z",
		},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup canary = %v, want ErrConflict", err)
	}
	if _, err := st.CommitDeployOutcomeTx(ctx, CommitDeployOutcomeInput{
		PipelineID: "pin-one",
		InsertRollback: &DeployRollbackRecord{
			ID: "orb-dup", ToReleaseID: pin1, ToArtifactSHA256: shaA,
			TriggerKind: "manual", Actor: "admin", Status: "succeeded", CreatedAt: "2026-12-22T17:00:00Z",
		},
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("dup rollback = %v, want ErrConflict", err)
	}

	// Bad CHECK constraint on CreateDeployPipeline surfaces DB error.
	bad := sampleDeployPipeline("bad-pipe", "proj-1", "qa")
	if err := st.CreateDeployPipeline(ctx, bad); err == nil {
		t.Fatal("expected CHECK error on bad environment")
	}
}
