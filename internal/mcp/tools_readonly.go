package mcp

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

const (
	defaultTailLines = 25
	maxTailLines     = 500
	maxTelemetryRows = 60
)

func readOnlyAnnotations(title string) ToolAnnotations {
	return ToolAnnotations{
		Title:           title,
		ReadOnlyHint:    true,
		DestructiveHint: false,
		IdempotentHint:  true,
		OpenWorldHint:   false,
	}
}

func (s *Server) registerReadOnlyTools() {
	_ = s.RegisterTool(ToolDefinition{
		Name:        "node_deep_search",
		Description: "Performs structured read-only searches and forensic inspections in 6 modes: content_grep, file_find, log_scan, process_and_port_map, sqlite_inspect, and security_forensics.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"node_id", "search_mode"},
			"properties": map[string]any{
				"node_id":       map[string]any{"type": "string"},
				"search_mode":   map[string]any{"type": "string", "enum": []string{"content_grep", "file_find", "log_scan", "process_and_port_map", "sqlite_inspect", "security_forensics"}},
				"query":         map[string]any{"type": "string"},
				"target_dir":    map[string]any{"type": "string"},
				"file_glob":     map[string]any{"type": "string"},
				"context_lines": map[string]any{"type": "integer", "default": 2},
			},
		},
		Annotations: readOnlyAnnotations("Run Senior DevOps Deep Forensic Search on Muscle"),
	}, ScopeRead, s.toolNodeDeepSearch)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_vault_search",
		Description: "Searches the Synapse Brain Vault (Architecture.md, Memory.md, Milestones.md, AGENTS.md, State.json services, Audit trail, Cartridges, and secret key names only).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query":      map[string]any{"type": "string"},
				"scope":      map[string]any{"type": "string", "enum": []string{"all", "architecture", "memory", "milestones", "agents", "services", "audit", "cartridges"}, "default": "all"},
				"project_id": map[string]any{"type": "string"},
			},
		},
		Annotations: readOnlyAnnotations("Search Brain Vault Documents, Audit & History"),
	}, ScopeRead, s.toolCoreVaultSearch)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_tail_service_logs",
		Description: "Retrieves secret-scrubbed live logs for a Docker container, systemd unit, service ID, or jailed workspace log file and highlights detected errors.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"service_id":     map[string]any{"type": "string"},
				"port":           map[string]any{"type": "integer"},
				"node_id":        map[string]any{"type": "string"},
				"container_name": map[string]any{"type": "string"},
				"unit_name":      map[string]any{"type": "string"},
				"lines":          map[string]any{"type": "integer", "default": defaultTailLines},
			},
		},
		Annotations: readOnlyAnnotations("Tail Live Service & Container Logs on Muscle"),
	}, ScopeRead, s.toolCoreTailServiceLogs)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_get_node_telemetry_history",
		Description: "Returns up to 60 persisted telemetry history samples (CPU, RAM, and Disk) for a managed node.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"node_id": map[string]any{"type": "string"},
			},
		},
		Annotations: readOnlyAnnotations("Get 60-Sample Node Telemetry History"),
	}, ScopeRead, s.toolCoreGetNodeTelemetryHistory)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_system_ota_status",
		Description: "Returns Go Core version, runtime, binary SHA-256 status, module states, and optional node inventory summary.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"inspect_nodes": map[string]any{"type": "boolean"},
			},
		},
		Annotations: readOnlyAnnotations("Inspect OTA System Update & Binary SHA-256 Status"),
	}, ScopeRead, s.toolCoreSystemOTAStatus)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "core_run_platform_self_test",
		Description: "Executes the 6-stage non-destructive Synapse Go Core platform diagnostic self-test.",
		InputSchema: map[string]any{
			"type":     "object",
			"required": []string{"action"},
			"properties": map[string]any{
				"action":  map[string]any{"type": "string", "enum": []string{"self_test", "toggle_debug"}},
				"enabled": map[string]any{"type": "boolean"},
			},
		},
		Annotations: readOnlyAnnotations("Run 6-Stage Synapse Platform Diagnostic Self-Test"),
	}, ScopeRead, s.toolCorePlatformSelfTest)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "synapse_list_peers",
		Description: "List connected Axon Muscle peers, autonomy tiers, online states, and latest host telemetry.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project_id": map[string]any{"type": "string"},
			},
		},
		Annotations: readOnlyAnnotations("List Connected Axon Muscle Peers"),
	}, ScopeRead, s.toolSynapseListPeers)

	_ = s.RegisterTool(ToolDefinition{
		Name:        "synapse_get_project_state",
		Description: "Read sanitized Synapse Project Brain Vault state (State.json, Architecture.md, Memory.md, Milestones.md, AGENTS.md, secret key names only, audit chain status).",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"project_id": map[string]any{"type": "string"},
			},
		},
		Annotations: readOnlyAnnotations("Read Project Brain Vault State"),
	}, ScopeRead, s.toolSynapseGetProjectState)
}

