package securitysvc

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// Module, Vault, event topic, and autonomy tier constants for securitysvc.
const (
	ModuleName                 = "security"
	VaultScopeSecurity         = "security"
	VaultPurposeCrowdSec       = "module:security:crowdsec"
	VaultPurposeProjectSecrets = "project-secrets"

	TopicCoreNodeAnomaly           = "core.node.anomaly"
	TopicHealthNodeAnomaly         = "health.node.anomaly"
	TopicSecurityIntrusionDetected = "security.intrusion.detected"
	TopicSecurityBlocklistUpdated  = "security.blocklist.updated"
	TopicSecurityScoreChanged      = "security.score.changed"

	AutonomyTier3Supervised = "TIER_3_SUPERVISED"

	DefaultPlanTimeout = 10 * time.Second
	DefaultLAPITimeout = 15 * time.Second
)

// Sentinel errors returned by securitysvc.
var (
	ErrInvalidInput          = errors.New("security: invalid input")
	ErrNotFound              = store.ErrNotFound
	ErrConflict              = store.ErrConflict
	ErrCapacityExceeded      = store.ErrCapacityExceeded
	ErrApprovalRequired      = errors.New("security: approval required for TIER_3_SUPERVISED operation")
	ErrValidationFailed      = errors.New("security: validation failed")
	ErrModuleUnavailable     = errors.New("security: module unavailable")
	ErrApplierUnavailable    = errors.New("security: applier unavailable")
	ErrCheckpointUnavailable = errors.New("security: checkpoint unavailable")
	ErrVaultUnavailable      = errors.New("security: vault unavailable")
	ErrApplierFailed         = errors.New("security: applier failed")
)

// LAPIStatusRequest matches modules/security.LAPIStatusRequest.
type LAPIStatusRequest struct {
	BaseURL    string `json:"base_url"`
	AuthScheme string `json:"auth_scheme,omitempty"`
	AuthToken  string `json:"auth_token,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	TimeoutMS  int    `json:"timeout_ms,omitempty"`
}

// LAPISummary matches modules/security.LAPISummary.
type LAPISummary struct {
	ActiveDecisions   int `json:"active_decisions"`
	BanDecisions      int `json:"ban_decisions"`
	CaptchaDecisions  int `json:"captcha_decisions"`
	AlertCount        int `json:"alert_count"`
	RemediationAlerts int `json:"remediation_alerts"`
}

// LAPIStatusResponse matches modules/security.LAPIStatusResponse.
type LAPIStatusResponse struct {
	OK         bool         `json:"ok"`
	Endpoint   string       `json:"endpoint"`
	Reachable  bool         `json:"reachable"`
	HTTPStatus int          `json:"http_status"`
	LatencyMS  int64        `json:"latency_ms"`
	ErrorClass string       `json:"error_class"`
	Summary    *LAPISummary `json:"summary,omitempty"`
}

// FIMFileEntry matches modules/security.FIMFileEntry.
type FIMFileEntry struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Mode   string `json:"mode,omitempty"`
}

// EvaluateFIMRequest matches modules/security.EvaluateFIMRequest.
type EvaluateFIMRequest struct {
	BaselineID  string         `json:"baseline_id"`
	NodeID      string         `json:"node_id,omitempty"`
	EvaluatedAt string         `json:"evaluated_at,omitempty"`
	Baseline    []FIMFileEntry `json:"baseline"`
	Observed    []FIMFileEntry `json:"observed"`
}

// FIMEntryResult matches modules/security.FIMEntryResult.
type FIMEntryResult struct {
	Path           string `json:"path"`
	Status         string `json:"status"`
	Reason         string `json:"reason,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	ObservedSHA256 string `json:"observed_sha256,omitempty"`
	ExpectedMode   string `json:"expected_mode,omitempty"`
	ObservedMode   string `json:"observed_mode,omitempty"`
}

// FIMSummary matches modules/security.FIMSummary.
type FIMSummary struct {
	TotalPaths    int  `json:"total_paths"`
	Unchanged     int  `json:"unchanged"`
	Modified      int  `json:"modified"`
	Added         int  `json:"added"`
	Removed       int  `json:"removed"`
	DriftDetected bool `json:"drift_detected"`
}

