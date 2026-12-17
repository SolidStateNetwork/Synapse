package updater

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// RollbackResult summarizes a manual or watchdog-initiated slot rollback.
type RollbackResult struct {
	FromSlot       string `json:"from_slot"`
	RestoredSlot   string `json:"restored_slot"`
	RestoredSHA256 string `json:"restored_sha256"`
	RestoredVer    string `json:"restored_version"`
	Reason         string `json:"reason"`
}

// Rollback reverts the active pointer and persisted state to PreviousSlot, failing closed
// with ErrNoRollbackSlot if no verified previous slot binary exists.
func (m *Manager) Rollback(ctx context.Context, reason string) (RollbackResult, error) {
	if err := ctx.Err(); err != nil {
		return RollbackResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.rollbackLocked(ctx, reason, true)
}

func (m *Manager) rollbackLocked(ctx context.Context, reason string, triggerRestart bool) (RollbackResult, error) {
	st, err := ReadState(m.cfg.RootDir)
	if err != nil {
		return RollbackResult{}, err
	}
	if st.PreviousSlot == "" || st.PreviousSlot == st.ActiveSlot {
		return RollbackResult{}, fmt.Errorf("%w: previous_slot is empty", ErrNoRollbackSlot)
	}

	prevBin := slotBinPath(m.cfg.RootDir, st.PreviousSlot)
	prevDigest, err := ComputeFileSHA256(prevBin)
	if err != nil {
		return RollbackResult{}, fmt.Errorf("%w: previous slot %q binary unavailable: %w", ErrNoRollbackSlot, st.PreviousSlot, err)
	}
	if st.PreviousSHA256 != "" && !EqualSHA256Hex(prevDigest, st.PreviousSHA256) {
		return RollbackResult{}, fmt.Errorf(
			"%w: previous slot %q digest %s does not match expected %s",
			ErrCorruptState,
			st.PreviousSlot,
			prevDigest,
			st.PreviousSHA256,
		)
	}

	cleanReason := strings.TrimSpace(reason)
	if cleanReason == "" {
		cleanReason = "manual rollback"
	}
	restoredVer := strings.TrimSpace(st.PreviousVersion)
	if restoredVer == "" {
		restoredVer = "unknown"
	}

	if err := WriteCurrentPointer(m.cfg.RootDir, st.PreviousSlot, m.cfg.PointerMode); err != nil {
		return RollbackResult{}, err
	}
	restoredState := UpdateState{
		ActiveSlot:          st.PreviousSlot,
		PreviousSlot:        "",
		ActiveSHA256:        prevDigest,
		ActiveVersion:       restoredVer,
		PreviousSHA256:      "",
		PreviousVersion:     "",
		PendingConfirmation: false,
		CheckpointID:        st.CheckpointID,
		UpdatedAt:           m.nowUTC().Format(time.RFC3339),
		LastRollbackReason:  cleanReason,
	}
	if err := WriteStateAtomic(m.cfg.RootDir, restoredState); err != nil {
		return RollbackResult{}, err
	}

	res := RollbackResult{
		FromSlot:       st.ActiveSlot,
		RestoredSlot:   st.PreviousSlot,
		RestoredSHA256: prevDigest,
		RestoredVer:    restoredVer,
		Reason:         cleanReason,
	}

	if triggerRestart && m.cfg.RestartTrigger != nil {
		restartCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultValidatorTimeout)
		defer cancel()
		if rErr := m.cfg.RestartTrigger.TriggerRestart(restartCtx, res.RestoredSlot, res.RestoredVer); rErr != nil {
			return res, fmt.Errorf("rollback pointer restored to slot %s, but restart trigger failed: %w", res.RestoredSlot, rErr)
		}
	}

	return res, nil
}
