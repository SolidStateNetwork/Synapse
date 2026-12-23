package store

import (
	"context"
	"database/sql"
	"errors"
)

const (
	deployReleaseColumns  = `id,pipeline_id,release_number,artifact_ref,artifact_sha256,plan_sha256,topology_fingerprint,status,autonomy_tier,approval_id,checkpoint_id,actor,summary,error_class,created_at,updated_at`
	deployCanaryColumns   = `id,pipeline_id,release_id,passed,samples_attempted,samples_passed,last_status_code,max_observed_latency_ms,error_class,recommend_rollback,checked_at`
	deployRollbackColumns = `id,pipeline_id,from_release_id,to_release_id,to_artifact_sha256,trigger_kind,reason,checkpoint_id,approval_id,actor,status,error_class,created_at`
)

// DeployReleaseRecord represents a secret-free row in deploy_releases.
type DeployReleaseRecord struct {
	ID                  string `json:"id"`
	PipelineID          string `json:"pipeline_id"`
	ReleaseNumber       int    `json:"release_number"`
	ArtifactRef         string `json:"artifact_ref"`
	ArtifactSHA256      string `json:"artifact_sha256"`
	PlanSHA256          string `json:"plan_sha256"`
	TopologyFingerprint string `json:"topology_fingerprint"`
	Status              string `json:"status"`
	AutonomyTier        string `json:"autonomy_tier"`
	ApprovalID          string `json:"approval_id"`
	CheckpointID        string `json:"checkpoint_id"`
	Actor               string `json:"actor"`
	Summary             string `json:"summary"`
	ErrorClass          string `json:"error_class"`
	CreatedAt           string `json:"created_at"`
	UpdatedAt           string `json:"updated_at"`
}

// DeployCanaryCheckRecord represents a sanitized row in deploy_canary_checks.
type DeployCanaryCheckRecord struct {
	ID                   string `json:"id"`
	PipelineID           string `json:"pipeline_id"`
	ReleaseID            string `json:"release_id"`
	Passed               bool   `json:"passed"`
	SamplesAttempted     int    `json:"samples_attempted"`
	SamplesPassed        int    `json:"samples_passed"`
	LastStatusCode       int    `json:"last_status_code"`
	MaxObservedLatencyMS int64  `json:"max_observed_latency_ms"`
	ErrorClass           string `json:"error_class"`
	RecommendRollback    bool   `json:"recommend_rollback"`
	CheckedAt            string `json:"checked_at"`
}

// DeployRollbackRecord represents a secret-free row in deploy_rollbacks.
type DeployRollbackRecord struct {
	ID               string `json:"id"`
	PipelineID       string `json:"pipeline_id"`
	FromReleaseID    string `json:"from_release_id"`
	ToReleaseID      string `json:"to_release_id"`
	ToArtifactSHA256 string `json:"to_artifact_sha256"`
	TriggerKind      string `json:"trigger_kind"`
	Reason           string `json:"reason"`
	CheckpointID     string `json:"checkpoint_id"`
	ApprovalID       string `json:"approval_id"`
	Actor            string `json:"actor"`
	Status           string `json:"status"`
	ErrorClass       string `json:"error_class"`
	CreatedAt        string `json:"created_at"`
}

// CommitDeployOutcomeInput groups atomic release/canary/rollback inserts,
// pipeline pointer/status updates, and bounded retention pruning.
type CommitDeployOutcomeInput struct {
	PipelineID             string
	InsertRelease          *DeployReleaseRecord
	InsertCanaryCheck      *DeployCanaryCheckRecord
	InsertRollback         *DeployRollbackRecord
	ActiveReleaseID        *string
	LastKnownGoodReleaseID *string
	CurrentStatus          *string
	StatusReason           *string
	UpdatedAt              string
}

// CommitDeployOutcomeResult returns the updated pipeline and any inserted child records.
type CommitDeployOutcomeResult struct {
	Pipeline    DeployPipelineRecord
	Release     *DeployReleaseRecord
	CanaryCheck *DeployCanaryCheckRecord
	Rollback    *DeployRollbackRecord
}

