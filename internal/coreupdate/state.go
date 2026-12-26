// Package coreupdate implements a fail-closed, minisign-verified A/B self-updater
// for the Synapse Core binary confined via os.OpenRoot.
package coreupdate

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	// ErrInvalidConfig indicates an invalid Manager or operation configuration.
	ErrInvalidConfig = errors.New("coreupdate: invalid configuration")
	// ErrPathViolation indicates a symlink, traversal, or non-regular file violation.
	ErrPathViolation = errors.New("coreupdate: path violation")
	// ErrCorruptState indicates malformed persisted state, checkpoint, or pointer data.
	ErrCorruptState = errors.New("coreupdate: corrupt state")
	// ErrStateMissing indicates that update state or the current pointer does not exist yet.
	ErrStateMissing = errors.New("coreupdate: state missing")
	// ErrPendingConfirmation indicates an active switch is awaiting confirmation or rollback.
	ErrPendingConfirmation = errors.New("coreupdate: update pending confirmation")
	// ErrNoStagedUpdate indicates Apply was called with no staged candidate.
	ErrNoStagedUpdate = errors.New("coreupdate: no staged update")
	// ErrNoRollbackSlot indicates Rollback was called with no previous slot recorded.
	ErrNoRollbackSlot = errors.New("coreupdate: no rollback slot available")
	// ErrInsecureTransport indicates plain HTTP or disallowed loopback DNS/IP usage.
	ErrInsecureTransport = errors.New("coreupdate: insecure transport blocked")
	// ErrRedirectBlocked indicates an HTTP redirect was refused.
	ErrRedirectBlocked = errors.New("coreupdate: redirect blocked")
	// ErrDownloadTooLarge indicates a remote payload exceeded its bounded byte ceiling.
	ErrDownloadTooLarge = errors.New("coreupdate: download exceeds size limit")
	// ErrInvalidManifest indicates malformed channel manifest syntax or invariants.
	ErrInvalidManifest = errors.New("coreupdate: invalid channel manifest")
	// ErrNoEligibleRelease indicates no release artifact matched the target OS/arch.
	ErrNoEligibleRelease = errors.New("coreupdate: no eligible release")
	// ErrMinVersionNotMet indicates the running version is below a release's min_version.
	ErrMinVersionNotMet = errors.New("coreupdate: minimum version requirement not met")
	// ErrDowngradeBlocked indicates all matching releases are older than the running version.
	ErrDowngradeBlocked = errors.New("coreupdate: downgrade blocked")
	// ErrSignatureInvalid indicates a missing key ring, bad signature, or invalid trusted comment.
	ErrSignatureInvalid = errors.New("coreupdate: signature verification failed")
	// ErrChecksumMismatch indicates a SHA-256 digest or artifact size mismatch.
	ErrChecksumMismatch = errors.New("coreupdate: checksum mismatch")
	// ErrCandidateValidation indicates candidate binary self-test failure.
	ErrCandidateValidation = errors.New("coreupdate: candidate validation failed")
	// ErrHealthCheckFailed indicates the loopback /healthz watchdog check failed or timed out.
	ErrHealthCheckFailed = errors.New("coreupdate: health check failed")
	// ErrUpstreamHTTP indicates the remote release server returned a non-200 HTTP status or transport failure.
	ErrUpstreamHTTP = errors.New("coreupdate: upstream HTTP error")
	// ErrLockBusy indicates another updater process currently holds .update.lock.
	ErrLockBusy = errors.New("coreupdate: update lock busy")
)

const (
	maxStateFileBytes      = 64 * 1024
	maxCheckpointFileBytes = 64 * 1024
	maxRollbackReasonBytes = 512
	maxKeyIDBytes          = 64
)

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for n < len(s) {
		_, size := utf8.DecodeRuneInString(s[n:])
		if n+size > maxBytes {
			break
		}
		n += size
	}
	return s[:n]
}

// UpdateState captures persisted A/B slot state in core-updates/update-state.json.
type UpdateState struct {
	Channel             string `json:"channel"`
	ActiveSlot          string `json:"active_slot"`
	ActiveVersion       string `json:"active_version"`
	ActiveSHA256        string `json:"active_sha256"`
	ActiveKeyID         string `json:"active_key_id,omitempty"`
	StagedSlot          string `json:"staged_slot,omitempty"`
	StagedVersion       string `json:"staged_version,omitempty"`
	StagedSHA256        string `json:"staged_sha256,omitempty"`
	StagedKeyID         string `json:"staged_key_id,omitempty"`
	StagedAt            string `json:"staged_at,omitempty"`
	PreviousSlot        string `json:"previous_slot,omitempty"`
	PreviousVersion     string `json:"previous_version,omitempty"`
	PreviousSHA256      string `json:"previous_sha256,omitempty"`
	PreviousKeyID       string `json:"previous_key_id,omitempty"`
	PendingConfirmation bool   `json:"pending_confirmation"`
	CheckpointID        string `json:"checkpoint_id,omitempty"`
	UpdatedAt           string `json:"updated_at"`
	LastRollbackReason  string `json:"last_rollback_reason,omitempty"`
}

