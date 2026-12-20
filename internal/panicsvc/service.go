package panicsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxActorRunes  = 128
	maxSourceRunes = 64
	maxReasonRunes = 280
)

var (
	// ErrInvalidInput indicates malformed caller parameters or JSON payloads.
	ErrInvalidInput = errors.New("panic: invalid input")
	// ErrNotFound indicates a requested record does not exist.
	ErrNotFound = store.ErrNotFound
	// ErrConflict indicates a conflicting unique identifier or replay step.
	ErrConflict = store.ErrConflict
	// ErrCapacity indicates a hard storage ceiling was reached.
	ErrCapacity = store.ErrCapacityExceeded
	// ErrAIActorForbidden rejects autonomous AI or MCP actors (R3).
	ErrAIActorForbidden = errors.New("panic: autonomous AI/MCP actor forbidden")
	// ErrModuleUnavailable indicates modules/panic is stopped, unreachable, or circuit-open (Z5).
	ErrModuleUnavailable = errors.New("panic: module unavailable")
	// ErrSecretsUnavailable indicates Vault SecretStore or SubkeyDeriver is missing or failed.
	ErrSecretsUnavailable = errors.New("panic: secret store unavailable")
	// ErrTOTPNotConfigured indicates no active break-glass TOTP seed is configured for the node.
	ErrTOTPNotConfigured = errors.New("panic: break-glass TOTP not configured")
	// ErrTOTPPendingNotFound indicates no pending TOTP enrollment exists to activate.
	ErrTOTPPendingNotFound = fmt.Errorf("%w: pending enrollment not found", ErrTOTPNotConfigured)
	// ErrTOTPRequired indicates a 6-digit human TOTP code is required.
	ErrTOTPRequired = errors.New("panic: TOTP code required")
	// ErrTOTPInvalidCode indicates the provided TOTP code did not match.
	ErrTOTPInvalidCode = errors.New("panic: invalid TOTP code")
	// ErrTOTPReplayedCode indicates the TOTP code step was already accepted.
	ErrTOTPReplayedCode = errors.New("panic: replayed TOTP code")
	// ErrTOTPRateLimited indicates too many failed TOTP attempts within the sliding window.
	ErrTOTPRateLimited = errors.New("panic: TOTP rate limit exceeded")
	// ErrProtectedPortViolation indicates a transition tried to shield a protected break-glass port.
	ErrProtectedPortViolation = errors.New("panic: protected break-glass port violation")
	// ErrPathViolation indicates a symlink escape or unsafe filesystem path.
	ErrPathViolation = errors.New("panic: path violates jail")
	// ErrBundleTooLarge indicates a sealed break-glass bundle exceeds MaxBreakGlassBundleBytes.
	ErrBundleTooLarge = errors.New("panic: break-glass bundle exceeds size limit")

	nodeSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)
)

// ModuleCaller is satisfied by internal/modules.Supervisor; nil-safe for offline reads.
type ModuleCaller interface {
	GetModule(context.Context, string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(context.Context, string, string, string, any, any, time.Duration) error
}

// SecretStore matches *vault.Vault Set/Get/Delete/ListKeys without importing internal/vault.
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// SubkeyDeriver matches *vault.Vault DeriveSubkey without importing internal/vault.
type SubkeyDeriver interface {
	DeriveSubkey(purpose string) ([]byte, error)
}

// FirewallCoordinator is an optional nil-safe interface implemented over internal/opsguard.
type FirewallCoordinator interface {
	ApplyLockdown(ctx context.Context, actor, projectID, nodeID, profile string, shieldPorts []int, sshPort int) (checkpointID string, err error)
	ReleaseLockdown(ctx context.Context, actor, projectID, nodeID, checkpointID string, sshPort int) error
}

// Outbox publishes durable secret-free events into the Core SQLite outbox.
type Outbox interface {
	Publish(context.Context, events.PublishInput) (*events.Event, bool, error)
}

// Audit appends SHA-256 hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(context.Context, audit.EntryInput) (*audit.Entry, error)
}