// EvaluateFIMResponse matches modules/security.EvaluateFIMResponse.
type EvaluateFIMResponse struct {
	OK             bool             `json:"ok"`
	BaselineID     string           `json:"baseline_id"`
	NodeID         string           `json:"node_id"`
	EvaluatedAt    string           `json:"evaluated_at"`
	BaselineSHA256 string           `json:"baseline_sha256"`
	ObservedSHA256 string           `json:"observed_sha256"`
	Results        []FIMEntryResult `json:"results"`
	Summary        FIMSummary       `json:"summary"`
}

// IntrusionEventInput matches modules/security.IntrusionEventInput.
type IntrusionEventInput struct {
	Kind          string `json:"kind,omitempty"`
	Code          string `json:"code,omitempty"`
	Severity      string `json:"severity,omitempty"`
	Username      string `json:"username,omitempty"`
	Message       string `json:"message,omitempty"`
	OccurredAt    string `json:"occurred_at,omitempty"`
	TimestampUnix int64  `json:"timestamp_unix,omitempty"`
}

// EvaluateIntrusionRequest matches modules/security.EvaluateIntrusionRequest.
type EvaluateIntrusionRequest struct {
	NodeID            string                `json:"node_id,omitempty"`
	NowUTC            string                `json:"now_utc"`
	WindowSeconds     int                   `json:"window_seconds,omitempty"`
	BurstThreshold    int                   `json:"burst_threshold,omitempty"`
	CriticalThreshold int                   `json:"critical_threshold,omitempty"`
	Events            []IntrusionEventInput `json:"events"`
	KnownSecrets      []string              `json:"known_secrets,omitempty"`
}

// IntrusionFinding matches modules/security.IntrusionFinding.
type IntrusionFinding struct {
	Kind       string `json:"kind"`
	Code       string `json:"code,omitempty"`
	Severity   string `json:"severity,omitempty"`
	Username   string `json:"username,omitempty"`
	Message    string `json:"message,omitempty"`
	OccurredAt string `json:"occurred_at"`
}

// EvaluateIntrusionResponse matches modules/security.EvaluateIntrusionResponse.
type EvaluateIntrusionResponse struct {
	OK                bool               `json:"ok"`
	NodeID            string             `json:"node_id"`
	NowUTC            string             `json:"now_utc"`
	WindowSeconds     int                `json:"window_seconds"`
	BurstThreshold    int                `json:"burst_threshold"`
	CriticalThreshold int                `json:"critical_threshold"`
	Severity          string             `json:"severity"`
	IntrusionDetected bool               `json:"intrusion_detected"`
	TotalEvents       int                `json:"total_events"`
	InWindowEvents    int                `json:"in_window_events"`
	SSHFailures       int                `json:"ssh_failures"`
	RootSSHFailures   int                `json:"root_ssh_failures"`
	AnomalyEvents     int                `json:"anomaly_events"`
	Findings          []IntrusionFinding `json:"findings"`
}

