package cockpitsvc

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"reflect"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// Vault isolation coordinates for optional LiteLLM/Bifrost gateway credentials (ADR-041 §2).
	VaultPurposeGateways = "core:cockpit:gateways"
	VaultScopeGateways   = "cockpit"
	VaultGatewayPrefix   = "gw:"
	MaxGateways          = 50

	// Approval action tuples bound to plan_sha256.
	ApprovalActionServiceRestart = "cockpit.service.restart"
	ApprovalActionUpgradeApply   = "cockpit.upgrade.apply"

	maxDisplayNameRunes = 120
	maxActorRunes       = 96
)

// Service-layer sentinel errors mapped cleanly to HTTP status codes in Slice 3c.
var (
	ErrNotFound              = errors.New("cockpit: record not found")
	ErrConflict              = errors.New("cockpit: state conflict")
	ErrCapExceeded           = errors.New("cockpit: capacity limit reached")
	ErrApprovalRequired      = errors.New("cockpit: TIER_3_SUPERVISED approval required")
	ErrRuntimeUnavailable    = errors.New("cockpit: runtime applier unavailable")
	ErrCheckpointUnavailable = errors.New("cockpit: pre-flight checkpoint unavailable")
	ErrVaultUnavailable      = errors.New("cockpit: vault secret store unavailable")
	ErrApplierFailed         = errors.New("cockpit: runtime applier failed")
	ErrGatewayDisabled       = errors.New("cockpit: gateway is disabled")
)

// SecretStore matches *vault.Vault directly without importing internal/vault (N4).
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// CheckpointCoordinator captures ADR-004 Pre-Flight Checkpoints before mutating host state.
type CheckpointCoordinator interface {
	CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error)
}

// ApprovalVerifier verifies single-use TIER_3_SUPERVISED approvals bound to a plan SHA-256 digest.
type ApprovalVerifier interface {
	VerifyApproval(ctx context.Context, projectID, action, targetID, planSHA256, approvalID string) error
}

// CockpitApplier executes declarative host service reloads/restarts and OS package upgrades.
// Implementations are closed by default and never expose raw shell execution.
type CockpitApplier interface {
	Available() bool
	ApplyServiceAction(ctx context.Context, plan ServiceActionPlan, checkpointID string) error
	ApplyPackageUpgrade(ctx context.Context, plan UpgradePlan, checkpointID string) error
}

// Outbox publishes durable secret-free events inside or outside SQLite transactions.
type Outbox interface {
	Publish(ctx context.Context, in events.PublishInput) (*events.Event, bool, error)
	PublishTx(ctx context.Context, tx *sql.Tx, in events.PublishInput) (*events.Event, bool, error)
}

// Audit appends SHA-256 hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(ctx context.Context, in audit.EntryInput) (*audit.Entry, error)
}

// StatusSnapshot summarizes active cockpit capability availability without secrets or URLs.
type StatusSnapshot struct {
	ApplierAvailable    bool     `json:"applier_available"`
	ApprovalsAvailable  bool     `json:"approvals_available"`
	VaultAvailable      bool     `json:"vault_available"`
	LoopbackHTTPAllowed bool     `json:"loopback_http_allowed"`
	Metrics             []string `json:"metrics"`
	Windows             []string `json:"windows"`
	ServiceUnitsCount   int      `json:"service_units_count"`
	UpgradePlansCount   int      `json:"upgrade_plans_count"`
	GatewaysCount       int      `json:"gateways_count"`
	UsageExportsCount   int      `json:"usage_exports_count"`
	GeneratedAt         string   `json:"generated_at"`
}

// Config wires dependencies into a Core cockpitsvc.Service.
type Config struct {
	Store             *store.Store
	Audit             Audit
	Outbox            Outbox
	Secrets           SecretStore
	Checkpoints       CheckpointCoordinator
	Approvals         ApprovalVerifier
	Applier           CockpitApplier
	AllowLoopbackHTTP bool
	Lookup            func(ctx context.Context, host string) ([]net.IP, error)
	Now               func() time.Time
}