// Clock provides deterministic UTC timestamps for tests and runtime operations.
type Clock func() time.Time

// Config wires dependencies into a Core panicsvc.Service instance.
type Config struct {
	Store        *store.Store
	Audit        Audit
	Outbox       Outbox
	ModuleCaller ModuleCaller
	Secrets      SecretStore
	Subkeys      SubkeyDeriver
	Firewall     FirewallCoordinator
	DataDir      string
	Clock        Clock
	CallTimeout  time.Duration
}

// Service coordinates break-glass TOTP lifecycle, DEFCON transitions, optional declarative
// firewall lockdown/rollback, symlink-jailed offline bundles, drills, and hash-chained logs.
type Service struct {
	store       *store.Store
	audit       Audit
	outbox      Outbox
	caller      ModuleCaller
	secrets     SecretStore
	subkeys     SubkeyDeriver
	firewall    FirewallCoordinator
	dataDir     string
	clock       Clock
	callTimeout time.Duration

	transitionMu sync.Mutex
}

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

// New validates required dependencies and constructs a Core panicsvc.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("panic: store, audit, and outbox are required")
	}
	caller := cfg.ModuleCaller
	if isNilInterface(caller) {
		caller = nil
	}
	secrets := cfg.Secrets
	if isNilInterface(secrets) {
		secrets = nil
	}
	subkeys := cfg.Subkeys
	if isNilInterface(subkeys) {
		subkeys = nil
	}
	if subkeys == nil && secrets != nil {
		if d, ok := secrets.(SubkeyDeriver); ok && !isNilInterface(d) {
			subkeys = d
		}
	}
	firewall := cfg.Firewall
	if isNilInterface(firewall) {
		firewall = nil
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = cfg.Store.DataDir()
	}
	dataDir = filepath.Clean(dataDir)
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	timeout := cfg.CallTimeout
	if timeout <= 0 {
		timeout = DefaultModuleCallTimeout
	}
	return &Service{
		store:       cfg.Store,
		audit:       cfg.Audit,
		outbox:      cfg.Outbox,
		caller:      caller,
		secrets:     secrets,
		subkeys:     subkeys,
		firewall:    firewall,
		dataDir:     dataDir,
		clock:       clock,
		callTimeout: timeout,
	}, nil
}

func stamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

// NormalizeNodeID defaults empty nodeID to "global" and enforces ^[a-z0-9][a-z0-9-]{1,63}$ without "..".
func NormalizeNodeID(raw string) (string, error) {
	if hasControl(raw) || raw != strings.TrimSpace(raw) {
		return "", ErrInvalidInput
	}
	if raw == "" {
		return DefaultNodeID, nil
	}
	if !nodeSlugPattern.MatchString(raw) || strings.Contains(raw, "..") {
		return "", ErrInvalidInput
	}
	return raw, nil
}

func normalizeProjectID(raw string) (string, error) {
	if hasControl(raw) || raw != strings.TrimSpace(raw) {
		return "", ErrInvalidInput
	}
	if raw == "" {
		return DefaultProjectID, nil
	}
	if !nodeSlugPattern.MatchString(raw) || strings.Contains(raw, "..") {
		return "", ErrInvalidInput
	}
	return raw, nil
}

func normalizeActorSource(actor, source string) (string, string, error) {
	if hasControl(actor) || hasControl(source) {
		return "", "", ErrInvalidInput
	}
	cleanActor := strings.TrimSpace(actor)
	cleanSource := strings.TrimSpace(source)
	if cleanSource == "" {
		cleanSource = "human"
	}
	if utf8.RuneCountInString(cleanActor) > maxActorRunes || utf8.RuneCountInString(cleanSource) > maxSourceRunes {
		return "", "", ErrInvalidInput
	}
	return cleanActor, cleanSource, nil
}

// IsAIOrMCPActor reports whether actor or source represents an autonomous AI/MCP caller (R3).
func IsAIOrMCPActor(actor, source string) bool {
	src := strings.ToLower(strings.TrimSpace(source))
	switch src {
	case "ai", "mcp", "ai_orchestrator":
		return true
	}
	act := strings.ToLower(strings.TrimSpace(actor))
	return strings.HasPrefix(act, "ai:") || strings.HasPrefix(act, "mcp:")
}

