// Package widgetsvc implements the core-side service for external tool tiles (ADR-012): validated CRUD
// and import over the Store, role-based visibility, and server-side reachability probing delegated to the
// isolated "widgets" module.v1 process with results cached in widgets_ping_cache.
package widgetsvc

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// ModuleName is the module.v1 name of the probing module.
	ModuleName = "widgets"
	// MaxItems is the maximum number of persisted tiles.
	MaxItems = 200
	// MaxProbeBatch is the maximum number of targets per /v1/probe call.
	MaxProbeBatch = 50
	// TopicTargetOffline is published when a tile transitions to offline.
	TopicTargetOffline = "widgets.target.offline"
	// TopicTargetOnline is published when a tile recovers from offline to online.
	TopicTargetOnline = "widgets.target.online"
	// RoleAdmin sees and manages all tiles.
	RoleAdmin = "admin"
	// RoleOperator sees tiles without role restriction or explicitly shared with operators.
	RoleOperator = "operator"

	stateUnknown  = "unknown"
	stateOnline   = "online"
	stateOffline  = "offline"
	stateDegraded = "degraded"

	noteNoCheck           = "no_check"
	noteModuleUnavailable = "module_unavailable"

	defaultTick     = 5 * time.Second
	defaultCoalesce = 5 * time.Second
)

var (
	// ErrInvalidInput is always wrapped with a short, safe reason that never echoes URLs.
	ErrInvalidInput = errors.New("widgets: invalid input")
	// ErrNotFound indicates the requested tile does not exist.
	ErrNotFound = errors.New("widgets: widget not found")
	// ErrExists indicates a tile with the same ID already exists.
	ErrExists = errors.New("widgets: widget already exists")
	// ErrCapacity indicates the MaxItems ceiling would be exceeded.
	ErrCapacity = errors.New("widgets: widget limit reached")
	// ErrModuleUnavailable indicates the widgets module is not running or its circuit is open.
	ErrModuleUnavailable = errors.New("widgets: module not running")
)

// ModuleRuntime is the subset of the module supervisor used by the service.
type ModuleRuntime interface {
	CallJSONWithTimeout(ctx context.Context, name, method, path string, reqBody, dst any, timeout time.Duration) error
	GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error)
}

// EventPublisher is the subset of the events outbox used for transition events.
type EventPublisher interface {
	Publish(ctx context.Context, in events.PublishInput) (*events.Event, bool, error)
}

// AuditAppender is the subset of the audit logger used for mutation records.
type AuditAppender interface {
	Append(ctx context.Context, in audit.EntryInput) (*audit.Entry, error)
}

// Config wires the service dependencies. Store and Audit are required; Runtime may be nil.
type Config struct {
	Store           *store.Store
	Audit           AuditAppender
	Events          EventPublisher
	Runtime         ModuleRuntime
	Now             func() time.Time
	TickInterval    time.Duration
	RefreshCoalesce time.Duration
}

// StatusCheckInput is the client-supplied reachability check configuration.
type StatusCheckInput struct {
	Kind           string `json:"kind"`
	URL            string `json:"url"`
	ExpectedStatus int    `json:"expected_status"`
	TimeoutMS      int    `json:"timeout_ms"`
	IntervalS      int    `json:"interval_s"`
}

// ItemInput is the client-supplied payload for creating or importing a tile.
type ItemInput struct {
	ID          string            `json:"id"`
	Title       string            `json:"title"`
	URL         string            `json:"url"`
	Icon        string            `json:"icon"`
	Category    string            `json:"category"`
	SortOrder   int               `json:"sort_order"`
	OpenMode    string            `json:"open_mode"`
	AuthHint    string            `json:"auth_hint"`
	Roles       []string          `json:"roles"`
	StatusCheck *StatusCheckInput `json:"status_check"`
}

// ItemPatch holds optional fields for a partial update; a non-nil StatusCheck replaces the whole check.
type ItemPatch struct {
	Title       *string           `json:"title"`
	URL         *string           `json:"url"`
	Icon        *string           `json:"icon"`
	Category    *string           `json:"category"`
	SortOrder   *int              `json:"sort_order"`
	OpenMode    *string           `json:"open_mode"`
	AuthHint    *string           `json:"auth_hint"`
	Roles       *[]string         `json:"roles"`
	StatusCheck *StatusCheckInput `json:"status_check"`
}

// StatusCheck is the normalized reachability check configuration of a tile.
type StatusCheck struct {
	Kind           string `json:"kind"`
	URL            string `json:"url,omitempty"`
	ExpectedStatus int    `json:"expected_status"`
	TimeoutMS      int    `json:"timeout_ms"`
	IntervalS      int    `json:"interval_s"`
}

// ItemStatus is the cached reachability state of a tile.
type ItemStatus struct {
	State          string `json:"state"`
	HTTPStatus     int    `json:"http_status"`
	LatencyMS      int64  `json:"latency_ms"`
	ErrorClass     string `json:"error_class,omitempty"`
	CheckedAt      string `json:"checked_at,omitempty"`
	LastChangeAt   string `json:"last_change_at,omitempty"`
	LastKnownState string `json:"last_known_state,omitempty"`
	Note           string `json:"note,omitempty"`
}

