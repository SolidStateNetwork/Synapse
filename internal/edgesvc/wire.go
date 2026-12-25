package edgesvc

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// Module, Vault, event topic, and autonomy tier constants for edgesvc.
const (
	ModuleName                 = "edge"
	VaultScopeEdge             = "edge"
	VaultPurposeEdgeAdapters   = "module:edge:adapters"
	VaultPurposeProjectSecrets = "project-secrets"

	TopicHealthCertExpiring = "health.cert.expiring"
	TopicEdgeRouteUpdated   = "edge.route.updated"
	TopicEdgeDNSChanged     = "edge.dns.changed"
	TopicEdgeCertRenewed    = "edge.cert.renewed"

	AutonomyTier2WorkspaceJail = "TIER_2_WORKSPACE_JAIL"
	AutonomyTier3Supervised    = "TIER_3_SUPERVISED"

	DefaultPlanTimeout    = 10 * time.Second
	DefaultAdapterTimeout = 15 * time.Second
)

// Sentinel errors returned by edgesvc.
var (
	ErrInvalidInput          = errors.New("edge: invalid input")
	ErrNotFound              = store.ErrNotFound
	ErrConflict              = store.ErrConflict
	ErrCapacityExceeded      = store.ErrCapacityExceeded
	ErrApprovalRequired      = errors.New("edge: approval required for TIER_3_SUPERVISED operation")
	ErrValidationFailed      = errors.New("edge: validation failed")
	ErrModuleUnavailable     = errors.New("edge: module unavailable")
	ErrApplierUnavailable    = errors.New("edge: applier unavailable")
	ErrCheckpointUnavailable = errors.New("edge: checkpoint unavailable")
	ErrVaultUnavailable      = errors.New("edge: vault unavailable")
	ErrApplierFailed         = errors.New("edge: applier failed")
)

// NormalizedRoute matches modules/edge.NormalizedRoute.
type NormalizedRoute struct {
	RouteID         string `json:"route_id"`
	ProjectID       string `json:"project_id"`
	Domain          string `json:"domain"`
	PathPrefix      string `json:"path_prefix"`
	UpstreamService string `json:"upstream_service"`
	UpstreamPort    int    `json:"upstream_port"`
	TLSMode         string `json:"tls_mode"`
	StripPrefix     bool   `json:"strip_prefix"`
}

// RoutePlanRequest matches modules/edge.RoutePlanRequest.
type RoutePlanRequest struct {
	Action          string           `json:"action,omitempty"`
	RouteID         string           `json:"route_id"`
	ProjectID       string           `json:"project_id"`
	Domain          string           `json:"domain"`
	PathPrefix      string           `json:"path_prefix,omitempty"`
	UpstreamService string           `json:"upstream_service"`
	UpstreamPort    int              `json:"upstream_port,omitempty"`
	TLSMode         string           `json:"tls_mode,omitempty"`
	StripPrefix     bool             `json:"strip_prefix,omitempty"`
	PreviousRoute   *NormalizedRoute `json:"previous_route,omitempty"`
}

// RoutePlanResponse matches modules/edge.RoutePlanResponse.
type RoutePlanResponse struct {
	OK                   bool             `json:"ok"`
	Valid                bool             `json:"valid"`
	Action               string           `json:"action"`
	Noop                 bool             `json:"noop"`
	Reason               string           `json:"reason,omitempty"`
	RequiredAutonomyTier string           `json:"required_autonomy_tier,omitempty"`
	RequiresCheckpoint   bool             `json:"requires_checkpoint"`
	Violations           []string         `json:"violations"`
	NormalizedRoute      *NormalizedRoute `json:"normalized_route,omitempty"`
	PlanSHA256           string           `json:"plan_sha256"`
}

