package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/gateway/hub"
	"github.com/SolidStateNetwork/Synapse/internal/jobs"
	"github.com/SolidStateNetwork/Synapse/internal/logsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// AuditLogger matches *audit.Logger without importing internal/auth or internal/vault.
type AuditLogger interface {
	Append(context.Context, audit.EntryInput) (*audit.Entry, error)
	Verify(context.Context) (*audit.VerifyReport, error)
	List(context.Context, int) ([]audit.Entry, error)
}

// SecretStore matches *vault.Vault read-only methods for secret-key listing and scrubbing.
type SecretStore interface {
	ListKeys(ctx context.Context, scope string) ([]string, error)
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
}

// NodeSnapshotter matches *hub.Hub.SnapshotNodes.
type NodeSnapshotter interface {
	SnapshotNodes() []hub.NodeSummary
}

// HealthReader matches *healthsvc.Service host telemetry read methods.
type HealthReader interface {
	LatestHosts(context.Context) ([]store.HostMetric, error)
	HostMetrics(ctx context.Context, nodeID string, limit int) ([]store.HostMetric, error)
}

// LogQuerier matches *logsvc.Service read-only query methods.
type LogQuerier interface {
	ModuleAvailable(context.Context) bool
	Query(context.Context, logsvc.QueryInput) (logsvc.QueryResult, error)
}

// ProjectLister matches *projects.Service.List.
type ProjectLister interface {
	List(context.Context) ([]projects.Project, error)
}

// ModuleLister matches *modules.Supervisor.ListModules.
type ModuleLister interface {
	ListModules(context.Context) []store.ModuleStateRecord
}

// JobStatsReader matches *jobs.Queue.Stats.
type JobStatsReader interface {
	Stats(context.Context) (jobs.Stats, error)
}

// GatewayProber optionally probes the mTLS Core Gateway control plane for self_test.
type GatewayProber interface {
	ProbeCoreGateway(context.Context) (configured bool, reachable bool, connectedNodes int, errorClass string)
}

// ToolHandlerFunc implements one registered MCP tool call.
type ToolHandlerFunc func(ctx context.Context, caller Caller, args map[string]any) (output any, isError bool, err error)

// RegisteredTool stores metadata, required scope, and execution handler for one tool.
type RegisteredTool struct {
	Def           ToolDefinition
	RequiredScope string
	Handler       ToolHandlerFunc
}

// Config wires optional Go Core subsystems into a pure-Go MCP server instance.
type Config struct {
	Store           *store.Store
	Audit           AuditLogger
	Secrets         SecretStore
	Nodes           NodeSnapshotter
	Health          HealthReader
	Logs            LogQuerier
	Projects        ProjectLister
	Modules         ModuleLister
	Jobs            JobStatsReader
	Gateway         GatewayProber
	Alerts          AlertManager
	MCPKeys         MCPKeyManager
	Bridge          MutationBridge
	AutonomyTier    string
	DataDir         string
	Version         string
	Clock           func() time.Time
	RateLimitPerMin int
}

// Server serves MCP JSON-RPC 2.0 requests over Streamable HTTP and Stdio transports.
type Server struct {
	store           *store.Store
	audit           AuditLogger
	secrets         SecretStore
	nodes           NodeSnapshotter
	health          HealthReader
	logs            LogQuerier
	projects        ProjectLister
	modules         ModuleLister
	jobs            JobStatsReader
	gateway         GatewayProber
	alerts          AlertManager
	mcpKeys         MCPKeyManager
	bridge          MutationBridge
	dataDir         string
	version         string
	clock           func() time.Time
	limiter         *RateLimiter
	rateLimitPerMin int
	approvals       *ApprovalStore
	checkpoints     *CheckpointStore

	mu           sync.RWMutex
	autonomyTier string
	tools        map[string]RegisteredTool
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

// New constructs a Go MCP server pre-registered with the 6 resources and all 42 Synapse tools.
func New(cfg Config) (*Server, error) {
	version := strings.TrimSpace(cfg.Version)
	if version == "" {
		version = DefaultVersion
	}
	tier, err := NormalizeTier(cfg.AutonomyTier)
	if err != nil {
		return nil, err
	}
	clock := cfg.Clock
	if clock == nil {
		clock = time.Now
	}
	rl := cfg.RateLimitPerMin
	if rl <= 0 {
		rl = DefaultRateLimitPerMin
	}
	s := &Server{
		store:           cfg.Store,
		dataDir:         strings.TrimSpace(cfg.DataDir),
		version:         version,
		clock:           clock,
		limiter:         NewRateLimiter(clock),
		rateLimitPerMin: rl,
		approvals:       NewApprovalStore(clock),
		checkpoints:     NewCheckpointStore(clock),
		autonomyTier:    tier,
		tools:           map[string]RegisteredTool{},
	}
	if !isNilInterface(cfg.Audit) {
		s.audit = cfg.Audit
	}
	if !isNilInterface(cfg.Secrets) {
		s.secrets = cfg.Secrets
	}
	if !isNilInterface(cfg.Nodes) {
		s.nodes = cfg.Nodes
	}
	if !isNilInterface(cfg.Health) {
		s.health = cfg.Health
	}
	if !isNilInterface(cfg.Logs) {
		s.logs = cfg.Logs
	}
	if !isNilInterface(cfg.Projects) {
		s.projects = cfg.Projects
	}
	if !isNilInterface(cfg.Modules) {
		s.modules = cfg.Modules
	}
	if !isNilInterface(cfg.Jobs) {
		s.jobs = cfg.Jobs
	}
	if !isNilInterface(cfg.Gateway) {
		s.gateway = cfg.Gateway
	}
	if !isNilInterface(cfg.Alerts) {
		s.alerts = cfg.Alerts
	}
	if !isNilInterface(cfg.MCPKeys) {
		s.mcpKeys = cfg.MCPKeys
	}
	if !isNilInterface(cfg.Bridge) {
		s.bridge = cfg.Bridge
	}
	s.registerReadOnlyTools()
	s.registerCoreMutatingTools()
	s.registerOpsMutatingTools()
	return s, nil
}

// AutonomyTier returns the server's active default Synapse autonomy tier.
func (s *Server) AutonomyTier() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.autonomyTier
}

