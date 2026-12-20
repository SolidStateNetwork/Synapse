package store

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// PanicActionGenesisHash anchors the first entry in panic_action_log.
const PanicActionGenesisHash = "GENESIS"

// PanicTOTPVerificationRecord represents a secret-free, code-free row in panic_totp_verifications.
type PanicTOTPVerificationRecord struct {
	ID          int64  `json:"id"`
	NodeID      string `json:"node_id"`
	Actor       string `json:"actor"`
	Source      string `json:"source"`
	Purpose     string `json:"purpose"`
	Verified    bool   `json:"verified"`
	MatchedStep int64  `json:"matched_step"`
	ErrorClass  string `json:"error_class"`
	CheckedAt   string `json:"checked_at"`
}

// PanicDrillRecord represents a sanitized row in panic_drills (migration 0012).
type PanicDrillRecord struct {
	ID                      string `json:"id"`
	NodeID                  string `json:"node_id"`
	KeyID                   string `json:"key_id"`
	Actor                   string `json:"actor"`
	Verified                bool   `json:"verified"`
	DecryptOK               bool   `json:"decrypt_ok"`
	AIBlocked               bool   `json:"ai_blocked"`
	LockdownVerified        bool   `json:"lockdown_verified"`
	ProtectedPortsPreserved bool   `json:"protected_ports_preserved"`
	ReplayBlocked           bool   `json:"replay_blocked"`
	ReleaseVerified         bool   `json:"release_verified"`
	ActionChainValid        bool   `json:"action_chain_valid"`
	ActionCount             int    `json:"action_count"`
	FinalChainHash          string `json:"final_chain_hash"`
	ErrorClass              string `json:"error_class"`
	CheckedAt               string `json:"checked_at"`
}

// PanicActionInput describes one secret-free entry to append to panic_action_log.
type PanicActionInput struct {
	NodeID        string
	Actor         string
	Source        string
	Action        string
	PreviousLevel string
	TargetLevel   string
	Reason        string
	CheckpointID  string
	CreatedAt     string
}

// PanicActionRecord represents a persisted hash-chained row in panic_action_log.
type PanicActionRecord struct {
	Seq           int64  `json:"seq"`
	NodeID        string `json:"node_id"`
	Actor         string `json:"actor"`
	Source        string `json:"source"`
	Action        string `json:"action"`
	PreviousLevel string `json:"previous_level"`
	TargetLevel   string `json:"target_level"`
	Reason        string `json:"reason"`
	CheckpointID  string `json:"checkpoint_id"`
	PrevHash      string `json:"prev_hash"`
	EntryHash     string `json:"entry_hash"`
	CreatedAt     string `json:"created_at"`
}

type panicActionHashPayload struct {
	Seq           int64  `json:"seq"`
	NodeID        string `json:"node_id"`
	Actor         string `json:"actor"`
	Source        string `json:"source"`
	Action        string `json:"action"`
	PreviousLevel string `json:"previous_level"`
	TargetLevel   string `json:"target_level"`
	Reason        string `json:"reason"`
	CheckpointID  string `json:"checkpoint_id"`
	CreatedAt     string `json:"created_at"`
	PrevHash      string `json:"prev_hash"`
}

const (
	panicVerifyColumns = `id,node_id,actor,source,purpose,verified,matched_step,error_class,checked_at`
	panicDrillColumns  = `id,node_id,key_id,actor,verified,decrypt_ok,ai_blocked,lockdown_verified,protected_ports_preserved,replay_blocked,release_verified,action_chain_valid,action_count,final_chain_hash,error_class,checked_at`
	panicActionColumns = `seq,node_id,actor,source,action,previous_level,target_level,reason,checkpoint_id,prev_hash,entry_hash,created_at`
)