// Service orchestrates cockpit SQLite persistence, Vault-backed gateway credentials,
// ADR-002/ADR-004 gates, audit chaining, outbox events, and N2 ERP usage exports.
type Service struct {
	store             *store.Store
	audit             Audit
	outbox            Outbox
	secrets           SecretStore
	checkpoints       CheckpointCoordinator
	approvals         ApprovalVerifier
	applier           CockpitApplier
	allowLoopbackHTTP bool
	lookup            func(ctx context.Context, host string) ([]net.IP, error)
	now               func() time.Time
	gatewayMu         sync.Mutex
	actionMu          sync.Mutex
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

// New validates required dependencies and returns a ready cockpitsvc.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("cockpit: store, audit, and outbox are required")
	}
	cleanIf := func(v any) bool { return isNilInterface(v) }
	var secrets SecretStore
	if !cleanIf(cfg.Secrets) {
		secrets = cfg.Secrets
	}
	var checkpoints CheckpointCoordinator
	if !cleanIf(cfg.Checkpoints) {
		checkpoints = cfg.Checkpoints
	}
	var approvals ApprovalVerifier
	if !cleanIf(cfg.Approvals) {
		approvals = cfg.Approvals
	}
	var applier CockpitApplier
	if !cleanIf(cfg.Applier) {
		applier = cfg.Applier
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		store:             cfg.Store,
		audit:             cfg.Audit,
		outbox:            cfg.Outbox,
		secrets:           secrets,
		checkpoints:       checkpoints,
		approvals:         approvals,
		applier:           applier,
		allowLoopbackHTTP: cfg.AllowLoopbackHTTP,
		lookup:            cfg.Lookup,
		now:               nowFn,
	}, nil
}

// Status returns a secret-free summary of cockpit capabilities and entity counts.
func (s *Service) Status(ctx context.Context) (StatusSnapshot, error) {
	units, err := s.store.ListCockpitServiceUnits(ctx, "", "", store.MaxCockpitServiceUnits)
	if err != nil {
		return StatusSnapshot{}, err
	}
	plans, err := s.store.ListCockpitUpgradePlans(ctx, "", store.MaxCockpitUpgradePlans)
	if err != nil {
		return StatusSnapshot{}, err
	}
	exports, err := s.store.ListERPUsageExports(ctx, "", store.MaxERPUsageExports)
	if err != nil {
		return StatusSnapshot{}, err
	}
	gwCount := 0
	if s.secrets != nil {
		keys, lErr := s.secrets.ListKeys(ctx, VaultScopeGateways)
		if lErr == nil {
			for _, k := range keys {
				if strings.HasPrefix(k, VaultGatewayPrefix) {
					gwCount++
				}
			}
		}
	}
	return StatusSnapshot{
		ApplierAvailable:    s.applier != nil && s.applier.Available(),
		ApprovalsAvailable:  s.approvals != nil,
		VaultAvailable:      s.secrets != nil,
		LoopbackHTTPAllowed: s.allowLoopbackHTTP,
		Metrics: []string{
			MetricCPUPercent, MetricMemPercent, MetricDiskPercent,
			MetricContainersHealthyRatio, MetricProbeLatencyMS, MetricAICostUSD,
		},
		Windows:           []string{Window1h, Window6h, Window24h, Window7d, Window30d},
		ServiceUnitsCount: len(units),
		UpgradePlansCount: len(plans),
		GatewaysCount:     gwCount,
		UsageExportsCount: len(exports),
		GeneratedAt:       s.now().UTC().Format(time.RFC3339),
	}, nil
}

func (s *Service) nowRFC3339() string {
	return s.now().UTC().Format(time.RFC3339Nano)
}

func sanitizeDisplayName(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if utf8.RuneCountInString(trimmed) > maxDisplayNameRunes {
		return "", fmt.Errorf("%w: display_name too long", ErrInvalidInput)
	}
	if err := CheckCleanRoomLabel(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

func normalizeActor(actor string) string {
	trimmed := strings.TrimSpace(actor)
	if trimmed == "" {
		return "cockpitsvc"
	}
	if hasControlOrInvalidUTF8(trimmed) {
		return "cockpitsvc"
	}
	runes := []rune(trimmed)
	if len(runes) > maxActorRunes {
		return string(runes[:maxActorRunes])
	}
	return trimmed
}

func randomID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

func (s *Service) appendAudit(ctx context.Context, actor, action, target, status string, details map[string]any) {
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.now().UTC(),
		Actor:     normalizeActor(actor),
		Action:    action,
		Target:    target,
		Status:    status,
		Details:   details,
	})
}

func mapStoreErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrConflict):
		return ErrConflict
	case errors.Is(err, store.ErrCockpitCapExceeded):
		return ErrCapExceeded
	default:
		return err
	}
}
