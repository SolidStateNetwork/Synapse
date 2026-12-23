// Package deploysvc implements the fail-isolated, taboo-safe Core orchestration
// service for canary application deployments, signed topology bundle drift
// verification, and automatic/manual rollbacks (ADR-035, P7 Slice 2b).
//
// Production code imports only the Go standard library and
// internal/{audit,events,probeguard,store} (zero modules/*, internal/vault,
// internal/auth, or os/exec imports per N4).
package deploysvc

const (
	// ModuleName is the canonical module.v1 identifier for the deploy engine.
	ModuleName = "deploy"
	// EndpointPlanRollout validates and computes a deterministic rollout stage plan.
	EndpointPlanRollout = "/v1/plan-rollout"
	// EndpointProbeCanary runs SSRF-guarded HTTP(S) canary probes.
	EndpointProbeCanary = "/v1/probe-canary"
	// EndpointVerifyTopologyDrift verifies HMAC-SHA256 topology signatures and computes drift.
	EndpointVerifyTopologyDrift = "/v1/verify-topology-drift"
	// EndpointEvaluateRollback deterministically maps probe/stage outcomes to promote/rollback/fail.
	EndpointEvaluateRollback = "/v1/evaluate-rollback"

	// AutonomyTier2WorkspaceJail applies to single-node dev/staging canary or rolling rollouts.
	AutonomyTier2WorkspaceJail = "TIER_2_WORKSPACE_JAIL"
	// AutonomyTier3Supervised applies to prod, multi-node, or all_at_once rollouts.
	AutonomyTier3Supervised = "TIER_3_SUPERVISED"

	// PurposeProjectSecrets matches internal/vault's domain-separated purpose for project secrets.
	PurposeProjectSecrets = "project-secrets"
	// PurposeTopologyKeyPrefix isolates per-project 32-byte HMAC topology signing keys.
	PurposeTopologyKeyPrefix = "module:deploy:topology:"
	// DefaultTopologySchema is the canonical schema version for signed topology bundles.
	DefaultTopologySchema = "synapse-topology/v1"
	// TopologyKeyBytes is the required byte length for HMAC-SHA256 topology signing keys.
	TopologyKeyBytes = 32

	// TopicDeployStarted is emitted when a canary rollout begins applying to targets.
	TopicDeployStarted = "deploy.started"
	// TopicDeployCanaryPassed is emitted when canary probes pass before fleet promotion.
	TopicDeployCanaryPassed = "deploy.canary.passed"
	// TopicDeployFailed is emitted when a rollout fails without a successful rollback.
	TopicDeployFailed = "deploy.failed"
	// TopicDeployRolledBack is emitted when an automatic or manual rollback succeeds.
	TopicDeployRolledBack = "deploy.rolled_back"

	// RedactedPlaceholder replaces secret values in scrubbed summaries and reasons.
	RedactedPlaceholder = "[REDACTED_SECRET]"
	// MinRedactionSecretLen prevents scrubbing overly short coincidental substrings.
	MinRedactionSecretLen = 6
	// MaxPipelineNodes caps target nodes allowed in a single rollout pipeline.
	MaxPipelineNodes = 32
	// MaxTopologyServices caps services, cartridges, or routes in a topology bundle.
	MaxTopologyServices = 128
)

// CanaryProbeSpec mirrors the HTTP(S) canary probe contract on modules/deploy.
type CanaryProbeSpec struct {
	URL                  string `json:"url"`
	Method               string `json:"method,omitempty"`
	ExpectedStatus       int    `json:"expected_status,omitempty"`
	ExpectedBodyContains string `json:"expected_body_contains,omitempty"`
	TimeoutMS            int    `json:"timeout_ms,omitempty"`
	MaxLatencyMS         int64  `json:"max_latency_ms,omitempty"`
	SampleCount          int    `json:"sample_count,omitempty"`
}

// RolloutStage describes a single ordered stage in a rollout plan.
type RolloutStage struct {
	Name        string   `json:"name"`
	TargetNodes []string `json:"target_nodes"`
}

// ReleaseBaseline describes a pinned previous release used for rollback safety.
type ReleaseBaseline struct {
	ReleaseID      string `json:"release_id"`
	ArtifactRef    string `json:"artifact_ref"`
	ArtifactSHA256 string `json:"artifact_sha256"`
}

// ValidationIssue describes a single validation error or warning from modules/deploy.
type ValidationIssue struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
}

// TopologyService describes a registered service entry inside a signed topology bundle.
type TopologyService struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name,omitempty"`
	Port      int    `json:"port,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
}

// TopologyRoute describes an edge routing entry inside a signed topology bundle.
type TopologyRoute struct {
	RouteID   string `json:"route_id"`
	ServiceID string `json:"service_id"`
	Path      string `json:"path"`
}

// TopologyBundle represents a signed declarative topology bundle.
type TopologyBundle struct {
	SchemaVersion     string            `json:"schema_version"`
	ProjectID         string            `json:"project_id"`
	Services          []TopologyService `json:"services"`
	ActiveCartridges  []string          `json:"active_cartridges"`
	Routes            []TopologyRoute   `json:"routes"`
	SignerFingerprint string            `json:"signer_fingerprint,omitempty"`
	BundleSignature   string            `json:"bundle_signature,omitempty"`
}

// PlanRolloutRequest mirrors POST /v1/plan-rollout on modules/deploy.
type PlanRolloutRequest struct {
	PipelineID      string            `json:"pipeline_id"`
	ReleaseID       string            `json:"release_id"`
	Environment     string            `json:"environment"`
	Strategy        string            `json:"strategy"`
	ArtifactRef     string            `json:"artifact_ref"`
	ArtifactSHA256  string            `json:"artifact_sha256"`
	TargetNodes     []string          `json:"target_nodes"`
	CanaryNodes     []string          `json:"canary_nodes,omitempty"`
	CanaryCount     int               `json:"canary_count,omitempty"`
	CanaryProbe     CanaryProbeSpec   `json:"canary_probe"`
	PreviousRelease *ReleaseBaseline  `json:"previous_release,omitempty"`
	AllowSameDigest bool              `json:"allow_same_digest,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
	Labels          map[string]string `json:"labels,omitempty"`
}

