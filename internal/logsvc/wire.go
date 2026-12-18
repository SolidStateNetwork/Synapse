// Package logsvc owns Core SQLite saved-query/bookmark persistence, per-call read-only
// Vault project-secret injection, durable outbox burst publication, and stateless
// modules/logs IPC orchestration without cross-module Go imports (ADR-029, N4).
package logsvc

import (
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// ModuleName is the canonical module.v1 identifier for the logs engine.
	ModuleName = "logs"
	// PurposeProjectSecrets is the Vault purpose enumerated read-only per log query/burst call.
	PurposeProjectSecrets = "project-secrets"

	// MaxSavedQueries caps total persisted saved log queries in Core SQLite.
	MaxSavedQueries = store.MaxLogSavedQueries
	// MaxBookmarks caps total persisted log stream bookmarks in Core SQLite.
	MaxBookmarks = store.MaxLogBookmarks

	// DefaultCallTimeout bounds /v1/query and /v1/detect-burst module IPC calls.
	DefaultCallTimeout = 5 * time.Second

	// DefaultQueryLimit is the default line ceiling when omitted by callers.
	DefaultQueryLimit = 100
	// MaxQueryLimit is the hard per-query line ceiling enforced by ADR-029.
	MaxQueryLimit = 500

	// DefaultBurstWindowSeconds is the default error-burst evaluation window (5 minutes).
	DefaultBurstWindowSeconds = 300
	// MaxBurstWindowSeconds is the maximum supported error-burst window (24 hours).
	MaxBurstWindowSeconds = 86400
	// DefaultBurstThreshold is the default minimum error count triggering a burst event.
	DefaultBurstThreshold = 5
	// MaxBurstThreshold is the maximum supported error threshold.
	MaxBurstThreshold = 500
	// MaxBurstEntries caps candidate entries evaluated per detect-burst request.
	MaxBurstEntries = 1000

	// MinRedactionSecretLen skips short strings (< 6 trimmed bytes) to avoid over-redacting common words.
	MinRedactionSecretLen = 6

	SourceJournald  = "journald"
	SourceDocker    = "docker"
	SourceWorkspace = "workspace"

	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"

	// TopicErrorBurstDetected is the canonical Core outbox topic published on detected error bursts.
	TopicErrorBurstDetected = "logs.error_burst.detected"
)

type SavedQuery = store.LogSavedQueryRecord
type Bookmark = store.LogBookmarkRecord

// SavedQueryInput specifies saved log query configuration for CreateSavedQuery and UpdateSavedQuery.
type SavedQueryInput struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Target     string `json:"target"`
	Level      string `json:"level,omitempty"`
	Contains   string `json:"contains,omitempty"`
	LimitLines int    `json:"limit_lines,omitempty"`
}

// BookmarkInput specifies a log stream bookmark for CreateBookmark.
type BookmarkInput struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Source   string `json:"source"`
	Target   string `json:"target"`
	AnchorTS string `json:"anchor_ts"`
	Note     string `json:"note,omitempty"`
}

// QueryInput specifies a live read-only log query. RedactSecrets carries optional internal
// transient values (json:"-") and is never accepted or echoed over public HTTP endpoints.
type QueryInput struct {
	Source        string   `json:"source"`
	Target        string   `json:"target"`
	Limit         int      `json:"limit,omitempty"`
	Since         string   `json:"since,omitempty"`
	Until         string   `json:"until,omitempty"`
	Level         string   `json:"level,omitempty"`
	Contains      string   `json:"contains,omitempty"`
	Cursor        string   `json:"cursor,omitempty"`
	RedactSecrets []string `json:"-"`
}

// QueryEntry represents one scrubbed log entry returned by modules/logs.
type QueryEntry struct {
	TS            string `json:"ts"`
	Level         string `json:"level"`
	Message       string `json:"message"`
	RedactedCount int    `json:"redacted_count"`
}

// QueryResult is the sanitized response returned by Service.Query.
type QueryResult struct {
	OK            bool         `json:"ok"`
	Source        string       `json:"source"`
	Target        string       `json:"target"`
	Entries       []QueryEntry `json:"entries"`
	Truncated     bool         `json:"truncated"`
	RedactedTotal int          `json:"redacted_total"`
	NextCursor    string       `json:"next_cursor"`
	ErrorClass    string       `json:"error_class,omitempty"`
	Error         string       `json:"error,omitempty"`
}

