package audit

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// GenesisHash anchors the first entry in the SHA-256 audit chain.
	GenesisHash = "GENESIS"
	// DefaultListLimit caps default /api/v2/audit page size.
	DefaultListLimit = 100
	// MaxListLimit caps maximum /api/v2/audit page size.
	MaxListLimit = 500
)

var (
	sensitiveKeyPattern  = regexp.MustCompile(`(?i)(password|passwd|secret|token|api_key|apikey|private_key|authorization|csrf|totp|recovery)`)
	inlineBearerPattern  = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/-]+=*`)
	ErrInvalidAuditInput = errors.New("audit: actor, action, and status are required")
)

// EntryInput specifies a new audit event to append to the hash chain.
type EntryInput struct {
	Timestamp time.Time
	Actor     string
	Action    string
	Target    string
	Status    string
	Summary   string
	Details   map[string]any
}

// Entry represents a persisted, hash-chained audit record.
type Entry struct {
	Seq         int64          `json:"seq"`
	Timestamp   string         `json:"timestamp"`
	Actor       string         `json:"actor"`
	Action      string         `json:"action"`
	Target      string         `json:"target,omitempty"`
	Status      string         `json:"status"`
	Summary     string         `json:"summary"`
	Details     map[string]any `json:"details,omitempty"`
	DetailsJSON string         `json:"-"`
	PrevHash    string         `json:"prev_hash"`
	EntryHash   string         `json:"entry_hash"`
}

// VerifyReport summarizes full chain integrity verification across audit_logs.
type VerifyReport struct {
	Valid        bool   `json:"valid"`
	TotalEntries int    `json:"total_entries"`
	HeadHash     string `json:"head_hash"`
	LastHash     string `json:"last_hash"`
	BrokenAtSeq  int64  `json:"broken_at_seq,omitempty"`
	ErrorReason  string `json:"error,omitempty"`
}

type canonicalHashPayload struct {
	Seq         int64  `json:"seq"`
	Timestamp   string `json:"timestamp"`
	Actor       string `json:"actor"`
	Action      string `json:"action"`
	Target      string `json:"target"`
	Status      string `json:"status"`
	Summary     string `json:"summary"`
	DetailsJSON string `json:"details_json"`
	PrevHash    string `json:"prev_hash"`
}

// Logger manages the append-only SHA-256 hash-chained audit log in SQLite.
type Logger struct {
	store *store.Store
	mu    sync.Mutex
}

// New constructs an append-only Audit Logger backed by st.
func New(st *store.Store) (*Logger, error) {
	if st == nil {
		return nil, errors.New("audit: store must not be nil")
	}
	return &Logger{store: st}, nil
}

// ComputeEntryHash computes the canonical SHA-256 digest over all immutable audit fields.
func ComputeEntryHash(seq int64, timestamp, actor, action, target, status, summary, detailsJSON, prevHash string) string {
	payload := canonicalHashPayload{
		Seq:         seq,
		Timestamp:   timestamp,
		Actor:       actor,
		Action:      action,
		Target:      target,
		Status:      status,
		Summary:     summary,
		DetailsJSON: detailsJSON,
		PrevHash:    prevHash,
	}
	encoded, _ := json.Marshal(payload)
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// Append redacts sensitive fields, links to the chain tip inside an atomic transaction, and inserts one audit row.
func (l *Logger) Append(ctx context.Context, in EntryInput) (*Entry, error) {
	actor := strings.TrimSpace(in.Actor)
	action := strings.TrimSpace(in.Action)
	status := strings.TrimSpace(in.Status)
	if actor == "" || action == "" || status == "" {
		return nil, ErrInvalidAuditInput
	}
	ts := in.Timestamp
	if ts.IsZero() {
		ts = time.Now().UTC()
	} else {
		ts = ts.UTC()
	}
	tsStr := ts.Format(time.RFC3339Nano)
	target := strings.TrimSpace(in.Target)
	summary := redactInlineSecrets(strings.TrimSpace(in.Summary))
	sanitizedDetails := sanitizeDetailsMap(in.Details)
	detailsBytes, err := json.Marshal(sanitizedDetails)
	if err != nil {
		return nil, fmt.Errorf("marshal audit details: %w", err)
	}
	detailsJSON := string(detailsBytes)

	l.mu.Lock()
	defer l.mu.Unlock()

	tx, err := l.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin audit tx: %w", err)
	}

	var lastSeq int64
	var lastHash string
	rowErr := tx.QueryRowContext(ctx, `SELECT seq, entry_hash FROM audit_logs ORDER BY seq DESC LIMIT 1`).Scan(&lastSeq, &lastHash)
	var nextSeq int64
	var prevHash string
	switch {
	case errors.Is(rowErr, sql.ErrNoRows):
		nextSeq = 1
		prevHash = GenesisHash
	case rowErr != nil:
		_ = tx.Rollback()
		return nil, fmt.Errorf("read audit chain tip: %w", rowErr)
	default:
		nextSeq = lastSeq + 1
		prevHash = lastHash
	}

	entryHash := ComputeEntryHash(nextSeq, tsStr, actor, action, target, status, summary, detailsJSON, prevHash)
	if _, execErr := tx.ExecContext(
		ctx,
		`INSERT INTO audit_logs (seq, timestamp, actor, action, target, status, summary, details_json, prev_hash, entry_hash)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		nextSeq,
		tsStr,
		actor,
		action,
		target,
		status,
		summary,
		detailsJSON,
		prevHash,
		entryHash,
	); execErr != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("insert audit entry: %w", execErr)
	}
	if commitErr := tx.Commit(); commitErr != nil {
		return nil, fmt.Errorf("commit audit entry: %w", commitErr)
	}

	return &Entry{
		Seq:         nextSeq,
		Timestamp:   tsStr,
		Actor:       actor,
		Action:      action,
		Target:      target,
		Status:      status,
		Summary:     summary,
		Details:     sanitizedDetails,
		DetailsJSON: detailsJSON,
		PrevHash:    prevHash,
		EntryHash:   entryHash,
	}, nil
}

