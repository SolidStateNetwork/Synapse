package hub

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

// SnapshotNodes returns a read-only, deterministically sorted snapshot of all known Axon nodes,
// combining live mTLS/Yamux sessions in memory with persisted node assignments and telemetry
// discovered across project vaults under VaultRoot. Live connected sessions take precedence.
func (h *Hub) SnapshotNodes() []NodeSummary {
	byID := make(map[string]NodeSummary)

	if h.VaultRoot != "" {
		h.vaultMu.Lock()
		entries, err := os.ReadDir(h.VaultRoot)
		if err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				statePath := filepath.Join(h.VaultRoot, entry.Name(), "State.json")
				state := readStateJsonWithBackup(statePath)
				if state == nil {
					continue
				}
				telemetryByNode := parseVaultTelemetryMap(state["telemetry"])
				assigned, _ := state["assigned_nodes"].([]any)
				for _, item := range assigned {
					m, ok := item.(map[string]any)
					if !ok {
						continue
					}
					nodeID, _ := m["node_id"].(string)
					nodeID = strings.TrimSpace(nodeID)
					if nodeID == "" {
						continue
					}
					if _, exists := byID[nodeID]; exists {
						continue
					}
					tierStr, _ := m["tier"].(string)
					tier := tunnelv1.AutonomyTier(strings.TrimSpace(tierStr))
					if tier == "" {
						tier = tunnelv1.Tier2WorkspaceJail
					}
					online, _ := m["online"].(bool)
					byID[nodeID] = NodeSummary{
						NodeID:        nodeID,
						Tier:          tier,
						Online:        online,
						LastHeartbeat: telemetryByNode[nodeID],
					}
				}
			}
		}
		h.vaultMu.Unlock()
	}

	for _, live := range h.ListNodes() {
		byID[live.NodeID] = live
	}

	out := make([]NodeSummary, 0, len(byID))
	for _, summary := range byID {
		out = append(out, summary)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].NodeID < out[j].NodeID
	})
	return out
}

func parseVaultTelemetryMap(raw any) map[string]*tunnelv1.NodeHeartbeat {
	out := make(map[string]*tunnelv1.NodeHeartbeat)
	m, ok := raw.(map[string]any)
	if !ok {
		return out
	}
	for nodeID, val := range m {
		if val == nil {
			continue
		}
		encoded, err := json.Marshal(val)
		if err != nil {
			continue
		}
		var hb tunnelv1.NodeHeartbeat
		if json.Unmarshal(encoded, &hb) == nil {
			out[nodeID] = &hb
		}
	}
	return out
}