// BurstInputEntry represents one candidate log entry evaluated for error bursts.
type BurstInputEntry struct {
	TS      string `json:"ts"`
	Level   string `json:"level,omitempty"`
	Message string `json:"message"`
}

// DetectBurstInput specifies parameters for error-burst detection. When Entries is omitted,
// Service.DetectBurst first queries recent error entries for (Source, Target).
type DetectBurstInput struct {
	Source        string            `json:"source"`
	Target        string            `json:"target"`
	Now           string            `json:"now,omitempty"`
	WindowSeconds int               `json:"window_seconds,omitempty"`
	Threshold     int               `json:"threshold,omitempty"`
	Entries       []BurstInputEntry `json:"entries,omitempty"`
	RedactSecrets []string          `json:"-"`
}

// BurstEvent is the scrubbed event payload produced by modules/logs when error_count >= threshold.
type BurstEvent struct {
	Topic          string `json:"topic"`
	Source         string `json:"source"`
	Target         string `json:"target"`
	ErrorCount     int    `json:"error_count"`
	WindowSeconds  int    `json:"window_seconds"`
	SampleMessage  string `json:"sample_message"`
	DetectedAt     string `json:"detected_at"`
	IdempotencyKey string `json:"idempotency_key"`
}

// DetectBurstResult summarizes error-burst evaluation and durable outbox publication.
type DetectBurstResult struct {
	OK                 bool        `json:"ok"`
	BurstDetected      bool        `json:"burst_detected"`
	ErrorCount         int         `json:"error_count"`
	Threshold          int         `json:"threshold"`
	WindowSeconds      int         `json:"window_seconds"`
	Event              *BurstEvent `json:"event,omitempty"`
	OutboxEventID      int64       `json:"outbox_event_id,omitempty"`
	OutboxDeduplicated bool        `json:"outbox_deduplicated,omitempty"`
	ErrorClass         string      `json:"error_class,omitempty"`
	Error              string      `json:"error,omitempty"`
}

// ErrorBurstOutboxPayload is published to events.Outbox under TopicErrorBurstDetected.
type ErrorBurstOutboxPayload struct {
	Topic          string `json:"topic"`
	Source         string `json:"source"`
	Target         string `json:"target"`
	EntityID       string `json:"entity_id"`
	Severity       string `json:"severity"`
	Summary        string `json:"summary"`
	ErrorCount     int    `json:"error_count"`
	WindowSeconds  int    `json:"window_seconds"`
	SampleMessage  string `json:"sample_message"`
	DetectedAt     string `json:"detected_at"`
	IdempotencyKey string `json:"idempotency_key"`
}

type wireQueryRequest struct {
	Source        string   `json:"source"`
	Target        string   `json:"target"`
	Limit         int      `json:"limit,omitempty"`
	Since         string   `json:"since,omitempty"`
	Until         string   `json:"until,omitempty"`
	Level         string   `json:"level,omitempty"`
	Contains      string   `json:"contains,omitempty"`
	Cursor        string   `json:"cursor,omitempty"`
	RedactSecrets []string `json:"redact_secrets,omitempty"`
}

type wireQueryResponse struct {
	OK            bool         `json:"ok"`
	Source        string       `json:"source"`
	Target        string       `json:"target"`
	Entries       []QueryEntry `json:"entries"`
	Truncated     bool         `json:"truncated"`
	RedactedTotal int          `json:"redacted_total"`
	NextCursor    string       `json:"next_cursor"`
	ErrorClass    string       `json:"error_class,omitempty"`
	Error         string       `json:"error,omitempty"`
}

type wireDetectBurstRequest struct {
	Source        string            `json:"source"`
	Target        string            `json:"target"`
	Now           string            `json:"now,omitempty"`
	WindowSeconds int               `json:"window_seconds,omitempty"`
	Threshold     int               `json:"threshold,omitempty"`
	Entries       []BurstInputEntry `json:"entries"`
	RedactSecrets []string          `json:"redact_secrets,omitempty"`
}

type wireDetectBurstResponse struct {
	OK            bool        `json:"ok"`
	BurstDetected bool        `json:"burst_detected"`
	ErrorCount    int         `json:"error_count"`
	Threshold     int         `json:"threshold"`
	WindowSeconds int         `json:"window_seconds"`
	Event         *BurstEvent `json:"event,omitempty"`
}
