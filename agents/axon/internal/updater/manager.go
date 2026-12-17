package updater

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// RestartTrigger delegates atomic process restart to an external supervisor
// (systemd, OpenRC, or graceful re-exec hook) without issuing raw PTY kills or
// firewall mutations that violate the axon Self-Lockout Guard.
type RestartTrigger interface {
	TriggerRestart(ctx context.Context, targetSlot string, targetVersion string) error
}

// RestartTriggerFunc adapts an ordinary function to RestartTrigger.
type RestartTriggerFunc func(ctx context.Context, targetSlot string, targetVersion string) error

// TriggerRestart calls f(ctx, targetSlot, targetVersion).
func (f RestartTriggerFunc) TriggerRestart(ctx context.Context, targetSlot string, targetVersion string) error {
	return f(ctx, targetSlot, targetVersion)
}

// Config parameterizes the A/B binary slot Manager.
type Config struct {
	RootDir           string
	PointerMode       PointerMode
	HTTPClient        *http.Client
	DownloadTimeout   time.Duration
	MaxDownloadBytes  int64
	SignatureVerifier SignatureVerifier
	BinaryValidator   BinaryValidator
	RestartTrigger    RestartTrigger
	PollInterval      time.Duration
	Clock             func() time.Time
}

// Manager coordinates serialized A/B binary slot staging, pre-flight checkpoints,
// atomic pointer switching, watchdog confirmation, and automatic rollback.
type Manager struct {
	mu  sync.Mutex
	cfg Config
}

// NewManager validates cfg and constructs a serialized A/B slot Manager.
func NewManager(cfg Config) (*Manager, error) {
	cleanRoot, err := cleanRootDir(cfg.RootDir)
	if err != nil {
		return nil, err
	}
	switch cfg.PointerMode {
	case PointerModeAuto, PointerModeSymlink, PointerModeFile:
	default:
		return nil, fmt.Errorf("%w: unsupported pointer mode %q", ErrInvalidConfig, cfg.PointerMode)
	}
	if cfg.MaxDownloadBytes < 0 {
		return nil, fmt.Errorf("%w: MaxDownloadBytes must not be negative", ErrInvalidConfig)
	}
	if cfg.DownloadTimeout < 0 {
		return nil, fmt.Errorf("%w: DownloadTimeout must not be negative", ErrInvalidConfig)
	}
	if cfg.PollInterval < 0 {
		return nil, fmt.Errorf("%w: PollInterval must not be negative", ErrInvalidConfig)
	}

	cfg.RootDir = cleanRoot
	if cfg.MaxDownloadBytes == 0 {
		cfg.MaxDownloadBytes = DefaultMaxDownloadBytes
	}
	if cfg.DownloadTimeout == 0 {
		cfg.DownloadTimeout = DefaultDownloadTimeout
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = DefaultWatchdogPollInterval
	}
	if cfg.BinaryValidator == nil {
		cfg.BinaryValidator = NewExecBinaryValidator(defaultValidatorTimeout)
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}

	return &Manager{cfg: cfg}, nil
}

// Request describes an over-the-air candidate binary staging and switch request.
type Request struct {
	DownloadURL    string `json:"download_url"`
	ExpectedSHA256 string `json:"expected_sha256"`
	TargetVersion  string `json:"target_version"`
}

// SwitchResult summarizes the outcome of StageAndSwitch.
type SwitchResult struct {
	NoOp                bool   `json:"no_op"`
	PreviousSlot        string `json:"previous_slot,omitempty"`
	ActiveSlot          string `json:"active_slot"`
	ActiveVersion       string `json:"active_version"`
	ActiveSHA256        string `json:"active_sha256"`
	CheckpointID        string `json:"checkpoint_id,omitempty"`
	PendingConfirmation bool   `json:"pending_confirmation"`
}

func (m *Manager) nowUTC() time.Time {
	return m.cfg.Clock().UTC()
}