func isValidDefconLevel(level string) bool {
	switch level {
	case LevelDEFCON5, LevelDEFCON4, LevelDEFCON3, LevelDEFCON2, LevelDEFCON1:
		return true
	default:
		return false
	}
}

func generateID(prefix string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return prefix + "-" + hex.EncodeToString(buf[:]), nil
}

// ModuleAvailable reports whether modules/panic is supervised, healthy/degraded, and circuit-closed (Z5).
func (s *Service) ModuleAvailable(ctx context.Context) bool {
	if isNilInterface(s.caller) {
		return false
	}
	m, err := s.caller.GetModule(ctx, ModuleName)
	return err == nil && (m.Status == "healthy" || m.Status == "degraded") && m.CircuitState != "open"
}

// GetState returns the secret-free panic state for nodeID (defaulting to DEFCON_5 when unpersisted).
// Works offline even when modules/panic is stopped.
func (s *Service) GetState(ctx context.Context, nodeID string) (store.PanicStateRecord, error) {
	cleanNode, err := NormalizeNodeID(nodeID)
	if err != nil {
		return store.PanicStateRecord{}, err
	}
	rec, err := s.store.GetPanicState(ctx, cleanNode)
	if errors.Is(err, store.ErrNotFound) {
		return store.DefaultPanicStateRecord(cleanNode), nil
	}
	return rec, err
}

// ListStates returns all persisted secret-free panic states ordered by node_id ascending.
// Works offline even when modules/panic is stopped.
func (s *Service) ListStates(ctx context.Context) ([]store.PanicStateRecord, error) {
	return s.store.ListPanicStates(ctx)
}

// ListTOTPVerifications returns verification events newest first, bounded to 1..500.
func (s *Service) ListTOTPVerifications(ctx context.Context, nodeID string, limit int) ([]store.PanicTOTPVerificationRecord, error) {
	cleanNode := ""
	if nodeID != "" {
		var err error
		cleanNode, err = NormalizeNodeID(nodeID)
		if err != nil {
			return nil, err
		}
	}
	return s.store.ListPanicTOTPVerifications(ctx, cleanNode, limit)
}

// ListDrills returns sanitized break-glass drill records newest first, bounded to 1..500.
func (s *Service) ListDrills(ctx context.Context, nodeID string, limit int) ([]store.PanicDrillRecord, error) {
	cleanNode := ""
	if nodeID != "" {
		var err error
		cleanNode, err = NormalizeNodeID(nodeID)
		if err != nil {
			return nil, err
		}
	}
	return s.store.ListPanicDrills(ctx, cleanNode, limit)
}

// ListActions returns hash-chained panic_action_log records newest first, bounded to 1..500.
func (s *Service) ListActions(ctx context.Context, nodeID string, limit int) ([]store.PanicActionRecord, error) {
	cleanNode := ""
	if nodeID != "" {
		var err error
		cleanNode, err = NormalizeNodeID(nodeID)
		if err != nil {
			return nil, err
		}
	}
	return s.store.ListPanicActions(ctx, cleanNode, limit)
}

// VerifyActionChain verifies sequential indices, GENESIS linkage, and SHA-256 digests across panic_action_log.
func (s *Service) VerifyActionChain(ctx context.Context) (bool, int, error) {
	return s.store.VerifyPanicActionChain(ctx)
}

func (s *Service) auditAction(ctx context.Context, actor, action, target, status, summary string, details map[string]any) {
	if actor == "" {
		actor = "unknown"
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    status,
		Summary:   summary,
		Details:   details,
	})
}

func (s *Service) publishEvent(ctx context.Context, topic, idemKey string, payload map[string]any) {
	_, _, _ = s.outbox.Publish(ctx, events.PublishInput{
		Topic:          topic,
		IdempotencyKey: idemKey,
		Payload:        payload,
	})
}
