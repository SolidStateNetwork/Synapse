// Package statussvc is the Core-side service for the P3a status module running in shadow mode
// (ADR-026). It owns validation, persistence, state resolution, auditing, and event forwarding for
// status pages; the isolated "status" module only renders sanitized snapshots.
package statussvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// ModuleName is the supervised module.v1 name of the status renderer.
	ModuleName = "status"
	// Mode is the ADR-026 rollout mode of the status module.
	Mode = "shadow"

	// TopicHealthDown is consumed to mark health-sourced components as major_outage.
	TopicHealthDown = "health.check.down"
	// TopicHealthRecovered is consumed to mark health-sourced components as operational.
	TopicHealthRecovered = "health.check.recovered"
	// TopicSnapshotPublished is emitted whenever a page snapshot content hash changes.
	TopicSnapshotPublished = "status.snapshot.published"

	// RoleAdmin is the only role that may see internal component source references.
	RoleAdmin = "admin"

	defaultTenant = "default"
)

var (
	// ErrInvalidInput is always wrapped with a short safe reason that never echoes the offending value.
	ErrInvalidInput = errors.New("status: invalid input")
	// ErrNotFound reports an unknown page, component, or incident.
	ErrNotFound = errors.New("status: not found")
	// ErrExists reports a duplicate page slug.
	ErrExists = errors.New("status: already exists")
	// ErrModuleUnavailable reports that the status module is not running or its circuit is open.
	ErrModuleUnavailable = errors.New("status: module not running")
)

// ModuleRuntime is the subset of the module supervisor used by the service.
type ModuleRuntime interface {
	CallJSON(ctx context.Context, name, method, path string, reqBody, dst any) error
	DeliverEvent(ctx context.Context, name string, env modulecontract.EventEnvelope) (modulecontract.EventAckResponse, error)
	GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error)
}

// EventPublisher persists events into the durable outbox.
type EventPublisher interface {
	Publish(ctx context.Context, in events.PublishInput) (*events.Event, bool, error)
}

// AuditAppender appends entries to the hash-chained audit log.
type AuditAppender interface {
	Append(ctx context.Context, in audit.EntryInput) (*audit.Entry, error)
}

// Config wires the service dependencies. Store and Audit are required; Runtime and Events may be nil.
type Config struct {
	Store   *store.Store
	Audit   AuditAppender
	Events  EventPublisher
	Runtime ModuleRuntime
	Now     func() time.Time
	NewID   func(prefix string) string
}

// Service implements status page management on top of the Core store.
type Service struct {
	store   *store.Store
	audit   AuditAppender
	events  EventPublisher
	runtime ModuleRuntime
	now     func() time.Time
	newID   func(prefix string) string

	mu       sync.Mutex
	lastHash map[string]string
}

// PageInput creates a status page.
type PageInput struct {
	Slug  string `json:"slug"`
	Title string `json:"title"`
}

// PagePatch updates a status page; the slug is immutable.
type PagePatch struct {
	Title *string `json:"title"`
}

// ComponentInput creates a status component.
type ComponentInput struct {
	Name        string `json:"name"`
	SortOrder   int    `json:"sort_order"`
	SourceKind  string `json:"source_kind"`
	SourceRef   string `json:"source_ref"`
	ManualState string `json:"manual_state"`
}

// ComponentPatch updates a status component.
type ComponentPatch struct {
	Name        *string `json:"name"`
	SortOrder   *int    `json:"sort_order"`
	SourceKind  *string `json:"source_kind"`
	SourceRef   *string `json:"source_ref"`
	ManualState *string `json:"manual_state"`
}

// IncidentInput opens a public incident.
type IncidentInput struct {
	Title    string `json:"title"`
	Body     string `json:"body"`
	Severity string `json:"severity"`
}

// IncidentPatch updates a public incident.
type IncidentPatch struct {
	Title    *string `json:"title"`
	Body     *string `json:"body"`
	Severity *string `json:"severity"`
	State    *string `json:"state"`
}

