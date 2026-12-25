package stage6svc

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// Constants for Stage 6 defaults, Vault scopes/purposes, autonomy tiers, limits, and event topics.
const (
	DefaultProjectID             = "default-project"
	DefaultNodeID                = "local-node"
	VaultScopeStage6             = "stage6"
	VaultPurposeProjectSecrets   = "project-secrets"
	VaultPurposePlaybookWebhooks = "stage6:playbook-webhooks"

	AutonomyTier1 = "TIER_1_UNLEASHED"
	AutonomyTier2 = "TIER_2_WORKSPACE_JAIL"
	AutonomyTier3 = "TIER_3_SUPERVISED"

	MaxCustomCartridges     = 200
	MaxDocBytes             = 512 * 1024
	MaxWebhookReplayEntries = 4096
	WebhookMaxSkewSeconds   = 300
	MaxPlaybookSteps        = 32

	TopicBlueprintChanged = "stage6.blueprint.changed"
	TopicPlaybookRan      = "stage6.playbook.ran"
	TopicUpdatePlanned    = "stage6.update.planned"
	TopicUpdateApplied    = "stage6.update.applied"
	TopicProjectUpdated   = "stage6.project.updated"
)

// Sentinel errors returned by stage6svc.
var (
	ErrInvalidInput          = errors.New("stage6: invalid input")
	ErrNotFound              = store.ErrNotFound
	ErrConflict              = store.ErrConflict
	ErrCapacityExceeded      = store.ErrCapacityExceeded
	ErrApprovalRequired      = errors.New("stage6: TIER_3_SUPERVISED approval required")
	ErrProtectedCartridge    = errors.New("stage6: built-in cartridge is read-only")
	ErrWebhookUnauthorized   = errors.New("stage6: webhook authentication failed")
	ErrWebhookReplay         = errors.New("stage6: webhook replay detected")
	ErrSignatureInvalid      = errors.New("stage6: signature verification failed")
	ErrCanaryRequired        = errors.New("stage6: canary verification required before fleet apply")
	ErrApplierUnavailable    = errors.New("stage6: applier unavailable")
	ErrCheckpointUnavailable = errors.New("stage6: checkpoint coordinator unavailable")
	ErrVaultUnavailable      = errors.New("stage6: vault unavailable")
	ErrCleanRoomViolation    = errors.New("stage6: public clean-room policy violation")
	ErrCycleDetected         = errors.New("stage6: cycle detected in playbook DAG")
)

// SecretStore matches *vault.Vault without importing internal/vault.
type SecretStore interface {
	ListKeys(ctx context.Context, scope string) ([]string, error)
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Delete(ctx context.Context, scope, key string) error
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

// CheckpointCoordinator captures Pre-Flight Checkpoints before mutating state (ADR-004).
type CheckpointCoordinator interface {
	CreatePreFlightCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error)
}

// BlueprintApplySpec describes a declarative blueprint apply or undeploy request.
type BlueprintApplySpec struct {
	DeploymentID string `json:"deployment_id"`
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	BlueprintID  string `json:"blueprint_id"`
	Port         int    `json:"port"`
	BindAddress  string `json:"bind_address"`
	CORSPolicy   string `json:"cors_policy"`
	CheckpointID string `json:"checkpoint_id"`
}

// UpdateApplySpec describes a declarative system update apply request.
type UpdateApplySpec struct {
	PlanID         string   `json:"plan_id"`
	ProjectID      string   `json:"project_id"`
	TargetKind     string   `json:"target_kind"`
	TargetVersion  string   `json:"target_version"`
	Stage          string   `json:"stage"`
	TargetNodes    []string `json:"target_nodes"`
	CanaryNodeID   string   `json:"canary_node_id"`
	ArtifactSHA256 string   `json:"artifact_sha256"`
	PlanSHA256     string   `json:"plan_sha256"`
	CheckpointID   string   `json:"checkpoint_id"`
}

// UpdateApplier applies or removes declarative blueprint and update operations.
type UpdateApplier interface {
	ApplyBlueprint(ctx context.Context, spec BlueprintApplySpec) error
	UndeployBlueprint(ctx context.Context, spec BlueprintApplySpec) error
	ApplyUpdate(ctx context.Context, spec UpdateApplySpec) error
}

// SignatureVerifier verifies detached Ed25519/minisign signatures without importing internal/minisign.
type SignatureVerifier interface {
	VerifyDetached(payload, sigBytes []byte) (alg string, err error)
}

// ApprovalCheck captures fields verified by an optional ApprovalVerifier.
type ApprovalCheck struct {
	ProjectID  string
	Action     string
	TargetID   string
	PlanSHA256 string
	ApprovalID string
}

// ApprovalVerifier validates TIER_3_SUPERVISED approval tokens when wired.
type ApprovalVerifier interface {
	VerifyApproval(ctx context.Context, check ApprovalCheck) error
}

// Clock returns deterministic UTC timestamps.
type Clock func() time.Time

