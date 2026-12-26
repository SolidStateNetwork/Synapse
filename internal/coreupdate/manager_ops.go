package coreupdate

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// Bootstrap seeds an initial A/B slot from binaryBytes, sets current, and persists state.
func (m *Manager) Bootstrap(_ context.Context, slot string, binaryBytes []byte, version, keyID string) (UpdateState, error) {
	if !isValidSlot(slot) {
		return UpdateState{}, fmt.Errorf("%w: invalid slot %q", ErrInvalidConfig, slot)
	}
	if len(binaryBytes) == 0 {
		return UpdateState{}, fmt.Errorf("%w: empty binary payload", ErrInvalidConfig)
	}
	if _, err := ParseSemVer(version); err != nil {
		return UpdateState{}, err
	}

	sum := sha256.Sum256(binaryBytes)
	shaHex := hex.EncodeToString(sum[:])

	var out UpdateState
	err := m.withLockedRoot(func(coreRoot *os.Root, now time.Time) error {
		randPart, err := randomHex(6)
		if err != nil {
			return err
		}
		tmpName := ".bootstrap-" + randPart + ".tmp"
		if err := writeFileAtomicInRoot(coreRoot, tmpName, binaryBytes, 0o600); err != nil {
			return err
		}
		if err := promoteTempInRoot(coreRoot, tmpName, slot); err != nil {
			_ = coreRoot.Remove(tmpName)
			return err
		}
		prevPtr, prevPtrErr := readCurrentPointer(coreRoot)
		if err := writeCurrentPointer(coreRoot, slot); err != nil {
			return err
		}
		out = UpdateState{
			Channel:       m.cfg.Channel,
			ActiveSlot:    slot,
			ActiveVersion: version,
			ActiveSHA256:  shaHex,
			ActiveKeyID:   truncateUTF8(keyID, maxKeyIDBytes),
			UpdatedAt:     now.Format(time.RFC3339),
		}
		if err := writeUpdateState(coreRoot, out); err != nil {
			if prevPtrErr == nil {
				_ = writeCurrentPointer(coreRoot, prevPtr)
			} else {
				_ = coreRoot.Remove(CurrentPointerName)
				_ = syncDir(coreRoot)
			}
			return err
		}
		return nil
	})
	return out, err
}

// BootstrapFromExecutable seeds an initial A/B slot by reading exePath from disk.
func (m *Manager) BootstrapFromExecutable(ctx context.Context, slot, exePath, version string) (UpdateState, error) {
	if strings.TrimSpace(exePath) == "" {
		return UpdateState{}, fmt.Errorf("%w: empty executable path", ErrInvalidConfig)
	}
	f, err := os.Open(exePath)
	if err != nil {
		return UpdateState{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return UpdateState{}, err
	}
	if !fi.Mode().IsRegular() {
		return UpdateState{}, fmt.Errorf("%w: executable path is not regular", ErrPathViolation)
	}
	data, err := io.ReadAll(io.LimitReader(f, m.cfg.MaxDownloadBytes+1))
	if err != nil {
		return UpdateState{}, err
	}
	if int64(len(data)) > m.cfg.MaxDownloadBytes {
		return UpdateState{}, fmt.Errorf("%w: executable exceeds %d bytes", ErrDownloadTooLarge, m.cfg.MaxDownloadBytes)
	}
	return m.Bootstrap(ctx, slot, data, version, "")
}

func verifyAndSwitchSlot(coreRoot *os.Root, activeSlot, targetSlot, expectedSHA, label string) error {
	if !isValidSlot(targetSlot) || targetSlot == activeSlot {
		return fmt.Errorf("%w: invalid %s slot transition", ErrCorruptState, label)
	}
	diskSHA, err := hashFileInSlot(coreRoot, targetSlot)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(diskSHA), []byte(expectedSHA)) != 1 {
		return fmt.Errorf("%w: %s slot %s digest changed", ErrChecksumMismatch, label, targetSlot)
	}
	return writeCurrentPointer(coreRoot, targetSlot)
}

