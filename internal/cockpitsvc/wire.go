// Package cockpitsvc provides stateless evaluators (and Core orchestration in Slice 3b)
// for P8 host cockpit service/upgrade planning, standard metric chart rollups,
// optional LiteLLM/Bifrost read-only gateway verification, and N2 ERP usage exports.
package cockpitsvc

import (
	"errors"
	"time"
)

const (
	// UsageExportSchemaVersion identifies the deterministic ERP usage export format.
	UsageExportSchemaVersion = "synapse.erp-usage-export.v1"

	// AutonomyTier2 is the workspace-jail tier required for non-protected service reloads.
	AutonomyTier2 = "TIER_2_WORKSPACE_JAIL"
	// AutonomyTier3 is the supervised tier required for restarts and OS package upgrades.
	AutonomyTier3 = "TIER_3_SUPERVISED"

	// ActionReload requests a declarative service reload.
	ActionReload = "reload"
	// ActionRestart requests a declarative service restart (TIER_3_SUPERVISED).
	ActionRestart = "restart"

	// UpgradeModeSecurityOnly plans security-only OS package upgrades.
	UpgradeModeSecurityOnly = "security_only"
	// UpgradeModeFullMinor plans full minor OS package upgrades.
	UpgradeModeFullMinor = "full_minor"

	// RebootNever prevents automatic reboots during upgrade planning.
	RebootNever = "never"
	// RebootMaintenanceWindow permits a scheduled maintenance-window reboot.
	RebootMaintenanceWindow = "maintenance_window"

	// GatewayKindLiteLLM identifies an optional external LiteLLM OpenAI-compatible gateway.
	GatewayKindLiteLLM = "litellm"
	// GatewayKindBifrost identifies an optional external Bifrost OpenAI-compatible gateway.
	GatewayKindBifrost = "bifrost"

	// FormatJSON renders deterministic JSON output.
	FormatJSON = "json"
	// FormatCSV renders deterministic RFC 4180 CSV output.
	FormatCSV = "csv"

	// Fixed chart metric identifiers.
	MetricCPUPercent             = "cpu_percent"
	MetricMemPercent             = "mem_percent"
	MetricDiskPercent            = "disk_percent"
	MetricContainersHealthyRatio = "containers_healthy_ratio"
	MetricProbeLatencyMS         = "probe_latency_ms"
	MetricAICostUSD              = "ai_cost_usd"

	// Fixed UTC chart windows.
	Window1h  = "1h"
	Window6h  = "6h"
	Window24h = "24h"
	Window7d  = "7d"
	Window30d = "30d"

	// Bounds and caps shared across evaluators.
	MaxUpgradePackages    = 64
	MaxModelIDs           = 16
	MinGatewayTimeoutMS   = 1000
	MaxGatewayTimeoutMS   = 15000
	DefaultGatewayTimeout = 5000
	MaxGatewayRespBytes   = 1 << 20 // 1 MiB
	MaxExportWindow       = 366 * 24 * time.Hour
	MaxSafeUSD            = 9e12 // Strictly below math.MaxInt64 / 1e6 (float64 micro-USD precision exact up to ~9e9).
	MaxLatencyMS          = 1e9  // Reject absurd finite latencies to avoid float64 sum overflow to +Inf.

	// Fixed gateway error_class enum values (zero URL/IP/body/secret echoes).
	ErrClassNone             = ""
	ErrClassInvalidRequest   = "invalid_request"
	ErrClassInvalidTarget    = "invalid_target"
	ErrClassBlockedAddress   = "blocked_address"
	ErrClassRedirectBlocked  = "redirect_blocked"
	ErrClassAuthError        = "auth_error"
	ErrClassRateLimited      = "rate_limited"
	ErrClassTimeout          = "timeout"
	ErrClassTLSError         = "tls_error"
	ErrClassUpstreamError    = "upstream_error"
	ErrClassBadResponse      = "bad_response"
	ErrClassResponseTooLarge = "response_too_large"
)

var (
	// ErrInvalidInput indicates malformed caller input or unsupported enum values.
	ErrInvalidInput = errors.New("cockpit: invalid input")
	// ErrAntiLockout indicates a non-bypassable ADR-002 life-support unit guard rejection.
	ErrAntiLockout = errors.New("cockpit: life-support unit protected by anti-lockout guard")
	// ErrCleanRoomViolation indicates a secret, IP, URL, path, or control-char leak in clean-room fields.
	ErrCleanRoomViolation = errors.New("cockpit: clean-room policy violation")
	// ErrOverflow indicates integer overflow during token or micro-USD accumulation.
	ErrOverflow = errors.New("cockpit: numeric accumulation overflow")
)

// ChartSample is a single timestamped numeric observation fed into BuildChartSeries.
type ChartSample struct {
	Timestamp time.Time
	Value     float64
	Healthy   int64
	Total     int64
}

// ChartBucket represents a single fixed UTC bucket in a standard chart series.
type ChartBucket struct {
	BucketStart string   `json:"bucket_start"`
	BucketEnd   string   `json:"bucket_end"`
	Value       *float64 `json:"value"`
	SampleCount int      `json:"sample_count"`
}

// ChartSummary summarizes all non-empty buckets in a standard chart series.
type ChartSummary struct {
	Min    *float64 `json:"min"`
	Max    *float64 `json:"max"`
	Avg    *float64 `json:"avg"`
	Latest *float64 `json:"latest"`
	Sum    float64  `json:"sum"`
	Count  int      `json:"count"`
}

// ChartSeries is the deterministic output of BuildChartSeries.
type ChartSeries struct {
	Metric      string        `json:"metric"`
	Unit        string        `json:"unit"`
	Window      string        `json:"window"`
	Aggregation string        `json:"aggregation"`
	NodeID      string        `json:"node_id,omitempty"`
	Buckets     []ChartBucket `json:"buckets"`
	Summary     ChartSummary  `json:"summary"`
	GeneratedAt string        `json:"generated_at"`
}