func optionalStringArg(args map[string]any, key string) (string, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok || hasControlChar(s) {
		return "", ErrInvalidParams
	}
	return strings.TrimSpace(s), nil
}

func optionalIntArg(args map[string]any, key string, def, minVal, maxVal int) (int, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return def, nil
	}
	var val int
	switch v := raw.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, ErrInvalidParams
		}
		val = int(v)
	case int:
		val = v
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return 0, ErrInvalidParams
		}
		val = int(n)
	default:
		return 0, ErrInvalidParams
	}
	if val < minVal || val > maxVal {
		return 0, ErrInvalidParams
	}
	return val, nil
}

func optionalBoolArg(args map[string]any, key string) (bool, error) {
	raw, exists := args[key]
	if !exists || raw == nil {
		return false, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return false, ErrInvalidParams
	}
	return b, nil
}

func (s *Server) toolProjectID(caller Caller, args map[string]any) (string, error) {
	raw, err := optionalStringArg(args, "project_id")
	if err != nil {
		return "", err
	}
	if raw == "" {
		raw = strings.TrimSpace(caller.ProjectID)
	}
	if raw == "" {
		raw = DefaultProjectID
	}
	if err := ValidateProjectID(raw); err != nil {
		return "", err
	}
	return raw, nil
}

