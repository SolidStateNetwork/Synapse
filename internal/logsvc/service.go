package logsvc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var (
	ErrInvalidInput       = errors.New("logs: invalid input")
	ErrNotFound           = store.ErrNotFound
	ErrExists             = store.ErrConflict
	ErrConflict           = store.ErrConflict
	ErrCapacity           = store.ErrCapacityExceeded
	ErrModuleUnavailable  = errors.New("logs: module unavailable")
	ErrInvalidResult      = errors.New("logs: invalid module response")
	ErrSecretsUnavailable = errors.New("logs: secret store unavailable")
)

// ModuleCaller is satisfied by internal/modules.Supervisor; nil-safe for offline SQLite CRUD.
type ModuleCaller interface {
	GetModule(context.Context, string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(context.Context, string, string, string, any, any, time.Duration) error
}

// Outbox publishes durable events into the Core SQLite event outbox.
type Outbox interface {
	Publish(context.Context, events.PublishInput) (*events.Event, bool, error)
}

// Audit appends SHA-256 hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(context.Context, audit.EntryInput) (*audit.Entry, error)
}

// SecretStore matches *vault.Vault's read-only ListKeys and Get methods without modifying internal/vault.
type SecretStore interface {
	ListKeys(ctx context.Context, scope string) ([]string, error)
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
}

// Clock supplies deterministic UTC timestamps for tests and runtime operations.
type Clock func() time.Time

// Config wires dependencies into a Core logsvc.Service instance.
type Config struct {
	Store        *store.Store
	Audit        Audit
	Outbox       Outbox
	ModuleCaller ModuleCaller
	Secrets      SecretStore
	Clock        Clock
}

// Service coordinates saved log queries, bookmarks, per-call Vault secret scrubbing, and burst outbox publication.
type Service struct {
	store   *store.Store
	audit   Audit
	outbox  Outbox
	caller  ModuleCaller
	secrets SecretStore
	clock   Clock
	mu      sync.Mutex
}

// isNilInterface uses reflect once on interface values to guard against Go typed-nil interface panics
// (e.g., passing (*modules.Supervisor)(nil) into Config.ModuleCaller).
func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// New validates required dependencies and constructs a Core logs Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("logs: store, audit, and outbox are required")
	}
	caller := cfg.ModuleCaller
	if isNilInterface(caller) {
		caller = nil
	}
	secrets := cfg.Secrets
	if isNilInterface(secrets) {
		secrets = nil
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	return &Service{
		store: cfg.Store, audit: cfg.Audit, outbox: cfg.Outbox,
		caller: caller, secrets: secrets, clock: clock,
	}, nil
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// ModuleAvailable reports whether modules/logs is supervised, healthy/degraded, and circuit-closed.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if isNilInterface(s.caller) {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}

func (s *Service) auditAction(ctx context.Context, actor, action, target, summary string, details map[string]any) error {
	_, err := s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(), Actor: actor, Action: action,
		Target: target, Status: "ok", Summary: summary, Details: details,
	})
	return err
}