// NormalizedDNSRecord matches modules/edge.NormalizedDNSRecord.
type NormalizedDNSRecord struct {
	RecordID   string `json:"record_id"`
	ProjectID  string `json:"project_id"`
	Zone       string `json:"zone"`
	Name       string `json:"name"`
	RecordType string `json:"record_type"`
	Value      string `json:"value"`
	TTLSeconds int    `json:"ttl_seconds"`
	Proxied    bool   `json:"proxied"`
}

// DNSPlanRequest matches modules/edge.DNSPlanRequest.
type DNSPlanRequest struct {
	Action         string               `json:"action,omitempty"`
	RecordID       string               `json:"record_id"`
	ProjectID      string               `json:"project_id"`
	Zone           string               `json:"zone"`
	Name           string               `json:"name"`
	RecordType     string               `json:"record_type"`
	Value          string               `json:"value"`
	TTLSeconds     int                  `json:"ttl_seconds,omitempty"`
	Proxied        bool                 `json:"proxied,omitempty"`
	PreviousRecord *NormalizedDNSRecord `json:"previous_record,omitempty"`
}

// DNSPlanResponse matches modules/edge.DNSPlanResponse.
type DNSPlanResponse struct {
	OK                   bool                 `json:"ok"`
	Valid                bool                 `json:"valid"`
	Action               string               `json:"action"`
	Noop                 bool                 `json:"noop"`
	Reason               string               `json:"reason,omitempty"`
	RequiredAutonomyTier string               `json:"required_autonomy_tier,omitempty"`
	RequiresCheckpoint   bool                 `json:"requires_checkpoint"`
	Violations           []string             `json:"violations"`
	NormalizedRecord     *NormalizedDNSRecord `json:"normalized_record,omitempty"`
	PlanSHA256           string               `json:"plan_sha256"`
}

// AdapterStatusRequest matches modules/edge.AdapterStatusRequest.
type AdapterStatusRequest struct {
	Kind         string `json:"kind"`
	BaseURL      string `json:"base_url"`
	AuthScheme   string `json:"auth_scheme,omitempty"`
	AuthToken    string `json:"auth_token,omitempty"`
	AuthUser     string `json:"auth_user,omitempty"`
	AuthPassword string `json:"auth_password,omitempty"`
	TimeoutMS    int    `json:"timeout_ms,omitempty"`
}

// AdapterSummary matches modules/edge.AdapterSummary.
type AdapterSummary struct {
	RouterCount       *int  `json:"router_count,omitempty"`
	ServiceCount      *int  `json:"service_count,omitempty"`
	PeerTotal         *int  `json:"peer_total,omitempty"`
	PeerConnected     *int  `json:"peer_connected,omitempty"`
	ProtectionEnabled *bool `json:"protection_enabled,omitempty"`
	DNSRunning        *bool `json:"dns_running,omitempty"`
	ZoneCount         *int  `json:"zone_count,omitempty"`
}

// AdapterStatusResponse matches modules/edge.AdapterStatusResponse.
type AdapterStatusResponse struct {
	OK         bool            `json:"ok"`
	Kind       string          `json:"kind,omitempty"`
	Reachable  bool            `json:"reachable"`
	HTTPStatus int             `json:"http_status"`
	LatencyMS  int64           `json:"latency_ms"`
	ErrorClass string          `json:"error_class"`
	Summary    *AdapterSummary `json:"summary,omitempty"`
}

// CertificateInput matches modules/edge.CertificateInput.
type CertificateInput struct {
	CertID    string `json:"cert_id"`
	Domain    string `json:"domain"`
	NotAfter  string `json:"not_after"`
	AutoRenew bool   `json:"auto_renew"`
	MonitorID string `json:"monitor_id,omitempty"`
}

// EvaluateCertsRequest matches modules/edge.EvaluateCertsRequest.
type EvaluateCertsRequest struct {
	NowUTC       string             `json:"now_utc"`
	WarnDays     int                `json:"warn_days,omitempty"`
	CriticalDays int                `json:"critical_days,omitempty"`
	Certificates []CertificateInput `json:"certificates"`
}