// Apply re-verifies the staged binary SHA-256 on disk, flips current atomically,
// records previous_*, and sets PendingConfirmation to true.
func (m *Manager) Apply(_ context.Context) (ApplyResult, error) {
	var res ApplyResult
	err := m.withLockedRoot(func(coreRoot *os.Root, now time.Time) error {
		st, err := loadVerifiedStateLocked(coreRoot)
		if err != nil {
			return err
		}
		if st.PendingConfirmation {
			return ErrPendingConfirmation
		}
		if st.StagedSlot == "" {
			return ErrNoStagedUpdate
		}
		prevSlot := st.ActiveSlot
		if err := verifyAndSwitchSlot(coreRoot, st.ActiveSlot, st.StagedSlot, st.StagedSHA256, "staged"); err != nil {
			return err
		}

		st.PreviousSlot, st.PreviousVersion, st.PreviousSHA256, st.PreviousKeyID =
			st.ActiveSlot, st.ActiveVersion, st.ActiveSHA256, st.ActiveKeyID
		st.ActiveSlot, st.ActiveVersion, st.ActiveSHA256, st.ActiveKeyID =
			st.StagedSlot, st.StagedVersion, st.StagedSHA256, st.StagedKeyID
		st.StagedSlot, st.StagedVersion, st.StagedSHA256, st.StagedKeyID, st.StagedAt = "", "", "", "", ""
		st.PendingConfirmation = true
		st.UpdatedAt = now.Format(time.RFC3339)
		if err := writeUpdateState(coreRoot, st); err != nil {
			_ = writeCurrentPointer(coreRoot, prevSlot)
			return err
		}
		res = ApplyResult{
			ActiveSlot:    st.ActiveSlot,
			ActiveVersion: st.ActiveVersion,
			PreviousSlot:  st.PreviousSlot,
			State:         st,
		}
		return nil
	})
	return res, err
}

// Confirm clears PendingConfirmation after a healthy restart is observed.
func (m *Manager) Confirm(_ context.Context) (UpdateState, error) {
	var out UpdateState
	err := m.withLockedRoot(func(coreRoot *os.Root, now time.Time) error {
		st, err := loadVerifiedStateLocked(coreRoot)
		if err != nil {
			return err
		}
		if !st.PendingConfirmation {
			out = st
			return nil
		}
		st.PendingConfirmation = false
		st.UpdatedAt = now.Format(time.RFC3339)
		if err := writeUpdateState(coreRoot, st); err != nil {
			return err
		}
		out = st
		return nil
	})
	return out, err
}

func matchesExpectedActive(st UpdateState, expectedSlot, expectedVer, expectedSHA string) bool {
	return st.PendingConfirmation &&
		st.ActiveSlot == expectedSlot &&
		st.ActiveVersion == expectedVer &&
		subtle.ConstantTimeCompare([]byte(st.ActiveSHA256), []byte(expectedSHA)) == 1
}

func (m *Manager) confirmIfMatches(_ context.Context, expectedSlot, expectedVer, expectedSHA string) (UpdateState, error) {
	var out UpdateState
	err := m.withLockedRoot(func(coreRoot *os.Root, now time.Time) error {
		st, err := loadVerifiedStateLocked(coreRoot)
		if err != nil {
			return err
		}
		if !matchesExpectedActive(st, expectedSlot, expectedVer, expectedSHA) {
			return fmt.Errorf("%w: pending update state changed before confirm", ErrCorruptState)
		}
		st.PendingConfirmation = false
		st.UpdatedAt = now.Format(time.RFC3339)
		if err := writeUpdateState(coreRoot, st); err != nil {
			return err
		}
		out = st
		return nil
	})
	return out, err
}

func rollbackLoadedLocked(coreRoot *os.Root, now time.Time, st UpdateState, reason string) (RollbackResult, error) {
	if st.PreviousSlot == "" {
		return RollbackResult{}, ErrNoRollbackSlot
	}
	prevSlot := st.ActiveSlot
	if err := verifyAndSwitchSlot(coreRoot, st.ActiveSlot, st.PreviousSlot, st.PreviousSHA256, "previous"); err != nil {
		return RollbackResult{}, err
	}
	st.ActiveSlot, st.ActiveVersion, st.ActiveSHA256, st.ActiveKeyID =
		st.PreviousSlot, st.PreviousVersion, st.PreviousSHA256, st.PreviousKeyID
	st.PreviousSlot, st.PreviousVersion, st.PreviousSHA256, st.PreviousKeyID = "", "", "", ""
	st.StagedSlot, st.StagedVersion, st.StagedSHA256, st.StagedKeyID, st.StagedAt = "", "", "", "", ""
	st.PendingConfirmation = false
	st.LastRollbackReason = truncateUTF8(strings.TrimSpace(reason), maxRollbackReasonBytes)
	st.UpdatedAt = now.Format(time.RFC3339)
	if err := writeUpdateState(coreRoot, st); err != nil {
		_ = writeCurrentPointer(coreRoot, prevSlot)
		return RollbackResult{}, err
	}
	return RollbackResult{
		RestoredSlot:    st.ActiveSlot,
		RestoredVersion: st.ActiveVersion,
		Reason:          st.LastRollbackReason,
		State:           st,
	}, nil
}

