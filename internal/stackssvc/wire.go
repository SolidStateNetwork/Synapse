// Package stackssvc implements the fail-isolated, taboo-safe Core orchestration
// service for gated Docker Compose stacks (ADR-034, P7 Slice 1b).
//
// Production code imports only the Go standard library and internal/{audit,events,store}
// (zero modules/*, internal/vault, internal/auth, or os/exec imports per N4).
package stackssvc

const (
	// ModuleName is the canonical module.v1 identifier for the stacks engine.
	ModuleName = "stacks"
	// EndpointValidateCompose validates a JSON or strict YAML Compose specification.
	EndpointValidateCompose = "/v1/validate-compose"
	// EndpointRenderEnv renders a 0600-ready .env payload and scrubbed preview.
	EndpointRenderEnv = "/v1/render-env"
	// EndpointPlanRevision computes a deterministic desired-vs-current revision plan.
	EndpointPlanRevision = "/v1/plan-revision"
	// EndpointEvaluateStatus classifies stack and per-service container health.
	EndpointEvaluateStatus = "/v1/evaluate-status"

	// AutonomyTier1Unleashed does not bypass Compose validation or Pre-Flight Checkpoints.
	AutonomyTier1Unleashed = "TIER_1_UNLEASHED"
	// AutonomyTier2WorkspaceJail is the default tier for low-risk Compose mutations.
	AutonomyTier2WorkspaceJail = "TIER_2_WORKSPACE_JAIL"
	// AutonomyTier3Supervised requires explicit operator ApprovalID before mutating.
	AutonomyTier3Supervised = "TIER_3_SUPERVISED"

	// PurposeStacksEnv isolates stack-specific Vault secrets (scope = "stacks:" + stackID).
	PurposeStacksEnv = "module:stacks:env"
	// PurposeProjectSecrets matches internal/vault's domain-separated purpose for project secrets.
	PurposeProjectSecrets = "project-secrets"

	// TopicStackDeployed is published when a stack deploy or rollback succeeds.
	TopicStackDeployed = "stacks.deployed"
	// TopicStackRedeployed is published when a redeploy or webhook redeploy succeeds.
	TopicStackRedeployed = "stacks.redeployed"
	// TopicStackRemoved is published when a stack removal succeeds.
	TopicStackRemoved = "stacks.removed"
	// TopicStackDegraded is published strictly on transitions into "degraded".
	TopicStackDegraded = "stacks.degraded"

	// WebhookTokenPrefix prefixes one-time CSPRNG webhook redeploy tokens.
	WebhookTokenPrefix = "syn_whk_"
	// RedactedPlaceholder replaces secret values in scrubbed previews, logs, and summaries.
	RedactedPlaceholder = "[REDACTED_SECRET]"
	// MinRedactionSecretLen prevents scrubbing overly short coincidental substrings.
	MinRedactionSecretLen = 6
)

// ValidationPolicy controls optional relaxations for Compose guardrail checks.
type ValidationPolicy struct {
	AllowBindMounts      bool     `json:"allow_bind_mounts,omitempty"`
	AllowedBindPrefixes  []string `json:"allowed_bind_prefixes,omitempty"`
	AllowUnpinnedImages  bool     `json:"allow_unpinned_images,omitempty"`
	AllowPrivilegedPorts bool     `json:"allow_privileged_ports,omitempty"`
}

// ValidationIssue describes a single line-numbered parse or policy finding.
type ValidationIssue struct {
	Severity string `json:"severity"`
	Code     string `json:"code"`
	Service  string `json:"service,omitempty"`
	Field    string `json:"field,omitempty"`
	Line     int    `json:"line,omitempty"`
	Message  string `json:"message"`
}

// NamedResourceSpec represents a top-level named volume or network declaration.
type NamedResourceSpec struct {
	Name     string `json:"name,omitempty"`
	Driver   string `json:"driver,omitempty"`
	External bool   `json:"external,omitempty"`
}