// ServiceActionPlanRequest describes a declarative host service reload/restart plan request.
type ServiceActionPlanRequest struct {
	ProjectID string `json:"project_id"`
	NodeID    string `json:"node_id"`
	UnitName  string `json:"unit_name"`
	Action    string `json:"action"`
}

// ServiceActionPlan is the deterministic plan returned by PlanServiceAction.
type ServiceActionPlan struct {
	ProjectID          string `json:"project_id"`
	NodeID             string `json:"node_id"`
	UnitName           string `json:"unit_name"`
	Action             string `json:"action"`
	LifeSupport        bool   `json:"life_support"`
	AutonomyTier       string `json:"autonomy_tier"`
	RequiresApproval   bool   `json:"requires_approval"`
	RequiresCheckpoint bool   `json:"requires_checkpoint"`
	PlanSHA256         string `json:"plan_sha256"`
}

// UpgradePlanRequest describes a declarative OS package upgrade plan request.
type UpgradePlanRequest struct {
	ProjectID    string   `json:"project_id"`
	NodeID       string   `json:"node_id"`
	Mode         string   `json:"mode"`
	RebootPolicy string   `json:"reboot_policy"`
	Packages     []string `json:"packages,omitempty"`
}

// UpgradePlan is the deterministic plan returned by PlanPackageUpgrade.
type UpgradePlan struct {
	ProjectID          string   `json:"project_id"`
	NodeID             string   `json:"node_id"`
	Mode               string   `json:"mode"`
	RebootPolicy       string   `json:"reboot_policy"`
	Packages           []string `json:"packages"`
	PackageCount       int      `json:"package_count"`
	AutonomyTier       string   `json:"autonomy_tier"`
	RequiresApproval   bool     `json:"requires_approval"`
	RequiresCheckpoint bool     `json:"requires_checkpoint"`
	PlanSHA256         string   `json:"plan_sha256"`
}

// GatewayProbeRequest configures a read-only LiteLLM/Bifrost gateway health probe.
type GatewayProbeRequest struct {
	Kind              string
	BaseURL           string
	APIKey            []byte // Wiped by the verifier via defer clear.
	TimeoutMS         int
	AllowLoopbackHTTP bool
}

// GatewayProbeResult contains strictly sanitized gateway verification outcomes.
type GatewayProbeResult struct {
	OK           bool     `json:"ok"`
	Reachable    bool     `json:"reachable"`
	Kind         string   `json:"kind"`
	HealthStatus int      `json:"health_status"`
	ModelsStatus int      `json:"models_status"`
	LatencyMS    int64    `json:"latency_ms"`
	ModelCount   int      `json:"model_count"`
	ModelIDs     []string `json:"model_ids"`
	ErrorClass   string   `json:"error_class"`
}

// UsageAIInput represents one raw AI provider usage row supplied to the ERP usage exporter.
type UsageAIInput struct {
	Scope            string
	ProviderID       string
	ProviderKind     string
	Model            string
	TotalTokens      int64
	EstimatedCostUSD float64
	ErrorClass       string
}

// UsageExportInput bundles all clean-room inputs for deterministic N2 ERP export generation.
type UsageExportInput struct {
	TenantID          string
	PeriodStart       time.Time
	PeriodEnd         time.Time
	Format            string
	AIRows            []UsageAIInput
	HostMetricSamples int64
	ProbeSamples      int64
	ArchiveRollups    int64
	GeneratedAt       time.Time
}

// UsageExportRow is one lexicographically grouped AI usage row in the ERP export.
type UsageExportRow struct {
	TenantID              string `json:"tenant_id"`
	PeriodStart           string `json:"period_start"`
	PeriodEnd             string `json:"period_end"`
	Scope                 string `json:"scope"`
	ProviderID            string `json:"provider_id"`
	ProviderKind          string `json:"provider_kind"`
	Model                 string `json:"model"`
	RequestCount          int64  `json:"request_count"`
	ErrorRows             int64  `json:"error_rows"`
	TotalAIUnits          int64  `json:"total_ai_units"`
	EstimatedCostMicroUSD int64  `json:"estimated_cost_micro_usd"`
	EstimatedCostUSD      string `json:"estimated_cost_usd"`
}

// UsageExportDocument is the canonical JSON document emitted for format="json".
type UsageExportDocument struct {
	SchemaVersion     string           `json:"schema_version"`
	TenantID          string           `json:"tenant_id"`
	PeriodStart       string           `json:"period_start"`
	PeriodEnd         string           `json:"period_end"`
	GeneratedAt       string           `json:"generated_at"`
	TotalAIUnits      int64            `json:"total_ai_units"`
	TotalCostMicroUSD int64            `json:"total_cost_micro_usd"`
	TotalCostUSD      string           `json:"total_cost_usd"`
	HostMetricSamples int64            `json:"host_metric_samples"`
	ProbeSamples      int64            `json:"probe_samples"`
	ArchiveRollups    int64            `json:"archive_rollups"`
	RowCount          int              `json:"row_count"`
	Rows              []UsageExportRow `json:"rows"`
}

// UsageExportResult holds the rendered payload bytes and SHA-256 content hash.
type UsageExportResult struct {
	TenantID          string
	PeriodStart       string
	PeriodEnd         string
	Format            string
	TotalAIUnits      int64
	TotalCostMicroUSD int64
	TotalCostUSD      string
	HostMetricSamples int64
	ProbeSamples      int64
	ArchiveRollups    int64
	RowCount          int
	ContentHash       string
	Payload           []byte
}