// NormalizedBlocklistEntry matches modules/security.NormalizedBlocklistEntry.
type NormalizedBlocklistEntry struct {
	EntryID   string `json:"entry_id"`
	ProjectID string `json:"project_id"`
	NodeID    string `json:"node_id"`
	CIDROrIP  string `json:"cidr_or_ip"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
	Reason    string `json:"reason,omitempty"`
}

// BlocklistPlanRequest matches modules/security.BlocklistPlanRequest.
type BlocklistPlanRequest struct {
	Action         string                    `json:"action,omitempty"`
	EntryID        string                    `json:"entry_id"`
	ProjectID      string                    `json:"project_id"`
	NodeID         string                    `json:"node_id"`
	CIDROrIP       string                    `json:"cidr_or_ip"`
	Protocol       string                    `json:"protocol,omitempty"`
	Port           int                       `json:"port,omitempty"`
	SSHPort        int                       `json:"ssh_port,omitempty"`
	Reason         string                    `json:"reason,omitempty"`
	ProtectedCIDRs []string                  `json:"protected_cidrs,omitempty"`
	PreviousEntry  *NormalizedBlocklistEntry `json:"previous_entry,omitempty"`
}

// BlocklistPlanResponse matches modules/security.BlocklistPlanResponse.
type BlocklistPlanResponse struct {
	OK                   bool                      `json:"ok"`
	Valid                bool                      `json:"valid"`
	Action               string                    `json:"action"`
	Noop                 bool                      `json:"noop"`
	Reason               string                    `json:"reason,omitempty"`
	RequiredAutonomyTier string                    `json:"required_autonomy_tier,omitempty"`
	RequiresCheckpoint   bool                      `json:"requires_checkpoint"`
	Violations           []string                  `json:"violations"`
	NormalizedEntry      *NormalizedBlocklistEntry `json:"normalized_entry,omitempty"`
	PlanSHA256           string                    `json:"plan_sha256"`
}

// ScorePenalties matches modules/security.ScorePenalties.
type ScorePenalties struct {
	FIM         int `json:"fim"`
	Intrusion   int `json:"intrusion"`
	LAPI        int `json:"lapi"`
	AntiLockout int `json:"anti_lockout"`
	Blocklist   int `json:"blocklist"`
}

// EvaluateScoreRequest matches modules/security.EvaluateScoreRequest.
type EvaluateScoreRequest struct {
	NodeID               string `json:"node_id,omitempty"`
	EvaluatedAt          string `json:"evaluated_at,omitempty"`
	FIMModified          int    `json:"fim_modified,omitempty"`
	FIMRemoved           int    `json:"fim_removed,omitempty"`
	FIMAdded             int    `json:"fim_added,omitempty"`
	OpenCritical         int    `json:"open_critical,omitempty"`
	OpenHigh             int    `json:"open_high,omitempty"`
	OpenMedium           int    `json:"open_medium,omitempty"`
	LAPIConfigured       bool   `json:"lapi_configured,omitempty"`
	LAPIReachable        bool   `json:"lapi_reachable,omitempty"`
	AntiLockoutActive    *bool  `json:"anti_lockout_active,omitempty"`
	FailedBlocklistCount int    `json:"failed_blocklist_count,omitempty"`
}

// EvaluateScoreResponse matches modules/security.EvaluateScoreResponse.
type EvaluateScoreResponse struct {
	OK           bool           `json:"ok"`
	NodeID       string         `json:"node_id"`
	EvaluatedAt  string         `json:"evaluated_at"`
	Score        int            `json:"score"`
	Grade        string         `json:"grade"`
	TotalPenalty int            `json:"total_penalty"`
	Penalties    ScorePenalties `json:"penalties"`
}

// StatusOverview summarizes security module/applier readiness and stored resource counts.
type StatusOverview struct {
	ModuleAvailable  bool `json:"module_available"`
	ApplierAvailable bool `json:"applier_available"`
	LAPITargetCount  int  `json:"lapi_target_count"`
	FIMBaselineCount int  `json:"fim_baseline_count"`
	OpenFindingCount int  `json:"open_finding_count"`
	BlocklistCount   int  `json:"blocklist_count"`
	ScoreCount       int  `json:"score_count"`
}

// LAPITargetInput carries write-only CrowdSec LAPI target creation/update parameters.
type LAPITargetInput struct {
	ID               string `json:"id"`
	TenantID         string `json:"tenant_id,omitempty"`
	Name             string `json:"name"`
	NodeID           string `json:"node_id,omitempty"`
	EndpointMode     string `json:"endpoint_mode,omitempty"`
	AuthScheme       string `json:"auth_scheme,omitempty"`
	BaseURL          string `json:"base_url,omitempty"`
	AuthToken        string `json:"auth_token,omitempty"`
	ClearCredentials bool   `json:"clear_credentials,omitempty"`
	Enabled          bool   `json:"enabled"`
	Actor            string `json:"actor,omitempty"`
}

// LAPITargetPatchInput carries atomic partial-update parameters for a CrowdSec LAPI target.
type LAPITargetPatchInput struct {
	ID               string  `json:"id"`
	Name             *string `json:"name,omitempty"`
	NodeID           *string `json:"node_id,omitempty"`
	EndpointMode     *string `json:"endpoint_mode,omitempty"`
	AuthScheme       *string `json:"auth_scheme,omitempty"`
	BaseURL          *string `json:"base_url,omitempty"`
	AuthToken        *string `json:"auth_token,omitempty"`
	ClearCredentials bool    `json:"clear_credentials,omitempty"`
	Enabled          *bool   `json:"enabled,omitempty"`
	Actor            string  `json:"actor,omitempty"`
}

// LAPITargetView is the secret-free, URL-free projection returned by read/probe APIs.
type LAPITargetView struct {
	ID                    string       `json:"id"`
	TenantID              string       `json:"tenant_id"`
	Name                  string       `json:"name"`
	NodeID                string       `json:"node_id"`
	EndpointMode          string       `json:"endpoint_mode"`
	AuthScheme            string       `json:"auth_scheme"`
	Enabled               bool         `json:"enabled"`
	EndpointConfigured    bool         `json:"endpoint_configured"`
	CredentialsConfigured bool         `json:"credentials_configured"`
	LastReachable         bool         `json:"last_reachable"`
	LastErrorClass        string       `json:"last_error_class"`
	LastSummary           *LAPISummary `json:"last_summary,omitempty"`
	LastCheckedAt         string       `json:"last_checked_at"`
	CreatedAt             string       `json:"created_at"`
	UpdatedAt             string       `json:"updated_at"`
}

// FIMBaselineInput carries parameters for registering or updating a FIM baseline.
type FIMBaselineInput struct {
	ID        string         `json:"id"`
	TenantID  string         `json:"tenant_id,omitempty"`
	ProjectID string         `json:"project_id"`
	NodeID    string         `json:"node_id,omitempty"`
	Name      string         `json:"name"`
	Files     []FIMFileEntry `json:"files"`
	Actor     string         `json:"actor,omitempty"`
}

// BlocklistUpsertInput describes a declarative threat blocklist mutation.
type BlocklistUpsertInput struct {
	EntryID        string   `json:"entry_id"`
	TenantID       string   `json:"tenant_id,omitempty"`
	ProjectID      string   `json:"project_id"`
	NodeID         string   `json:"node_id,omitempty"`
	CIDROrIP       string   `json:"cidr_or_ip"`
	Protocol       string   `json:"protocol,omitempty"`
	Port           int      `json:"port,omitempty"`
	SSHPort        int      `json:"ssh_port,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	ProtectedCIDRs []string `json:"protected_cidrs,omitempty"`
	ApprovalID     string   `json:"approval_id,omitempty"`
	Actor          string   `json:"actor,omitempty"`
}