func scanDeployRelease(row rowScanner) (DeployReleaseRecord, error) {
	var rec DeployReleaseRecord
	if err := row.Scan(
		&rec.ID, &rec.PipelineID, &rec.ReleaseNumber, &rec.ArtifactRef, &rec.ArtifactSHA256,
		&rec.PlanSHA256, &rec.TopologyFingerprint, &rec.Status, &rec.AutonomyTier,
		&rec.ApprovalID, &rec.CheckpointID, &rec.Actor, &rec.Summary, &rec.ErrorClass,
		&rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return DeployReleaseRecord{}, err
	}
	return rec, nil
}

func scanDeployCanaryCheck(row rowScanner) (DeployCanaryCheckRecord, error) {
	var rec DeployCanaryCheckRecord
	var passed, recommend int
	if err := row.Scan(
		&rec.ID, &rec.PipelineID, &rec.ReleaseID, &passed, &rec.SamplesAttempted,
		&rec.SamplesPassed, &rec.LastStatusCode, &rec.MaxObservedLatencyMS,
		&rec.ErrorClass, &recommend, &rec.CheckedAt,
	); err != nil {
		return DeployCanaryCheckRecord{}, err
	}
	rec.Passed = passed != 0
	rec.RecommendRollback = recommend != 0
	return rec, nil
}

func scanDeployRollback(row rowScanner) (DeployRollbackRecord, error) {
	var rec DeployRollbackRecord
	if err := row.Scan(
		&rec.ID, &rec.PipelineID, &rec.FromReleaseID, &rec.ToReleaseID, &rec.ToArtifactSHA256,
		&rec.TriggerKind, &rec.Reason, &rec.CheckpointID, &rec.ApprovalID, &rec.Actor,
		&rec.Status, &rec.ErrorClass, &rec.CreatedAt,
	); err != nil {
		return DeployRollbackRecord{}, err
	}
	return rec, nil
}