// Item is the API representation of a tile including its status.
type Item struct {
	ID          string      `json:"id"`
	Title       string      `json:"title"`
	URL         string      `json:"url"`
	Icon        string      `json:"icon"`
	Category    string      `json:"category"`
	SortOrder   int         `json:"sort_order"`
	OpenMode    string      `json:"open_mode"`
	AuthHint    string      `json:"auth_hint"`
	Roles       []string    `json:"roles"`
	StatusCheck StatusCheck `json:"status_check"`
	Status      ItemStatus  `json:"status"`
	CreatedAt   string      `json:"created_at"`
	UpdatedAt   string      `json:"updated_at"`
}

// RefreshResult is returned by Refresh.
type RefreshResult struct {
	Items     []Item `json:"items"`
	Coalesced bool   `json:"coalesced"`
	Probed    int    `json:"probed"`
}

// Service manages widget tiles and their reachability cache.
type Service struct {
	store    *store.Store
	audit    AuditAppender
	events   EventPublisher
	runtime  ModuleRuntime
	now      func() time.Time
	tick     time.Duration
	coalesce time.Duration

	probeMu     sync.Mutex // serializes probe runs so transitions are computed against a consistent cache
	refreshMu   sync.Mutex
	lastRefresh map[string]time.Time

	runMu  sync.Mutex
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// New validates cfg and constructs a Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil {
		return nil, errors.New("widgets: store must not be nil")
	}
	if cfg.Audit == nil {
		return nil, errors.New("widgets: audit must not be nil")
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = defaultTick
	}
	if cfg.RefreshCoalesce <= 0 {
		cfg.RefreshCoalesce = defaultCoalesce
	}
	return &Service{
		store: cfg.Store, audit: cfg.Audit, events: cfg.Events, runtime: cfg.Runtime,
		now: cfg.Now, tick: cfg.TickInterval, coalesce: cfg.RefreshCoalesce,
		lastRefresh: make(map[string]time.Time),
	}, nil
}

// ModuleAvailable reports whether the widgets module is running with a non-open circuit.
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if s.runtime == nil {
		return false
	}
	mod, err := s.runtime.GetModule(ctx, ModuleName)
	if err != nil {
		return false
	}
	if mod.Status != "healthy" && mod.Status != "degraded" {
		return false
	}
	return mod.CircuitState != "open"
}

// visibleTo reports whether a tile restricted to roles is visible to role.
func visibleTo(role string, roles []string) bool {
	switch role {
	case RoleAdmin:
		return true
	case RoleOperator:
		return len(roles) == 0 || slices.Contains(roles, RoleOperator)
	default:
		return false
	}
}

// List returns all tiles visible to role in store order with their cached status.
func (s *Service) List(ctx context.Context, role string) ([]Item, error) {
	out := []Item{}
	if role != RoleAdmin && role != RoleOperator {
		return out, nil
	}
	recs, err := s.store.ListWidgetItems(ctx)
	if err != nil {
		return nil, fmt.Errorf("widgets: list items: %w", err)
	}
	pings, err := s.store.ListWidgetPings(ctx)
	if err != nil {
		return nil, fmt.Errorf("widgets: list pings: %w", err)
	}
	available := s.ModuleAvailable(ctx)
	for _, rec := range recs {
		if !visibleTo(role, rec.Roles) {
			continue
		}
		p, ok := pings[rec.ID]
		out = append(out, toItem(rec, p, ok, available, role == RoleAdmin))
	}
	return out, nil
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// toItem converts a record and its optional ping into the API representation.
func toItem(rec store.WidgetItemRecord, p store.WidgetPingRecord, hasPing, available, admin bool) Item {
	roles := slices.Clone(rec.Roles)
	if roles == nil {
		roles = []string{}
	}
	it := Item{
		ID: rec.ID, Title: rec.Title, URL: rec.URL, Icon: rec.Icon, Category: rec.Category,
		SortOrder: rec.SortOrder, OpenMode: rec.OpenMode, AuthHint: rec.AuthHint, Roles: roles,
		StatusCheck: StatusCheck{
			Kind: rec.CheckKind, URL: rec.CheckURL, ExpectedStatus: rec.CheckExpectedStatus,
			TimeoutMS: rec.CheckTimeoutMS, IntervalS: rec.CheckIntervalS,
		},
		CreatedAt: formatTime(rec.CreatedAt),
		UpdatedAt: formatTime(rec.UpdatedAt),
	}
	if !admin {
		it.StatusCheck.URL = ""
	}
	it.Status = ItemStatus{State: stateUnknown}
	if rec.CheckKind == checkKindNone || rec.CheckKind == "" {
		it.Status.Note = noteNoCheck
		return it
	}
	if hasPing {
		it.Status = ItemStatus{
			State: p.State, HTTPStatus: p.HTTPStatus, LatencyMS: p.LatencyMS, ErrorClass: p.ErrorClass,
			CheckedAt: p.CheckedAt, LastChangeAt: p.LastChangeAt,
		}
	}
	if !available {
		if hasPing {
			it.Status.LastKnownState = p.State
		}
		it.Status.State = stateUnknown
		it.Status.Note = noteModuleUnavailable
	}
	return it
}

// itemWithStatus loads the cached status of rec and returns its full (admin) representation.
func (s *Service) itemWithStatus(ctx context.Context, rec store.WidgetItemRecord) (Item, error) {
	pings, err := s.store.ListWidgetPings(ctx)
	if err != nil {
		return Item{}, fmt.Errorf("widgets: list pings: %w", err)
	}
	p, ok := pings[rec.ID]
	return toItem(rec, p, ok, s.ModuleAvailable(ctx), true), nil
}

// appendAudit records a mutation without ever including URLs.
func (s *Service) appendAudit(ctx context.Context, actor, action, target, summary string, details map[string]any) error {
	if _, err := s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.now(), Actor: actor, Action: action, Target: target,
		Status: "ok", Summary: summary, Details: details,
	}); err != nil {
		return fmt.Errorf("widgets: audit: %w", err)
	}
	return nil
}

