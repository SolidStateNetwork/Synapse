package updater

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxJSONStateBytes int64  = 64 * 1024
	checkpointPrefix  string = "chk-axon-"
)

// UpdateState represents the persisted A/B slot state stored in update-state.json (mode 0600).
type UpdateState struct {
	ActiveSlot          string `json:"active_slot"`
	PreviousSlot        string `json:"previous_slot,omitempty"`
	ActiveSHA256        string `json:"active_sha256"`
	ActiveVersion       string `json:"active_version"`
	PreviousSHA256      string `json:"previous_sha256,omitempty"`
	PreviousVersion     string `json:"previous_version,omitempty"`
	PendingConfirmation bool   `json:"pending_confirmation"`
	CheckpointID        string `json:"checkpoint_id,omitempty"`
	UpdatedAt           string `json:"updated_at"`
	LastRollbackReason  string `json:"last_rollback_reason,omitempty"`
}

// Validate enforces structural and fail-closed invariants on UpdateState.
func (s *UpdateState) Validate() error {
	if s.ActiveSlot != SlotA && s.ActiveSlot != SlotB {
		return fmt.Errorf("%w: invalid active_slot %q", ErrCorruptState, s.ActiveSlot)
	}
	normActive, err := NormalizeSHA256Hex(s.ActiveSHA256)
	if err != nil {
		return fmt.Errorf("%w: invalid active_sha256: %w", ErrCorruptState, err)
	}
	s.ActiveSHA256 = normActive

	if strings.TrimSpace(s.ActiveVersion) == "" {
		return fmt.Errorf("%w: active_version must not be empty", ErrCorruptState)
	}
	if _, err := time.Parse(time.RFC3339, s.UpdatedAt); err != nil {
		return fmt.Errorf("%w: invalid updated_at timestamp %q: %w", ErrCorruptState, s.UpdatedAt, err)
	}

	if s.PreviousSlot != "" {
		if s.PreviousSlot != SlotA && s.PreviousSlot != SlotB {
			return fmt.Errorf("%w: invalid previous_slot %q", ErrCorruptState, s.PreviousSlot)
		}
		if s.PreviousSlot == s.ActiveSlot {
			return fmt.Errorf("%w: previous_slot %q must differ from active_slot", ErrCorruptState, s.PreviousSlot)
		}
	}

	if s.PreviousSHA256 != "" {
		normPrev, prevErr := NormalizeSHA256Hex(s.PreviousSHA256)
		if prevErr != nil {
			return fmt.Errorf("%w: invalid previous_sha256: %w", ErrCorruptState, prevErr)
		}
		s.PreviousSHA256 = normPrev
	}

	if s.PendingConfirmation {
		if s.PreviousSlot == "" {
			return fmt.Errorf("%w: pending_confirmation requires a non-empty previous_slot", ErrCorruptState)
		}
		if s.PreviousSHA256 == "" {
			return fmt.Errorf("%w: pending_confirmation requires previous_sha256", ErrCorruptState)
		}
	}

	if s.CheckpointID != "" {
		if err := validateCheckpointID(s.CheckpointID); err != nil {
			return fmt.Errorf("%w: invalid checkpoint_id %q", ErrCorruptState, s.CheckpointID)
		}
	}

	return nil
}

// WriteStateAtomic validates and atomically writes update-state.json with 0600 permissions.
func WriteStateAtomic(rootDir string, st UpdateState) error {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return err
	}
	if err := st.Validate(); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling update state: %w", err)
	}
	encoded = append(encoded, '\n')
	return writeFileAtomic(cleanRoot, StateFilePath(cleanRoot), encoded, stateFilePerm)
}

// ReadState reads, strictly parses, and validates update-state.json.
func ReadState(rootDir string) (UpdateState, error) {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return UpdateState{}, err
	}
	raw, err := readBoundedRegularFile(StateFilePath(cleanRoot), maxJSONStateBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return UpdateState{}, fmt.Errorf("%w: %w", ErrCorruptState, ErrStateMissing)
		}
		return UpdateState{}, fmt.Errorf("%w: reading update-state.json: %w", ErrCorruptState, err)
	}

	var st UpdateState
	if err := decodeStrictJSON(raw, &st); err != nil {
		return UpdateState{}, fmt.Errorf("%w: decoding update-state.json: %w", ErrCorruptState, err)
	}
	if err := st.Validate(); err != nil {
		return UpdateState{}, err
	}
	return st, nil
}

// Checkpoint captures pre-flight slot state prior to staging or switching ("chk-axon-...").
type Checkpoint struct {
	CheckpointID  string `json:"checkpoint_id"`
	ActiveSlot    string `json:"active_slot"`
	ActiveSHA256  string `json:"active_sha256"`
	ActiveVersion string `json:"active_version"`
	TargetVersion string `json:"target_version"`
	TargetSHA256  string `json:"target_sha256"`
	CreatedAt     string `json:"created_at"`
}