// ComputePanicActionHash returns the canonical lowercase 64-hex SHA-256 digest for a panic_action_log entry.
func ComputePanicActionHash(
	seq int64,
	nodeID, actor, source, action, previousLevel, targetLevel, reason, checkpointID, createdAt, prevHash string,
) string {
	raw, _ := json.Marshal(panicActionHashPayload{
		Seq: seq, NodeID: nodeID, Actor: actor, Source: source, Action: action,
		PreviousLevel: previousLevel, TargetLevel: targetLevel, Reason: reason,
		CheckpointID: checkpointID, CreatedAt: createdAt, PrevHash: prevHash,
	})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func normalizePanicLimit(limit int) int {
	if limit <= 0 {
		return DefaultPanicListLimit
	}
	if limit > MaxPanicListLimit {
		return MaxPanicListLimit
	}
	return limit
}

func nodeFilterQuery(base, orderBy, nodeID string, limit int) (string, []any) {
	if strings.TrimSpace(nodeID) != "" {
		return base + ` WHERE node_id = ? ORDER BY ` + orderBy + ` LIMIT ?`, []any{nodeID, normalizePanicLimit(limit)}
	}
	return base + ` ORDER BY ` + orderBy + ` LIMIT ?`, []any{normalizePanicLimit(limit)}
}

func insertPanicTOTPVerificationTx(ctx context.Context, tx *sql.Tx, rec PanicTOTPVerificationRecord) (int64, error) {
	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO panic_totp_verifications (node_id,actor,source,purpose,verified,matched_step,error_class,checked_at)
		 VALUES (?,?,?,?,?,?,?,?)`,
		rec.NodeID, rec.Actor, rec.Source, rec.Purpose, boolToInt(rec.Verified), rec.MatchedStep, rec.ErrorClass, rec.CheckedAt,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// InsertPanicTOTPVerification inserts a single secret-free TOTP verification event.
func (s *Store) InsertPanicTOTPVerification(ctx context.Context, rec PanicTOTPVerificationRecord) (int64, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	id, err := insertPanicTOTPVerificationTx(ctx, tx, rec)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return id, nil
}

// CountFailedPanicTOTPSince counts human TOTP failures for nodeID at or after sinceRFC3339,
// excluding non-secret rejections so AI spam or rate-limit retries cannot DoS operators.
func (s *Store) CountFailedPanicTOTPSince(ctx context.Context, nodeID, sinceRFC3339 string) (int, error) {
	cleanSince := strings.TrimSpace(sinceRFC3339)
	if _, err := time.Parse(time.RFC3339Nano, cleanSince); err != nil {
		return 0, fmt.Errorf("store: invalid sinceRFC3339 timestamp: %w", err)
	}
	var cnt int
	err := s.reader.QueryRowContext(
		ctx,
		`SELECT count(*) FROM panic_totp_verifications
		 WHERE node_id = ? AND verified = 0
		   AND error_class NOT IN ('ai_actor_forbidden', 'rate_limited', 'module_unavailable', 'totp_not_configured')
		   AND julianday(checked_at) >= julianday(?)`,
		nodeID, cleanSince,
	).Scan(&cnt)
	return cnt, err
}

// ListPanicTOTPVerifications lists verification events (newest first), bounded to 1..500.
func (s *Store) ListPanicTOTPVerifications(ctx context.Context, nodeID string, limit int) ([]PanicTOTPVerificationRecord, error) {
	q, args := nodeFilterQuery(`SELECT `+panicVerifyColumns+` FROM panic_totp_verifications`, `id DESC`, nodeID, limit)
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []PanicTOTPVerificationRecord{}
	for rows.Next() {
		var rec PanicTOTPVerificationRecord
		var verified int
		if err := rows.Scan(&rec.ID, &rec.NodeID, &rec.Actor, &rec.Source, &rec.Purpose, &verified, &rec.MatchedStep, &rec.ErrorClass, &rec.CheckedAt); err != nil {
			return nil, err
		}
		rec.Verified = verified != 0
		out = append(out, rec)
	}
	return out, rows.Err()
}

// InsertPanicDrill inserts a sanitized break-glass drill result, returning ErrConflict on duplicate ID.
func (s *Store) InsertPanicDrill(ctx context.Context, rec PanicDrillRecord) error {
	_, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO panic_drills (`+panicDrillColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, rec.NodeID, rec.KeyID, rec.Actor, boolToInt(rec.Verified), boolToInt(rec.DecryptOK),
		boolToInt(rec.AIBlocked), boolToInt(rec.LockdownVerified), boolToInt(rec.ProtectedPortsPreserved),
		boolToInt(rec.ReplayBlocked), boolToInt(rec.ReleaseVerified), boolToInt(rec.ActionChainValid),
		rec.ActionCount, rec.FinalChainHash, rec.ErrorClass, rec.CheckedAt,
	)
	if isSQLiteUniqueErr(err) {
		return ErrConflict
	}
	return err
}

func scanPanicDrill(row rowScanner) (PanicDrillRecord, error) {
	var rec PanicDrillRecord
	var verified, decryptOK, aiBlocked, lockdownOK, protectedOK, replayBlocked, releaseOK, chainValid int
	err := row.Scan(
		&rec.ID, &rec.NodeID, &rec.KeyID, &rec.Actor,
		&verified, &decryptOK, &aiBlocked, &lockdownOK,
		&protectedOK, &replayBlocked, &releaseOK, &chainValid,
		&rec.ActionCount, &rec.FinalChainHash, &rec.ErrorClass, &rec.CheckedAt,
	)
	if err != nil {
		return PanicDrillRecord{}, err
	}
	rec.Verified = verified != 0
	rec.DecryptOK = decryptOK != 0
	rec.AIBlocked = aiBlocked != 0
	rec.LockdownVerified = lockdownOK != 0
	rec.ProtectedPortsPreserved = protectedOK != 0
	rec.ReplayBlocked = replayBlocked != 0
	rec.ReleaseVerified = releaseOK != 0
	rec.ActionChainValid = chainValid != 0
	return rec, nil
}