// DependsOnSpec describes a service dependency edge and its optional condition.
type DependsOnSpec struct {
	Condition string `json:"condition,omitempty"`
}

// HealthcheckSpec describes a service healthcheck configuration.
type HealthcheckSpec struct {
	Test        []string `json:"test,omitempty"`
	Interval    string   `json:"interval,omitempty"`
	Timeout     string   `json:"timeout,omitempty"`
	Retries     int      `json:"retries,omitempty"`
	StartPeriod string   `json:"start_period,omitempty"`
	Disable     bool     `json:"disable,omitempty"`
}

// ServiceSpec describes a single Docker Compose service.
type ServiceSpec struct {
	Image         string                   `json:"image,omitempty"`
	ContainerName string                   `json:"container_name,omitempty"`
	Restart       string                   `json:"restart,omitempty"`
	Command       []string                 `json:"command,omitempty"`
	Entrypoint    []string                 `json:"entrypoint,omitempty"`
	Ports         []string                 `json:"ports,omitempty"`
	Environment   map[string]string        `json:"environment,omitempty"`
	EnvFile       []string                 `json:"env_file,omitempty"`
	Volumes       []string                 `json:"volumes,omitempty"`
	Networks      []string                 `json:"networks,omitempty"`
	DependsOn     map[string]DependsOnSpec `json:"depends_on,omitempty"`
	Healthcheck   *HealthcheckSpec         `json:"healthcheck,omitempty"`
	Labels        map[string]string        `json:"labels,omitempty"`
	Privileged    bool                     `json:"privileged,omitempty"`
	NetworkMode   string                   `json:"network_mode,omitempty"`
	PID           string                   `json:"pid,omitempty"`
	IPC           string                   `json:"ipc,omitempty"`
	UsernsMode    string                   `json:"userns_mode,omitempty"`
	CapAdd        []string                 `json:"cap_add,omitempty"`
	Devices       []string                 `json:"devices,omitempty"`
	SecurityOpt   []string                 `json:"security_opt,omitempty"`
}

// ComposeSpec is the normalized representation of a validated Docker Compose file.
type ComposeSpec struct {
	Name     string                       `json:"name,omitempty"`
	Services map[string]ServiceSpec       `json:"services"`
	Volumes  map[string]NamedResourceSpec `json:"volumes,omitempty"`
	Networks map[string]NamedResourceSpec `json:"networks,omitempty"`
}

// ValidateComposeRequest mirrors POST /v1/validate-compose on modules/stacks.
type ValidateComposeRequest struct {
	Compose  string           `json:"compose"`
	Filename string           `json:"filename,omitempty"`
	Policy   ValidationPolicy `json:"policy,omitempty"`
}

// ValidateComposeResponse mirrors the response of POST /v1/validate-compose.
type ValidateComposeResponse struct {
	OK               bool              `json:"ok"`
	Valid            bool              `json:"valid"`
	NormalizedSHA256 string            `json:"normalized_sha256,omitempty"`
	StartupOrder     []string          `json:"startup_order"`
	ReferencedVars   []string          `json:"referenced_vars"`
	HasBindMounts    bool              `json:"has_bind_mounts"`
	HasHostPorts     bool              `json:"has_host_ports"`
	Issues           []ValidationIssue `json:"issues"`
	Spec             *ComposeSpec      `json:"spec,omitempty"`
}

// RenderEnvRequest mirrors POST /v1/render-env on modules/stacks.
type RenderEnvRequest struct {
	StackID    string            `json:"stack_id"`
	Env        map[string]string `json:"env"`
	SecretKeys []string          `json:"secret_keys,omitempty"`
}

// RenderEnvResponse mirrors the response of POST /v1/render-env.
// INFO-01: RenderedEnv MUST NEVER be persisted to SQLite, outbox, audit, or logs.
type RenderEnvResponse struct {
	OK                 bool     `json:"ok"`
	StackID            string   `json:"stack_id"`
	RenderedEnv        string   `json:"rendered_env"`
	EnvSHA256          string   `json:"env_sha256"`
	InjectedSecretKeys []string `json:"injected_secret_keys"`
	ScrubbedPreview    string   `json:"scrubbed_preview"`
}

