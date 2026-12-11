package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	StatusQueued     = "queued"
	StatusLeased     = "leased"
	StatusSucceeded  = "succeeded"
	StatusFailed     = "failed"
	StatusDeadLetter = "dead_letter"
	timestampLayout  = "2006-01-02T15:04:05.000000000Z"
)

var (
	// ErrNoJobAvailable indicates no eligible job is ready to be leased in the target queue.
	ErrNoJobAvailable = errors.New("jobs: no eligible job available")
	// ErrLeaseLost indicates a worker attempted to heartbeat, complete, or fail a job it no longer owns.
	ErrLeaseLost = errors.New("jobs: lease expired or owned by another worker")
)

// Config parameterizes the SQLite durable job queue (ADR-011).
type Config struct {
	DefaultLeaseTTL    time.Duration
	DefaultMaxAttempts int
	BaseBackoff        time.Duration
	MaxBackoff         time.Duration
	Now                func() time.Time
}

// EnqueueInput specifies parameters for persisting a background job.
type EnqueueInput struct {
	TenantID       string
	Queue          string
	Kind           string
	IdempotencyKey string
	Payload        any
	MaxAttempts    int
	RunAfter       time.Time
}

// Job represents a persisted background job record in SQLite.
type Job struct {
	ID             string          `json:"id"`
	TenantID       string          `json:"tenant_id"`
	Queue          string          `json:"queue"`
	Kind           string          `json:"kind"`
	IdempotencyKey string          `json:"idempotency_key,omitempty"`
	Payload        json.RawMessage `json:"payload"`
	Status         string          `json:"status"`
	Attempts       int             `json:"attempts"`
	MaxAttempts    int             `json:"max_attempts"`
	LeaseOwner     string          `json:"lease_owner,omitempty"`
	LeaseUntil     string          `json:"lease_until,omitempty"`
	RunAfter       string          `json:"run_after"`
	Result         json.RawMessage `json:"result,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	CreatedAt      string          `json:"created_at"`
	UpdatedAt      string          `json:"updated_at"`
	CompletedAt    string          `json:"completed_at,omitempty"`
}

// ListFilter filters read-only job queries (used by GET /api/v2/jobs).
type ListFilter struct {
	Queue  string
	Status string
	Limit  int
}

// Stats summarizes job queue counts grouped by status.
type Stats struct {
	Total      int `json:"total"`
	Queued     int `json:"queued"`
	Leased     int `json:"leased"`
	Succeeded  int `json:"succeeded"`
	Failed     int `json:"failed"`
	DeadLetter int `json:"dead_letter"`
}

// Queue manages durable background jobs in SQLite with time-bounded leases and crash recovery.
type Queue struct {
	store *store.Store
	cfg   Config
}

// New constructs a durable SQLite Job Queue backed by st.
func New(st *store.Store, cfg Config) (*Queue, error) {
	if st == nil {
		return nil, errors.New("jobs: store must not be nil")
	}
	if cfg.DefaultLeaseTTL <= 0 {
		cfg.DefaultLeaseTTL = 30 * time.Second
	}
	if cfg.DefaultMaxAttempts <= 0 {
		cfg.DefaultMaxAttempts = 3
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = 200 * time.Millisecond
	}
	if cfg.MaxBackoff < cfg.BaseBackoff {
		cfg.MaxBackoff = 30 * time.Second
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Queue{store: st, cfg: cfg}, nil
}

// Enqueue inserts a job atomically into SQLite (deduplicating when IdempotencyKey already exists).
func (q *Queue) Enqueue(ctx context.Context, in EnqueueInput) (*Job, bool, error) {
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		return nil, false, errors.New("jobs: kind is required")
	}
	tenantID := strings.TrimSpace(in.TenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	queueName := strings.TrimSpace(in.Queue)
	if queueName == "" {
		queueName = "default"
	}
	idemKey := strings.TrimSpace(in.IdempotencyKey)

	payloadBytes := []byte("{}")
	if in.Payload != nil {
		var err error
		payloadBytes, err = json.Marshal(in.Payload)
		if err != nil {
			return nil, false, fmt.Errorf("marshal job payload: %w", err)
		}
	}

	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = q.cfg.DefaultMaxAttempts
	}
	now := q.cfg.Now().UTC()
	runAfter := in.RunAfter
	if runAfter.IsZero() {
		runAfter = now
	} else {
		runAfter = runAfter.UTC()
	}
	nowStr := now.Format(timestampLayout)
	runAfterStr := runAfter.Format(timestampLayout)

	jobID, err := randomJobID()
	if err != nil {
		return nil, false, err
	}

	var idemArg any
	if idemKey != "" {
		idemArg = idemKey
	}
	res, err := q.store.WriterDB().ExecContext(
		ctx,
		`INSERT INTO jobs (
			id, tenant_id, queue, kind, idempotency_key, payload_json, status,
			attempts, max_attempts, run_after, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, 'queued', 0, ?, ?, ?, ?)
		ON CONFLICT DO NOTHING`,
		jobID, tenantID, queueName, kind, idemArg, string(payloadBytes), maxAttempts, runAfterStr, nowStr, nowStr,
	)
	if err != nil {
		return nil, false, fmt.Errorf("insert job: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	if affected == 0 && idemKey != "" {
		existing, findErr := getJobByColumn(ctx, q.store.ReaderDB(), "idempotency_key", idemKey)
		if findErr != nil {
			return nil, false, findErr
		}
		return existing, true, nil
	}
	return &Job{
		ID:             jobID,
		TenantID:       tenantID,
		Queue:          queueName,
		Kind:           kind,
		IdempotencyKey: idemKey,
		Payload:        json.RawMessage(payloadBytes),
		Status:         StatusQueued,
		Attempts:       0,
		MaxAttempts:    maxAttempts,
		RunAfter:       runAfterStr,
		CreatedAt:      nowStr,
		UpdatedAt:      nowStr,
	}, false, nil
}

// ClaimNext atomically reaps exhausted crashed leases and claims the next ready queued or expired-lease job.
func (q *Queue) ClaimNext(ctx context.Context, queueName, workerID string, leaseTTL time.Duration) (*Job, error) {
	cleanWorker := strings.TrimSpace(workerID)
	if cleanWorker == "" {
		return nil, errors.New("jobs: workerID is required")
	}
	cleanQueue := strings.TrimSpace(queueName)
	if cleanQueue == "" {
		cleanQueue = "default"
	}
	if leaseTTL <= 0 {
		leaseTTL = q.cfg.DefaultLeaseTTL
	}

	now := q.cfg.Now().UTC()
	nowStr := now.Format(timestampLayout)
	leaseUntilStr := now.Add(leaseTTL).Format(timestampLayout)

	tx, err := q.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Transition crashed leases that already exhausted max_attempts into dead_letter.
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE jobs
		 SET status = 'dead_letter',
		     lease_owner = '',
		     lease_until = '',
		     last_error = CASE WHEN last_error = '' THEN 'worker lease expired at max_attempts' ELSE last_error END,
		     completed_at = ?,
		     updated_at = ?
		 WHERE queue = ?
		   AND status = 'leased'
		   AND lease_until != ''
		   AND lease_until <= ?
		   AND attempts >= max_attempts`,
		nowStr, nowStr, cleanQueue, nowStr,
	); err != nil {
		return nil, err
	}

	var targetID string
	var curAttempts int
	err = tx.QueryRowContext(
		ctx,
		`SELECT id, attempts
		 FROM jobs
		 WHERE queue = ?
		   AND attempts < max_attempts
		   AND (
		        (status = 'queued' AND run_after <= ?)
		     OR (status = 'leased' AND lease_until != '' AND lease_until <= ?)
		   )
		 ORDER BY run_after ASC, created_at ASC
		 LIMIT 1`,
		cleanQueue, nowStr, nowStr,
	).Scan(&targetID, &curAttempts)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tx.Commit()
			return nil, ErrNoJobAvailable
		}
		return nil, err
	}

	if _, err := tx.ExecContext(
		ctx,
		`UPDATE jobs
		 SET status = 'leased',
		     attempts = ?,
		     lease_owner = ?,
		     lease_until = ?,
		     updated_at = ?
		 WHERE id = ?`,
		curAttempts+1, cleanWorker, leaseUntilStr, nowStr, targetID,
	); err != nil {
		return nil, err
	}

	claimed, err := getJobByColumn(ctx, tx, "id", targetID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return claimed, nil
}