func (m *Manager) rollbackIfMatches(_ context.Context, expectedSlot, expectedVer, expectedSHA, reason string) (RollbackResult, error) {
	var res RollbackResult
	err := m.withLockedRoot(func(coreRoot *os.Root, now time.Time) error {
		st, err := loadVerifiedStateLocked(coreRoot)
		if err != nil {
			return err
		}
		if !matchesExpectedActive(st, expectedSlot, expectedVer, expectedSHA) {
			return fmt.Errorf("%w: pending update state changed before rollback", ErrCorruptState)
		}
		var rErr error
		res, rErr = rollbackLoadedLocked(coreRoot, now, st, reason)
		return rErr
	})
	return res, err
}

// Rollback re-verifies the previous slot binary digest and swaps current back atomically.
func (m *Manager) Rollback(_ context.Context, reason string) (RollbackResult, error) {
	var res RollbackResult
	err := m.withLockedRoot(func(coreRoot *os.Root, now time.Time) error {
		st, err := loadVerifiedStateLocked(coreRoot)
		if err != nil {
			return err
		}
		var rErr error
		res, rErr = rollbackLoadedLocked(coreRoot, now, st, reason)
		return rErr
	})
	return res, err
}

// ConfirmOrRollback polls healthzURL until it reports status=="ok", service=="synapse-core",
// and version==active_version, confirming on success or auto-rolling back on failure/timeout.
func (m *Manager) ConfirmOrRollback(ctx context.Context, healthzURL string, timeout time.Duration) (WatchdogResult, error) {
	if timeout <= 0 {
		return WatchdogResult{}, fmt.Errorf("%w: watchdog timeout must be positive", ErrInvalidConfig)
	}
	st, err := m.Status()
	if err != nil {
		return WatchdogResult{}, err
	}
	if !st.PendingConfirmation {
		return WatchdogResult{
			Confirmed: true,
			Outcome:   "noop",
			State:     st,
		}, nil
	}

	expectedSlot, expectedVer, expectedSHA := st.ActiveSlot, st.ActiveVersion, st.ActiveSHA256
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var lastErr error
	attempts := 0
	for {
		attempts++
		lastErr = m.cfg.HealthProber.Probe(probeCtx, healthzURL, expectedVer)
		if lastErr == nil {
			confirmed, cErr := m.confirmIfMatches(ctx, expectedSlot, expectedVer, expectedSHA)
			if cErr != nil {
				return WatchdogResult{}, cErr
			}
			return WatchdogResult{
				Confirmed: true,
				Outcome:   "confirmed",
				Attempts:  attempts,
				State:     confirmed,
			}, nil
		}
		if probeCtx.Err() != nil {
			break
		}
		timer := time.NewTimer(m.cfg.PollInterval)
		select {
		case <-probeCtx.Done():
			timer.Stop()
		case <-timer.C:
		}
		if probeCtx.Err() != nil {
			break
		}
	}

	safeErr := sanitizeHTTPError(lastErr, ErrHealthCheckFailed)
	reason := truncateUTF8(fmt.Sprintf("healthz check failed after %d attempt(s): %v", attempts, safeErr), maxRollbackReasonBytes)
	rb, rbErr := m.rollbackIfMatches(context.Background(), expectedSlot, expectedVer, expectedSHA, reason)
	if rbErr != nil {
		if errors.Is(rbErr, ErrCorruptState) {
			return WatchdogResult{
				Confirmed: false,
				Outcome:   "rollback_failed",
				Attempts:  attempts,
				Reason:    reason,
				State:     st,
			}, fmt.Errorf("%w: %s (rollback conflict: %w)", ErrHealthCheckFailed, reason, rbErr)
		}
		return WatchdogResult{
			Confirmed: false,
			Outcome:   "rollback_failed",
			Attempts:  attempts,
			Reason:    reason,
			State:     st,
		}, fmt.Errorf("%w: %s (rollback error: %v)", ErrHealthCheckFailed, reason, rbErr)
	}
	return WatchdogResult{
		Confirmed:  false,
		RolledBack: true,
		Outcome:    "rolled_back",
		Attempts:   attempts,
		Reason:     reason,
		State:      rb.State,
	}, fmt.Errorf("%w: %s", ErrHealthCheckFailed, reason)
}
