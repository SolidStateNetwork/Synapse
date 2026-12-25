package mcp

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/aisvc"
	"github.com/SolidStateNetwork/Synapse/internal/alertsvc"
	"github.com/SolidStateNetwork/Synapse/internal/projects"
)

// SecretMutator extends SecretStore with write/delete methods satisfied by *vault.Vault.
type SecretMutator interface {
	Set(ctx context.Context, purpose, scope, key string, plaintext []byte) error
	Delete(ctx context.Context, scope, key string) error
}

// AlertManager matches *alertsvc.Service for native core_manage_alerts execution.
type AlertManager interface {
	ListRules(context.Context) ([]alertsvc.Rule, error)
	ListIncidents(ctx context.Context, stateFilter string, limit int) ([]alertsvc.Incident, error)
	ListChannelStatuses(context.Context) ([]alertsvc.ChannelStatus, error)
	CreateRule(ctx context.Context, actor string, in alertsvc.RuleInput) (alertsvc.Rule, error)
	HandleEvent(ctx context.Context, in alertsvc.EventInput) (alertsvc.HandleResult, error)
}

// MCPKeyManager matches *aisvc.Service for native admin-only core_manage_mcp_keys execution.
type MCPKeyManager interface {
	ListMCPKeys(context.Context) ([]aisvc.MCPKeyMetadata, error)
	CreateMCPKey(ctx context.Context, actor, label string, scopes []string, expiresAt string) (aisvc.CreatedMCPKey, error)
	RevokeMCPKey(ctx context.Context, actor, id string) error
}

// ProjectCreator extends ProjectLister with native project creation satisfied by *projects.Service.
type ProjectCreator interface {
	Create(ctx context.Context, actor string, in projects.CreateInput) (projects.Project, error)
}

// BridgeRequest carries validated, checkpointed arguments to an optional P6/P7 mutation bridge.
type BridgeRequest struct {
	Tool          string         `json:"tool"`
	ProjectID     string         `json:"project_id"`
	Actor         string         `json:"actor"`
	CheckpointID  string         `json:"checkpoint_id"`
	DeferredPhase string         `json:"deferred_phase"`
	Arguments     map[string]any `json:"arguments"`
}

// MutationBridge optionally executes deferred P6/P7 mutating tools after Core guardrails pass.
type MutationBridge interface {
	Invoke(ctx context.Context, req BridgeRequest) (any, error)
}

// ErrBridgeUnavailable signals that a tool has no local Go handler and no remote Muscle bridge.
var ErrBridgeUnavailable = errors.New("mcp: remote muscle bridge unavailable")

var (
	secretKeyPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	cartridgeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	slugNonAlnum       = regexp.MustCompile(`[^a-z0-9]+`)
)

