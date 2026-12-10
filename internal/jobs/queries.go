package jobs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// Get retrieves a single Job by ID from SQLite.
func (q *Queue) Get(ctx context.Context, jobID string) (*Job, error) {
	j, err := getJobByColumn(ctx, q.store.ReaderDB(), "id", strings.TrimSpace(jobID))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, store.ErrNotFound
		}
		return nil, err
	}
	return j, nil
}

// List returns recent jobs matching filter ordered newest first (read-only view for GET /api/v2/jobs).
func (q *Queue) List(ctx context.Context, filter ListFilter) ([]Job, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	query := `SELECT id, tenant_id, queue, kind, COALESCE(idempotency_key, ''), payload_json, status,
	                 attempts, max_attempts, lease_owner, lease_until, run_after, result_json,
	                 last_error, created_at, updated_at, completed_at
	          FROM jobs WHERE 1=1`
	args := []any{}
	if cleanQ := strings.TrimSpace(filter.Queue); cleanQ != "" {
		query += ` AND queue = ?`
		args = append(args, cleanQ)
	}
	if cleanSt := strings.TrimSpace(filter.Status); cleanSt != "" {
		query += ` AND status = ?`
		args = append(args, cleanSt)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := q.store.ReaderDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()

	out := make([]Job, 0)
	for rows.Next() {
		j, scanErr := scanJob(rows.Scan)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// Stats returns aggregate job counts grouped by status.
func (q *Queue) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	rows, err := q.store.ReaderDB().QueryContext(ctx, `SELECT status, COUNT(*) FROM jobs GROUP BY status`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var status string
		var cnt int
		if err := rows.Scan(&status, &cnt); err != nil {
			return st, err
		}
		st.Total += cnt
		switch status {
		case StatusQueued:
			st.Queued = cnt
		case StatusLeased:
			st.Leased = cnt
		case StatusSucceeded:
			st.Succeeded = cnt
		case StatusFailed:
			st.Failed = cnt
		case StatusDeadLetter:
			st.DeadLetter = cnt
		}
	}
	return st, rows.Err()
}

func getJobByColumn(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, col, val string) (*Job, error) {
	if col != "id" && col != "idempotency_key" {
		return nil, errors.New("jobs: unsupported lookup column")
	}
	row := q.QueryRowContext(
		ctx,
		`SELECT id, tenant_id, queue, kind, COALESCE(idempotency_key, ''), payload_json, status,
		        attempts, max_attempts, lease_owner, lease_until, run_after, result_json,
		        last_error, created_at, updated_at, completed_at
		 FROM jobs WHERE `+col+` = ?`,
		val,
	)
	j, err := scanJob(row.Scan)
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func scanJob(scanFn func(dest ...any) error) (Job, error) {
	var j Job
	var payloadStr, resultStr string
	if err := scanFn(
		&j.ID, &j.TenantID, &j.Queue, &j.Kind, &j.IdempotencyKey, &payloadStr, &j.Status,
		&j.Attempts, &j.MaxAttempts, &j.LeaseOwner, &j.LeaseUntil, &j.RunAfter, &resultStr,
		&j.LastError, &j.CreatedAt, &j.UpdatedAt, &j.CompletedAt,
	); err != nil {
		return Job{}, err
	}
	j.Payload = json.RawMessage(payloadStr)
	if resultStr != "" && resultStr != "{}" {
		j.Result = json.RawMessage(resultStr)
	}
	return j, nil
}

func jobBackoff(attempt int, base, maxDelay time.Duration) time.Duration {
	if attempt <= 1 {
		return base
	}
	d := base
	for i := 1; i < attempt; i++ {
		if d >= maxDelay/2 {
			return maxDelay
		}
		d *= 2
	}
	if d > maxDelay {
		return maxDelay
	}
	return d
}

func randomJobID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "job_" + hex.EncodeToString(buf), nil
}
