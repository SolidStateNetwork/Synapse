// Package mcpbridge wires Core domain services into mcp.MutationBridge with
// strict fail-closed isolation for unported Muscle/daemon tools and zero panic routes.
package mcpbridge

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/backupsvc"
	"github.com/SolidStateNetwork/Synapse/internal/deploysvc"
	"github.com/SolidStateNetwork/Synapse/internal/edgesvc"
	"github.com/SolidStateNetwork/Synapse/internal/mcp"
	"github.com/SolidStateNetwork/Synapse/internal/opsguard"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/securitysvc"
	"github.com/SolidStateNetwork/Synapse/internal/stackssvc"
	"github.com/SolidStateNetwork/Synapse/internal/stage6svc"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	defaultNodeID     = "local-node"
	defaultListLimit  = 100
	defaultIntervalS  = int64(3600)
	defaultRetainCnt  = 7
	httpsEnrollNotice = "Set SYNAPSE_JOIN_TOKEN in the environment and enroll exclusively over https:// (never pass tokens in CLI args or plaintext http:// URLs)."
)

var (
	errInvalidArgs         = errors.New("mcpbridge: invalid arguments")
	errUnsupportedAction   = errors.New("mcpbridge: unsupported action")
	errServiceUnavailable  = errors.New("mcpbridge: required domain service unavailable")
	errRawShellRejected    = errors.New("mcpbridge: raw shell command execution is forbidden")
	errApprovalRequired    = errors.New("mcpbridge: TIER_3_SUPERVISED approval required")
	errModuleUnavailable   = errors.New("mcpbridge: required module unavailable")
	errRuntimeUnavailable  = errors.New("mcpbridge: target runtime unavailable")
	errNotFound            = errors.New("mcpbridge: requested resource not found")
	errConflict            = errors.New("mcpbridge: resource conflict")
	errProjectMismatch     = errors.New("mcpbridge: resource belongs to a different project")
	errSelfLockout         = errors.New("mcpbridge: blocked by anti-lockout guard")
	errCleanRoomRejected   = errors.New("mcpbridge: public clean-room policy violation")
	errInvalidSignature    = errors.New("mcpbridge: topology bundle signature invalid")
	errUnsignedSidePayload = errors.New("mcpbridge: unsigned lexicon_docs or custom_cartridges rejected on topology import")
	errJoinTokenFailed     = errors.New("mcpbridge: join token issuance failed")
	errBackupFailed        = errors.New("mcpbridge: backup operation failed")
	errFirewallFailed      = errors.New("mcpbridge: firewall operation failed")
	errStackFailed         = errors.New("mcpbridge: stack operation failed")
	errEdgeFailed          = errors.New("mcpbridge: edge route operation failed")
	errSecurityFailed      = errors.New("mcpbridge: security operation failed")
	errStage6Failed        = errors.New("mcpbridge: stage6 operation failed")
	errDeployFailed        = errors.New("mcpbridge: deploy operation failed")

	slugNonAlnum = regexp.MustCompile(`[^a-z0-9-]+`)
)

// BackupService defines the subset of *backupsvc.Service used by core_manage_backup.
type BackupService interface {
	ListPolicies(ctx context.Context) ([]backupsvc.PolicyView, error)
	ListRuns(ctx context.Context, policyID string, limit int) ([]store.BackupRunRecord, error)
	CreatePolicy(ctx context.Context, actor string, in backupsvc.PolicyInput) (backupsvc.PolicyView, error)
	RunRestoreDrill(ctx context.Context, actor, runID string) (store.BackupRestoreDrillRecord, error)
	DeletePolicy(ctx context.Context, actor, id string) error
}

// OpsGuardService defines the subset of *opsguard.Service used by firewall tools.
type OpsGuardService interface {
	GetFirewall(ctx context.Context, projectID, nodeID string) (opsguard.FirewallStateView, error)
	ApplyFirewallAction(ctx context.Context, actor string, in opsguard.FirewallActionInput) (opsguard.FirewallStateView, error)
}