// Verify traverses the entire audit_logs table from GENESIS and detects any row edit, deletion, or chain break.
func (l *Logger) Verify(ctx context.Context) (*VerifyReport, error) {
	rows, err := l.store.ReaderDB().QueryContext(
		ctx,
		`SELECT seq, timestamp, actor, action, target, status, summary, details_json, prev_hash, entry_hash
		 FROM audit_logs ORDER BY seq ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("query audit chain: %w", err)
	}
	defer rows.Close()

	report := &VerifyReport{
		Valid:    true,
		HeadHash: GenesisHash,
		LastHash: GenesisHash,
	}

	var expectedSeq int64 = 1
	expectedPrev := GenesisHash

	for rows.Next() {
		var e Entry
		if scanErr := rows.Scan(
			&e.Seq,
			&e.Timestamp,
			&e.Actor,
			&e.Action,
			&e.Target,
			&e.Status,
			&e.Summary,
			&e.DetailsJSON,
			&e.PrevHash,
			&e.EntryHash,
		); scanErr != nil {
			return nil, fmt.Errorf("scan audit row: %w", scanErr)
		}
		report.TotalEntries++
		if report.TotalEntries == 1 {
			report.HeadHash = e.EntryHash
		}
		report.LastHash = e.EntryHash

		if e.Seq != expectedSeq {
			report.Valid = false
			report.BrokenAtSeq = e.Seq
			report.ErrorReason = fmt.Sprintf("sequence gap detected: expected seq %d, found %d", expectedSeq, e.Seq)
			return report, nil
		}
		if e.PrevHash != expectedPrev {
			report.Valid = false
			report.BrokenAtSeq = e.Seq
			report.ErrorReason = fmt.Sprintf("prev_hash mismatch at seq %d", e.Seq)
			return report, nil
		}
		recomputed := ComputeEntryHash(
			e.Seq,
			e.Timestamp,
			e.Actor,
			e.Action,
			e.Target,
			e.Status,
			e.Summary,
			e.DetailsJSON,
			e.PrevHash,
		)
		if subtle.ConstantTimeCompare([]byte(recomputed), []byte(e.EntryHash)) != 1 {
			report.Valid = false
			report.BrokenAtSeq = e.Seq
			report.ErrorReason = fmt.Sprintf("entry_hash tamper detected at seq %d", e.Seq)
			return report, nil
		}

		expectedSeq++
		expectedPrev = e.EntryHash
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit chain: %w", err)
	}
	return report, nil
}

// List returns the most recent audit entries (newest first) up to limit.
func (l *Logger) List(ctx context.Context, limit int) ([]Entry, error) {
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}
	rows, err := l.store.ReaderDB().QueryContext(
		ctx,
		`SELECT seq, timestamp, actor, action, target, status, summary, details_json, prev_hash, entry_hash
		 FROM audit_logs ORDER BY seq DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("list audit entries: %w", err)
	}
	defer rows.Close()

	out := make([]Entry, 0)
	for rows.Next() {
		var e Entry
		if err := rows.Scan(
			&e.Seq,
			&e.Timestamp,
			&e.Actor,
			&e.Action,
			&e.Target,
			&e.Status,
			&e.Summary,
			&e.DetailsJSON,
			&e.PrevHash,
			&e.EntryHash,
		); err != nil {
			return nil, err
		}
		if e.DetailsJSON != "" && e.DetailsJSON != "{}" {
			_ = json.Unmarshal([]byte(e.DetailsJSON), &e.Details)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func redactInlineSecrets(s string) string {
	return inlineBearerPattern.ReplaceAllString(s, "Bearer [REDACTED]")
}

func sanitizeDetailsMap(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if sensitiveKeyPattern.MatchString(k) {
			out[k] = "[REDACTED]"
			continue
		}
		if strVal, ok := v.(string); ok {
			out[k] = redactInlineSecrets(strVal)
			continue
		}
		out[k] = v
	}
	return out
}
