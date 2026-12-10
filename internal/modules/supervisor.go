package modules

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/modulecontract"
	"github.com/SolidStateNetwork/Synapse/internal/store"
	"github.com/SolidStateNetwork/Synapse/internal/vault"
)

const (
	StatusStopped     = "stopped"
	StatusStarting    = "starting"
	StatusHealthy     = "healthy"
	StatusDegraded    = "degraded"
	StatusCircuitOpen = "circuit_open"
	StatusFailed      = "failed"

	maxSafeUnixSocketPathLen = 92
)

var (
	// ErrModuleNotFound is returned when looking up or controlling an unregistered module.
	ErrModuleNotFound = errors.New("modules: module not found")
	// ErrModuleNotRunning is returned when calling an endpoint on a stopped or failed module.
	ErrModuleNotRunning = errors.New("modules: module is not running")
)

// ModuleSpec declares how the Core supervisor launches and constrains a module.v1 child process.
type ModuleSpec struct {
	Name          string
	Command       string
	Args          []string
	ExtraEnv      []string
	AllowedRights []string
	AutoStart     bool
	PreferHTTP    bool
	TenantID      string
}

// Config configures timeouts, circuit breaker thresholds, and restart backoff for Supervisor.
type Config struct {
	DataDir            string
	SocketDir          string
	CoreContractMajor  int
	RequestTimeout     time.Duration
	StartupTimeout     time.Duration
	ShutdownTimeout    time.Duration
	HealthInterval     time.Duration
	BreakerThreshold   int
	BreakerCooldown    time.Duration
	RestartBaseBackoff time.Duration
	RestartMaxBackoff  time.Duration
	MaxRestarts        int
	Now                func() time.Time
}

type managedModule struct {
	mu            sync.Mutex
	spec          ModuleSpec
	breaker       *CircuitBreaker
	state         store.ModuleStateRecord
	client        *moduleClient
	cmd           *exec.Cmd
	procDone      chan struct{}
	stopping      bool
	generation    uint64
	grantedRights []string
	cancelBackoff context.CancelFunc
}

// Supervisor manages module.v1 child processes, Unix/HTTP transport, health checks, circuit breakers,
// bounded backoff restarts, Section 8 rights/Vault subkeys, and SQLite + hash-chained audit tracking.
type Supervisor struct {
	cfg           Config
	store         *store.Store
	vault         *vault.Vault
	audit         *audit.Logger
	socketDir     string
	tempSocketDir bool

	mu         sync.RWMutex
	modules    map[string]*managedModule
	closed     bool
	stopHealth context.CancelFunc
	healthWG   sync.WaitGroup
}

