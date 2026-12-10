package hub

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tunnelv1 "github.com/SolidStateNetwork/Synapse/proto"
)

func TestSnapshotNodesCombinesVaultAndLiveSessions(t *testing.T) {
	vaultRoot := t.TempDir()
	h := NewHub(vaultRoot)

	if got := h.SnapshotNodes(); len(got) != 0 {
		t.Fatalf("expected empty snapshot on empty vault, got %d", len(got))
	}

	// Write a vault project with two assigned nodes (one with telemetry, one minimal) plus malformed entries
	projDir := filepath.Join(vaultRoot, "proj-alpha")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(vaultRoot, "not-a-dir.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyProjDir := filepath.Join(vaultRoot, "proj-empty")
	if err := os.MkdirAll(emptyProjDir, 0o755); err != nil {
		t.Fatal(err)
	}

	stateJSON := `{
  "project_id": "proj-alpha",
  "assigned_nodes": [
    "invalid-entry",
    {"node_id": "   "},
    {"node_id": "node-b", "tier": "", "online": false},
    {"node_id": "node-b", "tier": "TIER_1_UNLEASHED", "online": true},
    {"node_id": "node-a", "tier": "TIER_3_SUPERVISED", "online": true}
  ],
  "telemetry": {
    "node-a": {"hostname": "alpha-host", "cpu_percent": 12.5},
    "nil-node": null
  }
}`
	if err := os.WriteFile(filepath.Join(projDir, "State.json"), []byte(stateJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	snap := h.SnapshotNodes()
	if len(snap) != 2 {
		t.Fatalf("expected 2 nodes from vault snapshot, got %d", len(snap))
	}
	if snap[0].NodeID != "node-a" || snap[0].Tier != tunnelv1.Tier3Supervised || !snap[0].Online {
		t.Fatalf("unexpected node-a snapshot: %+v", snap[0])
	}
	if snap[0].LastHeartbeat == nil || snap[0].LastHeartbeat.Hostname != "alpha-host" {
		t.Fatalf("expected telemetry heartbeat for node-a, got %+v", snap[0].LastHeartbeat)
	}
	if snap[1].NodeID != "node-b" || snap[1].Tier != tunnelv1.Tier2WorkspaceJail || snap[1].Online {
		t.Fatalf("unexpected node-b snapshot: %+v", snap[1])
	}

	// Inject a live entry for node-b and confirm live session data overrides vault state
	h.mu.Lock()
	h.nodes["node-b"] = &ConnectedNode{
		NodeID:      "node-b",
		Tier:        tunnelv1.Tier1Unleashed,
		RemoteAddr:  "127.0.0.1:54321",
		ConnectedAt: time.Now().UTC(),
	}
	h.mu.Unlock()

	snap2 := h.SnapshotNodes()
	if len(snap2) != 2 || snap2[1].RemoteAddr != "127.0.0.1:54321" || snap2[1].Tier != tunnelv1.Tier1Unleashed {
		t.Fatalf("expected live session override on node-b, got %+v", snap2)
	}
}