// CertificateResult matches modules/edge.CertificateResult.
type CertificateResult struct {
	CertID           string `json:"cert_id"`
	Domain           string `json:"domain"`
	NotAfter         string `json:"not_after"`
	AutoRenew        bool   `json:"auto_renew"`
	MonitorID        string `json:"monitor_id,omitempty"`
	State            string `json:"state"`
	DaysLeft         int    `json:"days_left"`
	RenewRecommended bool   `json:"renew_recommended"`
}

// CertificateSummary matches modules/edge.CertificateSummary.
type CertificateSummary struct {
	Total         int `json:"total"`
	Healthy       int `json:"healthy"`
	RenewalDue    int `json:"renewal_due"`
	Critical      int `json:"critical"`
	Expired       int `json:"expired"`
	InvalidExpiry int `json:"invalid_expiry"`
}

// EvaluateCertsResponse matches modules/edge.EvaluateCertsResponse.
type EvaluateCertsResponse struct {
	OK           bool                `json:"ok"`
	NowUTC       string              `json:"now_utc"`
	WarnDays     int                 `json:"warn_days"`
	CriticalDays int                 `json:"critical_days"`
	Results      []CertificateResult `json:"results"`
	Summary      CertificateSummary  `json:"summary"`
}

// StatusOverview summarizes edge module/applier readiness and stored resource counts.
type StatusOverview struct {
	ModuleAvailable  bool `json:"module_available"`
	ApplierAvailable bool `json:"applier_available"`
	AdapterCount     int  `json:"adapter_count"`
	RouteCount       int  `json:"route_count"`
	DNSRecordCount   int  `json:"dns_record_count"`
	CertificateCount int  `json:"certificate_count"`
}

// AdapterTargetInput carries write-only adapter creation/update parameters.
type AdapterTargetInput struct {
	ID               string `json:"id"`
	TenantID         string `json:"tenant_id,omitempty"`
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	NodeID           string `json:"node_id,omitempty"`
	AuthScheme       string `json:"auth_scheme,omitempty"`
	BaseURL          string `json:"base_url,omitempty"`
	AuthToken        string `json:"auth_token,omitempty"`
	AuthUser         string `json:"auth_user,omitempty"`
	AuthPassword     string `json:"auth_password,omitempty"`
	ClearCredentials bool   `json:"clear_credentials,omitempty"`
	Enabled          bool   `json:"enabled"`
	Actor            string `json:"actor,omitempty"`
}

// AdapterTargetPatchInput carries atomic partial-update parameters for an adapter target.
type AdapterTargetPatchInput struct {
	ID               string  `json:"id"`
	Name             *string `json:"name,omitempty"`
	NodeID           *string `json:"node_id,omitempty"`
	AuthScheme       *string `json:"auth_scheme,omitempty"`
	BaseURL          *string `json:"base_url,omitempty"`
	AuthToken        *string `json:"auth_token,omitempty"`
	AuthUser         *string `json:"auth_user,omitempty"`
	AuthPassword     *string `json:"auth_password,omitempty"`
	ClearCredentials bool    `json:"clear_credentials,omitempty"`
	Enabled          *bool   `json:"enabled,omitempty"`
	Actor            string  `json:"actor,omitempty"`
}

// AdapterTargetView is the secret-free, URL-free projection returned by read/probe APIs.
type AdapterTargetView struct {
	ID                    string          `json:"id"`
	TenantID              string          `json:"tenant_id"`
	Name                  string          `json:"name"`
	Kind                  string          `json:"kind"`
	NodeID                string          `json:"node_id"`
	AuthScheme            string          `json:"auth_scheme"`
	Enabled               bool            `json:"enabled"`
	EndpointConfigured    bool            `json:"endpoint_configured"`
	CredentialsConfigured bool            `json:"credentials_configured"`
	LastReachable         bool            `json:"last_reachable"`
	LastErrorClass        string          `json:"last_error_class"`
	LastSummary           *AdapterSummary `json:"last_summary,omitempty"`
	LastCheckedAt         string          `json:"last_checked_at"`
	CreatedAt             string          `json:"created_at"`
	UpdatedAt             string          `json:"updated_at"`
}