// Checkpoint records a pre-staging recovery snapshot under core-updates/checkpoints/.
type Checkpoint struct {
	ID            string `json:"id"`
	Action        string `json:"action"`
	ActiveSlot    string `json:"active_slot"`
	ActiveVersion string `json:"active_version"`
	ActiveSHA256  string `json:"active_sha256,omitempty"`
	ActiveKeyID   string `json:"active_key_id,omitempty"`
	TargetSlot    string `json:"target_slot"`
	TargetVersion string `json:"target_version"`
	TargetSHA256  string `json:"target_sha256,omitempty"`
	TargetKeyID   string `json:"target_key_id,omitempty"`
	CreatedAt     string `json:"created_at"`
}

// CheckResult reports the outcome of Manager.Check.
type CheckResult struct {
	Channel         string `json:"channel"`
	CurrentVersion  string `json:"current_version"`
	TargetVersion   string `json:"target_version"`
	UpdateAvailable bool   `json:"update_available"`
	ArtifactName    string `json:"artifact_name,omitempty"`
	ArtifactSHA256  string `json:"artifact_sha256,omitempty"`
	ArtifactSize    int64  `json:"artifact_size_bytes,omitempty"`
}

// StageResult reports the outcome of Manager.Stage.
type StageResult struct {
	Outcome       string      `json:"outcome"`
	Channel       string      `json:"channel"`
	FromVersion   string      `json:"from_version"`
	TargetVersion string      `json:"target_version"`
	TargetSlot    string      `json:"target_slot,omitempty"`
	SHA256        string      `json:"sha256,omitempty"`
	KeyID         string      `json:"key_id,omitempty"`
	CheckpointID  string      `json:"checkpoint_id,omitempty"`
	State         UpdateState `json:"state"`
}

// ApplyResult reports the outcome of Manager.Apply.
type ApplyResult struct {
	ActiveSlot    string      `json:"active_slot"`
	ActiveVersion string      `json:"active_version"`
	PreviousSlot  string      `json:"previous_slot"`
	State         UpdateState `json:"state"`
}

// RollbackResult reports the outcome of Manager.Rollback.
type RollbackResult struct {
	RestoredSlot    string      `json:"restored_slot"`
	RestoredVersion string      `json:"restored_version"`
	Reason          string      `json:"reason,omitempty"`
	State           UpdateState `json:"state"`
}

// WatchdogResult reports the outcome of Manager.ConfirmOrRollback.
type WatchdogResult struct {
	Confirmed  bool        `json:"confirmed"`
	RolledBack bool        `json:"rolled_back"`
	Outcome    string      `json:"outcome"`
	Attempts   int         `json:"attempts"`
	Reason     string      `json:"reason,omitempty"`
	State      UpdateState `json:"state"`
}

func decodeStrictJSON(data []byte, dst any, disallowUnknown bool) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return errors.New("empty JSON payload")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if disallowUnknown {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func newCheckpointID(now time.Time) (string, error) {
	suffix, err := randomHex(6)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("chk-core-%s-%s", now.UTC().Format("20060102T150405Z"), suffix), nil
}

func readUpdateState(coreRoot *os.Root) (UpdateState, error) {
	data, err := readRegularFileInRoot(coreRoot, StateFileName, maxStateFileBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return UpdateState{}, ErrStateMissing
		}
		return UpdateState{}, err
	}
	var st UpdateState
	if err := decodeStrictJSON(data, &st, true); err != nil {
		return UpdateState{}, fmt.Errorf("%w: %v", ErrCorruptState, err)
	}
	if err := validateUpdateState(st); err != nil {
		return UpdateState{}, err
	}
	return st, nil
}

func validateUpdateState(st UpdateState) error {
	if st.Channel != "" {
		if err := ValidateChannel(st.Channel); err != nil {
			return fmt.Errorf("%w: invalid channel", ErrCorruptState)
		}
	}
	if !isValidSlot(st.ActiveSlot) {
		return fmt.Errorf("%w: invalid active_slot %q", ErrCorruptState, st.ActiveSlot)
	}
	if _, err := ParseSemVer(st.ActiveVersion); err != nil {
		return fmt.Errorf("%w: invalid active_version", ErrCorruptState)
	}
	if !isLowerHex64(st.ActiveSHA256) {
		return fmt.Errorf("%w: invalid active_sha256", ErrCorruptState)
	}
	if st.StagedSlot != "" {
		if !isValidSlot(st.StagedSlot) {
			return fmt.Errorf("%w: invalid staged_slot %q", ErrCorruptState, st.StagedSlot)
		}
		if st.StagedSlot == st.ActiveSlot {
			return fmt.Errorf("%w: staged_slot matches active_slot %q", ErrCorruptState, st.StagedSlot)
		}
		if _, err := ParseSemVer(st.StagedVersion); err != nil {
			return fmt.Errorf("%w: invalid staged_version", ErrCorruptState)
		}
		if !isLowerHex64(st.StagedSHA256) {
			return fmt.Errorf("%w: invalid staged_sha256", ErrCorruptState)
		}
	} else if st.StagedVersion != "" || st.StagedSHA256 != "" || st.StagedKeyID != "" || st.StagedAt != "" {
		return fmt.Errorf("%w: orphan staged metadata without staged_slot", ErrCorruptState)
	}
	if st.PreviousSlot != "" {
		if !isValidSlot(st.PreviousSlot) {
			return fmt.Errorf("%w: invalid previous_slot %q", ErrCorruptState, st.PreviousSlot)
		}
		if st.PreviousSlot == st.ActiveSlot {
			return fmt.Errorf("%w: previous_slot matches active_slot %q", ErrCorruptState, st.PreviousSlot)
		}
		if _, err := ParseSemVer(st.PreviousVersion); err != nil {
			return fmt.Errorf("%w: invalid previous_version", ErrCorruptState)
		}
		if !isLowerHex64(st.PreviousSHA256) {
			return fmt.Errorf("%w: invalid previous_sha256", ErrCorruptState)
		}
	} else if st.PreviousVersion != "" || st.PreviousSHA256 != "" || st.PreviousKeyID != "" {
		return fmt.Errorf("%w: orphan previous metadata without previous_slot", ErrCorruptState)
	}
	return nil
}

