package alertsvc

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

var (
	ErrInvalidInput       = errors.New("alerts: invalid input")
	ErrNotFound           = store.ErrNotFound
	ErrExists             = store.ErrConflict
	ErrConflict           = store.ErrConflict
	ErrCapacity           = store.ErrCapacityExceeded
	ErrModuleUnavailable  = errors.New("alerts: module unavailable")
	ErrInvalidResult      = errors.New("alerts: invalid module response")
	ErrSecretsUnavailable = errors.New("alerts: secret store not configured")
)

// ModuleCaller is satisfied by internal/modules.Supervisor; nil-safe for offline reads.
type ModuleCaller interface {
	GetModule(context.Context, string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(context.Context, string, string, string, any, any, time.Duration) error
}

// Outbox stages events inside the supplied Store transaction without committing it.
type Outbox interface {
	PublishTx(context.Context, *sql.Tx, events.PublishInput) (*events.Event, bool, error)
}

// Audit appends hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(context.Context, audit.EntryInput) (*audit.Entry, error)
}

// SecretStore matches *vault.Vault's Set/Get/Delete/ListKeys methods without modifying internal/vault.
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// Clock provides deterministic UTC timestamps for tests and runtime operations.
type Clock func() time.Time

// Config wires dependencies into a Core alertsvc.Service instance.
type Config struct {
	Store        *store.Store
	Audit        Audit
	Outbox       Outbox
	ModuleCaller ModuleCaller
	Secrets      SecretStore
	Clock        Clock
}

type QuietHours = store.AlertQuietHours
type EscalationStep = store.AlertEscalationStep
type SilenceMatcher = store.AlertSilenceMatcher
type Rule = store.AlertRuleRecord
type Silence = store.AlertSilenceRecord
type Incident = store.AlertIncidentRecord
type Delivery = store.AlertDeliveryRecord
type Briefing = store.AlertBriefingRecord

// RuleInput specifies alert rule configuration for CreateRule and UpdateRule.
type RuleInput struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Enabled      bool             `json:"enabled"`
	EventTypes   []string         `json:"event_types"`
	Severities   []string         `json:"severities"`
	EntityFilter string           `json:"entity_filter"`
	Channels     []string         `json:"channels"`
	QuietHours   *QuietHours      `json:"quiet_hours,omitempty"`
	Escalation   []EscalationStep `json:"escalation"`
}

// SilenceInput specifies an alert silence window for CreateSilence.
type SilenceInput struct {
	ID       string         `json:"id"`
	Reason   string         `json:"reason"`
	Matcher  SilenceMatcher `json:"matcher"`
	StartsAt string         `json:"starts_at"`
	EndsAt   string         `json:"ends_at"`
}

// Service coordinates Core alert rules, silences, Vault channel secrets, incidents, and briefings.
type Service struct {
	store   *store.Store
	audit   Audit
	outbox  Outbox
	caller  ModuleCaller
	secrets SecretStore
	clock   Clock
	mu      sync.Mutex
}

// New validates required dependencies and constructs a Core alerts Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Audit == nil || cfg.Outbox == nil {
		return nil, errors.New("alerts: store, audit and transactional outbox required")
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &Service{
		store:   cfg.Store,
		audit:   cfg.Audit,
		outbox:  cfg.Outbox,
		caller:  cfg.ModuleCaller,
		secrets: cfg.Secrets,
		clock:   cfg.Clock,
	}, nil
}

func stamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// ModuleAvailable reports whether modules/alerts is supervised, healthy/degraded, and circuit-closed.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if s.caller == nil {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}

func (s *Service) auditAction(ctx context.Context, actor, action, target, summary string, details map[string]any) error {
	_, err := s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    "ok",
		Summary:   summary,
		Details:   details,
	})
	return err
}

