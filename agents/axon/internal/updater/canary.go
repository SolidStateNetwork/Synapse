package updater

import (
	"fmt"
	"slices"
	"strings"
)

// CanaryBatch partitions a target fleet into a single mandatory canary node (R7)
// and the remaining fleet nodes gated on canary confirmation.
type CanaryBatch struct {
	CanaryNodeID   string   `json:"canary_node_id"`
	RemainingNodes []string `json:"remaining_nodes"`
}

// SelectCanaryBatch enforces deterministic single-canary-first selection across nodes.
// When canaryNodeID is non-empty, it must exist in nodes; when empty, the lexicographically
// first node ID is selected deterministically.
func SelectCanaryBatch(nodes []string, canaryNodeID string) (CanaryBatch, error) {
	seen := make(map[string]struct{}, len(nodes))
	unique := make([]string, 0, len(nodes))
	for _, raw := range nodes {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return CanaryBatch{}, ErrEmptyFleet
	}
	slices.Sort(unique)

	wantCanary := strings.TrimSpace(canaryNodeID)
	if wantCanary == "" {
		wantCanary = unique[0]
	} else if _, ok := seen[wantCanary]; !ok {
		return CanaryBatch{}, fmt.Errorf("%w: %q", ErrCanaryNotFound, wantCanary)
	}

	remaining := make([]string, 0, len(unique)-1)
	for _, id := range unique {
		if id != wantCanary {
			remaining = append(remaining, id)
		}
	}

	return CanaryBatch{
		CanaryNodeID:   wantCanary,
		RemainingNodes: remaining,
	}, nil
}

// CanProceedFleetRollout enforces R7 single-canary-first gating: fleet rollout is
// permitted strictly when the canary node confirmed a switched slot without rollback.
func CanProceedFleetRollout(canaryResult WatchdogResult) bool {
	if !canaryResult.Confirmed || canaryResult.RolledBack || canaryResult.NoPendingUpdate {
		return false
	}
	if canaryResult.FailedSlot != "" || canaryResult.RollbackReason != "" {
		return false
	}
	if err := ValidateSlot(canaryResult.ActiveSlot); err != nil {
		return false
	}
	if _, err := NormalizeSHA256Hex(canaryResult.ActiveSHA256); err != nil {
		return false
	}
	return true
}