// IntrusionEvalInput describes an intrusion burst evaluation request.
type IntrusionEvalInput struct {
	TenantID          string                `json:"tenant_id,omitempty"`
	ProjectID         string                `json:"project_id,omitempty"`
	NodeID            string                `json:"node_id,omitempty"`
	WindowSeconds     int                   `json:"window_seconds,omitempty"`
	BurstThreshold    int                   `json:"burst_threshold,omitempty"`
	CriticalThreshold int                   `json:"critical_threshold,omitempty"`
	Events            []IntrusionEventInput `json:"events"`
	Actor             string                `json:"actor,omitempty"`
}

// ScoreEvalInput describes a security posture score evaluation request.
type ScoreEvalInput struct {
	TenantID          string `json:"tenant_id,omitempty"`
	ProjectID         string `json:"project_id"`
	NodeID            string `json:"node_id,omitempty"`
	AntiLockoutActive *bool  `json:"anti_lockout_active,omitempty"`
	Actor             string `json:"actor,omitempty"`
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

// CheckpointCoordinator captures Pre-Flight Checkpoints before mutating applied blocklist state (ADR-004).
type CheckpointCoordinator interface {
	CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error)
}

// SecurityApplier applies or removes anti-lockout-guarded blocklist rules on a node.
type SecurityApplier interface {
	ApplierAvailable(ctx context.Context, nodeID string) bool
	ApplyBlocklistEntry(ctx context.Context, nodeID string, entry NormalizedBlocklistEntry) error
	RemoveBlocklistEntry(ctx context.Context, nodeID string, entry NormalizedBlocklistEntry) error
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