// PlanRevisionRequest mirrors POST /v1/plan-revision on modules/stacks.
type PlanRevisionRequest struct {
	StackID          string           `json:"stack_id"`
	Action           string           `json:"action,omitempty"`
	DesiredCompose   string           `json:"desired_compose,omitempty"`
	CurrentCompose   string           `json:"current_compose,omitempty"`
	DesiredEnvSHA256 string           `json:"desired_env_sha256,omitempty"`
	CurrentEnvSHA256 string           `json:"current_env_sha256,omitempty"`
	Filename         string           `json:"filename,omitempty"`
	Policy           ValidationPolicy `json:"policy,omitempty"`
}

// PlanRevisionResponse mirrors the response of POST /v1/plan-revision.
type PlanRevisionResponse struct {
	OK                   bool              `json:"ok"`
	Valid                bool              `json:"valid"`
	StackID              string            `json:"stack_id"`
	Action               string            `json:"action"`
	AddedServices        []string          `json:"added_services"`
	UpdatedServices      []string          `json:"updated_services"`
	RemovedServices      []string          `json:"removed_services"`
	UnchangedServices    []string          `json:"unchanged_services"`
	EnvChanged           bool              `json:"env_changed"`
	RequiresCheckpoint   bool              `json:"requires_checkpoint"`
	RequiredAutonomyTier string            `json:"required_autonomy_tier,omitempty"`
	DesiredSHA256        string            `json:"desired_sha256,omitempty"`
	CurrentSHA256        string            `json:"current_sha256,omitempty"`
	Summary              string            `json:"summary"`
	Issues               []ValidationIssue `json:"issues"`
}

// ExpectedServiceStatus describes the desired state of a single service.
type ExpectedServiceStatus struct {
	Name   string `json:"name"`
	Image  string `json:"image,omitempty"`
	Digest string `json:"digest,omitempty"`
}

// ContainerStatus describes observed runtime state for a single container.
type ContainerStatus struct {
	Service      string `json:"service"`
	ContainerID  string `json:"container_id,omitempty"`
	Image        string `json:"image,omitempty"`
	Digest       string `json:"digest,omitempty"`
	State        string `json:"state"`
	Health       string `json:"health,omitempty"`
	ExitCode     int    `json:"exit_code,omitempty"`
	RestartCount int    `json:"restart_count,omitempty"`
}

// ServiceStatusEvaluation captures the computed health state of a single service.
type ServiceStatusEvaluation struct {
	Service string   `json:"service"`
	Status  string   `json:"status"`
	State   string   `json:"state,omitempty"`
	Health  string   `json:"health,omitempty"`
	Reasons []string `json:"reasons"`
}

// EvaluateStatusRequest mirrors POST /v1/evaluate-status on modules/stacks.
type EvaluateStatusRequest struct {
	StackID          string                  `json:"stack_id,omitempty"`
	DockerAvailable  bool                    `json:"docker_available"`
	Compose          string                  `json:"compose,omitempty"`
	ExpectedServices []ExpectedServiceStatus `json:"expected_services,omitempty"`
	Containers       []ContainerStatus       `json:"containers,omitempty"`
}

// EvaluateStatusResponse mirrors the response of POST /v1/evaluate-status.
type EvaluateStatusResponse struct {
	OK              bool                      `json:"ok"`
	StackID         string                    `json:"stack_id,omitempty"`
	Status          string                    `json:"status"`
	Reason          string                    `json:"reason,omitempty"`
	Degraded        bool                      `json:"degraded"`
	EmitEvent       string                    `json:"emit_event,omitempty"`
	DegradedReasons []string                  `json:"degraded_reasons"`
	Services        []ServiceStatusEvaluation `json:"services"`
}