// Bootstrap initializes the A/B slot layout, writes the initial binary into slot,
// sets the current pointer, and persists update-state.json (mode 0600).
func (m *Manager) Bootstrap(ctx context.Context, slot string, binary []byte, version string) (UpdateState, error) {
	if err := ctx.Err(); err != nil {
		return UpdateState{}, err
	}
	if err := ValidateSlot(slot); err != nil {
		return UpdateState{}, err
	}
	cleanVer := strings.TrimSpace(version)
	if len(binary) == 0 || cleanVer == "" {
		return UpdateState{}, fmt.Errorf("%w: bootstrap binary and version must not be empty", ErrInvalidConfig)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := EnsureLayout(m.cfg.RootDir); err != nil {
		return UpdateState{}, err
	}
	slotDir := slotDirPath(m.cfg.RootDir, slot)
	binPath := slotBinPath(m.cfg.RootDir, slot)
	if err := writeFileAtomic(slotDir, binPath, binary, binaryFilePerm); err != nil {
		return UpdateState{}, err
	}

	sum := sha256.Sum256(binary)
	return m.persistBootstrapStateLocked(slot, hex.EncodeToString(sum[:]), cleanVer)
}

// BootstrapFromExisting initializes current and update-state.json from an existing slot binary on disk.
func (m *Manager) BootstrapFromExisting(ctx context.Context, slot string, version string) (UpdateState, error) {
	if err := ctx.Err(); err != nil {
		return UpdateState{}, err
	}
	if err := ValidateSlot(slot); err != nil {
		return UpdateState{}, err
	}
	cleanVer := strings.TrimSpace(version)
	if cleanVer == "" {
		return UpdateState{}, fmt.Errorf("%w: bootstrap version must not be empty", ErrInvalidConfig)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if err := EnsureLayout(m.cfg.RootDir); err != nil {
		return UpdateState{}, err
	}
	digest, err := ComputeFileSHA256(slotBinPath(m.cfg.RootDir, slot))
	if err != nil {
		return UpdateState{}, err
	}
	return m.persistBootstrapStateLocked(slot, digest, cleanVer)
}

func (m *Manager) persistBootstrapStateLocked(slot, digest, version string) (UpdateState, error) {
	if err := WriteCurrentPointer(m.cfg.RootDir, slot, m.cfg.PointerMode); err != nil {
		return UpdateState{}, err
	}
	st := UpdateState{
		ActiveSlot:    slot,
		ActiveSHA256:  digest,
		ActiveVersion: version,
		UpdatedAt:     m.nowUTC().Format(time.RFC3339),
	}
	if err := WriteStateAtomic(m.cfg.RootDir, st); err != nil {
		return UpdateState{}, err
	}
	return st, nil
}

// LoadState reads and cross-verifies update-state.json, the current pointer, and the active binary digest.
func (m *Manager) LoadState() (UpdateState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadVerifiedStateLocked()
}

// LoadCheckpoint reads and validates a recorded Pre-Flight Checkpoint ("chk-axon-...").
func (m *Manager) LoadCheckpoint(checkpointID string) (Checkpoint, error) {
	return ReadCheckpoint(m.cfg.RootDir, checkpointID)
}

func (m *Manager) loadVerifiedStateLocked() (UpdateState, error) {
	st, err := ReadState(m.cfg.RootDir)
	if err != nil {
		return UpdateState{}, err
	}
	ptrSlot, binPath, err := ReadCurrentPointer(m.cfg.RootDir)
	if err != nil {
		return UpdateState{}, err
	}
	if ptrSlot != st.ActiveSlot {
		return UpdateState{}, fmt.Errorf(
			"%w: current pointer slot %q does not match active_slot %q",
			ErrCorruptState,
			ptrSlot,
			st.ActiveSlot,
		)
	}
	diskDigest, err := ComputeFileSHA256(binPath)
	if err != nil {
		return UpdateState{}, err
	}
	if !EqualSHA256Hex(diskDigest, st.ActiveSHA256) {
		return UpdateState{}, fmt.Errorf(
			"%w: active binary digest %s in slot %q does not match state %s",
			ErrCorruptState,
			diskDigest,
			st.ActiveSlot,
			st.ActiveSHA256,
		)
	}
	return st, nil
}

// StageAndSwitch stages and verifies a candidate binary in the inactive slot,
// records a Pre-Flight Checkpoint, switches the active pointer, and invokes RestartTrigger.
func (m *Manager) StageAndSwitch(ctx context.Context, req Request) (SwitchResult, error) {
	if err := ctx.Err(); err != nil {
		return SwitchResult{}, err
	}
	expectedNorm, err := NormalizeSHA256Hex(req.ExpectedSHA256)
	if err != nil {
		return SwitchResult{}, err
	}
	targetVer := strings.TrimSpace(req.TargetVersion)
	if targetVer == "" {
		return SwitchResult{}, fmt.Errorf("%w: TargetVersion must not be empty", ErrInvalidConfig)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	current, err := m.loadVerifiedStateLocked()
	if err != nil {
		return SwitchResult{}, err
	}

	// Step 1: Idempotent digest check before performing network or disk mutations.
	if !current.PendingConfirmation && EqualSHA256Hex(current.ActiveSHA256, expectedNorm) {
		return SwitchResult{
			NoOp:          true,
			PreviousSlot:  current.PreviousSlot,
			ActiveSlot:    current.ActiveSlot,
			ActiveVersion: current.ActiveVersion,
			ActiveSHA256:  current.ActiveSHA256,
		}, nil
	}
	if current.PendingConfirmation {
		return SwitchResult{}, ErrPendingConfirmation
	}
	if _, err := ValidateDownloadURL(req.DownloadURL); err != nil {
		return SwitchResult{}, err
	}
	if err := EnsureLayout(m.cfg.RootDir); err != nil {
		return SwitchResult{}, err
	}

	targetSlot, _ := InactiveSlot(current.ActiveSlot)

	// Step 2: Capture Pre-Flight Checkpoint before touching the inactive slot or switching pointers.
	now := m.nowUTC()
	cpID, err := NewCheckpointID(now)
	if err != nil {
		return SwitchResult{}, err
	}
	cp := Checkpoint{
		CheckpointID:  cpID,
		ActiveSlot:    current.ActiveSlot,
		ActiveSHA256:  current.ActiveSHA256,
		ActiveVersion: current.ActiveVersion,
		TargetVersion: targetVer,
		TargetSHA256:  expectedNorm,
		CreatedAt:     now.Format(time.RFC3339),
	}
	if err := WriteCheckpointAtomic(m.cfg.RootDir, cp); err != nil {
		return SwitchResult{}, err
	}

	// Step 3: Stage, verify SHA-256 + optional signature, and run BinaryValidator in inactive slot.
	if err := stageCandidate(ctx, stageParams{
		client:         m.cfg.HTTPClient,
		timeout:        m.cfg.DownloadTimeout,
		downloadURL:    req.DownloadURL,
		expectedSHA256: expectedNorm,
		targetVersion:  targetVer,
		slotDir:        slotDirPath(m.cfg.RootDir, targetSlot),
		destPath:       slotBinPath(m.cfg.RootDir, targetSlot),
		maxBytes:       m.cfg.MaxDownloadBytes,
		sigVerifier:    m.cfg.SignatureVerifier,
		validator:      m.cfg.BinaryValidator,
	}); err != nil {
		return SwitchResult{}, err
	}

	// Step 4: Atomically switch current pointer and persist PendingConfirmation = true.
	if err := WriteCurrentPointer(m.cfg.RootDir, targetSlot, m.cfg.PointerMode); err != nil {
		return SwitchResult{}, err
	}
	switchedState := UpdateState{
		ActiveSlot:          targetSlot,
		PreviousSlot:        current.ActiveSlot,
		ActiveSHA256:        expectedNorm,
		ActiveVersion:       targetVer,
		PreviousSHA256:      current.ActiveSHA256,
		PreviousVersion:     current.ActiveVersion,
		PendingConfirmation: true,
		CheckpointID:        cpID,
		UpdatedAt:           m.nowUTC().Format(time.RFC3339),
	}
	if err := WriteStateAtomic(m.cfg.RootDir, switchedState); err != nil {
		_ = WriteCurrentPointer(m.cfg.RootDir, current.ActiveSlot, m.cfg.PointerMode)
		return SwitchResult{}, err
	}

	// Step 5: Invoke RestartTrigger; roll back immediately on synchronous failure.
	if m.cfg.RestartTrigger != nil {
		if restartErr := m.cfg.RestartTrigger.TriggerRestart(ctx, targetSlot, targetVer); restartErr != nil {
			ptrErr := WriteCurrentPointer(m.cfg.RootDir, current.ActiveSlot, m.cfg.PointerMode)
			reverted := current
			reverted.PendingConfirmation = false
			reverted.CheckpointID = cpID
			reverted.UpdatedAt = m.nowUTC().Format(time.RFC3339)
			reverted.LastRollbackReason = fmt.Sprintf("restart trigger failed: %v", restartErr)
			stateErr := WriteStateAtomic(m.cfg.RootDir, reverted)
			return SwitchResult{}, fmt.Errorf(
				"restart trigger failed (rolled back to slot %s): %w",
				current.ActiveSlot,
				errors.Join(restartErr, ptrErr, stateErr),
			)
		}
	}

	return SwitchResult{
		NoOp:                false,
		PreviousSlot:        current.ActiveSlot,
		ActiveSlot:          targetSlot,
		ActiveVersion:       targetVer,
		ActiveSHA256:        expectedNorm,
		CheckpointID:        cpID,
		PendingConfirmation: true,
	}, nil
}
