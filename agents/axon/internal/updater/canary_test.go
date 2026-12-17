package updater

import (
	"errors"
	"reflect"
	"testing"
)

func TestSelectCanaryBatch(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		nodes        []string
		canaryNodeID string
		wantBatch    CanaryBatch
		wantErr      error
	}{
		{
			name:         "explicit canary selected first with deterministic remaining nodes",
			nodes:        []string{"node-gamma", "node-alpha", "node-beta", "node-alpha"},
			canaryNodeID: "node-beta",
			wantBatch: CanaryBatch{
				CanaryNodeID:   "node-beta",
				RemainingNodes: []string{"node-alpha", "node-gamma"},
			},
		},
		{
			name:         "default deterministic canary when canaryNodeID is blank",
			nodes:        []string{" edge-02 ", "edge-01", "worker-01"},
			canaryNodeID: "",
			wantBatch: CanaryBatch{
				CanaryNodeID:   "edge-01",
				RemainingNodes: []string{"edge-02", "worker-01"},
			},
		},
		{
			name:         "single-node fleet leaves non-nil empty remaining slice",
			nodes:        []string{"solo-node"},
			canaryNodeID: "solo-node",
			wantBatch: CanaryBatch{
				CanaryNodeID:   "solo-node",
				RemainingNodes: []string{},
			},
		},
		{
			name:         "empty node list fails closed",
			nodes:        nil,
			canaryNodeID: "",
			wantErr:      ErrEmptyFleet,
		},
		{
			name:         "whitespace-only node list fails closed",
			nodes:        []string{"  ", "\t"},
			canaryNodeID: "",
			wantErr:      ErrEmptyFleet,
		},
		{
			name:         "requested canary absent from fleet fails closed",
			nodes:        []string{"node-a", "node-b"},
			canaryNodeID: "node-missing",
			wantErr:      ErrCanaryNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := SelectCanaryBatch(tt.nodes, tt.canaryNodeID)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("SelectCanaryBatch error = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("SelectCanaryBatch unexpected error: %v", err)
			}
			if got.RemainingNodes == nil {
				t.Fatalf("RemainingNodes slice must be initialized (non-nil)")
			}
			if !reflect.DeepEqual(got, tt.wantBatch) {
				t.Fatalf("SelectCanaryBatch = %+v, want %+v", got, tt.wantBatch)
			}
		})
	}
}

func TestCanProceedFleetRollout(t *testing.T) {
	t.Parallel()

	validSHA := testDigest("confirmed-canary-v3")

	tests := []struct {
		name   string
		result WatchdogResult
		want   bool
	}{
		{
			name: "confirmed active canary unlocks fleet rollout",
			result: WatchdogResult{
				Confirmed:     true,
				RolledBack:    false,
				ActiveSlot:    SlotB,
				ActiveVersion: "v3.0.0",
				ActiveSHA256:  validSHA,
			},
			want: true,
		},
		{
			name:   "zero value unconfirmed canary blocks fleet rollout",
			result: WatchdogResult{},
			want:   false,
		},
		{
			name: "rolled-back canary blocks fleet rollout",
			result: WatchdogResult{
				Confirmed:      false,
				RolledBack:     true,
				ActiveSlot:     SlotA,
				FailedSlot:     SlotB,
				ActiveSHA256:   validSHA,
				RollbackReason: "watchdog timeout",
			},
			want: false,
		},
		{
			name: "contradictory confirmed+rolled-back flags block fleet rollout",
			result: WatchdogResult{
				Confirmed:    true,
				RolledBack:   true,
				ActiveSlot:   SlotB,
				ActiveSHA256: validSHA,
			},
			want: false,
		},
		{
			name: "no-pending-update result without actual switch blocks fleet rollout",
			result: WatchdogResult{
				Confirmed:       true,
				NoPendingUpdate: true,
				ActiveSlot:      SlotA,
				ActiveSHA256:    validSHA,
			},
			want: false,
		},
		{
			name: "missing or invalid active SHA256 blocks fleet rollout",
			result: WatchdogResult{
				Confirmed:    true,
				ActiveSlot:   SlotB,
				ActiveSHA256: "short",
			},
			want: false,
		},
		{
			name: "invalid active slot blocks fleet rollout",
			result: WatchdogResult{
				Confirmed:    true,
				ActiveSlot:   "invalid",
				ActiveSHA256: validSHA,
			},
			want: false,
		},
		{
			name: "non-empty failed slot or rollback reason blocks fleet rollout",
			result: WatchdogResult{
				Confirmed:      true,
				ActiveSlot:     SlotB,
				FailedSlot:     SlotA,
				ActiveSHA256:   validSHA,
				RollbackReason: "residual error",
			},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := CanProceedFleetRollout(tt.result); got != tt.want {
				t.Fatalf("CanProceedFleetRollout(%+v) = %v, want %v", tt.result, got, tt.want)
			}
		})
	}
}