func (s *Server) registerCoreMutatingTools() {
	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_manage_approvals",
		Description: "Lists pending TIER_3_SUPERVISED tool approvals or approves/rejects a pending approval request.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":      map[string]any{"type": "string", "enum": []string{"list", "approve", "reject"}},
				"approval_id": map[string]any{"type": "string"},
			},
		},
		Annotations: ToolAnnotations{Title: "Manage Tier-3 Supervised Execution Approvals", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false},
	}, ScopeExecute, s.toolCoreManageApprovals)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_manage_checkpoint",
		Description: "Manages Pre-Flight Time-Machine Checkpoints (list, inspect, create, rollback).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":        map[string]any{"type": "string", "enum": []string{"list", "inspect", "create", "rollback"}},
				"node_id":       map[string]any{"type": "string"},
				"checkpoint_id": map[string]any{"type": "string"},
				"title":         map[string]any{"type": "string"},
				"summary":       map[string]any{"type": "string"},
			},
		},
		Annotations: ToolAnnotations{Title: "Manage Time-Machine Server Checkpoints", ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: false},
	}, ScopeExecute, s.toolCoreManageCheckpoint)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_manage_alerts",
		Description: "Manages Watchdog Alert Rules & Multi-Channel Webhooks (inspect, configure, test_alert, evaluate).",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":        map[string]any{"type": "string", "enum": []string{"inspect", "configure", "test_alert", "evaluate"}},
				"enabled":       map[string]any{"type": "boolean"},
				"cpu_threshold": map[string]any{"type": "integer"},
				"ram_threshold": map[string]any{"type": "integer"},
				"title":         map[string]any{"type": "string"},
				"message":       map[string]any{"type": "string"},
				"severity":      map[string]any{"type": "string", "enum": []string{"INFO", "WARNING", "CRITICAL"}},
			},
		},
		Annotations: ToolAnnotations{Title: "Manage Watchdog Alert Rules & Webhooks", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: true},
	}, ScopeExecute, s.toolCoreManageAlerts)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_manage_mcp_keys",
		Description: "Lists, creates (with SHA-256 hashing and read/execute/admin scopes), or revokes External AI / MCP API tokens.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action": map[string]any{"type": "string", "enum": []string{"list", "create", "revoke"}},
				"name":   map[string]any{"type": "string"},
				"scopes": map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"read", "execute", "admin"}}},
				"key_id": map[string]any{"type": "string"},
			},
		},
		Annotations: ToolAnnotations{Title: "Manage External AI / MCP API Keys", ReadOnlyHint: false, DestructiveHint: true, IdempotentHint: false, OpenWorldHint: false},
	}, ScopeAdmin, s.toolCoreManageMCPKeys)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_manage_projects",
		Description: "Lists all Synapse project workspaces, creates a new project workspace, toggles planning_only mode, or retrieves recent Audit trail entries.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":        map[string]any{"type": "string", "enum": []string{"list", "create", "set_planning_only", "audit_trail"}},
				"name":          map[string]any{"type": "string"},
				"planning_only": map[string]any{"type": "boolean"},
				"limit":         map[string]any{"type": "integer"},
			},
		},
		Annotations: ToolAnnotations{Title: "Manage Multi-Project Workspaces & Audit Trail", ReadOnlyHint: false, DestructiveHint: false, IdempotentHint: true, OpenWorldHint: false},
	}, ScopeExecute, s.toolCoreManageProjects)

	s.registerVaultMutatingTools()
}

func (s *Server) toolCoreManageApprovals(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	action, err := optionalStringArg(args, "action")
	if err != nil || action == "" {
		return nil, true, ErrInvalidParams
	}
	projID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	actor := cleanCallerActor(caller)
	switch action {
	case "list":
		return map[string]any{"ok": true, "approvals": s.approvals.List(projID)}, false, nil
	case "approve", "reject":
		if !HasScope(caller.Scopes, ScopeAdmin) {
			return nil, true, ErrForbiddenScope
		}
		aprID, idErr := optionalStringArg(args, "approval_id")
		if idErr != nil || aprID == "" {
			return nil, true, ErrInvalidParams
		}
		var (
			rec    ApprovalRecord
			decErr error
		)
		if action == "approve" {
			rec, decErr = s.approvals.ApproveForProject(aprID, projID, actor)
		} else {
			rec, decErr = s.approvals.RejectForProject(aprID, projID, actor)
		}
		if decErr != nil {
			return map[string]any{"ok": false, "error": decErr.Error()}, true, nil
		}
		_ = s.appendAudit(ctx, actor, "mcp.approval."+action, rec.ID, "ok", "Admin "+action+"d Tier-3 request", map[string]any{
			"approval_id": rec.ID,
			"tool":        rec.Tool,
			"status":      rec.Status,
		})
		return map[string]any{"ok": true, "approval_id": rec.ID, "status": rec.Status, "tool": rec.Tool}, false, nil
	default:
		return nil, true, ErrInvalidParams
	}
}