// CreateSavedQuery validates, persists, and audits a new saved log query.
func (s *Service) CreateSavedQuery(ctx context.Context, actor string, in SavedQueryInput) (SavedQuery, error) {
	rec, err := normalizeSavedQueryInput(actor, in)
	if err != nil {
		return SavedQuery{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec.CreatedAt = stamp(s.clock())
	rec.UpdatedAt = rec.CreatedAt
	if err := s.store.InsertLogSavedQuery(ctx, rec); err != nil {
		return SavedQuery{}, err
	}
	if err := s.auditAction(ctx, rec.CreatedBy, "logs.query.saved", rec.ID, "Log saved query created", map[string]any{
		"query_id": rec.ID, "source": rec.Source, "target": rec.Target,
	}); err != nil {
		return SavedQuery{}, err
	}
	return s.store.GetLogSavedQuery(ctx, rec.ID)
}

// UpdateSavedQuery validates and updates mutable configuration on an existing saved log query.
func (s *Service) UpdateSavedQuery(ctx context.Context, actor, id string, in SavedQueryInput) (SavedQuery, error) {
	if err := ValidateID(id); err != nil || (in.ID != "" && in.ID != id) {
		return SavedQuery{}, ErrInvalidInput
	}
	in.ID = id
	rec, err := normalizeSavedQueryInput(actor, in)
	if err != nil {
		return SavedQuery{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	old, err := s.store.GetLogSavedQuery(ctx, id)
	if err != nil {
		return SavedQuery{}, err
	}
	auditActor := rec.CreatedBy
	rec.CreatedBy = old.CreatedBy
	rec.CreatedAt = old.CreatedAt
	rec.UpdatedAt = stamp(s.clock())
	if prevTime, parseErr := time.Parse(time.RFC3339Nano, old.UpdatedAt); parseErr == nil && !s.clock().After(prevTime) {
		rec.UpdatedAt = stamp(prevTime.Add(time.Nanosecond))
	}
	if err := s.store.UpdateLogSavedQuery(ctx, rec); err != nil {
		return SavedQuery{}, err
	}
	if err := s.auditAction(ctx, auditActor, "logs.query.updated", id, "Log saved query updated", map[string]any{
		"query_id": id, "source": rec.Source, "target": rec.Target,
	}); err != nil {
		return SavedQuery{}, err
	}
	return s.store.GetLogSavedQuery(ctx, id)
}

// GetSavedQuery fetches a single saved log query by slug ID.
func (s *Service) GetSavedQuery(ctx context.Context, id string) (SavedQuery, error) {
	if err := ValidateID(id); err != nil {
		return SavedQuery{}, err
	}
	return s.store.GetLogSavedQuery(ctx, id)
}

// ListSavedQueries returns all persisted saved log queries ordered by ID ascending.
func (s *Service) ListSavedQueries(ctx context.Context) ([]SavedQuery, error) {
	return s.store.ListLogSavedQueries(ctx)
}

// DeleteSavedQuery removes a saved log query and records an audit entry.
func (s *Service) DeleteSavedQuery(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.store.DeleteLogSavedQuery(ctx, id); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "logs.query.deleted", id, "Log saved query deleted", map[string]any{"query_id": id})
}

// CreateBookmark validates, persists, and audits a new log stream bookmark.
func (s *Service) CreateBookmark(ctx context.Context, actor string, in BookmarkInput) (Bookmark, error) {
	rec, err := normalizeBookmarkInput(actor, in)
	if err != nil {
		return Bookmark{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec.CreatedAt = stamp(s.clock())
	if err := s.store.InsertLogBookmark(ctx, rec); err != nil {
		return Bookmark{}, err
	}
	if err := s.auditAction(ctx, rec.CreatedBy, "logs.bookmark.created", rec.ID, "Log bookmark created", map[string]any{
		"bookmark_id": rec.ID, "source": rec.Source, "target": rec.Target, "anchor_ts": rec.AnchorTS,
	}); err != nil {
		return Bookmark{}, err
	}
	return s.store.GetLogBookmark(ctx, rec.ID)
}

// GetBookmark fetches a single log stream bookmark by slug ID.
func (s *Service) GetBookmark(ctx context.Context, id string) (Bookmark, error) {
	if err := ValidateID(id); err != nil {
		return Bookmark{}, err
	}
	return s.store.GetLogBookmark(ctx, id)
}

// ListBookmarks returns all persisted log stream bookmarks ordered by anchor_ts descending.
func (s *Service) ListBookmarks(ctx context.Context) ([]Bookmark, error) {
	return s.store.ListLogBookmarks(ctx)
}

// DeleteBookmark removes a log stream bookmark and records an audit entry.
func (s *Service) DeleteBookmark(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.store.DeleteLogBookmark(ctx, id); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "logs.bookmark.deleted", id, "Log bookmark deleted", map[string]any{"bookmark_id": id})
}

// resolveRedactSecrets resolves active project secrets read-only per call without caching, logging, or echoing values.
func (s *Service) resolveRedactSecrets(ctx context.Context, extra []string) ([]string, error) {
	scopes, err := s.store.ListVaultScopesByPurpose(ctx, PurposeProjectSecrets)
	if err != nil || (len(scopes) > 0 && isNilInterface(s.secrets)) {
		return nil, ErrSecretsUnavailable
	}
	seen := make(map[string]bool)
	secrets := []string{}
	addSecret := func(raw string) {
		if trimmed := strings.TrimSpace(raw); len(trimmed) >= MinRedactionSecretLen && !seen[trimmed] {
			seen[trimmed] = true
			secrets = append(secrets, trimmed)
		}
	}

	for _, scope := range scopes {
		keys, listErr := s.secrets.ListKeys(ctx, scope)
		if listErr != nil {
			return nil, ErrSecretsUnavailable
		}
		for _, key := range keys {
			rec, recErr := s.store.GetVaultEntry(ctx, scope, key)
			if errors.Is(recErr, store.ErrNotFound) {
				continue
			}
			if recErr != nil {
				return nil, ErrSecretsUnavailable
			}
			if rec.Purpose != PurposeProjectSecrets {
				continue
			}
			plain, getErr := s.secrets.Get(ctx, PurposeProjectSecrets, scope, key)
			if errors.Is(getErr, store.ErrNotFound) {
				continue
			}
			if getErr != nil {
				return nil, ErrSecretsUnavailable
			}
			addSecret(string(plain))
			clear(plain)
		}
	}
	for _, transient := range extra {
		addSecret(transient)
	}
	return secrets, nil
}

// Query validates in, injects per-call Vault project secrets, and executes POST /v1/query on modules/logs.
func (s *Service) Query(ctx context.Context, in QueryInput) (QueryResult, error) {
	norm, err := normalizeQueryInput(in)
	if err != nil {
		return QueryResult{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return QueryResult{}, ErrModuleUnavailable
	}
	redactSecrets, err := s.resolveRedactSecrets(ctx, norm.RedactSecrets)
	if err != nil {
		return QueryResult{}, err
	}
	return s.callQuery(ctx, norm, redactSecrets)
}

func (s *Service) callQuery(ctx context.Context, norm QueryInput, redactSecrets []string) (QueryResult, error) {
	wireReq := wireQueryRequest{
		Source: norm.Source, Target: norm.Target, Limit: norm.Limit, Since: norm.Since,
		Until: norm.Until, Level: norm.Level, Contains: norm.Contains, Cursor: norm.Cursor,
		RedactSecrets: redactSecrets,
	}
	callCtx, cancel := context.WithTimeout(ctx, DefaultCallTimeout)
	var wireResp wireQueryResponse
	callErr := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/query", wireReq, &wireResp, DefaultCallTimeout)
	cancel()
	if callErr != nil {
		return QueryResult{}, ErrModuleUnavailable
	}
	if !wireResp.OK {
		errClass, errMsg := sanitizeSourceError(wireResp.ErrorClass)
		return QueryResult{
			OK: false, Source: norm.Source, Target: norm.Target,
			Entries: []QueryEntry{}, ErrorClass: errClass, Error: errMsg,
		}, nil
	}
	entries := wireResp.Entries
	if entries == nil {
		entries = []QueryEntry{}
	}
	return QueryResult{
		OK: true, Source: norm.Source, Target: norm.Target, Entries: entries,
		Truncated: wireResp.Truncated, RedactedTotal: wireResp.RedactedTotal, NextCursor: wireResp.NextCursor,
	}, nil
}

// DetectBurst evaluates error bursts via modules/logs POST /v1/detect-burst (auto-querying recent
// error lines when in.Entries is omitted) and publishes logs.error_burst.detected to events.Outbox.
func (s *Service) DetectBurst(ctx context.Context, actor string, in DetectBurstInput) (DetectBurstResult, error) {
	cleanActor := "system"
	if strings.TrimSpace(actor) != "" {
		var err error
		if cleanActor, err = validateActor(actor); err != nil {
			return DetectBurstResult{}, err
		}
	}
	norm, err := normalizeDetectBurstInput(s.clock(), in)
	if err != nil {
		return DetectBurstResult{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return DetectBurstResult{}, ErrModuleUnavailable
	}
	redactSecrets, err := s.resolveRedactSecrets(ctx, norm.redactSecrets)
	if err != nil {
		return DetectBurstResult{}, err
	}

	entries := norm.entries
	if len(entries) == 0 {
		sinceStr := norm.now.Add(-time.Duration(norm.windowSeconds) * time.Second).UTC().Format(time.RFC3339)
		qRes, qErr := s.callQuery(ctx, QueryInput{
			Source: norm.source, Target: norm.target, Limit: MaxQueryLimit,
			Since: sinceStr, Until: norm.nowStr, Level: LevelError,
		}, redactSecrets)
		if qErr != nil {
			return DetectBurstResult{}, qErr
		}
		if !qRes.OK {
			return DetectBurstResult{
				OK: false, Threshold: norm.threshold, WindowSeconds: norm.windowSeconds,
				ErrorClass: qRes.ErrorClass, Error: qRes.Error,
			}, nil
		}
		entries = make([]BurstInputEntry, 0, len(qRes.Entries))
		for _, qe := range qRes.Entries {
			entries = append(entries, BurstInputEntry{TS: qe.TS, Level: qe.Level, Message: qe.Message})
		}
	}

	wireReq := wireDetectBurstRequest{
		Source: norm.source, Target: norm.target, Now: norm.nowStr,
		WindowSeconds: norm.windowSeconds, Threshold: norm.threshold,
		Entries: entries, RedactSecrets: redactSecrets,
	}
	callCtx, cancel := context.WithTimeout(ctx, DefaultCallTimeout)
	var wireResp wireDetectBurstResponse
	callErr := s.caller.CallJSONWithTimeout(callCtx, ModuleName, http.MethodPost, "/v1/detect-burst", wireReq, &wireResp, DefaultCallTimeout)
	cancel()
	if callErr != nil {
		return DetectBurstResult{}, ErrModuleUnavailable
	}
	if !wireResp.OK || (wireResp.BurstDetected && (wireResp.Event == nil || strings.TrimSpace(wireResp.Event.IdempotencyKey) == "")) {
		return DetectBurstResult{}, ErrInvalidResult
	}

	res := DetectBurstResult{
		OK: true, BurstDetected: wireResp.BurstDetected, ErrorCount: wireResp.ErrorCount,
		Threshold: wireResp.Threshold, WindowSeconds: wireResp.WindowSeconds, Event: wireResp.Event,
	}
	if !wireResp.BurstDetected || wireResp.Event == nil {
		return res, nil
	}

	ev := wireResp.Event
	entityID := burstEntityID(ev.Source, ev.Target)
	summary := fmt.Sprintf("Log error burst detected on %s (%d errors in %ds)", entityID, ev.ErrorCount, ev.WindowSeconds)
	pubEv, dedup, pubErr := s.outbox.Publish(ctx, events.PublishInput{
		Topic:          TopicErrorBurstDetected,
		IdempotencyKey: ev.IdempotencyKey,
		Payload: ErrorBurstOutboxPayload{
			Topic: TopicErrorBurstDetected, Source: ev.Source, Target: ev.Target,
			EntityID: entityID, Severity: "critical", Summary: summary,
			ErrorCount: ev.ErrorCount, WindowSeconds: ev.WindowSeconds,
			SampleMessage: ev.SampleMessage, DetectedAt: ev.DetectedAt, IdempotencyKey: ev.IdempotencyKey,
		},
	})
	if pubErr != nil {
		return DetectBurstResult{}, pubErr
	}
	res.OutboxEventID = pubEv.ID
	res.OutboxDeduplicated = dedup

	if err := s.auditAction(ctx, cleanActor, "logs.burst.detected", ev.Source+":"+ev.Target, summary, map[string]any{
		"source": ev.Source, "target": ev.Target, "error_count": ev.ErrorCount,
		"window_seconds": ev.WindowSeconds, "threshold": wireResp.Threshold,
		"idempotency_key": ev.IdempotencyKey, "outbox_deduplicated": dedup,
	}); err != nil {
		return DetectBurstResult{}, err
	}
	return res, nil
}