// RouteUpsertInput describes a declarative reverse-proxy route mutation.
type RouteUpsertInput struct {
	RouteID         string `json:"route_id"`
	TenantID        string `json:"tenant_id,omitempty"`
	ProjectID       string `json:"project_id"`
	NodeID          string `json:"node_id,omitempty"`
	Domain          string `json:"domain"`
	PathPrefix      string `json:"path_prefix,omitempty"`
	UpstreamService string `json:"upstream_service"`
	UpstreamPort    int    `json:"upstream_port"`
	TLSMode         string `json:"tls_mode,omitempty"`
	StripPrefix     bool   `json:"strip_prefix,omitempty"`
	ApprovalID      string `json:"approval_id,omitempty"`
	Actor           string `json:"actor,omitempty"`
}

// DNSRecordUpsertInput describes a declarative DNS record mutation.
type DNSRecordUpsertInput struct {
	RecordID   string `json:"record_id"`
	TenantID   string `json:"tenant_id,omitempty"`
	ProjectID  string `json:"project_id"`
	Zone       string `json:"zone"`
	Name       string `json:"name"`
	RecordType string `json:"record_type"`
	Value      string `json:"value"`
	TTLSeconds int    `json:"ttl_seconds,omitempty"`
	Proxied    bool   `json:"proxied,omitempty"`
	ApprovalID string `json:"approval_id,omitempty"`
	Actor      string `json:"actor,omitempty"`
}

// CertificateUpsertInput describes a tracked TLS certificate metadata record.
type CertificateUpsertInput struct {
	ID        string `json:"id"`
	TenantID  string `json:"tenant_id,omitempty"`
	ProjectID string `json:"project_id,omitempty"`
	Domain    string `json:"domain"`
	MonitorID string `json:"monitor_id,omitempty"`
	NotAfter  string `json:"not_after"`
	AutoRenew bool   `json:"auto_renew"`
	Source    string `json:"source,omitempty"`
	Actor     string `json:"actor,omitempty"`
}

// LegacyImportResult summarizes a symlink-jailed read-only Domains.json import.
type LegacyImportResult struct {
	Imported   int    `json:"imported"`
	Skipped    int    `json:"skipped"`
	SourceFile string `json:"source_file"`
}

// ModuleCaller invokes module.v1 endpoints through the supervisor.
type ModuleCaller interface {
	GetModule(ctx context.Context, name string) (store.ModuleStateRecord, error)
	CallJSONWithTimeout(ctx context.Context, module, method, path string, req, resp any, timeout time.Duration) error
}

// SecretStore matches *vault.Vault directly without importing internal/vault.
type SecretStore interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Delete(ctx context.Context, scope, key string) error
	ListKeys(ctx context.Context, scope string) ([]string, error)
}

// CheckpointCoordinator captures Pre-Flight Checkpoints before mutating applied edge state (ADR-004).
type CheckpointCoordinator interface {
	CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error)
}

// EdgeApplier applies declarative routes and DNS records to external edge infrastructure.
type EdgeApplier interface {
	ApplierAvailable(ctx context.Context, nodeID string) bool
	ApplyRoute(ctx context.Context, nodeID string, route NormalizedRoute) error
	RemoveRoute(ctx context.Context, nodeID string, route NormalizedRoute) error
	ApplyDNSRecord(ctx context.Context, record NormalizedDNSRecord) error
	RemoveDNSRecord(ctx context.Context, record NormalizedDNSRecord) error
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

// Clock provides deterministic UTC timestamps.
type Clock func() time.Time