// HeartbeatLease extends lease_until for an active lease owned by workerID (fencing stale workers).
func (q *Queue) HeartbeatLease(ctx context.Context, jobID, workerID string, leaseTTL time.Duration) error {
	if leaseTTL <= 0 {
		leaseTTL = q.cfg.DefaultLeaseTTL
	}
	now := q.cfg.Now().UTC()
	nowStr := now.Format(timestampLayout)
	untilStr := now.Add(leaseTTL).Format(timestampLayout)

	res, err := q.store.WriterDB().ExecContext(
		ctx,
		`UPDATE jobs
		 SET lease_until = ?, updated_at = ?
		 WHERE id = ? AND status = 'leased' AND lease_owner = ? AND lease_until > ?`,
		untilStr, nowStr, strings.TrimSpace(jobID), strings.TrimSpace(workerID), nowStr,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLeaseLost
	}
	return nil
}

// Complete marks a leased job as succeeded if workerID still holds an unexpired lease.
func (q *Queue) Complete(ctx context.Context, jobID, workerID string, result any) error {
	resBytes := []byte("{}")
	if result != nil {
		var err error
		resBytes, err = json.Marshal(result)
		if err != nil {
			return fmt.Errorf("marshal job result: %w", err)
		}
	}
	nowStr := q.cfg.Now().UTC().Format(timestampLayout)
	res, err := q.store.WriterDB().ExecContext(
		ctx,
		`UPDATE jobs
		 SET status = 'succeeded',
		     lease_owner = '',
		     lease_until = '',
		     result_json = ?,
		     last_error = '',
		     completed_at = ?,
		     updated_at = ?
		 WHERE id = ? AND status = 'leased' AND lease_owner = ? AND lease_until > ?`,
		string(resBytes), nowStr, nowStr, strings.TrimSpace(jobID), strings.TrimSpace(workerID), nowStr,
	)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrLeaseLost
	}
	return nil
}

