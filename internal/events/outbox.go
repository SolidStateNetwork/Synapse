package events

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	StatusPending    = "pending"
	StatusInFlight   = "in_flight"
	StatusAcked      = "acked"
	StatusDeadLetter = "dead_letter"
	timestampLayout  = "2006-01-02T15:04:05.000000000Z"
)

// DeliverFunc delivers an outbox event envelope to a registered consumer; returning nil acknowledges it.
type DeliverFunc func(ctx context.Context, env modulecontract.EventEnvelope) error

// Config configures durable outbox leasing, retry backoff, dead-letter thresholds, and polling (ADR-011).
type Config struct {
	LeaseTTL           time.Duration
	PollInterval       time.Duration
	DefaultMaxAttempts int
	BaseBackoff        time.Duration
	MaxBackoff         time.Duration
	BatchSize          int
	Now                func() time.Time
}

// PublishInput describes an event to persist atomically into the SQLite outbox.
type PublishInput struct {
	TenantID       string
	Topic          string
	IdempotencyKey string
	Payload        any
	Consumers      []string
	MaxAttempts    int
}

// Event represents an immutable row in the SQLite events outbox table.
type Event struct {
	ID             int64           `json:"id"`
	TenantID       string          `json:"tenant_id"`
	Topic          string          `json:"topic"`
	IdempotencyKey string          `json:"idempotency_key"`
	Payload        json.RawMessage `json:"payload"`
	CreatedAt      time.Time       `json:"created_at"`
}

// Delivery tracks per-consumer delivery state, retry count, and dead-lettering for an Event.
type Delivery struct {
	EventID        int64     `json:"event_id"`
	Consumer       string    `json:"consumer"`
	Status         string    `json:"status"`
	Attempts       int       `json:"attempts"`
	MaxAttempts    int       `json:"max_attempts"`
	NextAttemptAt  time.Time `json:"next_attempt_at"`
	LeaseUntil     string    `json:"lease_until,omitempty"`
	AckedAt        string    `json:"acked_at,omitempty"`
	DeadLetteredAt string    `json:"dead_lettered_at,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	Topic          string    `json:"topic"`
	IdempotencyKey string    `json:"idempotency_key"`
	Payload        string    `json:"payload_json"`
}

// Stats summarizes outbox event and delivery counts across all consumers.
type Stats struct {
	TotalEvents int `json:"total_events"`
	Pending     int `json:"pending"`
	InFlight    int `json:"in_flight"`
	Acked       int `json:"acked"`
	DeadLetter  int `json:"dead_letter"`
}

// Outbox implements a durable SQLite at-least-once event outbox with idempotency keys,
// lease recovery, bounded exponential backoff retries, and dead-letter isolation.
type Outbox struct {
	store  *store.Store
	cfg    Config
	wakeCh chan struct{}

	mu         sync.RWMutex
	consumers  map[string]DeliverFunc
	loopCancel context.CancelFunc
	loopWG     sync.WaitGroup
}

// New constructs a durable Outbox backed by st.
func New(st *store.Store, cfg Config) (*Outbox, error) {
	if st == nil {
		return nil, errors.New("events: store must not be nil")
	}
	if cfg.LeaseTTL <= 0 {
		cfg.LeaseTTL = 5 * time.Second
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = 250 * time.Millisecond
	}
	if cfg.DefaultMaxAttempts <= 0 {
		cfg.DefaultMaxAttempts = 5
	}
	if cfg.BaseBackoff <= 0 {
		cfg.BaseBackoff = 150 * time.Millisecond
	}
	if cfg.MaxBackoff < cfg.BaseBackoff {
		cfg.MaxBackoff = 15 * time.Second
	}
	if cfg.BatchSize <= 0 {
		cfg.BatchSize = 32
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	return &Outbox{
		store:     st,
		cfg:       cfg,
		wakeCh:    make(chan struct{}, 1),
		consumers: make(map[string]DeliverFunc),
	}, nil
}

// RegisterConsumer attaches a delivery callback for consumerName and backfills any unacknowledged events
// published after consumerName's durable cursor so zero events are lost across restarts (R8).
func (o *Outbox) RegisterConsumer(ctx context.Context, consumerName string, fn DeliverFunc) error {
	clean := strings.TrimSpace(consumerName)
	if clean == "" || fn == nil {
		return errors.New("events: consumerName and DeliverFunc are required")
	}
	o.mu.Lock()
	o.consumers[clean] = fn
	o.mu.Unlock()

	nowStr := o.cfg.Now().UTC().Format(timestampLayout)
	tx, err := o.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin consumer backfill tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO event_cursors (consumer, last_acked_event_id, updated_at)
		 VALUES (?, 0, ?) ON CONFLICT(consumer) DO NOTHING`,
		clean, nowStr,
	); err != nil {
		return err
	}
	if _, err := tx.ExecContext(
		ctx,
		`INSERT INTO event_deliveries (
			event_id, consumer, status, attempts, max_attempts, next_attempt_at, updated_at
		)
		SELECT e.id, ?, 'pending', 0, ?, ?, ?
		FROM events e
		WHERE e.id > COALESCE((SELECT last_acked_event_id FROM event_cursors WHERE consumer = ?), 0)
		  AND NOT EXISTS (
			SELECT 1 FROM event_deliveries d WHERE d.event_id = e.id AND d.consumer = ?
		  )`,
		clean, o.cfg.DefaultMaxAttempts, nowStr, nowStr, clean, clean,
	); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	o.signalWake()
	return nil
}

