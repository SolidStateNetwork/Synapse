package mcp

import (
	"context"
	"errors"
	"slices"
)

type bridgedToolSpec struct {
	name          string
	title         string
	description   string
	requiredScope string
	deferredPhase string
	destructive   bool
	idempotent    bool
	openWorld     bool
	inputSchema   map[string]any
	adminActions  []string
}

var opsToolAdminActions = map[string][]string{
	"core_manage_backup":       {"create", "restore", "delete"},
	"core_intrusion_scan":      {"block_ip"},
	"core_manage_blueprint":    {"deploy", "undeploy"},
	"core_manage_domain_tls":   {"bind", "unbind"},
	"core_manage_playbooks":    {"upsert", "delete", "run_dag", "create_custom_cartridge", "delete_custom_cartridge"},
	"core_cluster_canary_exec": {"canary_rollout"},
}

func (s *Server) registerOpsMutatingTools() {
	specs := []bridgedToolSpec{
		{
			name: "core_register_service", title: "Register Live-Preview Service Endpoint",
			description:   "Registers, updates, or removes a service running on a Connector in State.json.",
			requiredScope: ScopeExecute, deferredPhase: "P6", idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"service_id", "node_id"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"upsert", "remove"}}, "service_id": map[string]any{"type": "string"}, "node_id": map[string]any{"type": "string"}, "port": map[string]any{"type": "integer"}}},
		},
		{
			name: "node_pty_exec", title: "Execute Command in Persistent Stateful PTY",
			description:   "Executes a shell command in a persistent PTY session on an assigned Connector.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, openWorld: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"node_id", "session_id", "command"}, "properties": map[string]any{"node_id": map[string]any{"type": "string"}, "session_id": map[string]any{"type": "string"}, "command": map[string]any{"type": "string"}}},
		},
		{
			name: "node_fs_operation", title: "Execute Remote Atomic Filesystem Operation",
			description:   "Direct, atomic filesystem operations on a Connector over the mTLS stream.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"node_id", "operation", "path"}, "properties": map[string]any{"node_id": map[string]any{"type": "string"}, "operation": map[string]any{"type": "string", "enum": []string{"read_file", "write_file", "apply_unified_diff", "list_dir", "stat", "delete"}}, "path": map[string]any{"type": "string"}}},
		},
		{
			name: "core_link_peers", title: "Manage Inter-Node Peer Mesh Links",
			description:   "Creates or removes a secure Peer-to-Peer Mesh Tunnel between two Muscle Nodes.",
			requiredScope: ScopeExecute, deferredPhase: "P6", idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"source_node_id", "target_node_id", "remote_port"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"upsert", "remove"}}, "source_node_id": map[string]any{"type": "string"}, "target_node_id": map[string]any{"type": "string"}, "remote_port": map[string]any{"type": "integer"}}},
		},
		{
			name: "node_firewall_control", title: "Control Synapse Firewall & Port-Shield on Muscle",
			description:   "Inspects or configures the Synapse Firewall & Port-Shield on a Linux Muscle server with Anti-Lockout.",
			requiredScope: ScopeAdmin, deferredPhase: "P6", destructive: true, idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"node_id": map[string]any{"type": "string"}, "action": map[string]any{"type": "string", "enum": []string{"inspect", "set_profile", "shield_port", "unshield_port", "add_ip_rule", "remove_ip_rule"}}}},
		},
		{
			name: "core_deploy_git_stack", title: "Deploy GitOps Repository Stack on Muscle",
			description:   "Clones or pulls a Git repository onto a Linux Muscle server and executes docker compose up -d --build.",
			requiredScope: ScopeAdmin, deferredPhase: "P6", destructive: true, openWorld: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"name", "repo_url", "port"}, "properties": map[string]any{"name": map[string]any{"type": "string"}, "repo_url": map[string]any{"type": "string"}, "port": map[string]any{"type": "integer"}, "compose_path": map[string]any{"type": "string"}}},
		},
		{
			name: "core_delete_git_stack", title: "Tear Down Deployed GitOps Stack on Muscle",
			description:   "Tears down a deployed GitOps stack on a Muscle node and removes it from project state.",
			requiredScope: ScopeAdmin, deferredPhase: "P6", destructive: true, idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"stack_id"}, "properties": map[string]any{"stack_id": map[string]any{"type": "string"}}},
		},
		{
			name: "core_run_due_cron_jobs", title: "Evaluate and Execute Due Cron-Runbooks",
			description:   "Evaluates enabled Cron-Runbooks in the project and executes due jobs over the mTLS PTY tunnel.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, openWorld: true,
			inputSchema: map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "string"}, "force_all": map[string]any{"type": "boolean"}}},
		},
		{
			name: "core_manage_backup", title: "Manage AES-256-GCM Encrypted Offsite Backups",
			description:   "Manages AES-256-GCM encrypted Offsite Core Backups (list, create, restore, delete).",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true,
			adminActions: opsToolAdminActions["core_manage_backup"],
			inputSchema:  map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"list", "create", "restore", "delete"}}, "backup_id": map[string]any{"type": "string"}}},
		},
		{
			name: "core_intrusion_scan", title: "Scan Muscle SSH/Auth Logs for Brute-Force Intrusions",
			description:   "Scans Linux Muscle SSH/Auth logs for brute-force attacker IPs and optionally blocks an IP.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, idempotent: true,
			adminActions: opsToolAdminActions["core_intrusion_scan"],
			inputSchema:  map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"scan", "block_ip"}}, "node_id": map[string]any{"type": "string"}, "ip": map[string]any{"type": "string"}}},
		},
		{
			name: "core_hot_reload_service_code", title: "Inspect or Hot-Reload Microservice Code on Muscle",
			description:   "Inspects or hot-reloads the live source code of a running microservice on a Muscle node.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action", "port"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"inspect", "hot_reload"}}, "port": map[string]any{"type": "integer"}, "file_path": map[string]any{"type": "string"}}},
		},
		{
			name: "core_sqlite_studio", title: "Inspect & Query SQLite Databases on Muscle",
			description:   "Inspects SQLite database tables, executes custom SQL queries, or inserts rows on a Muscle node.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true,
			inputSchema: map[string]any{"type": "object", "properties": map[string]any{"node_id": map[string]any{"type": "string"}, "db_path": map[string]any{"type": "string"}, "table": map[string]any{"type": "string"}, "custom_sql": map[string]any{"type": "string"}}},
		},
		{
			name: "core_manage_cron_jobs", title: "Manage Scheduled Cron-Runbooks",
			description:   "Manages scheduled Cron-Runbooks (list, save, delete, run_now) on a Muscle node.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, idempotent: true, openWorld: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"list", "save", "delete", "run_now"}}, "id": map[string]any{"type": "string"}}},
		},
		{
			name: "core_manage_self_healing", title: "Manage Autonomous Self-Healing & Chaos Policies",
			description:   "Manages Autonomous Self-Healing policies and triggers service recovery or crash simulation.",
			requiredScope: ScopeExecute, deferredPhase: "P6", idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"inspect", "configure", "heal_now", "simulate_crash"}}}},
		},
		{
			name: "core_probe_service_mesh", title: "Probe Service Mesh Health & Deploy Custom Microservice",
			description:   "Probes live service HTTP/TCP health, measures mesh link latency, or deploys a custom microservice.",
			requiredScope: ScopeExecute, deferredPhase: "P6", idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"probe_service", "probe_link", "deploy_custom_service"}}}},
		},
		{
			name: "core_manage_blueprint", title: "Deploy or Undeploy Official 1-Click Stack Blueprints",
			description:   "Lists, deploys, or undeploys official 1-Click Stack Blueprints on a Muscle node.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, openWorld: true,
			adminActions: opsToolAdminActions["core_manage_blueprint"],
			inputSchema:  map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"list", "deploy", "undeploy"}}, "blueprint_id": map[string]any{"type": "string"}}},
		},
		{
			name: "core_manage_domain_tls", title: "Manage Custom Domain & Auto-TLS Reverse Proxy Bindings",
			description:   "Manages Custom Domain & Auto-TLS Reverse-Proxy bindings (list, bind, unbind).",
			requiredScope: ScopeExecute, deferredPhase: "P6", idempotent: true,
			adminActions: opsToolAdminActions["core_manage_domain_tls"],
			inputSchema:  map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"list", "bind", "unbind"}}, "domain": map[string]any{"type": "string"}}},
		},
		{
			name: "core_manage_firewall", title: "Manage Synapse Shield Firewall Policy",
			description:   "Manages Synapse Shield firewall policy on a Muscle node with automatic Pre-Flight Checkpoint.",
			requiredScope: ScopeAdmin, deferredPhase: "P6", destructive: true, idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"inspect", "toggle_port_shield", "apply_profile", "add_ip_rule", "remove_ip_rule"}}}},
		},
		{
			name: "core_manage_cluster_nodes", title: "Manage Muscle Cluster Nodes & Join Tokens",
			description:   "Lists live Muscle nodes, generates one-time CSR join tokens, or assigns/unassigns Muscle nodes.",
			requiredScope: ScopeAdmin, deferredPhase: "P6", idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"list", "create_join_token", "assign_node", "unassign_node"}}}},
		},
		{
			name: "core_manage_playbooks", title: "Manage Scheduled AI Playbooks & Custom Cartridges",
			description:   "Manages scheduled AI Playbooks and custom AI Rule Cartridges in the active project.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, idempotent: true,
			adminActions: opsToolAdminActions["core_manage_playbooks"],
			inputSchema:  map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"list", "upsert", "delete", "run_dag", "create_custom_cartridge", "delete_custom_cartridge"}}}},
		},
		{
			name: "core_invoke_service_action", title: "Invoke Service REST Endpoint or SQLite Query",
			description:   "Invokes an HTTP REST request via mTLS Reverse Proxy or executes a SQLite query on a Muscle node.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, openWorld: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"port", "method"}, "properties": map[string]any{"port": map[string]any{"type": "integer"}, "method": map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "DELETE", "SQL"}}, "path": map[string]any{"type": "string"}}},
		},
		{
			name: "core_manage_auth_and_ai", title: "Manage WebUI RBAC/2FA & AI Provider Endpoint",
			description:   "Inspects WebUI RBAC & 2FA protection status, revokes sessions, or configures the AI Provider endpoint.",
			requiredScope: ScopeAdmin, deferredPhase: "P7", idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"inspect_auth", "revoke_sessions", "configure_ai_endpoint"}}}},
		},
		{
			name: "core_manage_topology_bundle", title: "Export or Import Declarative Topology Bundle",
			description:   "Exports or imports the complete declarative project topology bundle with automatic Pre-Flight Checkpoint.",
			requiredScope: ScopeAdmin, deferredPhase: "P7", idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"export", "import"}}}},
		},
		{
			name: "core_cluster_canary_exec", title: "Execute Staged Multi-Node Canary Rollout",
			description:   "Executes a staged Multi-Node Canary Rollout or verifies fleet health across assigned Muscle nodes.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, openWorld: true,
			adminActions: opsToolAdminActions["core_cluster_canary_exec"],
			inputSchema:  map[string]any{"type": "object", "required": []string{"action"}, "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"canary_rollout", "verify_fleet_health"}}}},
		},
		{
			name: "synapse_create_join_token", title: "Generate Muscle Enrollment Join Token",
			description:   "Generates a one-time mTLS CSR join token and install/switch commands to enroll a Linux Muscle server.",
			requiredScope: ScopeAdmin, deferredPhase: "P6",
			inputSchema: map[string]any{"type": "object", "properties": map[string]any{"tier": map[string]any{"type": "string", "enum": []string{"TIER_1_UNLEASHED", "TIER_2_WORKSPACE_JAIL", "TIER_3_SUPERVISED"}}, "ttl_minutes": map[string]any{"type": "number"}}},
		},
		{
			name: "synapse_rollback_snapshot", title: "Rollback File to Pre-Write Snapshot",
			description:   "Restores a remote file on a Muscle peer to a previous pre-write snapshot ID.",
			requiredScope: ScopeExecute, deferredPhase: "P6", destructive: true, idempotent: true,
			inputSchema: map[string]any{"type": "object", "required": []string{"snapshot_id"}, "properties": map[string]any{"snapshot_id": map[string]any{"type": "string"}}},
		},
	}

	for _, spec := range specs {
		sp := spec
		_ = s.RegisterTool(ToolDefinition{
			Name:        sp.name,
			Description: sp.description,
			InputSchema: sp.inputSchema,
			Annotations: ToolAnnotations{
				Title:           sp.title,
				ReadOnlyHint:    false,
				DestructiveHint: sp.destructive,
				IdempotentHint:  sp.idempotent,
				OpenWorldHint:   sp.openWorld,
			},
		}, sp.requiredScope, func(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
			if len(sp.adminActions) > 0 {
				act, actErr := optionalStringArg(args, "action")
				if actErr != nil {
					return nil, true, ErrInvalidParams
				}
				if slices.Contains(sp.adminActions, act) && !HasScope(caller.Scopes, ScopeAdmin) {
					return nil, true, ErrForbiddenScope
				}
			}
			return s.invokeBridge(ctx, caller, sp.name, sp.deferredPhase, args)
		})
	}
}

