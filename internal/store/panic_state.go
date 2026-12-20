package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	// MaxPanicStates caps the number of tracked node_id rows in panic_states.
	MaxPanicStates = 200
	// DefaultPanicListLimit is the default page size for panic ledger list queries.
	DefaultPanicListLimit = 50
	// MaxPanicListLimit is the maximum page size for panic ledger list queries.
	MaxPanicListLimit = 500
)

// PanicStateRecord represents a secret-free row in panic_states (migration 0012).
// It intentionally contains zero TOTP seed, encryption key, or 6-digit code fields.
type PanicStateRecord struct {
	NodeID                     string `json:"node_id"`
	CurrentLevel               string `json:"current_level"`
	LockdownActive             bool   `json:"lockdown_active"`
	RecommendedFirewallProfile string `json:"recommended_firewall_profile"`
	PauseNonessentialJobs      bool   `json:"pause_nonessential_jobs"`
	FreezeAIMutations          bool   `json:"freeze_ai_mutations"`
	ShieldPorts                []int  `json:"shield_ports"`
	ShieldPortsJSON            string `json:"-"`
	ProtectedPorts             []int  `json:"protected_ports"`
	ProtectedPortsJSON         string `json:"-"`
	SSHPort                    int    `json:"ssh_port"`
	WireGuardPort              int    `json:"wireguard_port"`
	CoreTunnelPort             int    `json:"core_tunnel_port"`
	TOTPConfigured             bool   `json:"totp_configured"`
	LastAcceptedStep           int64  `json:"last_accepted_step"`
	PreLockdownCheckpointID    string `json:"pre_lockdown_checkpoint_id"`
	Reason                     string `json:"reason"`
	UpdatedBy                  string `json:"updated_by"`
	UpdatedAt                  string `json:"updated_at"`
}

// CommitPanicTransitionInput groups the atomic state, TOTP verification, and action-log writes.
type CommitPanicTransitionInput struct {
	State        PanicStateRecord
	Verification PanicTOTPVerificationRecord
	Action       PanicActionInput
}

const panicStateColumns = `node_id,current_level,lockdown_active,recommended_firewall_profile,pause_nonessential_jobs,freeze_ai_mutations,shield_ports_json,protected_ports_json,ssh_port,wireguard_port,core_tunnel_port,totp_configured,last_accepted_step,pre_lockdown_checkpoint_id,reason,updated_by,updated_at`

// DefaultPanicStateRecord returns the default secret-free DEFCON_5 posture for nodeID.
func DefaultPanicStateRecord(nodeID string) PanicStateRecord {
	return PanicStateRecord{
		NodeID:                     nodeID,
		CurrentLevel:               "DEFCON_5",
		LockdownActive:             false,
		RecommendedFirewallProfile: "web_standard",
		PauseNonessentialJobs:      false,
		FreezeAIMutations:          false,
		ShieldPorts:                []int{},
		ShieldPortsJSON:            "[]",
		ProtectedPorts:             []int{22, 8443, 51820},
		ProtectedPortsJSON:         "[22,8443,51820]",
		SSHPort:                    22,
		WireGuardPort:              51820,
		CoreTunnelPort:             8443,
		TOTPConfigured:             false,
		LastAcceptedStep:           0,
		PreLockdownCheckpointID:    "",
		Reason:                     "",
		UpdatedBy:                  "system",
		UpdatedAt:                  "",
	}
}