// CommitDeployOutcomeTx atomically inserts optional release, canary check, and rollback rows,
// updates pipeline release pointers/status, prunes unreferenced releases beyond MaxReleasesPerPipeline
// (preserving both active_release_id and last_known_good_release_id), and FIFO-prunes checks/rollbacks.
func (s *Store) CommitDeployOutcomeTx(ctx context.Context, in CommitDeployOutcomeInput) (CommitDeployOutcomeResult, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return CommitDeployOutcomeResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	pipe, err := scanDeployPipeline(tx.QueryRowContext(ctx, `SELECT `+deployPipelineColumns+` FROM deploy_pipelines WHERE id=?`, in.PipelineID))
	if errors.Is(err, sql.ErrNoRows) {
		return CommitDeployOutcomeResult{}, ErrNotFound
	}
	if err != nil {
		return CommitDeployOutcomeResult{}, err
	}

	var outRel *DeployReleaseRecord
	var outCanary *DeployCanaryCheckRecord
	var outRB *DeployRollbackRecord

	if in.InsertRelease != nil {
		var nextNum int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(release_number), 0) + 1 FROM deploy_releases WHERE pipeline_id=?`, in.PipelineID).Scan(&nextNum); err != nil {
			return CommitDeployOutcomeResult{}, err
		}
		rel := *in.InsertRelease
		rel.PipelineID = in.PipelineID
		rel.ReleaseNumber = nextNum
		if rel.UpdatedAt == "" {
			rel.UpdatedAt = rel.CreatedAt
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO deploy_releases (`+deployReleaseColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rel.ID, rel.PipelineID, rel.ReleaseNumber, rel.ArtifactRef, rel.ArtifactSHA256,
			rel.PlanSHA256, rel.TopologyFingerprint, rel.Status, rel.AutonomyTier,
			rel.ApprovalID, rel.CheckpointID, rel.Actor, rel.Summary, rel.ErrorClass,
			rel.CreatedAt, rel.UpdatedAt,
		); err != nil {
			if isSQLiteUniqueErr(err) {
				return CommitDeployOutcomeResult{}, ErrConflict
			}
			return CommitDeployOutcomeResult{}, err
		}
		outRel = &rel
	}

	if in.InsertCanaryCheck != nil {
		chk := *in.InsertCanaryCheck
		chk.PipelineID = in.PipelineID
		if chk.ReleaseID == "" && outRel != nil {
			chk.ReleaseID = outRel.ID
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO deploy_canary_checks (`+deployCanaryColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			chk.ID, chk.PipelineID, chk.ReleaseID, boolToInt(chk.Passed), chk.SamplesAttempted,
			chk.SamplesPassed, chk.LastStatusCode, chk.MaxObservedLatencyMS,
			chk.ErrorClass, boolToInt(chk.RecommendRollback), chk.CheckedAt,
		); err != nil {
			if isSQLiteUniqueErr(err) {
				return CommitDeployOutcomeResult{}, ErrConflict
			}
			return CommitDeployOutcomeResult{}, err
		}
		outCanary = &chk
	}

	if in.InsertRollback != nil {
		rb := *in.InsertRollback
		rb.PipelineID = in.PipelineID
		if rb.FromReleaseID == "" && outRel != nil {
			rb.FromReleaseID = outRel.ID
		}
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO deploy_rollbacks (`+deployRollbackColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rb.ID, rb.PipelineID, rb.FromReleaseID, rb.ToReleaseID, rb.ToArtifactSHA256,
			rb.TriggerKind, rb.Reason, rb.CheckpointID, rb.ApprovalID, rb.Actor,
			rb.Status, rb.ErrorClass, rb.CreatedAt,
		); err != nil {
			if isSQLiteUniqueErr(err) {
				return CommitDeployOutcomeResult{}, ErrConflict
			}
			return CommitDeployOutcomeResult{}, err
		}
		outRB = &rb
	}

	if in.ActiveReleaseID != nil || in.LastKnownGoodReleaseID != nil || in.CurrentStatus != nil || in.StatusReason != nil {
		if in.ActiveReleaseID != nil {
			pipe.ActiveReleaseID = *in.ActiveReleaseID
		}
		if in.LastKnownGoodReleaseID != nil {
			pipe.LastKnownGoodReleaseID = *in.LastKnownGoodReleaseID
		}
		if in.CurrentStatus != nil {
			pipe.CurrentStatus = *in.CurrentStatus
		}
		if in.StatusReason != nil {
			pipe.StatusReason = *in.StatusReason
		}
		if in.UpdatedAt != "" {
			pipe.UpdatedAt = in.UpdatedAt
		}
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE deploy_pipelines SET active_release_id=?, last_known_good_release_id=?, current_status=?, status_reason=?, updated_at=? WHERE id=?`,
			pipe.ActiveReleaseID, pipe.LastKnownGoodReleaseID, pipe.CurrentStatus, pipe.StatusReason, pipe.UpdatedAt, in.PipelineID,
		); err != nil {
			return CommitDeployOutcomeResult{}, err
		}
	}

	if err := pruneDeployReleasesTx(ctx, tx, in.PipelineID, pipe.ActiveReleaseID, pipe.LastKnownGoodReleaseID); err != nil {
		return CommitDeployOutcomeResult{}, err
	}
	if _, err := tx.ExecContext(
		ctx,
		`DELETE FROM deploy_canary_checks WHERE pipeline_id=? AND id NOT IN (SELECT id FROM deploy_canary_checks WHERE pipeline_id=? ORDER BY checked_at DESC, rowid DESC LIMIT ?)`,
		in.PipelineID, in.PipelineID, MaxCanaryChecksPerPipeline,
	); err != nil {
		return CommitDeployOutcomeResult{}, err
	}
	if _, err := tx.ExecContext(
		ctx,
		`DELETE FROM deploy_rollbacks WHERE pipeline_id=? AND id NOT IN (SELECT id FROM deploy_rollbacks WHERE pipeline_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?)`,
		in.PipelineID, in.PipelineID, MaxRollbacksPerPipeline,
	); err != nil {
		return CommitDeployOutcomeResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return CommitDeployOutcomeResult{}, err
	}
	return CommitDeployOutcomeResult{Pipeline: pipe, Release: outRel, CanaryCheck: outCanary, Rollback: outRB}, nil
}

func pruneDeployReleasesTx(ctx context.Context, tx *sql.Tx, pipelineID, activeID, lkgID string) error {
	pinned := []string{}
	seen := map[string]bool{}
	for _, cand := range []string{activeID, lkgID} {
		if cand == "" || seen[cand] {
			continue
		}
		var exists int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM deploy_releases WHERE pipeline_id=? AND id=?`, pipelineID, cand).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			seen[cand] = true
			pinned = append(pinned, cand)
		}
	}
	switch len(pinned) {
	case 0:
		_, err := tx.ExecContext(
			ctx,
			`DELETE FROM deploy_releases WHERE pipeline_id=? AND id NOT IN (SELECT id FROM deploy_releases WHERE pipeline_id=? ORDER BY release_number DESC LIMIT ?)`,
			pipelineID, pipelineID, MaxReleasesPerPipeline,
		)
		return err
	case 1:
		keepOthers := MaxReleasesPerPipeline - 1
		_, err := tx.ExecContext(
			ctx,
			`DELETE FROM deploy_releases WHERE pipeline_id=? AND id != ? AND id NOT IN (SELECT id FROM deploy_releases WHERE pipeline_id=? AND id != ? ORDER BY release_number DESC LIMIT ?)`,
			pipelineID, pinned[0], pipelineID, pinned[0], keepOthers,
		)
		return err
	default:
		keepOthers := MaxReleasesPerPipeline - 2
		_, err := tx.ExecContext(
			ctx,
			`DELETE FROM deploy_releases WHERE pipeline_id=? AND id NOT IN (?, ?) AND id NOT IN (SELECT id FROM deploy_releases WHERE pipeline_id=? AND id NOT IN (?, ?) ORDER BY release_number DESC LIMIT ?)`,
			pipelineID, pinned[0], pinned[1], pipelineID, pinned[0], pinned[1], keepOthers,
		)
		return err
	}
}