func (s *Server) invokeBridge(
	ctx context.Context,
	caller Caller,
	toolName string,
	deferredPhase string,
	args map[string]any,
) (any, bool, error) {
	projID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	chkID := checkpointIDFromContext(ctx)
	if s.bridge == nil {
		return map[string]any{
			"ok":             false,
			"status":         "bridge_unavailable",
			"deferred_phase": deferredPhase,
			"checkpoint_id":  chkID,
			"tool":           toolName,
		}, true, nil
	}
	res, invokeErr := s.bridge.Invoke(ctx, BridgeRequest{
		Tool:          toolName,
		ProjectID:     projID,
		Actor:         cleanCallerActor(caller),
		CheckpointID:  chkID,
		DeferredPhase: deferredPhase,
		Arguments:     args,
	})
	if invokeErr != nil {
		if errors.Is(invokeErr, ErrBridgeUnavailable) {
			return map[string]any{
				"ok":             false,
				"status":         "bridge_unavailable",
				"deferred_phase": deferredPhase,
				"checkpoint_id":  chkID,
				"tool":           toolName,
			}, true, nil
		}
		return map[string]any{
			"ok":            false,
			"status":        "bridge_error",
			"checkpoint_id": chkID,
			"tool":          toolName,
			"error":         invokeErr.Error(),
		}, true, nil
	}
	attachCheckpointID(res, chkID)
	return res, false, nil
}
