package events

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
)

type claimedDelivery struct {
	env         modulecontract.EventEnvelope
	consumer    string
	attempts    int
	maxAttempts int
}

// Start launches the background SQLite outbox dispatcher loop until Stop or ctx cancellation.
func (o *Outbox) Start(ctx context.Context) {
	o.mu.Lock()
	if o.loopCancel != nil {
		o.mu.Unlock()
		return
	}
	loopCtx, cancel := context.WithCancel(ctx)
	o.loopCancel = cancel
	o.loopWG.Add(1)
	o.mu.Unlock()

	go func() {
		defer o.loopWG.Done()
		ticker := time.NewTicker(o.cfg.PollInterval)
		defer ticker.Stop()
		for {
			_, _ = o.DispatchOnce(loopCtx)
			select {
			case <-loopCtx.Done():
				return
			case <-o.wakeCh:
			case <-ticker.C:
			}
		}
	}()
}

// Stop halts the background dispatcher loop and waits for any in-flight batch to return.
func (o *Outbox) Stop() {
	o.mu.Lock()
	cancel := o.loopCancel
	o.loopCancel = nil
	o.mu.Unlock()
	if cancel != nil {
		cancel()
		o.loopWG.Wait()
	}
}

// DispatchOnce reaps expired leases, claims due deliveries across all registered consumers,
// dispatches them with their durable idempotency key, and records acks, backoff retries, or dead letters.
func (o *Outbox) DispatchOnce(ctx context.Context) (int, error) {
	o.mu.RLock()
	names := make([]string, 0, len(o.consumers))
	handlers := make(map[string]DeliverFunc, len(o.consumers))
	for name, fn := range o.consumers {
		names = append(names, name)
		handlers[name] = fn
	}
	o.mu.RUnlock()
	sort.Strings(names)

	processed := 0
	for _, consumer := range names {
		claimed, err := o.claimBatch(ctx, consumer)
		if err != nil {
			return processed, err
		}
		fn := handlers[consumer]
		for _, item := range claimed {
			if ctx.Err() != nil {
				return processed, ctx.Err()
			}
			deliverErr := fn(ctx, item.env)
			if deliverErr == nil {
				if ackErr := o.markAcked(ctx, consumer, item.env.EventID); ackErr != nil {
					return processed, ackErr
				}
			} else {
				if failErr := o.markFailed(ctx, item, deliverErr); failErr != nil {
					return processed, failErr
				}
			}
			processed++
		}
	}
	return processed, nil
}

