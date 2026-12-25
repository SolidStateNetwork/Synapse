package store

import (
	"context"
	"database/sql"
	"errors"
)

const (
	securityBlocklistColumns = `id,tenant_id,project_id,node_id,cidr_or_ip,protocol,port,reason,autonomy_tier,approval_id,checkpoint_id,plan_sha256,current_status,status_reason,created_at,updated_at`
	securityScoreColumns     = `id,tenant_id,project_id,node_id,score,grade,fim_drift_count,open_intrusion_count,lapi_reachable,anti_lockout_active,failed_blocklist_count,penalties_json,evaluated_at`
)

// SecurityBlocklistRecord represents a secret-free row in security_blocklist_entries.
type SecurityBlocklistRecord struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id"`
	ProjectID     string `json:"project_id"`
	NodeID        string `json:"node_id"`
	CIDROrIP      string `json:"cidr_or_ip"`
	Protocol      string `json:"protocol"`
	Port          int    `json:"port"`
	Reason        string `json:"reason"`
	AutonomyTier  string `json:"autonomy_tier"`
	ApprovalID    string `json:"approval_id"`
	CheckpointID  string `json:"checkpoint_id"`
	PlanSHA256    string `json:"plan_sha256"`
	CurrentStatus string `json:"current_status"`
	StatusReason  string `json:"status_reason"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// SecurityAuditScoreRecord represents a secret-free row in security_audit_scores.
type SecurityAuditScoreRecord struct {
	ID                   string `json:"id"`
	TenantID             string `json:"tenant_id"`
	ProjectID            string `json:"project_id"`
	NodeID               string `json:"node_id"`
	Score                int    `json:"score"`
	Grade                string `json:"grade"`
	FIMDriftCount        int    `json:"fim_drift_count"`
	OpenIntrusionCount   int    `json:"open_intrusion_count"`
	LAPIReachable        bool   `json:"lapi_reachable"`
	AntiLockoutActive    bool   `json:"anti_lockout_active"`
	FailedBlocklistCount int    `json:"failed_blocklist_count"`
	PenaltiesJSON        string `json:"penalties_json"`
	EvaluatedAt          string `json:"evaluated_at"`
}

func scanSecurityBlocklist(row rowScanner) (SecurityBlocklistRecord, error) {
	var rec SecurityBlocklistRecord
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &rec.CIDROrIP,
		&rec.Protocol, &rec.Port, &rec.Reason, &rec.AutonomyTier, &rec.ApprovalID,
		&rec.CheckpointID, &rec.PlanSHA256, &rec.CurrentStatus, &rec.StatusReason,
		&rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return SecurityBlocklistRecord{}, err
	}
	return rec, nil
}

func scanSecurityAuditScore(row rowScanner) (SecurityAuditScoreRecord, error) {
	var rec SecurityAuditScoreRecord
	var lapiReachable, antiLockout int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &rec.Score, &rec.Grade,
		&rec.FIMDriftCount, &rec.OpenIntrusionCount, &lapiReachable, &antiLockout,
		&rec.FailedBlocklistCount, &rec.PenaltiesJSON, &rec.EvaluatedAt,
	); err != nil {
		return SecurityAuditScoreRecord{}, err
	}
	rec.LAPIReachable = lapiReachable != 0
	rec.AntiLockoutActive = antiLockout != 0
	return rec, nil
}

func upsertSecurityFindingInTx(ctx context.Context, tx *sql.Tx, rec SecurityFindingRecord) (SecurityFindingRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.NodeID = defaultIfEmpty(rec.NodeID, "local-node")
	rec.Status = defaultIfEmpty(rec.Status, "open")
	rec.Source = defaultIfEmpty(rec.Source, "manual")
	if rec.FirstSeenAt == "" {
		rec.FirstSeenAt = rec.LastSeenAt
	}
	var existingFirst string
	var existingCount int
	err := tx.QueryRowContext(
		ctx, `SELECT first_seen_at, event_count FROM security_findings WHERE id=?`, rec.ID,
	).Scan(&existingFirst, &existingCount)
	if errors.Is(err, sql.ErrNoRows) {
		if rec.EventCount < 1 {
			rec.EventCount = 1
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO security_findings (`+securityFindingColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.NodeID, rec.Category,
			nullIfEmpty(rec.BaselineID), nullIfEmpty(rec.LAPITargetID),
			rec.Code, rec.Severity, rec.Status, rec.Summary, rec.EventCount,
			rec.Source, rec.FirstSeenAt, rec.LastSeenAt, rec.ResolvedAt,
		)
	} else if err == nil {
		rec.FirstSeenAt = existingFirst
		switch {
		case rec.Status == "resolved":
			if rec.EventCount < existingCount {
				rec.EventCount = existingCount
			}
		case rec.EventCount > existingCount:
			// Preserve caller-supplied higher count.
		default:
			rec.EventCount = existingCount + 1
		}
		if rec.EventCount < 1 {
			rec.EventCount = 1
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE security_findings
			 SET tenant_id=?, project_id=?, node_id=?, category=?, baseline_id=?, lapi_target_id=?,
			     code=?, severity=?, status=?, summary=?, event_count=?, source=?,
			     last_seen_at=?, resolved_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.NodeID, rec.Category,
			nullIfEmpty(rec.BaselineID), nullIfEmpty(rec.LAPITargetID),
			rec.Code, rec.Severity, rec.Status, rec.Summary, rec.EventCount,
			rec.Source, rec.LastSeenAt, rec.ResolvedAt, rec.ID,
		)
	}
	return rec, err
}