// StacksService defines the subset of *stackssvc.Service used by git-stack tools.
type StacksService interface {
	ListStacks(ctx context.Context, projectID, nodeID string, limit int) ([]store.StackDefinitionRecord, error)
	GetStack(ctx context.Context, stackID string) (store.StackDefinitionRecord, error)
	CreateStack(ctx context.Context, actor string, in stackssvc.CreateStackInput) (store.StackDefinitionRecord, error)
	UpdateStack(ctx context.Context, actor, stackID string, in stackssvc.UpdateStackInput) (store.StackDefinitionRecord, error)
	DeployStack(ctx context.Context, in stackssvc.DeployStackInput) (store.CommitStackDeploymentResult, error)
	RemoveStack(ctx context.Context, stackID, actor, callerTier, approvalID string) (store.CommitStackDeploymentResult, error)
	DeleteStack(ctx context.Context, actor, stackID string) error
	ModuleAvailable(ctx context.Context) bool
	DockerAvailable(ctx context.Context, nodeID string) bool
}

// DeployService defines the subset of *deploysvc.Service used by rollout and topology tools.
type DeployService interface {
	ListPipelines(ctx context.Context, projectID, environment string, limit int) ([]store.DeployPipelineRecord, error)
	GetPipeline(ctx context.Context, pipelineID string) (store.DeployPipelineRecord, error)
	ExecuteRollout(ctx context.Context, in deploysvc.ExecuteRolloutInput) (store.CommitDeployOutcomeResult, error)
	SignTopologyBundle(ctx context.Context, projectID string, bundle deploysvc.TopologyBundle) (deploysvc.TopologyBundle, error)
	VerifyTopologyDrift(ctx context.Context, projectID string, in deploysvc.VerifyTopologyDriftInput) (deploysvc.VerifyTopologyDriftResponse, error)
	ModuleAvailable(ctx context.Context) bool
	TargetsAvailable(ctx context.Context, nodes []string) bool
}

// EdgeService defines the subset of *edgesvc.Service used by core_manage_domain_tls.
type EdgeService interface {
	GetRoute(ctx context.Context, id string) (store.EdgeRouteRecord, error)
	ListRoutes(ctx context.Context, projectID string, limit int) ([]store.EdgeRouteRecord, error)
	UpsertRoute(ctx context.Context, in edgesvc.RouteUpsertInput) (store.EdgeRouteRecord, error)
	DeleteRoute(ctx context.Context, id, approvalID, actor string) error
}

// SecurityService defines the subset of *securitysvc.Service used by core_intrusion_scan.
type SecurityService interface {
	EvaluateIntrusion(ctx context.Context, in securitysvc.IntrusionEvalInput) (securitysvc.EvaluateIntrusionResponse, error)
	ListFindings(ctx context.Context, projectID, nodeID, category, status string, limit int) ([]store.SecurityFindingRecord, error)
	UpsertBlocklistEntry(ctx context.Context, in securitysvc.BlocklistUpsertInput) (store.SecurityBlocklistRecord, error)
}