// CreateRule validates, persists, and audits a new alert rule.
func (s *Service) CreateRule(ctx context.Context, actor string, in RuleInput) (Rule, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return Rule{}, err
	}
	rec, err := normalizeRuleInput(in)
	if err != nil {
		return Rule{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	rec.CreatedAt = stamp(s.clock())
	rec.UpdatedAt = rec.CreatedAt
	if err := s.store.InsertAlertRule(ctx, rec); err != nil {
		return Rule{}, err
	}
	if err := s.auditAction(ctx, cleanActor, "alerts.rule.created", rec.ID, "Alert rule created", map[string]any{"rule_id": rec.ID}); err != nil {
		return Rule{}, err
	}
	return s.store.GetAlertRule(ctx, rec.ID)
}

// UpdateRule validates and replaces mutable configuration on an existing alert rule.
func (s *Service) UpdateRule(ctx context.Context, actor, id string, in RuleInput) (Rule, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return Rule{}, err
	}
	if in.ID != "" && in.ID != id {
		return Rule{}, ErrInvalidInput
	}
	in.ID = id
	rec, err := normalizeRuleInput(in)
	if err != nil {
		return Rule{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	old, err := s.store.GetAlertRule(ctx, id)
	if err != nil {
		return Rule{}, err
	}
	rec.CreatedAt = old.CreatedAt
	rec.UpdatedAt = stamp(s.clock())
	if prevTime, parseErr := time.Parse(time.RFC3339Nano, old.UpdatedAt); parseErr == nil && !s.clock().After(prevTime) {
		rec.UpdatedAt = stamp(prevTime.Add(time.Nanosecond))
	}
	if err := s.store.UpdateAlertRule(ctx, rec); err != nil {
		return Rule{}, err
	}
	if err := s.auditAction(ctx, cleanActor, "alerts.rule.updated", id, "Alert rule updated", map[string]any{"rule_id": id}); err != nil {
		return Rule{}, err
	}
	return s.store.GetAlertRule(ctx, id)
}

// DeleteRule removes an alert rule and records an audit entry.
func (s *Service) DeleteRule(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.store.DeleteAlertRule(ctx, id); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "alerts.rule.deleted", id, "Alert rule deleted", map[string]any{"rule_id": id})
}

// GetRule returns a single alert rule by ID.
func (s *Service) GetRule(ctx context.Context, id string) (Rule, error) {
	if err := ValidateID(id); err != nil {
		return Rule{}, err
	}
	return s.store.GetAlertRule(ctx, id)
}

// ListRules returns all persisted alert rules ordered by ID ascending.
func (s *Service) ListRules(ctx context.Context) ([]Rule, error) {
	return s.store.ListAlertRules(ctx)
}

// CreateSilence validates, persists, and audits a new alert silence window.
func (s *Service) CreateSilence(ctx context.Context, actor string, in SilenceInput) (Silence, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.clock().UTC()
	rec, err := normalizeSilenceInput(actor, now, in)
	if err != nil {
		return Silence{}, err
	}
	if err := s.store.InsertAlertSilence(ctx, rec, stamp(now)); err != nil {
		return Silence{}, err
	}
	if err := s.auditAction(ctx, rec.CreatedBy, "alerts.silence.created", rec.ID, "Alert silence created", map[string]any{"silence_id": rec.ID}); err != nil {
		return Silence{}, err
	}
	return s.store.GetAlertSilence(ctx, rec.ID)
}

// DeleteSilence removes an alert silence and records an audit entry.
func (s *Service) DeleteSilence(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.store.DeleteAlertSilence(ctx, id); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "alerts.silence.deleted", id, "Alert silence deleted", map[string]any{"silence_id": id})
}

// GetSilence returns a single alert silence by ID.
func (s *Service) GetSilence(ctx context.Context, id string) (Silence, error) {
	if err := ValidateID(id); err != nil {
		return Silence{}, err
	}
	return s.store.GetAlertSilence(ctx, id)
}

// ListSilences returns all persisted silences ordered by starts_at descending.
func (s *Service) ListSilences(ctx context.Context) ([]Silence, error) {
	return s.store.ListAlertSilences(ctx)
}

// ListActiveSilences returns all non-expired silences relative to the service clock.
func (s *Service) ListActiveSilences(ctx context.Context) ([]Silence, error) {
	return s.store.ListActiveAlertSilences(ctx, stamp(s.clock()))
}

// GetIncident returns a single alert incident by integer ID.
func (s *Service) GetIncident(ctx context.Context, id int64) (Incident, error) {
	if id <= 0 {
		return Incident{}, ErrInvalidInput
	}
	return s.store.GetAlertIncident(ctx, id)
}

// ListIncidents returns persisted incidents filtered by state ("", "active", "open", "acknowledged", "resolved").
func (s *Service) ListIncidents(ctx context.Context, stateFilter string, limit int) ([]Incident, error) {
	switch stateFilter {
	case "", "active", "open", "acknowledged", "resolved":
	default:
		return nil, ErrInvalidInput
	}
	return s.store.ListAlertIncidents(ctx, stateFilter, limit)
}

// ListDeliveries returns sanitized delivery attempts ordered by attempted_at descending.
func (s *Service) ListDeliveries(ctx context.Context, limit int) ([]Delivery, error) {
	return s.store.ListAlertDeliveries(ctx, limit)
}

// ListBriefings returns persisted morning briefings ordered by generated_at descending.
func (s *Service) ListBriefings(ctx context.Context, limit int) ([]Briefing, error) {
	return s.store.ListAlertBriefings(ctx, limit)
}