// Publish persists an event and its per-consumer delivery rows atomically. Publishing with an
// existing IdempotencyKey is idempotent and returns (existingEvent, true, nil).
func (o *Outbox) Publish(ctx context.Context, in PublishInput) (*Event, bool, error) {
	return o.publish(ctx, nil, in)
}

// PublishTx stages an event and delivery rows in the caller's transaction.
// The caller owns commit/rollback; polling discovers committed rows without a wake.
// The transaction must belong to the same Store as this Outbox.
func (o *Outbox) PublishTx(ctx context.Context, tx *sql.Tx, in PublishInput) (*Event, bool, error) {
	if tx == nil {
		return nil, false, errors.New("events: transaction is required")
	}
	return o.publish(ctx, tx, in)
}

func (o *Outbox) publish(ctx context.Context, tx *sql.Tx, in PublishInput) (*Event, bool, error) {
	owned := tx == nil
	topic := strings.TrimSpace(in.Topic)
	if topic == "" {
		return nil, false, errors.New("events: topic is required")
	}
	tenantID := strings.TrimSpace(in.TenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	if idemKey == "" {
		var err error
		idemKey, err = randomEventKey()
		if err != nil {
			return nil, false, err
		}
	}

	payloadBytes := []byte("{}")
	if in.Payload != nil {
		if raw, ok := in.Payload.(json.RawMessage); ok && len(raw) > 0 {
			if !json.Valid(raw) {
				return nil, false, errors.New("events: invalid raw JSON payload")
			}
			payloadBytes = raw
		} else {
			var err error
			payloadBytes, err = json.Marshal(in.Payload)
			if err != nil {
				return nil, false, fmt.Errorf("marshal event payload: %w", err)
			}
		}
	}

	maxAttempts := in.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = o.cfg.DefaultMaxAttempts
	}

	consumers := o.collectTargetConsumers(in.Consumers)
	now := o.cfg.Now().UTC()
	nowStr := now.Format(timestampLayout)

	if owned {
		var err error
		tx, err = o.store.WriterDB().BeginTx(ctx, nil)
		if err != nil {
			return nil, false, fmt.Errorf("begin publish tx: %w", err)
		}
		defer func() { _ = tx.Rollback() }()
	}

	res, err := tx.ExecContext(
		ctx,
		`INSERT INTO events (tenant_id, topic, idempotency_key, payload_json, created_at)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(idempotency_key) DO NOTHING`,
		tenantID, topic, idemKey, string(payloadBytes), nowStr,
	)
	if err != nil {
		return nil, false, fmt.Errorf("insert event: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	if affected == 0 {
		existing, findErr := lookupEventByIdemKey(ctx, tx, idemKey)
		if findErr != nil {
			return nil, false, findErr
		}
		return existing, true, nil
	}
	eventID, err := res.LastInsertId()
	if err != nil {
		return nil, false, err
	}

	for _, cName := range consumers {
		if _, err := tx.ExecContext(
			ctx,
			`INSERT INTO event_deliveries (
				event_id, consumer, status, attempts, max_attempts, next_attempt_at, updated_at
			) VALUES (?, ?, 'pending', 0, ?, ?, ?)`,
			eventID, cName, maxAttempts, nowStr, nowStr,
		); err != nil {
			return nil, false, fmt.Errorf("insert event_delivery for %s: %w", cName, err)
		}
	}

	if owned {
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("commit publish tx: %w", err)
		}
		o.signalWake()
	}
	return &Event{
		ID:             eventID,
		TenantID:       tenantID,
		Topic:          topic,
		IdempotencyKey: idemKey,
		Payload:        json.RawMessage(payloadBytes),
		CreatedAt:      now,
	}, false, nil
}

func (o *Outbox) collectTargetConsumers(extra []string) []string {
	set := make(map[string]bool)
	o.mu.RLock()
	for name := range o.consumers {
		set[name] = true
	}
	o.mu.RUnlock()
	for _, c := range extra {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			set[trimmed] = true
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func lookupEventByIdemKey(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, idemKey string) (*Event, error) {
	var ev Event
	var payloadStr, createdStr string
	err := q.QueryRowContext(
		ctx,
		`SELECT id, tenant_id, topic, idempotency_key, payload_json, created_at
		 FROM events WHERE idempotency_key = ?`,
		idemKey,
	).Scan(&ev.ID, &ev.TenantID, &ev.Topic, &ev.IdempotencyKey, &payloadStr, &createdStr)
	if err != nil {
		return nil, err
	}
	ev.Payload = json.RawMessage(payloadStr)
	ev.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	return &ev, nil
}

func (o *Outbox) signalWake() {
	select {
	case o.wakeCh <- struct{}{}:
	default:
	}
}

func randomEventKey() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return "evt_" + hex.EncodeToString(buf), nil
}