// PlanRolloutResponse mirrors the response of POST /v1/plan-rollout.
type PlanRolloutResponse struct {
	OK                   bool              `json:"ok"`
	Valid                bool              `json:"valid"`
	PipelineID           string            `json:"pipeline_id"`
	ReleaseID            string            `json:"release_id"`
	Environment          string            `json:"environment"`
	Strategy             string            `json:"strategy"`
	CanaryNodes          []string          `json:"canary_nodes"`
	RemainingNodes       []string          `json:"remaining_nodes"`
	Stages               []RolloutStage    `json:"stages"`
	RequiresCheckpoint   bool              `json:"requires_checkpoint"`
	RequiredAutonomyTier string            `json:"required_autonomy_tier"`
	PlanSHA256           string            `json:"plan_sha256,omitempty"`
	Issues               []ValidationIssue `json:"issues"`
}

// ProbeCanaryRequest mirrors POST /v1/probe-canary on modules/deploy.
type ProbeCanaryRequest struct {
	URL                  string `json:"url"`
	Method               string `json:"method,omitempty"`
	ExpectedStatus       int    `json:"expected_status,omitempty"`
	ExpectedBodyContains string `json:"expected_body_contains,omitempty"`
	TimeoutMS            int    `json:"timeout_ms,omitempty"`
	MaxLatencyMS         int64  `json:"max_latency_ms,omitempty"`
	SampleCount          int    `json:"sample_count,omitempty"`
}

// ProbeCanaryResponse mirrors the sanitized response of POST /v1/probe-canary.
type ProbeCanaryResponse struct {
	OK                   bool   `json:"ok"`
	Passed               bool   `json:"passed"`
	SamplesAttempted     int    `json:"samples_attempted"`
	SamplesPassed        int    `json:"samples_passed"`
	LastStatusCode       int    `json:"last_status_code"`
	MaxObservedLatencyMS int64  `json:"max_observed_latency_ms"`
	ErrorClass           string `json:"error_class"`
	RecommendRollback    bool   `json:"recommend_rollback"`
}

// VerifyTopologyDriftRequest mirrors POST /v1/verify-topology-drift on modules/deploy.
type VerifyTopologyDriftRequest struct {
	SigningKeyB64     string            `json:"signing_key_b64"`
	DesiredBundle     TopologyBundle    `json:"desired_bundle"`
	CurrentServices   []TopologyService `json:"current_services"`
	CurrentCartridges []string          `json:"current_cartridges,omitempty"`
	CurrentRoutes     []TopologyRoute   `json:"current_routes,omitempty"`
}

// VerifyTopologyDriftResponse mirrors the fail-closed response of POST /v1/verify-topology-drift.
type VerifyTopologyDriftResponse struct {
	OK                 bool     `json:"ok"`
	SignatureValid     bool     `json:"signature_valid"`
	SignerFingerprint  string   `json:"signer_fingerprint,omitempty"`
	ErrorClass         string   `json:"error_class,omitempty"`
	DriftDetected      bool     `json:"drift_detected"`
	ServicesToAdd      []string `json:"services_to_add"`
	ServicesToUpdate   []string `json:"services_to_update"`
	ServicesToRemove   []string `json:"services_to_remove"`
	ServicesUnchanged  []string `json:"services_unchanged"`
	CartridgesToAdd    []string `json:"cartridges_to_add"`
	CartridgesToRemove []string `json:"cartridges_to_remove"`
	RoutesToAdd        []string `json:"routes_to_add"`
	RoutesToUpdate     []string `json:"routes_to_update"`
	RoutesToRemove     []string `json:"routes_to_remove"`
	TotalChanges       int      `json:"total_changes"`
}

// EvaluateRollbackRequest mirrors POST /v1/evaluate-rollback on modules/deploy.
type EvaluateRollbackRequest struct {
	PipelineID      string           `json:"pipeline_id"`
	ReleaseID       string           `json:"release_id"`
	CanaryPassed    bool             `json:"canary_passed"`
	StageErrorClass string           `json:"stage_error_class,omitempty"`
	AutoRollback    *bool            `json:"auto_rollback,omitempty"`
	PreviousRelease *ReleaseBaseline `json:"previous_release,omitempty"`
}

// EvaluateRollbackResponse mirrors the response of POST /v1/evaluate-rollback.
type EvaluateRollbackResponse struct {
	OK                   bool   `json:"ok"`
	PipelineID           string `json:"pipeline_id"`
	ReleaseID            string `json:"release_id"`
	Decision             string `json:"decision"`
	EmitEvent            string `json:"emit_event"`
	Reason               string `json:"reason"`
	TargetReleaseID      string `json:"target_release_id,omitempty"`
	TargetArtifactRef    string `json:"target_artifact_ref,omitempty"`
	TargetArtifactSHA256 string `json:"target_artifact_sha256,omitempty"`
}