func scanPanicState(row rowScanner) (PanicStateRecord, error) {
	var rec PanicStateRecord
	var lockdown, pauseJobs, freezeAI, totpCfg int
	err := row.Scan(
		&rec.NodeID,
		&rec.CurrentLevel,
		&lockdown,
		&rec.RecommendedFirewallProfile,
		&pauseJobs,
		&freezeAI,
		&rec.ShieldPortsJSON,
		&rec.ProtectedPortsJSON,
		&rec.SSHPort,
		&rec.WireGuardPort,
		&rec.CoreTunnelPort,
		&totpCfg,
		&rec.LastAcceptedStep,
		&rec.PreLockdownCheckpointID,
		&rec.Reason,
		&rec.UpdatedBy,
		&rec.UpdatedAt,
	)
	if err != nil {
		return PanicStateRecord{}, err
	}
	rec.LockdownActive = lockdown != 0
	rec.PauseNonessentialJobs = pauseJobs != 0
	rec.FreezeAIMutations = freezeAI != 0
	rec.TOTPConfigured = totpCfg != 0
	rec.ShieldPorts = decodePortSlice(rec.ShieldPortsJSON)
	rec.ProtectedPorts = decodePortSlice(rec.ProtectedPortsJSON)
	return rec, nil
}

func decodePortSlice(raw string) []int {
	if raw == "" {
		return []int{}
	}
	var out []int
	if err := json.Unmarshal([]byte(raw), &out); err != nil || out == nil {
		return []int{}
	}
	return out
}

