package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

const (
	// MaxCheckpointsPerProject bounds per-project checkpoint history with FIFO eviction.
	MaxCheckpointsPerProject = 200
	// MaxFirewallIPRulesPerNode bounds declarative IP rules stored per (project_id, node_id).
	MaxFirewallIPRulesPerNode = 200
	// DefaultCheckpointsListLimit is the default page size for ListCheckpoints.
	DefaultCheckpointsListLimit = 50
	// MaxCheckpointsListLimit is the maximum page size accepted by ListCheckpoints.
	MaxCheckpointsListLimit = 200
)

// CheckpointRecord represents a persisted row in checkpoints (migration 0011).
// It intentionally contains zero rollback_cmd, secret, or token columns.
type CheckpointRecord struct {
	ID                 string
	ProjectID          string
	NodeID             string
	Title              string
	Actor              string
	Kind               string
	Summary            string
	FilesJSON          string
	ServicesJSON       string
	PolicySnapshotJSON string
	CreatedAt          string
	RestoredAt         string
	RestoreStatus      string
}

// FirewallPolicyRecord represents a persisted row in firewall_policies (migration 0011).
type FirewallPolicyRecord struct {
	ProjectID         string
	NodeID            string
	Profile           string
	SSHPort           int
	AntiLockoutActive bool
	RollbackGuardS    int
	ShieldedPortsJSON string
	UpdatedAt         string
}

// FirewallIPRuleRecord represents a persisted row in firewall_ip_rules (migration 0011).
type FirewallIPRuleRecord struct {
	ID         string
	ProjectID  string
	NodeID     string
	IPOrCIDR   string
	RuleAction string
	Protocol   string
	Port       int
	Note       string
	CreatedAt  string
}

const checkpointColumns = `id,project_id,node_id,title,actor,kind,summary,files_json,services_json,policy_snapshot_json,created_at,restored_at,restore_status`

const firewallPolicyColumns = `project_id,node_id,profile,ssh_port,anti_lockout_active,rollback_guard_s,shielded_ports_json,updated_at`

const firewallIPRuleColumns = `id,project_id,node_id,ip_or_cidr,rule_action,protocol,port,note,created_at`

func scanCheckpoint(row rowScanner) (CheckpointRecord, error) {
	var rec CheckpointRecord
	err := row.Scan(
		&rec.ID, &rec.ProjectID, &rec.NodeID, &rec.Title, &rec.Actor,
		&rec.Kind, &rec.Summary, &rec.FilesJSON, &rec.ServicesJSON,
		&rec.PolicySnapshotJSON, &rec.CreatedAt, &rec.RestoredAt, &rec.RestoreStatus,
	)
	if err != nil {
		return CheckpointRecord{}, err
	}
	return rec, nil
}

func scanFirewallPolicy(row rowScanner) (FirewallPolicyRecord, error) {
	var rec FirewallPolicyRecord
	var antiLockout int
	err := row.Scan(
		&rec.ProjectID, &rec.NodeID, &rec.Profile, &rec.SSHPort,
		&antiLockout, &rec.RollbackGuardS, &rec.ShieldedPortsJSON, &rec.UpdatedAt,
	)
	if err != nil {
		return FirewallPolicyRecord{}, err
	}
	rec.AntiLockoutActive = antiLockout != 0
	return rec, nil
}

func scanFirewallIPRule(row rowScanner) (FirewallIPRuleRecord, error) {
	var rec FirewallIPRuleRecord
	err := row.Scan(
		&rec.ID, &rec.ProjectID, &rec.NodeID, &rec.IPOrCIDR,
		&rec.RuleAction, &rec.Protocol, &rec.Port, &rec.Note, &rec.CreatedAt,
	)
	if err != nil {
		return FirewallIPRuleRecord{}, err
	}
	return rec, nil
}