// Page is the API view of a status page.
type Page struct {
	ID             string `json:"id"`
	Slug           string `json:"slug"`
	Title          string `json:"title"`
	ComponentCount int    `json:"component_count"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

// Component is the API view of a status component with its resolved state.
type Component struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	SortOrder     int    `json:"sort_order"`
	SourceKind    string `json:"source_kind"`
	SourceRef     string `json:"source_ref,omitempty"`
	ManualState   string `json:"manual_state"`
	ObservedState string `json:"observed_state"`
	ObservedAt    string `json:"observed_at,omitempty"`
	State         string `json:"state"`
	UpdatedAt     string `json:"updated_at"`
}

// Incident is the API view of a public incident.
type Incident struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Severity   string `json:"severity"`
	State      string `json:"state"`
	StartedAt  string `json:"started_at"`
	ResolvedAt string `json:"resolved_at"`
}

// PageDetail bundles a page with its components and incidents; slices are never nil.
type PageDetail struct {
	Page       Page        `json:"page"`
	Components []Component `json:"components"`
	Incidents  []Incident  `json:"incidents"`
}

// SnapshotComponent is a sanitized component inside a rendered snapshot.
type SnapshotComponent struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	State     string            `json:"state"`
	Uptime    []store.HealthDay `json:"uptime,omitempty"`
	Uptime30D *float64          `json:"uptime_30d"`
}

// Snapshot is the sanitized page rendering returned by the status module.
type Snapshot struct {
	Slug        string              `json:"slug"`
	Title       string              `json:"title"`
	Overall     string              `json:"overall"`
	Components  []SnapshotComponent `json:"components"`
	Incidents   []Incident          `json:"incidents"`
	GeneratedAt string              `json:"generated_at"`
	ContentHash string              `json:"content_hash"`
}

// New validates cfg and constructs a Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("statussvc: store is required")
	}
	if isNil(cfg.Audit) {
		return nil, errors.New("statussvc: audit is required")
	}
	svc := &Service{
		store:    cfg.Store,
		audit:    cfg.Audit,
		now:      cfg.Now,
		newID:    cfg.NewID,
		lastHash: make(map[string]string),
	}
	if !isNil(cfg.Events) {
		svc.events = cfg.Events
	}
	if !isNil(cfg.Runtime) {
		svc.runtime = cfg.Runtime
	}
	if svc.now == nil {
		svc.now = time.Now
	}
	if svc.newID == nil {
		svc.newID = defaultNewID
	}
	return svc, nil
}

// isNil reports nil interfaces and interfaces holding typed nil pointers.
func isNil(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	return rv.Kind() == reflect.Pointer && rv.IsNil()
}

func defaultNewID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:]) // crypto/rand.Read never returns an error on supported platforms.
	return prefix + "_" + hex.EncodeToString(b[:])
}

func (s *Service) nowTime() time.Time { return s.now().UTC() }

func (s *Service) nowTS() string { return s.nowTime().Format(time.RFC3339) }

func formatTS(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// mapStoreErr translates store sentinel errors into service sentinels.
func mapStoreErr(op string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrConflict):
		return ErrExists
	default:
		return fmt.Errorf("statussvc: %s: %w", op, err)
	}
}

func requireActor(actor string) (string, error) {
	a := strings.TrimSpace(actor)
	if a == "" {
		return "", invalid("actor is required")
	}
	return a, nil
}

// record appends a successful mutation to the audit chain.
func (s *Service) record(ctx context.Context, actor, action, target, summary string, details map[string]any) error {
	_, err := s.audit.Append(ctx, audit.EntryInput{
		Actor:   actor,
		Action:  action,
		Target:  target,
		Status:  "ok",
		Summary: summary,
		Details: details,
	})
	if err != nil {
		return fmt.Errorf("statussvc: audit append: %w", err)
	}
	return nil
}