func encodePortSlice(ports []int, fallbackJSON, defaultJSON string) string {
	if ports != nil {
		raw, err := json.Marshal(ports)
		if err == nil {
			return string(raw)
		}
	}
	if fallbackJSON != "" {
		return fallbackJSON
	}
	return defaultJSON
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func readLastAcceptedStepTx(ctx context.Context, tx *sql.Tx, nodeID string) (int64, bool, error) {
	var step int64
	err := tx.QueryRowContext(
		ctx,
		`SELECT last_accepted_step FROM panic_states WHERE node_id = ?`,
		nodeID,
	).Scan(&step)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return step, true, nil
}

func upsertPanicStateTx(ctx context.Context, tx *sql.Tx, rec PanicStateRecord) error {
	var exists int
	err := tx.QueryRowContext(
		ctx,
		`SELECT count(*) FROM panic_states WHERE node_id = ?`,
		rec.NodeID,
	).Scan(&exists)
	if err != nil {
		return err
	}
	if exists == 0 {
		var total int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM panic_states`).Scan(&total); err != nil {
			return err
		}
		if total >= MaxPanicStates {
			return ErrCapacityExceeded
		}
	}

	shieldJSON := encodePortSlice(rec.ShieldPorts, rec.ShieldPortsJSON, "[]")
	protectedJSON := encodePortSlice(rec.ProtectedPorts, rec.ProtectedPortsJSON, "[22,8443,51820]")

	_, err = tx.ExecContext(
		ctx,
		`INSERT INTO panic_states (`+panicStateColumns+`)
		 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(node_id) DO UPDATE SET
		   current_level = excluded.current_level,
		   lockdown_active = excluded.lockdown_active,
		   recommended_firewall_profile = excluded.recommended_firewall_profile,
		   pause_nonessential_jobs = excluded.pause_nonessential_jobs,
		   freeze_ai_mutations = excluded.freeze_ai_mutations,
		   shield_ports_json = excluded.shield_ports_json,
		   protected_ports_json = excluded.protected_ports_json,
		   ssh_port = excluded.ssh_port,
		   wireguard_port = excluded.wireguard_port,
		   core_tunnel_port = excluded.core_tunnel_port,
		   totp_configured = excluded.totp_configured,
		   last_accepted_step = excluded.last_accepted_step,
		   pre_lockdown_checkpoint_id = excluded.pre_lockdown_checkpoint_id,
		   reason = excluded.reason,
		   updated_by = excluded.updated_by,
		   updated_at = excluded.updated_at`,
		rec.NodeID,
		rec.CurrentLevel,
		boolToInt(rec.LockdownActive),
		rec.RecommendedFirewallProfile,
		boolToInt(rec.PauseNonessentialJobs),
		boolToInt(rec.FreezeAIMutations),
		shieldJSON,
		protectedJSON,
		rec.SSHPort,
		rec.WireGuardPort,
		rec.CoreTunnelPort,
		boolToInt(rec.TOTPConfigured),
		rec.LastAcceptedStep,
		rec.PreLockdownCheckpointID,
		rec.Reason,
		rec.UpdatedBy,
		rec.UpdatedAt,
	)
	return err
}

// GetPanicState returns the persisted panic state for nodeID or ErrNotFound.
func (s *Store) GetPanicState(ctx context.Context, nodeID string) (PanicStateRecord, error) {
	rec, err := scanPanicState(s.reader.QueryRowContext(
		ctx,
		`SELECT `+panicStateColumns+` FROM panic_states WHERE node_id = ?`,
		nodeID,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return PanicStateRecord{}, ErrNotFound
	}
	return rec, err
}

// ListPanicStates returns all persisted panic_states rows ordered by node_id ascending.
func (s *Store) ListPanicStates(ctx context.Context) ([]PanicStateRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT `+panicStateColumns+` FROM panic_states ORDER BY node_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []PanicStateRecord{}
	for rows.Next() {
		rec, scanErr := scanPanicState(rows)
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

// UpsertPanicState inserts or updates a panic_states row enforcing MaxPanicStates.
func (s *Store) UpsertPanicState(ctx context.Context, rec PanicStateRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := upsertPanicStateTx(ctx, tx, rec); err != nil {
		return err
	}
	return tx.Commit()
}

// CommitPanicTransitionTx atomically enforces monotonic last_accepted_step replay protection,
// upserts panic_states, inserts panic_totp_verifications, and appends a hash-chained panic_action_log entry.
func (s *Store) CommitPanicTransitionTx(
	ctx context.Context,
	in CommitPanicTransitionInput,
) (PanicActionRecord, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return PanicActionRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	currentStep, _, err := readLastAcceptedStepTx(ctx, tx, in.State.NodeID)
	if err != nil {
		return PanicActionRecord{}, err
	}
	if in.Verification.MatchedStep <= currentStep || in.State.LastAcceptedStep <= currentStep {
		return PanicActionRecord{}, fmt.Errorf("%w: matched step %d is not newer than %d", ErrConflict, in.Verification.MatchedStep, currentStep)
	}
	if err := upsertPanicStateTx(ctx, tx, in.State); err != nil {
		return PanicActionRecord{}, err
	}
	if _, err := insertPanicTOTPVerificationTx(ctx, tx, in.Verification); err != nil {
		return PanicActionRecord{}, err
	}
	actionRec, err := appendPanicActionTx(ctx, tx, in.Action)
	if err != nil {
		return PanicActionRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return PanicActionRecord{}, err
	}
	return actionRec, nil
}

// RecordPanicTOTPRotationVerificationTx atomically checks and advances last_accepted_step
// while recording a successful rotate_totp verification so rotation codes cannot be replayed.
func (s *Store) RecordPanicTOTPRotationVerificationTx(
	ctx context.Context,
	nodeID, actor, updatedAt string,
	verification PanicTOTPVerificationRecord,
) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	currentStep, exists, err := readLastAcceptedStepTx(ctx, tx, nodeID)
	if err != nil {
		return err
	}
	if verification.MatchedStep <= currentStep {
		return fmt.Errorf("%w: matched step %d is not newer than %d", ErrConflict, verification.MatchedStep, currentStep)
	}
	if exists {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE panic_states SET last_accepted_step = ?, updated_by = ?, updated_at = ? WHERE node_id = ?`,
			verification.MatchedStep,
			actor,
			updatedAt,
			nodeID,
		); err != nil {
			return err
		}
	} else {
		def := DefaultPanicStateRecord(nodeID)
		def.TOTPConfigured = true
		def.LastAcceptedStep = verification.MatchedStep
		def.UpdatedBy = actor
		def.UpdatedAt = updatedAt
		if err := upsertPanicStateTx(ctx, tx, def); err != nil {
			return err
		}
	}
	if _, err := insertPanicTOTPVerificationTx(ctx, tx, verification); err != nil {
		return err
	}
	return tx.Commit()
}
