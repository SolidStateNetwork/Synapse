// Package healthsvc owns shadow health configuration, scheduling and durable transitions in Core.
package healthsvc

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

const (
	ModuleName        = "health"
	MaxMonitors       = 200
	MaxProbeBatch     = 50
	TickInterval      = 5 * time.Second
	TopicDown         = "health.check.down"
	TopicRecovered    = "health.check.recovered"
	TopicCertExpiring = "health.cert.expiring"
)

var (
	ErrInvalidInput      = errors.New("health: invalid input")
	ErrNotFound          = store.ErrNotFound
	ErrExists            = store.ErrConflict
	ErrCapacity          = store.ErrCapacityExceeded
	ErrModuleUnavailable = errors.New("health: module unavailable")
	ErrInvalidResult     = errors.New("health: invalid probe response")
)

// ModuleCaller is satisfied by the supervisor; calls always use its breaker.
type ModuleCaller interface {
	GetModule(context.Context, string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(context.Context, string, string, string, any, any, time.Duration) error
}

// Outbox must stage rows in the supplied Store transaction, never commit it.
// events.Outbox satisfies this interface; both must use the same Store.
type Outbox interface {
	PublishTx(context.Context, *sql.Tx, events.PublishInput) (*events.Event, bool, error)
}
type Audit interface {
	Append(context.Context, audit.EntryInput) (*audit.Entry, error)
}
type Clock func() time.Time

type Config struct {
	Store        *store.Store
	ModuleCaller ModuleCaller
	HostSource   HostSnapshotSource
	Clock        Clock
	Outbox       Outbox
	Audit        Audit
}

// MonitorInput replaces configuration on Update; Enabled is explicit, not inferred.
type MonitorInput struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Kind              string `json:"kind"`
	Target            string `json:"target"`
	ExpectedStatus    int    `json:"expected_status"`
	TimeoutMS         int    `json:"timeout_ms"`
	IntervalS         int    `json:"interval_s"`
	FailureThreshold  int    `json:"failure_threshold"`
	RecoveryThreshold int    `json:"recovery_threshold"`
	CertWarnDays      []int  `json:"cert_warn_days"`
	Enabled           bool   `json:"enabled"`
}

// Monitor includes persisted last-known state and a transient effective state.
// Module unavailability changes State to unknown without modifying Observation.
type Monitor struct {
	store.HealthMonitorRecord
	Observation     store.HealthObservation `json:"observation"`
	State           string                  `json:"state"`
	LastSample      *Sample                 `json:"last_sample,omitempty"`
	Availability24H *float64                `json:"availability_24h"`
}
type Sample = store.HealthSample
type Incident = store.HealthIncident

// Probe wire structs mirror the stateless engine without importing module code.
type ProbeTarget struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Target         string `json:"target"`
	ExpectedStatus int    `json:"expected_status"`
	TimeoutMS      int    `json:"timeout_ms"`
	CertWarnDays   []int  `json:"cert_warn_days"`
}
type ProbeResult struct {
	ID           string `json:"id"`
	State        string `json:"state"`
	LatencyMS    int64  `json:"latency_ms"`
	HTTPStatus   int    `json:"http_status"`
	ErrorClass   string `json:"error_class"`
	CertDaysLeft *int   `json:"cert_days_left"`
	NotAfter     string `json:"not_after,omitempty"`
	CheckedAt    string `json:"checked_at"`
}
type ProbeRequest struct {
	Targets []ProbeTarget `json:"targets"`
}
type ProbeResponse struct {
	OK      bool          `json:"ok"`
	Results []ProbeResult `json:"results"`
}

type Service struct {
	store             *store.Store
	caller            ModuleCaller
	hostSource        HostSnapshotSource
	clock             Clock
	outbox            Outbox
	audit             Audit
	mu                sync.Mutex // serializes CRUD, refresh and due runs against in-flight configuration
	lastRetention     time.Time
	lastRefresh       time.Time
	refreshed         bool
	hostMu            sync.Mutex // serializes host snapshot polls and daily host metric retention
	lastHostRetention time.Time
	lifecycle         sync.Mutex
	cancel            context.CancelFunc
	done              chan struct{}
}