// GetDeployRelease returns a single release scoped to pipelineID or ErrNotFound.
func (s *Store) GetDeployRelease(ctx context.Context, pipelineID, releaseID string) (DeployReleaseRecord, error) {
	rec, err := scanDeployRelease(s.reader.QueryRowContext(
		ctx,
		`SELECT `+deployReleaseColumns+` FROM deploy_releases WHERE pipeline_id=? AND id=?`,
		pipelineID, releaseID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return DeployReleaseRecord{}, ErrNotFound
	}
	return rec, err
}

// ListDeployReleases returns releases for pipelineID newest first (release_number DESC), bounded to 1..500.
func (s *Store) ListDeployReleases(ctx context.Context, pipelineID string, limit int) ([]DeployReleaseRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+deployReleaseColumns+` FROM deploy_releases WHERE pipeline_id=? ORDER BY release_number DESC LIMIT ?`,
		pipelineID, clampDeployListLimit(limit),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DeployReleaseRecord{}
	for rows.Next() {
		rec, scanErr := scanDeployRelease(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListDeployCanaryChecks returns canary checks for pipelineID newest first, bounded to 1..500.
func (s *Store) ListDeployCanaryChecks(ctx context.Context, pipelineID string, limit int) ([]DeployCanaryCheckRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+deployCanaryColumns+` FROM deploy_canary_checks WHERE pipeline_id=? ORDER BY checked_at DESC, rowid DESC LIMIT ?`,
		pipelineID, clampDeployListLimit(limit),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DeployCanaryCheckRecord{}
	for rows.Next() {
		rec, scanErr := scanDeployCanaryCheck(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// ListDeployRollbacks returns rollbacks for pipelineID newest first, bounded to 1..500.
func (s *Store) ListDeployRollbacks(ctx context.Context, pipelineID string, limit int) ([]DeployRollbackRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+deployRollbackColumns+` FROM deploy_rollbacks WHERE pipeline_id=? ORDER BY created_at DESC, rowid DESC LIMIT ?`,
		pipelineID, clampDeployListLimit(limit),
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []DeployRollbackRecord{}
	for rows.Next() {
		rec, scanErr := scanDeployRollback(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}