func (s *Server) toolCoreManageCheckpoint(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	action, err := optionalStringArg(args, "action")
	if err != nil || action == "" {
		return nil, true, ErrInvalidParams
	}
	projID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	switch action {
	case "list":
		return map[string]any{"ok": true, "checkpoints": s.checkpoints.List(projID)}, false, nil
	case "inspect":
		id, idErr := optionalStringArg(args, "checkpoint_id")
		if idErr != nil || id == "" {
			return nil, true, ErrInvalidParams
		}
		chk, ok := s.checkpoints.Get(id)
		if !ok {
			return map[string]any{"ok": false, "error": "checkpoint not found"}, true, nil
		}
		return map[string]any{"ok": true, "checkpoint": chk}, false, nil
	case "create":
		title, _ := optionalStringArg(args, "title")
		summary, _ := optionalStringArg(args, "summary")
		knownSecrets, _ := s.resolveKnownSecrets(ctx)
		chk := s.checkpoints.Create(CheckpointInput{
			Tool:      "core_manage_checkpoint",
			ProjectID: projID,
			Actor:     cleanCallerActor(caller),
			Title:     title,
			Summary:   summary,
			Metadata:  args,
		}, knownSecrets)
		return map[string]any{"ok": true, "checkpoint_id": chk.ID, "checkpoint": chk}, false, nil
	case "rollback":
		id, idErr := optionalStringArg(args, "checkpoint_id")
		if idErr != nil || id == "" {
			return nil, true, ErrInvalidParams
		}
		chk, ok := s.checkpoints.MarkRolledBack(id)
		if !ok {
			return map[string]any{"ok": false, "error": "checkpoint not found"}, true, nil
		}
		return map[string]any{"ok": true, "checkpoint_id": chk.ID, "rolled_back": true}, false, nil
	default:
		return nil, true, ErrInvalidParams
	}
}

func (s *Server) toolCoreManageAlerts(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	action, err := optionalStringArg(args, "action")
	if err != nil || action == "" {
		return nil, true, ErrInvalidParams
	}
	if s.alerts == nil {
		return map[string]any{"ok": false, "status": "alerts_unavailable", "action": action}, true, nil
	}
	actor := cleanCallerActor(caller)
	switch action {
	case "inspect":
		rules, _ := s.alerts.ListRules(ctx)
		incidents, _ := s.alerts.ListIncidents(ctx, "", 20)
		channels, _ := s.alerts.ListChannelStatuses(ctx)
		return map[string]any{"ok": true, "rules": rules, "incidents": incidents, "channels": channels}, false, nil
	case "configure":
		enabled, _ := optionalBoolArg(args, "enabled")
		title, _ := optionalStringArg(args, "title")
		if title == "" {
			title = "MCP Watchdog Rule"
		}
		rule, rErr := s.alerts.CreateRule(ctx, actor, alertsvc.RuleInput{
			ID:      "mcp-rule-" + randomHexToken(4),
			Name:    title,
			Enabled: enabled,
		})
		if rErr != nil {
			return map[string]any{"ok": false, "error": rErr.Error()}, true, nil
		}
		return map[string]any{"ok": true, "rule": rule}, false, nil
	case "test_alert", "evaluate":
		sev, _ := optionalStringArg(args, "severity")
		if sev == "" {
			sev = "INFO"
		}
		res, hErr := s.alerts.HandleEvent(ctx, alertsvc.EventInput{
			Type:     "mcp.alert." + action,
			Severity: strings.ToLower(sev),
			EntityID: "core",
		})
		if hErr != nil {
			return map[string]any{"ok": false, "error": hErr.Error()}, true, nil
		}
		return map[string]any{"ok": true, "action": action, "result": res}, false, nil
	default:
		return nil, true, ErrInvalidParams
	}
}