func loadVerifiedStateLocked(coreRoot *os.Root) (UpdateState, error) {
	st, err := readUpdateState(coreRoot)
	if err != nil {
		return UpdateState{}, err
	}
	curSlot, err := readCurrentPointer(coreRoot)
	if err != nil {
		if errors.Is(err, ErrStateMissing) {
			return UpdateState{}, fmt.Errorf("%w: current pointer missing for active slot %s", ErrCorruptState, st.ActiveSlot)
		}
		return UpdateState{}, err
	}
	if curSlot != st.ActiveSlot {
		return UpdateState{}, fmt.Errorf("%w: current pointer %s does not match active_slot %s", ErrCorruptState, curSlot, st.ActiveSlot)
	}
	return st, nil
}

func writeUpdateState(coreRoot *os.Root, st UpdateState) error {
	st.LastRollbackReason = truncateUTF8(st.LastRollbackReason, maxRollbackReasonBytes)
	st.ActiveKeyID = truncateUTF8(st.ActiveKeyID, maxKeyIDBytes)
	st.StagedKeyID = truncateUTF8(st.StagedKeyID, maxKeyIDBytes)
	st.PreviousKeyID = truncateUTF8(st.PreviousKeyID, maxKeyIDBytes)
	if err := validateUpdateState(st); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if len(data) > maxStateFileBytes {
		return fmt.Errorf("%w: encoded state exceeds %d bytes", ErrCorruptState, maxStateFileBytes)
	}
	return writeFileAtomicInRoot(coreRoot, StateFileName, data, 0o600)
}

func writeCheckpoint(coreRoot *os.Root, cp Checkpoint) error {
	if !isSafeSingleName(cp.ID) || !strings.HasPrefix(cp.ID, "chk-core-") {
		return fmt.Errorf("%w: invalid checkpoint id", ErrCorruptState)
	}
	cpRoot, err := openSubRoot(coreRoot, CheckpointsDirName, true)
	if err != nil {
		return err
	}
	defer cpRoot.Close()

	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomicInRoot(cpRoot, cp.ID+".json", data, 0o600)
}

func readCheckpointNames(cpRoot *os.Root) ([]string, error) {
	dirFile, err := cpRoot.Open(".")
	if err != nil {
		return nil, err
	}
	defer dirFile.Close()

	entries, err := dirFile.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasPrefix(name, "chk-core-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		if !isSafeSingleName(name) {
			continue
		}
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool { return names[i] > names[j] })
	return names, nil
}

func pruneCheckpoints(coreRoot *os.Root, maxKeep int) error {
	if maxKeep < 0 {
		return ErrInvalidConfig
	}
	cpRoot, err := openSubRoot(coreRoot, CheckpointsDirName, true)
	if err != nil {
		return err
	}
	defer cpRoot.Close()

	names, err := readCheckpointNames(cpRoot)
	if err != nil {
		return err
	}
	if len(names) <= maxKeep {
		return nil
	}
	for _, stale := range names[maxKeep:] {
		if err := cpRoot.Remove(stale); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return syncDir(cpRoot)
}

func listCheckpoints(coreRoot *os.Root, limit int) ([]Checkpoint, error) {
	cpRoot, err := openSubRoot(coreRoot, CheckpointsDirName, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Checkpoint{}, nil
		}
		return nil, err
	}
	defer cpRoot.Close()

	names, err := readCheckpointNames(cpRoot)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(names) > limit {
		names = names[:limit]
	}
	out := make([]Checkpoint, 0, len(names))
	for _, name := range names {
		data, err := readRegularFileInRoot(cpRoot, name, maxCheckpointFileBytes)
		if err != nil {
			return nil, err
		}
		var cp Checkpoint
		if err := decodeStrictJSON(data, &cp, true); err != nil {
			return nil, fmt.Errorf("%w: checkpoint %s: %v", ErrCorruptState, name, err)
		}
		out = append(out, cp)
	}
	return out, nil
}