// Config wires dependencies into a Core stage6svc.Service.
type Config struct {
	Store       *store.Store
	Audit       Audit
	Outbox      Outbox
	Secrets     SecretStore
	Checkpoints CheckpointCoordinator
	Applier     UpdateApplier
	Verifier    SignatureVerifier
	Approvals   ApprovalVerifier
	DataDir     string
	Now         Clock
}

// StatusView summarizes Stage 6 readiness, governance, and resource counts.
type StatusView struct {
	ProjectID                 string   `json:"project_id"`
	NodeID                    string   `json:"node_id"`
	BlueprintCount            int      `json:"blueprint_count"`
	PlaybookCount             int      `json:"playbook_count"`
	AssignedNodeCount         int      `json:"assigned_node_count"`
	UpdatePlanCount           int      `json:"update_plan_count"`
	Visibility                string   `json:"visibility"`
	ActiveCartridges          []string `json:"active_cartridges"`
	ApplierAvailable          bool     `json:"applier_available"`
	VaultAvailable            bool     `json:"vault_available"`
	CheckpointAvailable       bool     `json:"checkpoint_available"`
	VerifierAvailable         bool     `json:"verifier_available"`
	ApprovalVerifierAvailable bool     `json:"approval_verifier_available"`
}

// BlueprintCatalogEntry describes a declarative, shell-free 1-Click stack blueprint.
type BlueprintCatalogEntry struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	DefaultPort   int    `json:"default_port"`
	CORSPolicy    string `json:"cors_policy"`
	AutonomyTier  string `json:"autonomy_tier"`
	RequiresVault bool   `json:"requires_vault"`
}

// BlueprintDeployInput specifies a blueprint deployment request.
type BlueprintDeployInput struct {
	ProjectID   string `json:"project_id"`
	NodeID      string `json:"node_id"`
	BlueprintID string `json:"blueprint_id"`
	Port        int    `json:"port,omitempty"`
	BindAddress string `json:"bind_address,omitempty"`
	CORSPolicy  string `json:"cors_policy,omitempty"`
	ApprovalID  string `json:"approval_id,omitempty"`
}