// Fail records a job execution error, rescheduling with exponential backoff or dead-lettering at max_attempts.
func (q *Queue) Fail(ctx context.Context, jobID, workerID, errMsg string) error {
	now := q.cfg.Now().UTC()
	nowStr := now.Format(timestampLayout)
	cleanID := strings.TrimSpace(jobID)
	cleanWorker := strings.TrimSpace(workerID)

	tx, err := q.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	job, err := getJobByColumn(ctx, tx, "id", cleanID)
	if err != nil {
		_ = tx.Rollback()
		return ErrLeaseLost
	}
	if job.Status != StatusLeased || job.LeaseOwner != cleanWorker || job.LeaseUntil <= nowStr {
		_ = tx.Rollback()
		return ErrLeaseLost
	}

	if job.Attempts >= job.MaxAttempts {
		_, err = tx.ExecContext(
			ctx,
			`UPDATE jobs
			 SET status = 'dead_letter', lease_owner = '', lease_until = '',
			     last_error = ?, completed_at = ?, updated_at = ?
			 WHERE id = ?`,
			strings.TrimSpace(errMsg), nowStr, nowStr, cleanID,
		)
	} else {
		backoff := jobBackoff(job.Attempts, q.cfg.BaseBackoff, q.cfg.MaxBackoff)
		nextStr := now.Add(backoff).Format(timestampLayout)
		_, err = tx.ExecContext(
			ctx,
			`UPDATE jobs
			 SET status = 'queued', lease_owner = '', lease_until = '',
			     run_after = ?, last_error = ?, updated_at = ?
			 WHERE id = ?`,
			nextStr, strings.TrimSpace(errMsg), nowStr, cleanID,
		)
	}
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