func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || cfg.Audit == nil || cfg.Outbox == nil {
		return nil, errors.New("health: store, audit and transactional outbox required")
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	return &Service{
		store:      cfg.Store,
		caller:     cfg.ModuleCaller,
		hostSource: cfg.HostSource,
		clock:      cfg.Clock,
		outbox:     cfg.Outbox,
		audit:      cfg.Audit,
	}, nil
}
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if s.caller == nil {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}
func (s *Service) auditMutation(ctx context.Context, actor, action, id string) error {
	_, err := s.audit.Append(ctx, audit.EntryInput{Timestamp: s.clock(), Actor: actor, Action: action, Target: id, Status: "ok", Summary: "Health monitor configuration changed", Details: map[string]any{"monitor_id": id}})
	return err
}
func (s *Service) Create(ctx context.Context, actor string, in MonitorInput) (Monitor, error) {
	rec, err := normalize(in)
	if err != nil {
		return Monitor{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec.CreatedAt = stamp(s.clock())
	rec.UpdatedAt = rec.CreatedAt
	if err := s.store.InsertHealthMonitor(ctx, rec); err != nil {
		return Monitor{}, err
	}
	if err := s.auditMutation(ctx, actor, "health.monitor.created", rec.ID); err != nil {
		return Monitor{}, err
	}
	return s.Get(ctx, rec.ID)
}
func (s *Service) Update(ctx context.Context, actor, id string, in MonitorInput) (Monitor, error) {
	if in.ID != "" && in.ID != id {
		return Monitor{}, ErrInvalidInput
	}
	in.ID = id
	rec, err := normalize(in)
	if err != nil {
		return Monitor{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.store.GetHealthMonitor(ctx, id)
	if err != nil {
		return Monitor{}, err
	}
	rec.CreatedAt = old.CreatedAt
	rec.UpdatedAt = stamp(s.clock())
	// Preserve a monotonic configuration token even with a frozen clock.
	previousUpdate, err := time.Parse(time.RFC3339Nano, old.UpdatedAt)
	if err != nil {
		return Monitor{}, err
	}
	if !s.clock().After(previousUpdate) {
		rec.UpdatedAt = stamp(previousUpdate.Add(time.Nanosecond))
	}
	if err := s.store.UpdateHealthMonitor(ctx, rec); err != nil {
		return Monitor{}, err
	}
	if err := s.auditMutation(ctx, actor, "health.monitor.updated", id); err != nil {
		return Monitor{}, err
	}
	return s.Get(ctx, id)
}
func (s *Service) Delete(ctx context.Context, actor, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.DeleteHealthMonitor(ctx, id); err != nil {
		return err
	}
	return s.auditMutation(ctx, actor, "health.monitor.deleted", id)
}
func (s *Service) Get(ctx context.Context, id string) (Monitor, error) {
	rec, err := s.store.GetHealthMonitor(ctx, id)
	if err != nil {
		return Monitor{}, err
	}
	obs, err := s.store.GetHealthObservation(ctx, id)
	if err != nil {
		return Monitor{}, err
	}
	m := Monitor{HealthMonitorRecord: rec, Observation: obs, State: obs.State}
	if !rec.Enabled || !s.ModuleAvailable(ctx) {
		m.State = "unknown"
	}
	samples, err := s.store.ListHealthSamples(ctx, id, 1)
	if err != nil {
		return Monitor{}, err
	}
	if len(samples) > 0 {
		m.LastSample = &samples[0]
	}
	now := s.clock()
	m.Availability24H, err = s.store.HealthAvailability(ctx, id, stamp(now.Add(-24*time.Hour)), stamp(now.Add(time.Second)))
	return m, err
}
func (s *Service) List(ctx context.Context) ([]Monitor, error) {
	recs, err := s.store.ListHealthMonitors(ctx)
	if err != nil {
		return nil, err
	}
	out := []Monitor{}
	for _, rec := range recs {
		m, err := s.Get(ctx, rec.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}
func (s *Service) Samples(ctx context.Context, id string, limit int) ([]Sample, error) {
	if _, err := s.store.GetHealthMonitor(ctx, id); err != nil {
		return nil, err
	}
	return s.store.ListHealthSamples(ctx, id, limit)
}
func (s *Service) Incidents(ctx context.Context) ([]Incident, error) {
	return s.store.ListHealthIncidents(ctx)
}