func (o *Outbox) claimBatch(ctx context.Context, consumer string) ([]claimedDelivery, error) {
	now := o.cfg.Now().UTC()
	nowStr := now.Format(timestampLayout)
	leaseUntilStr := now.Add(o.cfg.LeaseTTL).Format(timestampLayout)

	tx, err := o.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Reap any crashed in-flight deliveries that already reached max_attempts and whose lease expired.
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE event_deliveries
		 SET status = 'dead_letter',
		     lease_until = '',
		     dead_lettered_at = ?,
		     last_error = CASE WHEN last_error = '' THEN 'in-flight lease expired after crash at max_attempts' ELSE last_error END,
		     updated_at = ?
		 WHERE consumer = ?
		   AND status = 'in_flight'
		   AND lease_until != ''
		   AND lease_until <= ?
		   AND attempts >= max_attempts`,
		nowStr, nowStr, consumer, nowStr,
	); err != nil {
		return nil, err
	}

	rows, err := tx.QueryContext(
		ctx,
		`SELECT d.event_id, d.attempts, d.max_attempts,
		        e.tenant_id, e.topic, e.idempotency_key, e.payload_json, e.created_at
		 FROM event_deliveries d
		 JOIN events e ON e.id = d.event_id
		 WHERE d.consumer = ?
		   AND d.attempts < d.max_attempts
		   AND (
		        (d.status = 'pending' AND d.next_attempt_at <= ?)
		     OR (d.status = 'in_flight' AND d.lease_until != '' AND d.lease_until <= ?)
		   )
		 ORDER BY d.event_id ASC
		 LIMIT ?`,
		consumer, nowStr, nowStr, o.cfg.BatchSize,
	)
	if err != nil {
		return nil, err
	}

	claimed := make([]claimedDelivery, 0)
	for rows.Next() {
		var item claimedDelivery
		var payloadStr string
		if scanErr := rows.Scan(
			&item.env.EventID,
			&item.attempts,
			&item.maxAttempts,
			&item.env.TenantID,
			&item.env.Topic,
			&item.env.IdempotencyKey,
			&payloadStr,
			&item.env.CreatedAt,
		); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		item.consumer = consumer
		item.attempts++
		item.env.Payload = json.RawMessage(payloadStr)
		claimed = append(claimed, item)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	for _, item := range claimed {
		if _, err := tx.ExecContext(
			ctx,
			`UPDATE event_deliveries
			 SET status = 'in_flight',
			     attempts = ?,
			     lease_until = ?,
			     updated_at = ?
			 WHERE event_id = ? AND consumer = ?`,
			item.attempts, leaseUntilStr, nowStr, item.env.EventID, consumer,
		); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return claimed, nil
}

func (o *Outbox) markAcked(ctx context.Context, consumer string, eventID int64) error {
	nowStr := o.cfg.Now().UTC().Format(timestampLayout)
	tx, err := o.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(
		ctx,
		`UPDATE event_deliveries
		 SET status = 'acked',
		     lease_until = '',
		     acked_at = ?,
		     last_error = '',
		     updated_at = ?
		 WHERE event_id = ? AND consumer = ?`,
		nowStr, nowStr, eventID, consumer,
	); err != nil {
		return err
	}

	// Advance contiguous acknowledged cursor up to the lowest still-unacked delivery (or highest acked).
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO event_cursors (consumer, last_acked_event_id, updated_at)
		 VALUES (
		   ?,
		   COALESCE(
		     (SELECT MIN(event_id) - 1 FROM event_deliveries WHERE consumer = ? AND status IN ('pending', 'in_flight')),
		     (SELECT MAX(event_id) FROM event_deliveries WHERE consumer = ? AND status IN ('acked', 'dead_letter')),
		     0
		   ),
		   ?
		 )
		 ON CONFLICT(consumer) DO UPDATE SET
		   last_acked_event_id = excluded.last_acked_event_id,
		   updated_at = excluded.updated_at`,
		consumer, consumer, consumer, nowStr,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (o *Outbox) markFailed(ctx context.Context, item claimedDelivery, deliverErr error) error {
	now := o.cfg.Now().UTC()
	nowStr := now.Format(timestampLayout)
	errMsg := strings.TrimSpace(deliverErr.Error())

	if item.attempts >= item.maxAttempts {
		_, err := o.store.WriterDB().ExecContext(
			ctx,
			`UPDATE event_deliveries
			 SET status = 'dead_letter',
			     lease_until = '',
			     dead_lettered_at = ?,
			     last_error = ?,
			     updated_at = ?
			 WHERE event_id = ? AND consumer = ?`,
			nowStr, errMsg, nowStr, item.env.EventID, item.consumer,
		)
		return err
	}

	backoff := computeRetryBackoff(item.attempts, o.cfg.BaseBackoff, o.cfg.MaxBackoff)
	nextStr := now.Add(backoff).Format(timestampLayout)
	_, err := o.store.WriterDB().ExecContext(
		ctx,
		`UPDATE event_deliveries
		 SET status = 'pending',
		     lease_until = '',
		     next_attempt_at = ?,
		     last_error = ?,
		     updated_at = ?
		 WHERE event_id = ? AND consumer = ?`,
		nextStr, errMsg, nowStr, item.env.EventID, item.consumer,
	)
	return err
}

// ConsumerCursor returns the last contiguously acknowledged event ID for consumer.
func (o *Outbox) ConsumerCursor(ctx context.Context, consumer string) (int64, error) {
	var cursor int64
	err := o.store.ReaderDB().QueryRowContext(
		ctx,
		`SELECT COALESCE((SELECT last_acked_event_id FROM event_cursors WHERE consumer = ?), 0)`,
		strings.TrimSpace(consumer),
	).Scan(&cursor)
	return cursor, err
}

// Stats queries total event count and delivery status distribution across SQLite.
func (o *Outbox) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	if err := o.store.ReaderDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM events`).Scan(&st.TotalEvents); err != nil {
		return st, err
	}
	rows, err := o.store.ReaderDB().QueryContext(ctx, `SELECT status, COUNT(*) FROM event_deliveries GROUP BY status`)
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
		switch status {
		case StatusPending:
			st.Pending = cnt
		case StatusInFlight:
			st.InFlight = cnt
		case StatusAcked:
			st.Acked = cnt
		case StatusDeadLetter:
			st.DeadLetter = cnt
		}
	}
	return st, rows.Err()
}

// ListDeadLetters returns dead-lettered deliveries (optionally filtered by consumer).
func (o *Outbox) ListDeadLetters(ctx context.Context, consumer string, limit int) ([]Delivery, error) {
	if limit <= 0 {
		limit = 50
	}
	cleanConsumer := strings.TrimSpace(consumer)
	query := `SELECT d.event_id, d.consumer, d.status, d.attempts, d.max_attempts, d.next_attempt_at,
	                 d.dead_lettered_at, d.last_error, e.topic, e.idempotency_key, e.payload_json
	          FROM event_deliveries d
	          JOIN events e ON e.id = d.event_id
	          WHERE d.status = 'dead_letter'`
	args := []any{}
	if cleanConsumer != "" {
		query += ` AND d.consumer = ?`
		args = append(args, cleanConsumer)
	}
	query += ` ORDER BY d.event_id ASC LIMIT ?`
	args = append(args, limit)

	rows, err := o.store.ReaderDB().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list dead letters: %w", err)
	}
	defer rows.Close()

	out := make([]Delivery, 0)
	for rows.Next() {
		var d Delivery
		var nextRaw string
		if err := rows.Scan(
			&d.EventID, &d.Consumer, &d.Status, &d.Attempts, &d.MaxAttempts, &nextRaw,
			&d.DeadLetteredAt, &d.LastError, &d.Topic, &d.IdempotencyKey, &d.Payload,
		); err != nil {
			return nil, err
		}
		d.NextAttemptAt, _ = time.Parse(time.RFC3339Nano, nextRaw)
		out = append(out, d)
	}
	return out, rows.Err()
}

func computeRetryBackoff(attempt int, base, maxDelay time.Duration) time.Duration {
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
