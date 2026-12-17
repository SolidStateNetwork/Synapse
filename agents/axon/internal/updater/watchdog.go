package updater

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// DefaultWatchdogTimeout bounds the post-restart mTLS tunnel confirmation window.
	DefaultWatchdogTimeout = 30 * time.Second
	// DefaultWatchdogPollInterval separates transient TunnelProbe retry attempts.
	DefaultWatchdogPollInterval = 250 * time.Millisecond
)

// TunnelProbe checks whether the newly booted axon binary re-established a healthy
// outbound mTLS 1.3 + Yamux tunnel session to the Core Gateway.
type TunnelProbe interface {
	Probe(ctx context.Context) error
}

// TunnelProbeFunc adapts an ordinary function to TunnelProbe.
type TunnelProbeFunc func(ctx context.Context) error

// Probe calls f(ctx).
func (f TunnelProbeFunc) Probe(ctx context.Context) error {
	return f(ctx)
}

// WatchdogResult reports whether ConfirmOrRollback confirmed the newly switched
// binary slot or automatically rolled back to PreviousSlot.
type WatchdogResult struct {
	Confirmed       bool   `json:"confirmed"`
	RolledBack      bool   `json:"rolled_back"`
	NoPendingUpdate bool   `json:"no_pending_update,omitempty"`
	ActiveSlot      string `json:"active_slot"`
	FailedSlot      string `json:"failed_slot,omitempty"`
	ActiveVersion   string `json:"active_version"`
	ActiveSHA256    string `json:"active_sha256"`
	CheckpointID    string `json:"checkpoint_id,omitempty"`
	RollbackReason  string `json:"rollback_reason,omitempty"`
}

// ConfirmOrRollback runs after axon starts in a newly switched slot:
//   - If PendingConfirmation is false, it validates state consistency and returns Confirmed: true, NoPendingUpdate: true.
//   - Otherwise it polls probe until tunnel connectivity succeeds (persisting PendingConfirmation = false)
//     or until watchdogTimeout/context cancellation/ErrProbeFatal triggers automatic rollback to PreviousSlot.
func (m *Manager) ConfirmOrRollback(
	ctx context.Context,
	probe TunnelProbe,
	watchdogTimeout time.Duration,
) (WatchdogResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	st, err := m.loadVerifiedStateLocked()
	if err != nil {
		return WatchdogResult{}, err
	}

	if !st.PendingConfirmation {
		return WatchdogResult{
			Confirmed:       true,
			RolledBack:      false,
			NoPendingUpdate: true,
			ActiveSlot:      st.ActiveSlot,
			ActiveVersion:   st.ActiveVersion,
			ActiveSHA256:    st.ActiveSHA256,
			CheckpointID:    st.CheckpointID,
		}, nil
	}

	if probe == nil {
		return WatchdogResult{}, fmt.Errorf("%w: TunnelProbe must not be nil when confirmation is pending", ErrInvalidConfig)
	}
	if watchdogTimeout <= 0 {
		watchdogTimeout = DefaultWatchdogTimeout
	}

	probeCtx, cancel := context.WithTimeout(ctx, watchdogTimeout)
	defer cancel()

	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	var rollbackReason string
	for {
		probeErr := probe.Probe(probeCtx)
		if probeErr == nil {
			st.PendingConfirmation = false
			st.UpdatedAt = m.nowUTC().Format(time.RFC3339)
			if err := WriteStateAtomic(m.cfg.RootDir, st); err != nil {
				return WatchdogResult{}, err
			}
			return WatchdogResult{
				Confirmed:     true,
				RolledBack:    false,
				ActiveSlot:    st.ActiveSlot,
				ActiveVersion: st.ActiveVersion,
				ActiveSHA256:  st.ActiveSHA256,
				CheckpointID:  st.CheckpointID,
			}, nil
		}

		if errors.Is(probeErr, ErrProbeFatal) {
			rollbackReason = fmt.Sprintf("watchdog fatal tunnel probe failure: %v", probeErr)
			break
		}
		if probeCtx.Err() != nil {
			rollbackReason = fmt.Sprintf("watchdog timeout expired (%v): last probe error: %v", probeCtx.Err(), probeErr)
			break
		}

		if timer == nil {
			timer = time.NewTimer(m.cfg.PollInterval)
		} else {
			timer.Reset(m.cfg.PollInterval)
		}

		select {
		case <-probeCtx.Done():
			rollbackReason = fmt.Sprintf("watchdog timeout expired (%v): last probe error: %v", probeCtx.Err(), probeErr)
		case <-timer.C:
		}
		if rollbackReason != "" {
			break
		}
	}

	failedSlot := st.ActiveSlot
	rbRes, rbErr := m.rollbackLocked(ctx, rollbackReason, true)
	if rbErr != nil && rbRes.RestoredSlot == "" {
		return WatchdogResult{
			Confirmed:      false,
			RolledBack:     false,
			ActiveSlot:     st.ActiveSlot,
			FailedSlot:     failedSlot,
			ActiveVersion:  st.ActiveVersion,
			ActiveSHA256:   st.ActiveSHA256,
			CheckpointID:   st.CheckpointID,
			RollbackReason: rollbackReason,
		}, rbErr
	}

	return WatchdogResult{
		Confirmed:      false,
		RolledBack:     true,
		ActiveSlot:     rbRes.RestoredSlot,
		FailedSlot:     failedSlot,
		ActiveVersion:  rbRes.RestoredVer,
		ActiveSHA256:   rbRes.RestoredSHA256,
		CheckpointID:   st.CheckpointID,
		RollbackReason: rollbackReason,
	}, rbErr
}