// Stage6Service defines the subset of *stage6svc.Service used by Stage 6 MCP tools.
type Stage6Service interface {
	ListBlueprintCatalog() []stage6svc.BlueprintCatalogEntry
	ListBlueprintDeployments(ctx context.Context, projectID, nodeID string, limit int) ([]stage6svc.BlueprintDeploymentView, error)
	DeployBlueprint(ctx context.Context, actor string, in stage6svc.BlueprintDeployInput) (stage6svc.BlueprintDeploymentView, error)
	UndeployBlueprint(ctx context.Context, actor, projectID, nodeID, blueprintID, approvalID string) (stage6svc.BlueprintDeploymentView, error)
	GetPlaybook(ctx context.Context, id string) (stage6svc.PlaybookView, error)
	ListPlaybooks(ctx context.Context, projectID string, limit int) ([]stage6svc.PlaybookView, error)
	SavePlaybook(ctx context.Context, actor string, in stage6svc.PlaybookInput) (stage6svc.PlaybookView, error)
	DeletePlaybook(ctx context.Context, actor, id string) error
	RunPlaybook(ctx context.Context, actor, playbookID, triggerKind string) (stage6svc.PlaybookRunView, error)
	ListCartridges(ctx context.Context, projectID string) ([]stage6svc.CartridgeInfo, error)
	CreateCustomCartridge(ctx context.Context, actor string, in stage6svc.CustomCartridgeInput) (stage6svc.CartridgeInfo, error)
	DeleteCustomCartridge(ctx context.Context, actor, cartridgeID string) error
	GetLexiconDocs(ctx context.Context, projectID string) ([]stage6svc.LexiconDocView, error)
	UpdateLexiconDoc(ctx context.Context, actor, projectID, name string, in stage6svc.LexiconUpdateInput) (stage6svc.LexiconDocView, error)
	ListProjectNodes(ctx context.Context, projectID string, limit int) ([]stage6svc.ProjectNodeView, error)
	AssignProjectNode(ctx context.Context, actor string, in stage6svc.ProjectNodeInput) (stage6svc.ProjectNodeView, error)
	UnassignProjectNode(ctx context.Context, actor, projectID, nodeID string) error
}

// JoinTokenIssuer defines the subset of *projects.TokenIssuer used for join-token tools.
type JoinTokenIssuer interface {
	Issue(ctx context.Context, actor string, req projects.IssueTokenRequest) (projects.IssuedJoinToken, error)
}

// Config wires optional Go Core services and an optional remote bridge for unported tools.
type Config struct {
	Backups      BackupService
	OpsGuard     OpsGuardService
	Stacks       StacksService
	Deploy       DeployService
	Edge         EdgeService
	Security     SecurityService
	Stage6       Stage6Service
	Nodes        mcp.NodeSnapshotter
	Tokens       JoinTokenIssuer
	RemoteBridge mcp.MutationBridge
}

// Bridge implements mcp.MutationBridge across the 13 native Go domain tools.
type Bridge struct {
	backups  BackupService
	opsGuard OpsGuardService
	stacks   StacksService
	deploy   DeployService
	edge     EdgeService
	security SecurityService
	stage6   Stage6Service
	nodes    mcp.NodeSnapshotter
	tokens   JoinTokenIssuer
	remote   mcp.MutationBridge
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

// New constructs a nil-safe Bridge; any omitted or typed-nil dependency fails closed.
func New(cfg Config) *Bridge {
	b := &Bridge{}
	if !isNilInterface(cfg.Backups) {
		b.backups = cfg.Backups
	}
	if !isNilInterface(cfg.OpsGuard) {
		b.opsGuard = cfg.OpsGuard
	}
	if !isNilInterface(cfg.Stacks) {
		b.stacks = cfg.Stacks
	}
	if !isNilInterface(cfg.Deploy) {
		b.deploy = cfg.Deploy
	}
	if !isNilInterface(cfg.Edge) {
		b.edge = cfg.Edge
	}
	if !isNilInterface(cfg.Security) {
		b.security = cfg.Security
	}
	if !isNilInterface(cfg.Stage6) {
		b.stage6 = cfg.Stage6
	}
	if !isNilInterface(cfg.Nodes) {
		b.nodes = cfg.Nodes
	}
	if !isNilInterface(cfg.Tokens) {
		b.tokens = cfg.Tokens
	}
	if !isNilInterface(cfg.RemoteBridge) {
		b.remote = cfg.RemoteBridge
	}
	return b
}

func defaultStr(v, fallback string) string {
	if trimmed := strings.TrimSpace(v); trimmed != "" {
		return trimmed
	}
	return fallback
}

func slugify(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, ".", "-")
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, "/", "-")
	s = strings.ReplaceAll(s, ":", "-")
	s = slugNonAlnum.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-")
	if len(s) > 48 {
		s = strings.TrimRight(s[:48], "-")
	}
	return s
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return ""
	}
	s, ok := raw.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

func argRawString(args map[string]any, key string) (string, bool) {
	if args == nil {
		return "", false
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", false
	}
	s, ok := raw.(string)
	return s, ok
}