func itemDetails(rec store.WidgetItemRecord) map[string]any {
	return map[string]any{"id": rec.ID, "title": rec.Title, "category": rec.Category, "check_kind": rec.CheckKind}
}

func mapStoreErr(err error) error {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrConflict):
		return ErrExists
	case errors.Is(err, store.ErrCapacityExceeded):
		return ErrCapacity
	default:
		return fmt.Errorf("widgets: store: %w", err)
	}
}

// Create validates and persists a new tile.
func (s *Service) Create(ctx context.Context, actor string, in ItemInput) (Item, error) {
	rec, err := buildRecord(in)
	if err != nil {
		return Item{}, err
	}
	now := s.now().UTC()
	rec.CreatedAt, rec.UpdatedAt = now, now
	if err := s.store.InsertWidgetItem(ctx, rec, MaxItems); err != nil {
		return Item{}, mapStoreErr(err)
	}
	if err := s.appendAudit(ctx, actor, "widgets.created", "widget:"+rec.ID, "widget created", itemDetails(rec)); err != nil {
		return Item{}, err
	}
	return s.itemWithStatus(ctx, rec)
}

// Update merges patch onto the existing tile, re-validates the result, and persists it.
func (s *Service) Update(ctx context.Context, actor, id string, patch ItemPatch) (Item, error) {
	existing, err := s.store.GetWidgetItem(ctx, id)
	if err != nil {
		return Item{}, mapStoreErr(err)
	}
	rec, err := buildRecord(mergePatch(existing, patch))
	if err != nil {
		return Item{}, err
	}
	rec.TenantID = existing.TenantID
	rec.CreatedAt = existing.CreatedAt
	rec.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateWidgetItem(ctx, rec); err != nil {
		return Item{}, mapStoreErr(err)
	}
	if err := s.appendAudit(ctx, actor, "widgets.updated", "widget:"+rec.ID, "widget updated", itemDetails(rec)); err != nil {
		return Item{}, err
	}
	return s.itemWithStatus(ctx, rec)
}

// Delete removes a tile and its cached status.
func (s *Service) Delete(ctx context.Context, actor, id string) error {
	existing, err := s.store.GetWidgetItem(ctx, id)
	if err != nil {
		return mapStoreErr(err)
	}
	if err := s.store.DeleteWidgetItem(ctx, existing.ID); err != nil {
		return mapStoreErr(err)
	}
	return s.appendAudit(ctx, actor, "widgets.deleted", "widget:"+existing.ID, "widget deleted", itemDetails(existing))
}

// Import validates all items first and then upserts them atomically; nothing is stored on any failure.
func (s *Service) Import(ctx context.Context, actor string, items []ItemInput) (int, error) {
	if len(items) == 0 {
		return 0, invalid("import must contain at least one item")
	}
	if len(items) > MaxItems {
		return 0, invalid(fmt.Sprintf("import must contain at most %d items", MaxItems))
	}
	now := s.now().UTC()
	seen := make(map[string]struct{}, len(items))
	recs := make([]store.WidgetItemRecord, 0, len(items))
	for i, in := range items {
		rec, err := buildRecord(in)
		if err != nil {
			reason := strings.TrimPrefix(err.Error(), ErrInvalidInput.Error()+": ")
			return 0, invalid(fmt.Sprintf("item %d: %s", i, reason))
		}
		if _, dup := seen[rec.ID]; dup {
			return 0, invalid(fmt.Sprintf("item %d: duplicate id", i))
		}
		seen[rec.ID] = struct{}{}
		rec.CreatedAt, rec.UpdatedAt = now, now
		recs = append(recs, rec)
	}
	if err := s.store.ImportWidgetItems(ctx, recs, MaxItems); err != nil {
		return 0, mapStoreErr(err)
	}
	details := map[string]any{"count": len(recs)}
	if err := s.appendAudit(ctx, actor, "widgets.imported", "widgets", "widgets imported", details); err != nil {
		return 0, err
	}
	return len(recs), nil
}