// GetPanicDrill fetches a single break-glass drill record by ID or returns ErrNotFound.
func (s *Store) GetPanicDrill(ctx context.Context, id string) (PanicDrillRecord, error) {
	rec, err := scanPanicDrill(s.reader.QueryRowContext(ctx, `SELECT `+panicDrillColumns+` FROM panic_drills WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return PanicDrillRecord{}, ErrNotFound
	}
	return rec, err
}

// ListPanicDrills lists break-glass drill results (newest first), bounded to 1..500.
func (s *Store) ListPanicDrills(ctx context.Context, nodeID string, limit int) ([]PanicDrillRecord, error) {
	q, args := nodeFilterQuery(`SELECT `+panicDrillColumns+` FROM panic_drills`, `checked_at DESC, id DESC`, nodeID, limit)
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []PanicDrillRecord{}
	for rows.Next() {
		rec, scanErr := scanPanicDrill(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func appendPanicActionTx(ctx context.Context, tx *sql.Tx, in PanicActionInput) (PanicActionRecord, error) {
	var lastSeq int64
	var lastHash string
	rowErr := tx.QueryRowContext(ctx, `SELECT seq, entry_hash FROM panic_action_log ORDER BY seq DESC LIMIT 1`).Scan(&lastSeq, &lastHash)
	var prevHash string
	switch {
	case errors.Is(rowErr, sql.ErrNoRows):
		lastSeq, prevHash = 0, PanicActionGenesisHash
	case rowErr != nil:
		return PanicActionRecord{}, rowErr
	default:
		prevHash = lastHash
	}

	var highWater int64
	_ = tx.QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name = 'panic_action_log'`).Scan(&highWater)
	if highWater > lastSeq {
		lastSeq = highWater
	}
	nextSeq := lastSeq + 1
	entryHash := ComputePanicActionHash(nextSeq, in.NodeID, in.Actor, in.Source, in.Action, in.PreviousLevel, in.TargetLevel, in.Reason, in.CheckpointID, in.CreatedAt, prevHash)
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO panic_action_log (`+panicActionColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		nextSeq, in.NodeID, in.Actor, in.Source, in.Action, in.PreviousLevel, in.TargetLevel, in.Reason, in.CheckpointID, prevHash, entryHash, in.CreatedAt,
	); err != nil {
		return PanicActionRecord{}, err
	}
	return PanicActionRecord{
		Seq: nextSeq, NodeID: in.NodeID, Actor: in.Actor, Source: in.Source,
		Action: in.Action, PreviousLevel: in.PreviousLevel, TargetLevel: in.TargetLevel,
		Reason: in.Reason, CheckpointID: in.CheckpointID, PrevHash: prevHash, EntryHash: entryHash, CreatedAt: in.CreatedAt,
	}, nil
}

// AppendPanicAction appends one SHA-256 hash-chained row to panic_action_log atomically.
func (s *Store) AppendPanicAction(ctx context.Context, in PanicActionInput) (PanicActionRecord, error) {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return PanicActionRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()
	rec, err := appendPanicActionTx(ctx, tx, in)
	if err != nil {
		return PanicActionRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return PanicActionRecord{}, err
	}
	return rec, nil
}

func scanPanicAction(row rowScanner) (PanicActionRecord, error) {
	var rec PanicActionRecord
	err := row.Scan(
		&rec.Seq, &rec.NodeID, &rec.Actor, &rec.Source,
		&rec.Action, &rec.PreviousLevel, &rec.TargetLevel, &rec.Reason,
		&rec.CheckpointID, &rec.PrevHash, &rec.EntryHash, &rec.CreatedAt,
	)
	return rec, err
}

// ListPanicActions lists hash-chained panic_action_log entries (newest first), bounded to 1..500.
func (s *Store) ListPanicActions(ctx context.Context, nodeID string, limit int) ([]PanicActionRecord, error) {
	q, args := nodeFilterQuery(`SELECT `+panicActionColumns+` FROM panic_action_log`, `seq DESC`, nodeID, limit)
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := []PanicActionRecord{}
	for rows.Next() {
		rec, scanErr := scanPanicAction(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// VerifyPanicActionChain validates sequential indices, GENESIS linkage, and SHA-256 digests across panic_action_log.
func (s *Store) VerifyPanicActionChain(ctx context.Context) (bool, int, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT `+panicActionColumns+` FROM panic_action_log ORDER BY seq ASC`)
	if err != nil {
		return false, 0, err
	}
	defer func() { _ = rows.Close() }()

	var expectedSeq int64 = 1
	expectedPrev := PanicActionGenesisHash
	count := 0
	for rows.Next() {
		rec, scanErr := scanPanicAction(rows)
		if scanErr != nil {
			return false, count, scanErr
		}
		count++
		if rec.Seq != expectedSeq || subtle.ConstantTimeCompare([]byte(rec.PrevHash), []byte(expectedPrev)) != 1 {
			return false, count, nil
		}
		want := ComputePanicActionHash(rec.Seq, rec.NodeID, rec.Actor, rec.Source, rec.Action, rec.PreviousLevel, rec.TargetLevel, rec.Reason, rec.CheckpointID, rec.CreatedAt, rec.PrevHash)
		if subtle.ConstantTimeCompare([]byte(rec.EntryHash), []byte(want)) != 1 {
			return false, count, nil
		}
		expectedSeq++
		expectedPrev = rec.EntryHash
	}
	if err := rows.Err(); err != nil {
		return false, count, err
	}
	return true, count, nil
}