// pruneSecurityFindingsTx evicts oldest resolved/lowest-severity rows first so open high/critical
// findings are preserved under FIFO pressure.
func pruneSecurityFindingsTx(ctx context.Context, tx *sql.Tx) error {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM security_findings`).Scan(&total); err != nil {
		return err
	}
	excess := total - MaxSecurityFindings
	if excess <= 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx,
		`DELETE FROM security_findings WHERE id IN (
			SELECT id FROM security_findings
			ORDER BY
				CASE status WHEN 'resolved' THEN 0 ELSE 1 END ASC,
				CASE severity WHEN 'low' THEN 0 WHEN 'medium' THEN 1 WHEN 'high' THEN 2 ELSE 3 END ASC,
				last_seen_at ASC,
				id ASC
			LIMIT ?
		)`, excess,
	)
	return err
}

// CommitSecurityFindingsTx atomically upserts security findings (preserving first_seen_at
// and pruning resolved/low-severity oldest rows past MaxSecurityFindings) and runs publishTx.
func (s *Store) CommitSecurityFindingsTx(ctx context.Context, findings []SecurityFindingRecord, publishTx func(tx *sql.Tx) error) ([]SecurityFindingRecord, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	out := make([]SecurityFindingRecord, 0, len(findings))
	for _, rec := range findings {
		saved, uerr := upsertSecurityFindingInTx(ctx, tx, rec)
		if uerr != nil {
			return nil, uerr
		}
		out = append(out, saved)
	}
	if err := pruneSecurityFindingsTx(ctx, tx); err != nil {
		return nil, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return nil, err
	}
	return out, nil
}

// GetSecurityFinding returns a security finding by ID or ErrNotFound.
func (s *Store) GetSecurityFinding(ctx context.Context, id string) (SecurityFindingRecord, error) {
	return getEdgeByID(ctx, s.reader, "security_findings", securityFindingColumns, id, scanSecurityFinding)
}

// ListSecurityFindings lists findings optionally filtered by scope, category, and status.
func (s *Store) ListSecurityFindings(ctx context.Context, projectID, nodeID, category, status string, limit int) ([]SecurityFindingRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if nodeID != "" {
		clauses, args = append(clauses, "node_id=?"), append(args, nodeID)
	}
	if category != "" {
		clauses, args = append(clauses, "category=?"), append(args, category)
	}
	if status != "" {
		clauses, args = append(clauses, "status=?"), append(args, status)
	}
	return listSecurityRows(ctx, s.reader, "security_findings", securityFindingColumns, clauses, args, "last_seen_at DESC, id ASC", limit, scanSecurityFinding)
}

// ResolveSecurityFinding marks a finding resolved with the supplied timestamp.
func (s *Store) ResolveSecurityFinding(ctx context.Context, id, resolvedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE security_findings SET status='resolved', resolved_at=? WHERE id=?`,
		resolvedAt, id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteSecurityFinding removes a security finding by ID or returns ErrNotFound.
func (s *Store) DeleteSecurityFinding(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM security_findings WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteSecurityFindingsByBaseline removes all findings associated with baselineID.
func (s *Store) DeleteSecurityFindingsByBaseline(ctx context.Context, baselineID string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM security_findings WHERE baseline_id=?`, baselineID)
	return err
}

// CommitSecurityBlocklistTx atomically upserts a blocklist entry and runs publishTx before committing.
func (s *Store) CommitSecurityBlocklistTx(ctx context.Context, rec SecurityBlocklistRecord, publishTx func(tx *sql.Tx) error) (SecurityBlocklistRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.NodeID = defaultIfEmpty(rec.NodeID, "local-node")
	rec.Protocol = defaultIfEmpty(rec.Protocol, "any")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return SecurityBlocklistRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreatedAt string
	err = tx.QueryRowContext(ctx, `SELECT created_at FROM security_blocklist_entries WHERE id=?`, rec.ID).Scan(&existingCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "security_blocklist_entries", MaxSecurityBlocklistEntries); err != nil {
			return SecurityBlocklistRecord{}, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO security_blocklist_entries (`+securityBlocklistColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.NodeID, rec.CIDROrIP, rec.Protocol, rec.Port,
			rec.Reason, rec.AutonomyTier, rec.ApprovalID, rec.CheckpointID, rec.PlanSHA256,
			rec.CurrentStatus, rec.StatusReason, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreatedAt
		_, err = tx.ExecContext(ctx,
			`UPDATE security_blocklist_entries
			 SET tenant_id=?, project_id=?, node_id=?, cidr_or_ip=?, protocol=?, port=?, reason=?,
			     autonomy_tier=?, approval_id=?, checkpoint_id=?, plan_sha256=?,
			     current_status=?, status_reason=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.NodeID, rec.CIDROrIP, rec.Protocol, rec.Port, rec.Reason,
			rec.AutonomyTier, rec.ApprovalID, rec.CheckpointID, rec.PlanSHA256,
			rec.CurrentStatus, rec.StatusReason, rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return SecurityBlocklistRecord{}, ErrConflict
		}
		return SecurityBlocklistRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return SecurityBlocklistRecord{}, err
	}
	return rec, nil
}

// CommitSecurityBlocklistDeleteTx deletes a blocklist entry and runs publishTx atomically before commit.
func (s *Store) CommitSecurityBlocklistDeleteTx(ctx context.Context, id string, publishTx func(tx *sql.Tx) error) (SecurityBlocklistRecord, error) {
	return deleteEdgeTx(ctx, s.writer, "security_blocklist_entries", securityBlocklistColumns, id, scanSecurityBlocklist, publishTx)
}

// GetSecurityBlocklistEntry returns a blocklist entry by ID or ErrNotFound.
func (s *Store) GetSecurityBlocklistEntry(ctx context.Context, id string) (SecurityBlocklistRecord, error) {
	return getEdgeByID(ctx, s.reader, "security_blocklist_entries", securityBlocklistColumns, id, scanSecurityBlocklist)
}

// GetSecurityBlocklistByTuple returns the entry owning (nodeID, cidrOrIP, protocol, port) or ErrNotFound.
func (s *Store) GetSecurityBlocklistByTuple(ctx context.Context, nodeID, cidrOrIP, protocol string, port int) (SecurityBlocklistRecord, error) {
	rec, err := scanSecurityBlocklist(s.reader.QueryRowContext(
		ctx,
		`SELECT `+securityBlocklistColumns+` FROM security_blocklist_entries WHERE node_id=? AND cidr_or_ip=? AND protocol=? AND port=?`,
		defaultIfEmpty(nodeID, "local-node"), cidrOrIP, defaultIfEmpty(protocol, "any"), port,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return SecurityBlocklistRecord{}, ErrNotFound
	}
	return rec, err
}

// ListSecurityBlocklistEntries lists blocklist entries optionally filtered by project, node, and status.
func (s *Store) ListSecurityBlocklistEntries(ctx context.Context, projectID, nodeID, status string, limit int) ([]SecurityBlocklistRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if nodeID != "" {
		clauses, args = append(clauses, "node_id=?"), append(args, nodeID)
	}
	if status != "" {
		clauses, args = append(clauses, "current_status=?"), append(args, status)
	}
	return listSecurityRows(ctx, s.reader, "security_blocklist_entries", securityBlocklistColumns, clauses, args, "id ASC", limit, scanSecurityBlocklist)
}

// CommitSecurityScoreTx atomically upserts a posture score keyed by (project_id, node_id) and runs publishTx.
func (s *Store) CommitSecurityScoreTx(ctx context.Context, rec SecurityAuditScoreRecord, publishTx func(tx *sql.Tx) error) (SecurityAuditScoreRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.NodeID = defaultIfEmpty(rec.NodeID, "local-node")
	rec.PenaltiesJSON = defaultIfEmpty(rec.PenaltiesJSON, "{}")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return SecurityAuditScoreRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingID string
	err = tx.QueryRowContext(
		ctx, `SELECT id FROM security_audit_scores WHERE project_id=? AND node_id=?`,
		rec.ProjectID, rec.NodeID,
	).Scan(&existingID)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "security_audit_scores", MaxSecurityAuditScores); err != nil {
			return SecurityAuditScoreRecord{}, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO security_audit_scores (`+securityScoreColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.NodeID, rec.Score, rec.Grade,
			rec.FIMDriftCount, rec.OpenIntrusionCount, boolToInt(rec.LAPIReachable),
			boolToInt(rec.AntiLockoutActive), rec.FailedBlocklistCount, rec.PenaltiesJSON, rec.EvaluatedAt,
		)
	} else if err == nil {
		rec.ID = existingID
		_, err = tx.ExecContext(ctx,
			`UPDATE security_audit_scores
			 SET tenant_id=?, score=?, grade=?, fim_drift_count=?, open_intrusion_count=?,
			     lapi_reachable=?, anti_lockout_active=?, failed_blocklist_count=?,
			     penalties_json=?, evaluated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.Score, rec.Grade, rec.FIMDriftCount, rec.OpenIntrusionCount,
			boolToInt(rec.LAPIReachable), boolToInt(rec.AntiLockoutActive),
			rec.FailedBlocklistCount, rec.PenaltiesJSON, rec.EvaluatedAt, rec.ID,
		)
	}
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return SecurityAuditScoreRecord{}, ErrConflict
		}
		return SecurityAuditScoreRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return SecurityAuditScoreRecord{}, err
	}
	return rec, nil
}

// GetSecurityAuditScore returns a posture score by ID or ErrNotFound.
func (s *Store) GetSecurityAuditScore(ctx context.Context, id string) (SecurityAuditScoreRecord, error) {
	return getEdgeByID(ctx, s.reader, "security_audit_scores", securityScoreColumns, id, scanSecurityAuditScore)
}

// GetSecurityAuditScoreByScope returns the posture score for (projectID, nodeID) or ErrNotFound.
func (s *Store) GetSecurityAuditScoreByScope(ctx context.Context, projectID, nodeID string) (SecurityAuditScoreRecord, error) {
	rec, err := scanSecurityAuditScore(s.reader.QueryRowContext(
		ctx,
		`SELECT `+securityScoreColumns+` FROM security_audit_scores WHERE project_id=? AND node_id=?`,
		projectID, defaultIfEmpty(nodeID, "local-node"),
	))
	if errors.Is(err, sql.ErrNoRows) {
		return SecurityAuditScoreRecord{}, ErrNotFound
	}
	return rec, err
}

// ListSecurityAuditScores lists posture scores optionally filtered by projectID and nodeID.
func (s *Store) ListSecurityAuditScores(ctx context.Context, projectID, nodeID string, limit int) ([]SecurityAuditScoreRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if nodeID != "" {
		clauses, args = append(clauses, "node_id=?"), append(args, nodeID)
	}
	return listSecurityRows(ctx, s.reader, "security_audit_scores", securityScoreColumns, clauses, args, "id ASC", limit, scanSecurityAuditScore)
}

// DeleteSecurityAuditScore removes a posture score by ID or returns ErrNotFound.
func (s *Store) DeleteSecurityAuditScore(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM security_audit_scores WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