func insertCheckpointTx(ctx context.Context, tx *sql.Tx, rec CheckpointRecord) error {
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO checkpoints (`+checkpointColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.ProjectID, rec.NodeID, rec.Title, rec.Actor,
		rec.Kind, rec.Summary, rec.FilesJSON, rec.ServicesJSON,
		rec.PolicySnapshotJSON, rec.CreatedAt, rec.RestoredAt, rec.RestoreStatus,
	); err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	_, err := tx.ExecContext(
		ctx,
		`DELETE FROM checkpoints
		 WHERE project_id = ?
		   AND id NOT IN (
		       SELECT id FROM checkpoints
		       WHERE project_id = ?
		       ORDER BY created_at DESC, id DESC
		       LIMIT ?
		   )`,
		rec.ProjectID, rec.ProjectID, MaxCheckpointsPerProject,
	)
	return err
}

func replacePolicyAndRulesTx(
	ctx context.Context,
	tx *sql.Tx,
	policy FirewallPolicyRecord,
	rules []FirewallIPRuleRecord,
) error {
	if len(rules) > MaxFirewallIPRulesPerNode {
		return ErrCapacityExceeded
	}
	for _, r := range rules {
		if r.ProjectID != policy.ProjectID || r.NodeID != policy.NodeID {
			return fmt.Errorf("store: rule %q scope does not match policy (%s/%s)", r.ID, policy.ProjectID, policy.NodeID)
		}
	}
	antiLockout := 0
	if policy.AntiLockoutActive {
		antiLockout = 1
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO firewall_policies (`+firewallPolicyColumns+`)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(project_id, node_id) DO UPDATE SET
		   profile = excluded.profile,
		   ssh_port = excluded.ssh_port,
		   anti_lockout_active = excluded.anti_lockout_active,
		   rollback_guard_s = excluded.rollback_guard_s,
		   shielded_ports_json = excluded.shielded_ports_json,
		   updated_at = excluded.updated_at`,
		policy.ProjectID, policy.NodeID, policy.Profile, policy.SSHPort,
		antiLockout, policy.RollbackGuardS, policy.ShieldedPortsJSON, policy.UpdatedAt,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(
		ctx,
		`DELETE FROM firewall_ip_rules WHERE project_id = ? AND node_id = ?`,
		policy.ProjectID, policy.NodeID,
	); err != nil {
		return err
	}
	for _, r := range rules {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO firewall_ip_rules (`+firewallIPRuleColumns+`) VALUES (?,?,?,?,?,?,?,?,?)`,
			r.ID, r.ProjectID, r.NodeID, r.IPOrCIDR,
			r.RuleAction, r.Protocol, r.Port, r.Note, r.CreatedAt,
		); err != nil {
			if isSQLiteUniqueErr(err) {
				return ErrConflict
			}
			return err
		}
	}
	return nil
}

// InsertCheckpoint persists a checkpoint and applies atomic FIFO retention per project_id.
func (s *Store) InsertCheckpoint(ctx context.Context, rec CheckpointRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := insertCheckpointTx(ctx, tx, rec); err != nil {
		return err
	}
	return tx.Commit()
}

// CountCheckpointsByProject returns the persisted checkpoint count for projectID.
func (s *Store) CountCheckpointsByProject(ctx context.Context, projectID string) (int, error) {
	var cnt int
	err := s.reader.QueryRowContext(
		ctx,
		`SELECT count(*) FROM checkpoints WHERE project_id = ?`,
		projectID,
	).Scan(&cnt)
	return cnt, err
}

// GetCheckpoint fetches a single checkpoint record by ID.
func (s *Store) GetCheckpoint(ctx context.Context, id string) (CheckpointRecord, error) {
	rec, err := scanCheckpoint(s.reader.QueryRowContext(
		ctx,
		`SELECT `+checkpointColumns+` FROM checkpoints WHERE id = ?`,
		id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return CheckpointRecord{}, ErrNotFound
	}
	return rec, err
}

// ListCheckpoints lists checkpoints for projectID (optionally filtered by nodeID), newest first.
func (s *Store) ListCheckpoints(ctx context.Context, projectID, nodeID string, limit int) ([]CheckpointRecord, error) {
	if limit <= 0 {
		limit = DefaultCheckpointsListLimit
	}
	if limit > MaxCheckpointsListLimit {
		limit = MaxCheckpointsListLimit
	}
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(nodeID) != "" {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+checkpointColumns+`
			 FROM checkpoints
			 WHERE project_id = ? AND node_id = ?
			 ORDER BY created_at DESC, id DESC
			 LIMIT ?`,
			projectID,
			nodeID,
			limit,
		)
	} else {
		rows, err = s.reader.QueryContext(
			ctx,
			`SELECT `+checkpointColumns+`
			 FROM checkpoints
			 WHERE project_id = ?
			 ORDER BY created_at DESC, id DESC
			 LIMIT ?`,
			projectID,
			limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []CheckpointRecord{}
	for rows.Next() {
		rec, scanErr := scanCheckpoint(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetFirewallPolicyAndRules fetches a node's declarative firewall policy and ordered IP rules.
func (s *Store) GetFirewallPolicyAndRules(
	ctx context.Context,
	projectID, nodeID string,
) (FirewallPolicyRecord, []FirewallIPRuleRecord, error) {
	pol, err := scanFirewallPolicy(s.reader.QueryRowContext(
		ctx,
		`SELECT `+firewallPolicyColumns+` FROM firewall_policies WHERE project_id = ? AND node_id = ?`,
		projectID,
		nodeID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return FirewallPolicyRecord{}, nil, ErrNotFound
	}
	if err != nil {
		return FirewallPolicyRecord{}, nil, err
	}

	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+firewallIPRuleColumns+`
		 FROM firewall_ip_rules
		 WHERE project_id = ? AND node_id = ?
		 ORDER BY created_at ASC, id ASC`,
		projectID,
		nodeID,
	)
	if err != nil {
		return FirewallPolicyRecord{}, nil, err
	}
	defer func() { _ = rows.Close() }()

	rules := []FirewallIPRuleRecord{}
	for rows.Next() {
		r, scanErr := scanFirewallIPRule(rows)
		if scanErr != nil {
			return FirewallPolicyRecord{}, nil, scanErr
		}
		rules = append(rules, r)
	}
	if err := rows.Err(); err != nil {
		return FirewallPolicyRecord{}, nil, err
	}
	return pol, rules, nil
}

// ReplaceFirewallPolicyAndRulesTx atomically persists an optional pre-flight checkpoint (with FIFO eviction)
// together with the updated firewall policy and full IP rule set for (policy.ProjectID, policy.NodeID).
func (s *Store) ReplaceFirewallPolicyAndRulesTx(
	ctx context.Context,
	preflight *CheckpointRecord,
	policy FirewallPolicyRecord,
	rules []FirewallIPRuleRecord,
) error {
	if len(rules) > MaxFirewallIPRulesPerNode {
		return ErrCapacityExceeded
	}
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if preflight != nil {
		if err := insertCheckpointTx(ctx, tx, *preflight); err != nil {
			return err
		}
	}
	if err := replacePolicyAndRulesTx(ctx, tx, policy, rules); err != nil {
		return err
	}
	return tx.Commit()
}

// RollbackCheckpointTx atomically restores an optional declarative firewall snapshot and marks
// checkpointID as restored inside a single SQLite writer transaction.
func (s *Store) RollbackCheckpointTx(
	ctx context.Context,
	checkpointID, restoredAt string,
	restorePolicy *FirewallPolicyRecord,
	restoreRules []FirewallIPRuleRecord,
) (CheckpointRecord, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return CheckpointRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	rec, err := scanCheckpoint(tx.QueryRowContext(
		ctx,
		`SELECT `+checkpointColumns+` FROM checkpoints WHERE id = ?`,
		checkpointID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return CheckpointRecord{}, ErrNotFound
	}
	if err != nil {
		return CheckpointRecord{}, err
	}
	if restorePolicy != nil {
		if err := replacePolicyAndRulesTx(ctx, tx, *restorePolicy, restoreRules); err != nil {
			return CheckpointRecord{}, err
		}
	}
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE checkpoints SET restored_at = ?, restore_status = 'restored' WHERE id = ?`,
		restoredAt,
		checkpointID,
	); err != nil {
		return CheckpointRecord{}, err
	}
	rec.RestoredAt = restoredAt
	rec.RestoreStatus = "restored"
	if err := tx.Commit(); err != nil {
		return CheckpointRecord{}, err
	}
	return rec, nil
}

// DeleteFirewallPolicy deletes a node firewall policy, cascading deletion to its IP rules.
func (s *Store) DeleteFirewallPolicy(ctx context.Context, projectID, nodeID string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`DELETE FROM firewall_policies WHERE project_id = ? AND node_id = ?`,
		projectID,
		nodeID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}