// Validate checks structural invariants on a Pre-Flight Checkpoint.
func (c *Checkpoint) Validate() error {
	if err := validateCheckpointID(c.CheckpointID); err != nil {
		return err
	}
	if err := ValidateSlot(c.ActiveSlot); err != nil {
		return err
	}
	normActive, err := NormalizeSHA256Hex(c.ActiveSHA256)
	if err != nil {
		return fmt.Errorf("%w: active_sha256: %w", ErrInvalidConfig, err)
	}
	c.ActiveSHA256 = normActive

	normTarget, err := NormalizeSHA256Hex(c.TargetSHA256)
	if err != nil {
		return fmt.Errorf("%w: target_sha256: %w", ErrInvalidConfig, err)
	}
	c.TargetSHA256 = normTarget

	if strings.TrimSpace(c.ActiveVersion) == "" || strings.TrimSpace(c.TargetVersion) == "" {
		return fmt.Errorf("%w: checkpoint versions must not be empty", ErrInvalidConfig)
	}
	if _, err := time.Parse(time.RFC3339, c.CreatedAt); err != nil {
		return fmt.Errorf("%w: invalid created_at %q: %w", ErrInvalidConfig, c.CreatedAt, err)
	}
	return nil
}

// NewCheckpointID generates a collision-resistant identifier "chk-axon-<UTC>-<rand>".
func NewCheckpointID(now time.Time) (string, error) {
	suffix, err := randomHex(6)
	if err != nil {
		return "", err
	}
	ts := now.UTC().Format("20060102T150405Z")
	return checkpointPrefix + ts + "-" + suffix, nil
}

func validateCheckpointID(id string) error {
	if !strings.HasPrefix(id, checkpointPrefix) || len(id) <= len(checkpointPrefix) || len(id) > 96 {
		return fmt.Errorf("%w: checkpoint ID %q must start with %q", ErrInvalidConfig, id, checkpointPrefix)
	}
	for _, r := range id {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum && r != '-' {
			return fmt.Errorf("%w: checkpoint ID %q contains invalid character %q", ErrInvalidConfig, id, r)
		}
	}
	return nil
}

// WriteCheckpointAtomic persists a Pre-Flight Checkpoint under checkpoints/<id>.json (mode 0600).
func WriteCheckpointAtomic(rootDir string, cp Checkpoint) error {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return err
	}
	if err := cp.Validate(); err != nil {
		return err
	}
	cpDir := CheckpointsDir(cleanRoot)
	if err := os.MkdirAll(cpDir, checkpointsDirPerm); err != nil {
		return fmt.Errorf("creating checkpoints directory %q: %w", cpDir, err)
	}
	encoded, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling checkpoint %q: %w", cp.CheckpointID, err)
	}
	encoded = append(encoded, '\n')
	destPath := filepath.Join(cpDir, cp.CheckpointID+".json")
	return writeFileAtomic(cpDir, destPath, encoded, stateFilePerm)
}

// ReadCheckpoint loads and strictly validates a saved Pre-Flight Checkpoint by ID.
func ReadCheckpoint(rootDir, checkpointID string) (Checkpoint, error) {
	cleanRoot, err := cleanRootDir(rootDir)
	if err != nil {
		return Checkpoint{}, err
	}
	if err := validateCheckpointID(checkpointID); err != nil {
		return Checkpoint{}, err
	}
	cpPath := filepath.Join(CheckpointsDir(cleanRoot), checkpointID+".json")
	raw, err := readBoundedRegularFile(cpPath, maxJSONStateBytes)
	if err != nil {
		return Checkpoint{}, fmt.Errorf("reading checkpoint %q: %w", checkpointID, err)
	}
	var cp Checkpoint
	if err := decodeStrictJSON(raw, &cp); err != nil {
		return Checkpoint{}, fmt.Errorf("%w: decoding checkpoint %q: %w", ErrCorruptState, checkpointID, err)
	}
	if cp.CheckpointID != checkpointID {
		return Checkpoint{}, fmt.Errorf("%w: checkpoint ID mismatch (%q != %q)", ErrCorruptState, cp.CheckpointID, checkpointID)
	}
	if err := cp.Validate(); err != nil {
		return Checkpoint{}, fmt.Errorf("%w: %w", ErrCorruptState, err)
	}
	return cp, nil
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	linfo, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !linfo.Mode().IsRegular() {
		return nil, fmt.Errorf("path %q is not a regular file", path)
	}
	if linfo.Size() <= 0 || linfo.Size() > maxBytes {
		return nil, fmt.Errorf("file %q size %d outside bounds (1..%d)", path, linfo.Size(), maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) == 0 || int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file %q read length %d outside bounds", path, len(data))
	}
	return data, nil
}

func decodeStrictJSON(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("unexpected trailing JSON content")
	}
	return nil
}