func argStringStrict(args map[string]any, key string) (string, bool) {
	if args == nil {
		return "", true
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return "", true
	}
	s, ok := raw.(string)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(s), true
}

func argBoolPtrStrict(args map[string]any, key string) (*bool, bool) {
	if args == nil {
		return nil, true
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, true
	}
	b, ok := raw.(bool)
	if !ok {
		return nil, false
	}
	return &b, true
}

func argIntPtr(args map[string]any, key string) (*int, bool) {
	if args == nil {
		return nil, true
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, true
	}
	switch v := raw.(type) {
	case int:
		n := v
		return &n, true
	case int64:
		n := int(v)
		return &n, true
	case float64:
		if v != float64(int(v)) {
			return nil, false
		}
		n := int(v)
		return &n, true
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return nil, false
		}
		i := int(n)
		return &i, true
	default:
		return nil, false
	}
}

func decodeArgValue(raw any, dst any) error {
	if raw == nil {
		return errInvalidArgs
	}
	buf, err := json.Marshal(raw)
	if err != nil {
		return errInvalidArgs
	}
	dec := json.NewDecoder(strings.NewReader(string(buf)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errInvalidArgs
	}
	return nil
}

func sanitizeDomainErr(err error, fallback error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, securitysvc.ErrValidationFailed) && strings.Contains(err.Error(), "anti_lockout_"):
		return errSelfLockout
	case errors.Is(err, backupsvc.ErrInvalidInput),
		errors.Is(err, opsguard.ErrInvalidInput),
		errors.Is(err, stackssvc.ErrInvalidInput),
		errors.Is(err, stackssvc.ErrValidationFailed),
		errors.Is(err, deploysvc.ErrInvalidInput),
		errors.Is(err, deploysvc.ErrValidationFailed),
		errors.Is(err, edgesvc.ErrInvalidInput),
		errors.Is(err, edgesvc.ErrValidationFailed),
		errors.Is(err, securitysvc.ErrInvalidInput),
		errors.Is(err, securitysvc.ErrValidationFailed),
		errors.Is(err, stage6svc.ErrInvalidInput),
		errors.Is(err, stage6svc.ErrProtectedCartridge),
		errors.Is(err, stage6svc.ErrCycleDetected):
		return errInvalidArgs
	case errors.Is(err, store.ErrNotFound):
		return errNotFound
	case errors.Is(err, store.ErrConflict):
		return errConflict
	case errors.Is(err, opsguard.ErrSelfLockout):
		return errSelfLockout
	case errors.Is(err, stackssvc.ErrApprovalRequired),
		errors.Is(err, deploysvc.ErrApprovalRequired),
		errors.Is(err, edgesvc.ErrApprovalRequired),
		errors.Is(err, securitysvc.ErrApprovalRequired),
		errors.Is(err, stage6svc.ErrApprovalRequired):
		return errApprovalRequired
	case errors.Is(err, backupsvc.ErrModuleUnavailable),
		errors.Is(err, stackssvc.ErrModuleUnavailable),
		errors.Is(err, deploysvc.ErrModuleUnavailable),
		errors.Is(err, edgesvc.ErrModuleUnavailable),
		errors.Is(err, securitysvc.ErrModuleUnavailable):
		return errModuleUnavailable
	case errors.Is(err, stackssvc.ErrDockerUnavailable),
		errors.Is(err, deploysvc.ErrTargetsUnavailable),
		errors.Is(err, edgesvc.ErrApplierUnavailable),
		errors.Is(err, securitysvc.ErrApplierUnavailable),
		errors.Is(err, stage6svc.ErrApplierUnavailable):
		return errRuntimeUnavailable
	case errors.Is(err, stage6svc.ErrCleanRoomViolation):
		return errCleanRoomRejected
	case errors.Is(err, deploysvc.ErrTopologySignatureInvalid),
		errors.Is(err, stage6svc.ErrSignatureInvalid):
		return errInvalidSignature
	default:
		return fallback
	}
}