// BlueprintDeploymentView is the secret-free projection of a blueprint deployment.
type BlueprintDeploymentView struct {
	ID            string `json:"id"`
	ProjectID     string `json:"project_id"`
	NodeID        string `json:"node_id"`
	BlueprintID   string `json:"blueprint_id"`
	Port          int    `json:"port"`
	BindAddress   string `json:"bind_address"`
	CORSPolicy    string `json:"cors_policy"`
	AutonomyTier  string `json:"autonomy_tier"`
	ApprovalID    string `json:"approval_id,omitempty"`
	CheckpointID  string `json:"checkpoint_id,omitempty"`
	CurrentStatus string `json:"current_status"`
	StatusReason  string `json:"status_reason,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

// PlaybookStep defines one node in a bounded declarative playbook DAG.
type PlaybookStep struct {
	ID        string `json:"id"`
	Action    string `json:"action"`
	Note      string `json:"note,omitempty"`
	OnSuccess string `json:"on_success,omitempty"`
	OnFailure string `json:"on_failure,omitempty"`
}

// PlaybookInput specifies creation or update of a declarative playbook.
type PlaybookInput struct {
	ID        string         `json:"id"`
	ProjectID string         `json:"project_id"`
	Name      string         `json:"name"`
	CronExpr  string         `json:"cron_expr,omitempty"`
	Enabled   bool           `json:"enabled"`
	Steps     []PlaybookStep `json:"steps"`
}

// PlaybookView is the secret-free projection of a playbook.
type PlaybookView struct {
	ID                string         `json:"id"`
	ProjectID         string         `json:"project_id"`
	Name              string         `json:"name"`
	CronExpr          string         `json:"cron_expr"`
	Enabled           bool           `json:"enabled"`
	Steps             []PlaybookStep `json:"steps"`
	WebhookConfigured bool           `json:"webhook_configured"`
	LastStatus        string         `json:"last_status"`
	LastRunAt         string         `json:"last_run_at,omitempty"`
	CreatedAt         string         `json:"created_at"`
	UpdatedAt         string         `json:"updated_at"`
}

// PlaybookRunView is the secret-free projection of a playbook execution record.
type PlaybookRunView struct {
	ID            string `json:"id"`
	PlaybookID    string `json:"playbook_id"`
	ProjectID     string `json:"project_id"`
	TriggerKind   string `json:"trigger_kind"`
	Status        string `json:"status"`
	CheckpointID  string `json:"checkpoint_id,omitempty"`
	Summary       string `json:"summary"`
	StepsExecuted int    `json:"steps_executed"`
	StartedAt     string `json:"started_at"`
	FinishedAt    string `json:"finished_at"`
}

// WebhookRotateResult returns a newly rotated webhook secret once (never persisted in SQLite).
type WebhookRotateResult struct {
	PlaybookID string `json:"playbook_id"`
	Secret     string `json:"secret"`
	UpdatedAt  string `json:"updated_at"`
}

// WebhookTriggerInput describes an incoming HMAC-SHA256 authenticated playbook webhook request.
type WebhookTriggerInput struct {
	PlaybookID   string
	Timestamp    string
	Signature    string
	HubSignature string
	RawBody      []byte
}

// ProjectNodeInput specifies a node assignment mutation.
type ProjectNodeInput struct {
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	AutonomyTier string `json:"autonomy_tier"`
	ApprovalID   string `json:"approval_id,omitempty"`
}

// ProjectNodeView represents an assigned project node.
type ProjectNodeView struct {
	ProjectID    string `json:"project_id"`
	NodeID       string `json:"node_id"`
	AutonomyTier string `json:"autonomy_tier"`
	AssignedBy   string `json:"assigned_by"`
	CreatedAt    string `json:"created_at"`
	UpdatedAt    string `json:"updated_at"`
}

// ProjectVisibilityView represents a project's visibility and active cartridges.
type ProjectVisibilityView struct {
	ProjectID        string   `json:"project_id"`
	Visibility       string   `json:"visibility"`
	ActiveCartridges []string `json:"active_cartridges"`
	UpdatedBy        string   `json:"updated_by,omitempty"`
	UpdatedAt        string   `json:"updated_at,omitempty"`
}

// LexiconDocView represents a project lexicon markdown document.
type LexiconDocView struct {
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Content   string `json:"content"`
	SizeBytes int    `json:"size_bytes"`
	Exists    bool   `json:"exists"`
}

// LexiconUpdateInput specifies an atomic lexicon document update.
type LexiconUpdateInput struct {
	Mode        string `json:"mode"` // overwrite, append, replace_section
	Content     string `json:"content"`
	StartMarker string `json:"start_marker,omitempty"`
	EndMarker   string `json:"end_marker,omitempty"`
}

// CartridgeInfo describes a built-in or custom cartridge.
type CartridgeInfo struct {
	ID       string `json:"id"`
	ReadOnly bool   `json:"read_only"`
	Active   bool   `json:"active"`
	Content  string `json:"content,omitempty"`
}

// CustomCartridgeInput specifies a new or updated custom cartridge.
type CustomCartridgeInput struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// UpdateStatusView summarizes system update readiness and latest plan metadata.
type UpdateStatusView struct {
	PlanCount         int              `json:"plan_count"`
	ApplierAvailable  bool             `json:"applier_available"`
	VerifierAvailable bool             `json:"verifier_available"`
	LatestPlan        *UpdatePlanView  `json:"latest_plan,omitempty"`
	RecentPlans       []UpdatePlanView `json:"recent_plans"`
}

// UpdateCheckInput validates a prospective release artifact URL, digest, and signature.
type UpdateCheckInput struct {
	ArtifactURL    string `json:"artifact_url"`
	ArtifactSHA256 string `json:"artifact_sha256"`
	Signature      string `json:"signature,omitempty"`
	Payload        []byte `json:"payload,omitempty"`
}

// UpdateCheckResult summarizes validation results without echoing external URLs.
type UpdateCheckResult struct {
	Valid        bool   `json:"valid"`
	SignatureAlg string `json:"signature_alg,omitempty"`
}

// UpdatePlanInput creates a declarative, shell-free update plan.
type UpdatePlanInput struct {
	ID             string   `json:"id"`
	ProjectID      string   `json:"project_id"`
	TargetKind     string   `json:"target_kind"`
	TargetVersion  string   `json:"target_version"`
	TargetNodes    []string `json:"target_nodes"`
	CanaryNodeID   string   `json:"canary_node_id,omitempty"`
	ArtifactURL    string   `json:"artifact_url"`
	ArtifactSHA256 string   `json:"artifact_sha256"`
	Signature      string   `json:"signature,omitempty"`
	Payload        []byte   `json:"payload,omitempty"`
}

// UpdatePlanView is the secret-free, URL-free projection of a system update plan.
type UpdatePlanView struct {
	ID             string   `json:"id"`
	ProjectID      string   `json:"project_id"`
	TargetKind     string   `json:"target_kind"`
	TargetVersion  string   `json:"target_version"`
	TargetNodes    []string `json:"target_nodes"`
	CanaryNodeID   string   `json:"canary_node_id,omitempty"`
	CanaryVerified bool     `json:"canary_verified"`
	ArtifactSHA256 string   `json:"artifact_sha256"`
	PlanSHA256     string   `json:"plan_sha256"`
	SignatureAlg   string   `json:"signature_alg,omitempty"`
	AutonomyTier   string   `json:"autonomy_tier"`
	ApprovalID     string   `json:"approval_id,omitempty"`
	CheckpointID   string   `json:"checkpoint_id,omitempty"`
	CurrentStatus  string   `json:"current_status"`
	StatusReason   string   `json:"status_reason,omitempty"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

// UpdateApplyInput requests application of a planned update stage ("canary" or "fleet").
type UpdateApplyInput struct {
	PlanID     string `json:"plan_id"`
	Stage      string `json:"stage"` // canary, fleet
	ApprovalID string `json:"approval_id"`
}