func (s *Server) collectSecretKeyNames(ctx context.Context, projectID string) []string {
	if s.secrets == nil {
		return []string{}
	}
	seen := map[string]bool{}
	keys := []string{}
	scopes := []string{projectID}
	if s.store != nil {
		if extra, err := s.store.ListVaultScopesByPurpose(ctx, PurposeProjectSecrets); err == nil {
			scopes = append(scopes, extra...)
		}
	}
	for _, sc := range scopes {
		if sc == "" {
			continue
		}
		list, err := s.secrets.ListKeys(ctx, sc)
		if err != nil {
			continue
		}
		for _, k := range list {
			if k != "" && !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
	}
	sort.Strings(keys)
	return keys
}

func validateAllowedArgs(args map[string]any, allowed ...string) error {
	if len(args) == 0 {
		return nil
	}
	allowSet := make(map[string]struct{}, len(allowed))
	for _, k := range allowed {
		allowSet[k] = struct{}{}
	}
	for k := range args {
		if _, ok := allowSet[k]; !ok {
			return ErrInvalidParams
		}
	}
	return nil
}

func (s *Server) toolSynapseListPeers(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "project_id"); err != nil {
		return nil, true, err
	}
	projectID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	type peerEntry struct {
		NodeID     string `json:"node_id"`
		Tier       string `json:"tier"`
		Online     bool   `json:"online"`
		Source     string `json:"source"`
		CPUPercent any    `json:"cpu_percent,omitempty"`
		RAMPercent any    `json:"ram_percent,omitempty"`
	}
	byID := map[string]peerEntry{}
	if s.nodes != nil {
		for _, n := range s.nodes.SnapshotNodes() {
			tier := string(n.Tier)
			if tier == "" {
				tier = string(tunnelv1.Tier2WorkspaceJail)
			}
			byID[n.NodeID] = peerEntry{NodeID: n.NodeID, Tier: tier, Online: n.Online, Source: "live_hub"}
		}
	}
	if s.store != nil {
		if stored, listErr := s.store.ListNodes(ctx); listErr == nil {
			for _, sn := range stored {
				if _, ok := byID[sn.NodeID]; ok {
					continue
				}
				tier := sn.Tier
				if tier == "" {
					tier = string(tunnelv1.Tier2WorkspaceJail)
				}
				byID[sn.NodeID] = peerEntry{NodeID: sn.NodeID, Tier: tier, Online: sn.Online, Source: "store"}
			}
		}
	}
	if s.health != nil {
		if hosts, hErr := s.health.LatestHosts(ctx); hErr == nil {
			for _, h := range hosts {
				entry := byID[h.NodeID]
				entry.NodeID = h.NodeID
				if entry.Tier == "" {
					entry.Tier = string(tunnelv1.Tier2WorkspaceJail)
				}
				if entry.Source == "" {
					entry.Source = "health_metrics"
				}
				entry.Online = entry.Online || h.Online
				entry.CPUPercent = h.CPUPercent
				entry.RAMPercent = h.RAMPercent
				byID[h.NodeID] = entry
			}
		}
	}
	peers := make([]peerEntry, 0, len(byID))
	for _, p := range byID {
		peers = append(peers, p)
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].NodeID < peers[j].NodeID })

	assigned := []any{}
	if raw, exists, rErr := readJailedProjectFile(s.dataDir, projectID, "State.json"); rErr == nil && exists {
		var parsed map[string]any
		if json.Unmarshal(raw, &parsed) == nil {
			if list, ok := parsed["assigned_nodes"].([]any); ok {
				assigned = list
			}
		}
	}
	return map[string]any{
		"project_id":     projectID,
		"peers":          peers,
		"gateway_nodes":  peers,
		"assigned_nodes": assigned,
	}, false, nil
}

func (s *Server) toolSynapseGetProjectState(ctx context.Context, caller Caller, args map[string]any) (any, bool, error) {
	if err := validateAllowedArgs(args, "project_id"); err != nil {
		return nil, true, err
	}
	projectID, err := s.toolProjectID(caller, args)
	if err != nil {
		return nil, true, err
	}
	stateText, err := s.readResourceText(ctx, projectID, "State.json", nil)
	if err != nil {
		return nil, true, err
	}
	var stateObj map[string]any
	_ = json.Unmarshal([]byte(stateText), &stateObj)
	if stateObj == nil {
		stateObj = map[string]any{"project_id": projectID}
	}
	readDoc := func(name string) string {
		txt, _ := s.readResourceText(ctx, projectID, name, nil)
		return txt
	}
	visibility := "private"
	if v, ok := stateObj["visibility"].(string); ok && (v == "public" || v == "private") {
		visibility = v
	}
	var auditChain any = map[string]any{"valid": false, "status": "unavailable"}
	if s.audit != nil {
		if rep, verErr := s.audit.Verify(ctx); verErr == nil && rep != nil {
			auditChain = rep
		}
	}
	return map[string]any{
		"project_id":           projectID,
		"visibility":           visibility,
		"state":                stateObj,
		"architecture_md":      readDoc("Architecture.md"),
		"memory_md":            readDoc("Memory.md"),
		"milestones_md":        readDoc("Milestones.md"),
		"agents_md":            readDoc("AGENTS.md"),
		"secret_keys":          s.collectSecretKeyNames(ctx, projectID),
		"audit_chain":          auditChain,
		"available_cartridges": s.listCartridgeNames(),
	}, false, nil
}