func (s *Server) toolCoreManageMCPKeys(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	action, err := optionalStringArg(args, "action")
	if err != nil || action == "" {
		return nil, true, ErrInvalidParams
	}
	if s.mcpKeys == nil {
		return map[string]any{"ok": false, "status": "mcp_keys_unavailable", "action": action}, true, nil
	}
	actor := cleanCallerActor(caller)
	switch action {
	case "list":
		keys, lErr := s.mcpKeys.ListMCPKeys(ctx)
		if lErr != nil {
			return map[string]any{"ok": false, "error": "failed to list MCP keys"}, true, nil
		}
		return map[string]any{"ok": true, "keys": keys}, false, nil
	case "create":
		label, _ := optionalStringArg(args, "name")
		if label == "" {
			label = "MCP Client Key"
		}
		scopes := extractStringSlice(args["scopes"])
		if len(scopes) == 0 {
			scopes = []string{ScopeRead}
		}
		created, cErr := s.mcpKeys.CreateMCPKey(ctx, actor, label, scopes, "")
		if cErr != nil {
			return map[string]any{"ok": false, "error": "failed to create MCP key"}, true, nil
		}
		return map[string]any{"ok": true, "key": created.Key}, false, nil
	case "revoke":
		keyID, kErr := optionalStringArg(args, "key_id")
		if kErr != nil || keyID == "" {
			return nil, true, ErrInvalidParams
		}
		if rErr := s.mcpKeys.RevokeMCPKey(ctx, actor, keyID); rErr != nil {
			return map[string]any{"ok": false, "error": "failed to revoke MCP key"}, true, nil
		}
		return map[string]any{"ok": true, "revoked": true, "key_id": keyID}, false, nil
	default:
		return nil, true, ErrInvalidParams
	}
}

func (s *Server) toolCoreManageProjects(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	action, err := optionalStringArg(args, "action")
	if err != nil || action == "" {
		return nil, true, ErrInvalidParams
	}
	projID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	switch action {
	case "list":
		if s.projects == nil {
			return map[string]any{"ok": true, "projects": []any{}}, false, nil
		}
		list, lErr := s.projects.List(ctx)
		if lErr != nil {
			return map[string]any{"ok": false, "error": "failed to list projects"}, true, nil
		}
		return map[string]any{"ok": true, "projects": list}, false, nil
	case "create":
		name, nErr := optionalStringArg(args, "name")
		if nErr != nil || name == "" {
			return nil, true, ErrInvalidParams
		}
		creator, ok := s.projects.(ProjectCreator)
		if !ok {
			return map[string]any{"ok": false, "error": "project creation unavailable"}, true, nil
		}
		slug := strings.Trim(slugNonAlnum.ReplaceAllString(strings.ToLower(name), "-"), "-")
		if len(slug) < 3 {
			slug = "proj-" + randomHexToken(3)
		}
		proj, cErr := creator.Create(ctx, cleanCallerActor(caller), projects.CreateInput{ID: slug, Name: name})
		if cErr != nil {
			return map[string]any{"ok": false, "error": cErr.Error()}, true, nil
		}
		return map[string]any{"ok": true, "project": proj}, false, nil
	case "set_planning_only":
		flag, fErr := optionalBoolArg(args, "planning_only")
		if fErr != nil {
			return nil, true, ErrInvalidParams
		}
		if wErr := s.updateProjectStateField(projID, func(st map[string]any) { st["planning_only"] = flag }); wErr != nil {
			return map[string]any{"ok": false, "error": wErr.Error()}, true, nil
		}
		return map[string]any{"ok": true, "project_id": projID, "planning_only": flag}, false, nil
	case "audit_trail":
		limit, lErr := optionalIntArg(args, "limit", 20, 1, 100)
		if lErr != nil {
			return nil, true, ErrInvalidParams
		}
		if s.audit == nil {
			return map[string]any{"ok": true, "entries": []any{}}, false, nil
		}
		entries, aErr := s.audit.List(ctx, limit)
		if aErr != nil {
			return map[string]any{"ok": false, "error": "failed to read audit trail"}, true, nil
		}
		return map[string]any{"ok": true, "entries": entries}, false, nil
	default:
		return nil, true, ErrInvalidParams
	}
}