// NewSupervisor initializes a module.v1 Supervisor backed by SQLite, Vault, and Audit.
func NewSupervisor(cfg Config, st *store.Store, v *vault.Vault, aud *audit.Logger) (*Supervisor, error) {
	if st == nil || v == nil || aud == nil {
		return nil, errors.New("modules: store, vault, and audit logger are required")
	}
	if cfg.CoreContractMajor <= 0 {
		cfg.CoreContractMajor = modulecontract.CurrentContractMajor
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 2 * time.Second
	}
	if cfg.StartupTimeout <= 0 {
		cfg.StartupTimeout = 5 * time.Second
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = 3 * time.Second
	}
	if cfg.BreakerThreshold <= 0 {
		cfg.BreakerThreshold = 3
	}
	if cfg.BreakerCooldown <= 0 {
		cfg.BreakerCooldown = 10 * time.Second
	}
	if cfg.RestartBaseBackoff <= 0 {
		cfg.RestartBaseBackoff = 100 * time.Millisecond
	}
	if cfg.RestartMaxBackoff < cfg.RestartBaseBackoff {
		cfg.RestartMaxBackoff = 2 * time.Second
	}
	if cfg.MaxRestarts < 0 {
		cfg.MaxRestarts = 0
	} else if cfg.MaxRestarts == 0 {
		cfg.MaxRestarts = 3
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	if strings.TrimSpace(cfg.DataDir) == "" {
		cfg.DataDir = st.DataDir()
	}

	sockDir := strings.TrimSpace(cfg.SocketDir)
	isTemp := false
	if sockDir == "" {
		candidate := filepath.Join(cfg.DataDir, "run")
		if len(filepath.Join(candidate, "module-max-length-probe.sock")) > maxSafeUnixSocketPathLen {
			shortTmp, err := os.MkdirTemp("", "syn-mod-")
			if err == nil {
				sockDir = shortTmp
				isTemp = true
			} else {
				sockDir = candidate
			}
		} else {
			sockDir = candidate
		}
	}
	_ = os.MkdirAll(sockDir, 0o700)
	_ = os.Chmod(sockDir, 0o700)

	s := &Supervisor{
		cfg:           cfg,
		store:         st,
		vault:         v,
		audit:         aud,
		socketDir:     sockDir,
		tempSocketDir: isTemp,
		modules:       make(map[string]*managedModule),
	}

	if cfg.HealthInterval > 0 {
		hCtx, cancel := context.WithCancel(context.Background())
		s.stopHealth = cancel
		s.healthWG.Add(1)
		go s.runHealthLoop(hCtx, cfg.HealthInterval)
	}
	return s, nil
}

// Register adds a ModuleSpec to the supervisor and persists its initial stopped state in SQLite.
func (s *Supervisor) Register(ctx context.Context, spec ModuleSpec) error {
	cleanName := strings.TrimSpace(spec.Name)
	if cleanName == "" || strings.TrimSpace(spec.Command) == "" {
		return errors.New("modules: spec Name and Command are required")
	}
	spec.Name = cleanName
	if strings.TrimSpace(spec.TenantID) == "" {
		spec.TenantID = "default"
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("modules: supervisor is closed")
	}
	if _, exists := s.modules[cleanName]; exists {
		s.mu.Unlock()
		return fmt.Errorf("modules: %q is already registered", cleanName)
	}
	mm := &managedModule{
		spec:    spec,
		breaker: NewCircuitBreaker(s.cfg.BreakerThreshold, s.cfg.BreakerCooldown, s.cfg.Now),
		state: store.ModuleStateRecord{
			Name:         cleanName,
			TenantID:     spec.TenantID,
			Enabled:      spec.AutoStart,
			Status:       StatusStopped,
			Rights:       append([]string{}, spec.AllowedRights...),
			UIEntries:    []store.ModuleUIEntry{},
			CircuitState: string(CircuitClosed),
			UpdatedAt:    s.cfg.Now(),
		},
	}
	s.modules[cleanName] = mm
	s.mu.Unlock()

	return s.store.UpsertModuleState(ctx, mm.state)
}

// StartAll launches every registered module marked with AutoStart (faults in one module never block others).
func (s *Supervisor) StartAll(ctx context.Context) error {
	s.mu.RLock()
	names := make([]string, 0, len(s.modules))
	for name, mm := range s.modules {
		mm.mu.Lock()
		auto := mm.spec.AutoStart
		mm.mu.Unlock()
		if auto {
			names = append(names, name)
		}
	}
	s.mu.RUnlock()
	sort.Strings(names)

	var firstErr error
	for _, name := range names {
		if err := s.StartModule(ctx, "system", name); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// StartModule starts (or enables and launches) a registered module and resets its circuit breaker.
func (s *Supervisor) StartModule(ctx context.Context, actor, name string) error {
	mm, err := s.lookup(name)
	if err != nil {
		return err
	}
	mm.mu.Lock()
	defer mm.mu.Unlock()

	if mm.cancelBackoff != nil {
		mm.cancelBackoff()
		mm.cancelBackoff = nil
	}
	if mm.cmd != nil && mm.state.Status == StatusHealthy {
		return nil
	}
	if mm.cmd != nil {
		s.terminateProcessLocked(mm)
	}
	mm.state.Enabled = true
	mm.state.RestartCount = 0
	mm.breaker.Reset()
	return s.spawnAndHandshakeLocked(ctx, mm, actor, false)
}

// StopModule cleanly stops a running module child process and disables automatic restarts.
func (s *Supervisor) StopModule(ctx context.Context, actor, name string) error {
	mm, err := s.lookup(name)
	if err != nil {
		return err
	}
	mm.mu.Lock()
	defer mm.mu.Unlock()

	if mm.cancelBackoff != nil {
		mm.cancelBackoff()
		mm.cancelBackoff = nil
	}
	mm.state.Enabled = false
	s.terminateProcessLocked(mm)
	mm.state.Status = StatusStopped
	mm.state.PID = 0
	mm.state.Endpoint = ""
	mm.state.CircuitState = string(mm.breaker.State())
	mm.state.UpdatedAt = s.cfg.Now()
	s.persistAndAudit(ctx, mm.state, actor, "module.stopped", "ok", fmt.Sprintf("Stopped module %s", mm.spec.Name))
	return nil
}

// RestartModule stops any active instance of name, resets its circuit breaker, and spawns a fresh child process.
func (s *Supervisor) RestartModule(ctx context.Context, actor, name string) error {
	mm, err := s.lookup(name)
	if err != nil {
		return err
	}
	mm.mu.Lock()
	defer mm.mu.Unlock()

	if mm.cancelBackoff != nil {
		mm.cancelBackoff()
		mm.cancelBackoff = nil
	}
	s.terminateProcessLocked(mm)
	mm.state.Enabled = true
	mm.state.RestartCount = 0
	mm.breaker.Reset()
	return s.spawnAndHandshakeLocked(ctx, mm, actor, true)
}

// ListModules returns live snapshots of all registered modules sorted alphabetically by name.
func (s *Supervisor) ListModules(_ context.Context) []store.ModuleStateRecord {
	s.mu.RLock()
	names := make([]string, 0, len(s.modules))
	for name := range s.modules {
		names = append(names, name)
	}
	list := make([]store.ModuleStateRecord, 0, len(names))
	sort.Strings(names)
	for _, name := range names {
		mm := s.modules[name]
		mm.mu.Lock()
		snap := mm.state
		snap.CircuitState = string(mm.breaker.State())
		snap.Rights = append([]string{}, mm.state.Rights...)
		snap.UIEntries = append([]store.ModuleUIEntry{}, mm.state.UIEntries...)
		mm.mu.Unlock()
		list = append(list, snap)
	}
	s.mu.RUnlock()
	return list
}

// GetModule returns the live snapshot of a single registered module.
func (s *Supervisor) GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error) {
	mm, err := s.lookup(name)
	if err != nil {
		return store.ModuleStateRecord{}, err
	}
	mm.mu.Lock()
	snap := mm.state
	snap.CircuitState = string(mm.breaker.State())
	snap.Rights = append([]string{}, mm.state.Rights...)
	snap.UIEntries = append([]store.ModuleUIEntry{}, mm.state.UIEntries...)
	mm.mu.Unlock()
	_ = ctx
	return snap, nil
}

// ScopedVaultFor returns a Section 8 least-privilege Vault view restricted to module name's granted rights.
func (s *Supervisor) ScopedVaultFor(name string) (*ScopedVault, error) {
	mm, err := s.lookup(name)
	if err != nil {
		return nil, err
	}
	mm.mu.Lock()
	rights := append([]string{}, mm.grantedRights...)
	if len(rights) == 0 {
		rights = append([]string{}, mm.spec.AllowedRights...)
	}
	mm.mu.Unlock()
	return NewScopedVault(s.vault, mm.spec.Name, rights)
}

func (s *Supervisor) lookup(name string) (*managedModule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	mm, ok := s.modules[strings.TrimSpace(name)]
	if !ok {
		return nil, ErrModuleNotFound
	}
	return mm, nil
}