// SetAutonomyTier updates the server's active default Synapse autonomy tier.
func (s *Server) SetAutonomyTier(tier string) error {
	norm, err := NormalizeTier(tier)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.autonomyTier = norm
	return nil
}

// RegisterTool adds or replaces a tool definition with explicit scope enforcement.
func (s *Server) RegisterTool(def ToolDefinition, requiredScope string, handler ToolHandlerFunc) error {
	name := strings.TrimSpace(def.Name)
	if name == "" || !IsValidScope(requiredScope) || handler == nil {
		return ErrInvalidParams
	}
	def.Name = name
	if def.Annotations.Title == "" {
		def.Annotations.Title = name
	}
	if def.InputSchema == nil {
		def.InputSchema = map[string]any{"type": "object"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tools[name] = RegisteredTool{
		Def:           def,
		RequiredScope: requiredScope,
		Handler:       handler,
	}
	return nil
}

// CheckRateLimit checks the per-key sliding-window rate limit for keyID.
func (s *Server) CheckRateLimit(keyID string, limitPerMin int) RateLimitDecision {
	if limitPerMin <= 0 {
		limitPerMin = s.rateLimitPerMin
	}
	return s.limiter.Allow(keyID, limitPerMin)
}

// ListTools returns registered tool definitions sorted deterministically by name.
func (s *Server) ListTools() []ToolDefinition {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ToolDefinition, 0, len(s.tools))
	for _, t := range s.tools {
		out = append(out, t.Def)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// HandleBytes parses and dispatches one JSON-RPC 2.0 MCP request envelope.
func (s *Server) HandleBytes(ctx context.Context, caller Caller, raw []byte) *Response {
	req, id, hasID, errResp := parseRequest(raw)
	if errResp != nil {
		return errResp
	}

	switch req.Method {
	case "initialize":
		return okResponse(id, map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools":     map[string]any{},
				"resources": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    ServerName,
				"version": s.version,
			},
		}, false)
	case "notifications/initialized":
		return okResponse(id, map[string]any{}, !hasID)
	case "ping":
		return okResponse(id, map[string]any{}, false)
	case "tools/list":
		if !HasScope(caller.Scopes, ScopeRead) {
			return errorResponse(id, CodeForbidden, "MCP caller lacks required 'read' scope")
		}
		return okResponse(id, map[string]any{"tools": s.ListTools()}, false)
	case "tools/call":
		return s.handleToolsCall(ctx, caller, id, req.Params)
	case "resources/list":
		return s.handleResourcesList(caller, id, req.Params)
	case "resources/read":
		return s.handleResourcesRead(ctx, caller, id, req.Params)
	default:
		return errorResponse(id, CodeMethodNotFound, "unsupported MCP method")
	}
}

func (s *Server) handleToolsCall(ctx context.Context, caller Caller, id any, rawParams json.RawMessage) *Response {
	var params struct {
		Name      string         `json:"name"`
		Arguments map[string]any `json:"arguments"`
		Meta      map[string]any `json:"_meta"`
	}
	if err := decodeStrictJSON(rawParams, &params); err != nil {
		return errorResponse(id, CodeInvalidParams, "invalid tools/call params")
	}
	toolName := strings.TrimSpace(params.Name)
	if toolName == "" || hasControlChar(toolName) {
		return errorResponse(id, CodeInvalidParams, "tool name is required")
	}
	if params.Arguments == nil {
		params.Arguments = map[string]any{}
	}

	s.mu.RLock()
	tool, exists := s.tools[toolName]
	s.mu.RUnlock()
	if !exists {
		return errorResponse(id, CodeMethodNotFound, fmt.Sprintf("unknown or unregistered MCP tool: %s", toolName))
	}

	actor := cleanCallerActor(caller)
	if !HasScope(caller.Scopes, tool.RequiredScope) {
		_ = s.appendAudit(ctx, actor, "mcp.tool.denied", toolName, "denied", "MCP tool denied: insufficient scope", map[string]any{
			"tool":           toolName,
			"required_scope": tool.RequiredScope,
		})
		return errorResponse(id, CodeForbidden, fmt.Sprintf("MCP caller lacks required '%s' scope for tool '%s'", tool.RequiredScope, toolName))
	}

	projID := resolveCallerProjectID(caller, params.Arguments)
	execCtx, chkID, pendingOut, interceptErr := s.prepareToolExecution(ctx, caller, actor, projID, tool, params.Arguments)
	if interceptErr != nil {
		return errorResponse(id, interceptErr.Code, interceptErr.Message)
	}
	var (
		out     any
		isErr   bool
		execErr error
	)
	if pendingOut != nil {
		out = pendingOut
	} else {
		out, isErr, execErr = tool.Handler(execCtx, caller, params.Arguments)
	}
	if errors.Is(execErr, ErrForbiddenScope) {
		_ = s.appendAudit(ctx, actor, "mcp.tool.denied", toolName, "denied", "MCP tool action forbidden", map[string]any{"tool": toolName})
		return errorResponse(id, CodeForbidden, "requested tool action is forbidden for caller scope")
	}
	if errors.Is(execErr, ErrInvalidParams) {
		return errorResponse(id, CodeInvalidParams, "invalid tool arguments")
	}
	if execErr != nil {
		out = map[string]any{"ok": false, "error": "tool execution failed"}
		isErr = true
	}
	attachCheckpointID(out, chkID)

	knownSecrets, secretErr := s.resolveKnownSecrets(ctx)
	if secretErr != nil {
		return errorResponse(id, CodeInternalError, "failed to load secret scrubbing context")
	}
	scrubbedVal := ScrubValue(out, knownSecrets)
	encoded, err := json.MarshalIndent(scrubbedVal, "", "  ")
	if err != nil {
		return errorResponse(id, CodeInternalError, "failed to serialize tool result")
	}
	scrubbedText, _ := ScrubText(string(encoded), knownSecrets)
	if len(scrubbedText) > MaxToolOutputBytes {
		scrubbedText = scrubbedText[:MaxToolOutputBytes] + "\n...[truncated]"
	}

	status := "ok"
	if isErr {
		status = "error"
	}
	if audErr := s.appendAudit(ctx, actor, "mcp.tool.call", toolName, status, fmt.Sprintf("MCP tool %s executed", toolName), map[string]any{
		"tool":          toolName,
		"project_id":    projID,
		"read_only":     tool.Def.Annotations.ReadOnlyHint,
		"checkpoint_id": chkID,
	}); audErr != nil {
		return errorResponse(id, CodeInternalError, "audit log write failed")
	}

	return okResponse(id, CallToolResult{
		Content: []ToolContent{{Type: "text", Text: scrubbedText}},
		IsError: isErr,
	}, false)
}

func (s *Server) resolveKnownSecrets(ctx context.Context) ([]string, error) {
	if s.store == nil || s.secrets == nil {
		return nil, nil
	}
	scopes, err := s.store.ListVaultScopesByPurpose(ctx, PurposeProjectSecrets)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []string{}
	for _, scope := range scopes {
		keys, listErr := s.secrets.ListKeys(ctx, scope)
		if listErr != nil {
			return nil, listErr
		}
		for _, k := range keys {
			rec, recErr := s.store.GetVaultEntry(ctx, scope, k)
			if errors.Is(recErr, store.ErrNotFound) {
				continue
			}
			if recErr != nil || rec.Purpose != PurposeProjectSecrets {
				continue
			}
			plain, getErr := s.secrets.Get(ctx, PurposeProjectSecrets, scope, k)
			if errors.Is(getErr, store.ErrNotFound) {
				continue
			}
			if getErr != nil {
				return nil, getErr
			}
			trimmed := strings.TrimSpace(string(plain))
			clear(plain)
			if len(trimmed) >= minKnownSecretLen && !seen[trimmed] {
				seen[trimmed] = true
				out = append(out, trimmed)
			}
		}
	}
	return out, nil
}

func (s *Server) appendAudit(ctx context.Context, actor, action, target, status, summary string, details map[string]any) error {
	if s.audit == nil {
		return nil
	}
	_, err := s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    status,
		Summary:   summary,
		Details:   details,
	})
	return err
}

func cleanCallerActor(caller Caller) string {
	actor := strings.TrimSpace(caller.Actor)
	if actor == "" || hasControlChar(actor) {
		return "mcp:unknown"
	}
	if len(actor) > 80 {
		return actor[:80]
	}
	return actor
}

func resolveCallerProjectID(caller Caller, args map[string]any) string {
	if args != nil {
		if raw, ok := args["project_id"].(string); ok && strings.TrimSpace(raw) != "" {
			if ValidateProjectID(strings.TrimSpace(raw)) == nil {
				return strings.TrimSpace(raw)
			}
		}
	}
	if trimmed := strings.TrimSpace(caller.ProjectID); trimmed != "" && ValidateProjectID(trimmed) == nil {
		return trimmed
	}
	return DefaultProjectID
}
