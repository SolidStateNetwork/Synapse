package coreupdate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/minisign"
)

const defaultPollInterval = 250 * time.Millisecond

// Config configures a Manager instance managing A/B Core slots under <DataDir>/core-updates/.
type Config struct {
	DataDir              string
	Channel              string
	KeyRing              minisign.KeyRing
	AllowLoopbackHTTP    bool
	RequireSignedComment bool
	DownloadTimeout      time.Duration
	MaxDownloadBytes     int64
	Validator            BinaryValidator
	HealthProber         HealthProber
	PollInterval         time.Duration
	Clock                func() time.Time
	GOOS                 string
	GOARCH               string
	LookupIP             func(context.Context, string) ([]net.IP, error)
}

// Manager coordinates fail-closed, locked A/B Core updates under <DataDir>/core-updates/.
type Manager struct {
	mu  sync.Mutex
	cfg Config
}

// NewManager validates cfg and applies safe defaults.
func NewManager(cfg Config) (*Manager, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, fmt.Errorf("%w: DataDir is required", ErrInvalidConfig)
	}
	if cfg.Channel == "" {
		cfg.Channel = ChannelStable
	}
	if err := ValidateChannel(cfg.Channel); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if cfg.DownloadTimeout <= 0 {
		cfg.DownloadTimeout = DefaultDownloadTimeout
	}
	if cfg.MaxDownloadBytes <= 0 || cfg.MaxDownloadBytes > MaxDownloadBytes {
		cfg.MaxDownloadBytes = MaxDownloadBytes
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.Clock == nil {
		cfg.Clock = time.Now
	}
	if cfg.GOOS == "" {
		cfg.GOOS = runtime.GOOS
	}
	if cfg.GOARCH == "" {
		cfg.GOARCH = runtime.GOARCH
	}
	if cfg.Validator == nil {
		cfg.Validator = &ExecBinaryValidator{DataDir: cfg.DataDir}
	}
	if cfg.HealthProber == nil {
		cfg.HealthProber = &LoopbackHealthProber{
			AllowLoopbackHTTP: cfg.AllowLoopbackHTTP,
			LookupIP:          cfg.LookupIP,
		}
	}
	return &Manager{cfg: cfg}, nil
}

func (m *Manager) fetchOptions(channel string) FetchOptions {
	return FetchOptions{
		AllowLoopbackHTTP:    m.cfg.AllowLoopbackHTTP,
		RequireSignedComment: m.cfg.RequireSignedComment,
		Channel:              channel,
		Timeout:              m.cfg.DownloadTimeout,
		MaxDownloadBytes:     m.cfg.MaxDownloadBytes,
		LookupIP:             m.cfg.LookupIP,
	}
}

func (m *Manager) resolveChannel(channel string) (string, error) {
	if channel == "" {
		channel = m.cfg.Channel
	}
	if err := ValidateChannel(channel); err != nil {
		return "", err
	}
	return channel, nil
}

func (m *Manager) withLockedRoot(fn func(coreRoot *os.Root, now time.Time) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	coreRoot, err := ensureLayout(m.cfg.DataDir)
	if err != nil {
		return err
	}
	defer coreRoot.Close()

	now := m.cfg.Clock().UTC()
	unlock, err := acquireFileLock(coreRoot, now)
	if err != nil {
		return err
	}
	defer unlock()

	return fn(coreRoot, now)
}

// Status returns the current persisted UpdateState (or ErrStateMissing if uninitialized).
func (m *Manager) Status() (UpdateState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	dataRoot, err := openDataDirRoot(m.cfg.DataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return UpdateState{}, ErrStateMissing
		}
		return UpdateState{}, err
	}
	defer dataRoot.Close()

	coreRoot, err := openSubRoot(dataRoot, RootDirName, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return UpdateState{}, ErrStateMissing
		}
		return UpdateState{}, err
	}
	defer coreRoot.Close()

	return loadVerifiedStateLocked(coreRoot)
}

// ListCheckpoints returns newest-first checkpoint snapshots (never nil slice).
func (m *Manager) ListCheckpoints(limit int) ([]Checkpoint, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	dataRoot, err := openDataDirRoot(m.cfg.DataDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Checkpoint{}, nil
		}
		return nil, err
	}
	defer dataRoot.Close()

	coreRoot, err := openSubRoot(dataRoot, RootDirName, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Checkpoint{}, nil
		}
		return nil, err
	}
	defer coreRoot.Close()

	return listCheckpoints(coreRoot, limit)
}

// Check fetches manifestURL and reports whether a newer eligible release is available.
func (m *Manager) Check(ctx context.Context, manifestURL, channel string) (CheckResult, error) {
	ch, err := m.resolveChannel(channel)
	if err != nil {
		return CheckResult{}, err
	}
	st, err := m.Status()
	if err != nil {
		return CheckResult{}, err
	}
	manifest, err := FetchChannelManifest(ctx, manifestURL, m.fetchOptions(ch))
	if err != nil {
		return CheckResult{}, err
	}
	rel, art, err := SelectRelease(manifest, ch, st.ActiveVersion, m.cfg.GOOS, m.cfg.GOARCH)
	if err != nil {
		return CheckResult{}, err
	}
	cmp, err := CompareVersions(rel.Version, st.ActiveVersion)
	if err != nil {
		return CheckResult{}, err
	}
	return CheckResult{
		Channel:         ch,
		CurrentVersion:  st.ActiveVersion,
		TargetVersion:   rel.Version,
		UpdateAvailable: cmp > 0,
		ArtifactName:    art.Name,
		ArtifactSHA256:  strings.ToLower(art.SHA256),
		ArtifactSize:    art.SizeBytes,
	}, nil
}

// Stage verifies signature/comment/checksum BEFORE creating a checkpoint and promoting
// into the inactive slot, then runs BinaryValidator (cleaning the slot on failure).
func (m *Manager) Stage(ctx context.Context, manifestURL, channel string) (StageResult, error) {
	ch, err := m.resolveChannel(channel)
	if err != nil {
		return StageResult{}, err
	}
	var res StageResult
	err = m.withLockedRoot(func(coreRoot *os.Root, now time.Time) error {
		st, err := loadVerifiedStateLocked(coreRoot)
		if err != nil {
			return err
		}
		if st.PendingConfirmation {
			return ErrPendingConfirmation
		}
		manifest, err := FetchChannelManifest(ctx, manifestURL, m.fetchOptions(ch))
		if err != nil {
			return err
		}
		rel, art, err := SelectRelease(manifest, ch, st.ActiveVersion, m.cfg.GOOS, m.cfg.GOARCH)
		if err != nil {
			return err
		}
		cmp, err := CompareVersions(rel.Version, st.ActiveVersion)
		if err != nil {
			return err
		}
		if cmp == 0 {
			res = StageResult{
				Outcome:       "noop",
				Channel:       ch,
				FromVersion:   st.ActiveVersion,
				TargetVersion: rel.Version,
				State:         st,
			}
			return nil
		}

		tmpName, gotSHA, gotKeyID, err := DownloadAndVerifyToTemp(ctx, coreRoot, rel, art, m.cfg.KeyRing, m.fetchOptions(ch))
		if err != nil {
			return err
		}

		targetSlot := otherSlot(st.ActiveSlot)
		cpID, err := newCheckpointID(now)
		if err != nil {
			_ = coreRoot.Remove(tmpName)
			return err
		}
		cp := Checkpoint{
			ID:            cpID,
			Action:        "stage",
			ActiveSlot:    st.ActiveSlot,
			ActiveVersion: st.ActiveVersion,
			ActiveSHA256:  st.ActiveSHA256,
			ActiveKeyID:   st.ActiveKeyID,
			TargetSlot:    targetSlot,
			TargetVersion: rel.Version,
			TargetSHA256:  gotSHA,
			TargetKeyID:   gotKeyID,
			CreatedAt:     now.Format(time.RFC3339),
		}
		if err := writeCheckpoint(coreRoot, cp); err != nil {
			_ = coreRoot.Remove(tmpName)
			return err
		}
		_ = pruneCheckpoints(coreRoot, MaxCheckpoints)

		if err := promoteTempInRoot(coreRoot, tmpName, targetSlot); err != nil {
			_ = coreRoot.Remove(tmpName)
			return err
		}

		binPath := filepath.Join(filepath.Clean(m.cfg.DataDir), RootDirName, SlotsDirName, slotDirName(targetSlot), BinaryName)
		if err := m.cfg.Validator.Validate(ctx, binPath, rel.Version); err != nil {
			_ = removeSlotBinary(coreRoot, targetSlot)
			if errors.Is(err, ErrCandidateValidation) {
				return err
			}
			return fmt.Errorf("%w: %v", ErrCandidateValidation, err)
		}

		st.Channel = ch
		st.StagedSlot = targetSlot
		st.StagedVersion = rel.Version
		st.StagedSHA256 = gotSHA
		st.StagedKeyID = gotKeyID
		st.StagedAt = now.Format(time.RFC3339)
		st.CheckpointID = cpID
		st.UpdatedAt = now.Format(time.RFC3339)
		if err := writeUpdateState(coreRoot, st); err != nil {
			_ = removeSlotBinary(coreRoot, targetSlot)
			return err
		}
		res = StageResult{
			Outcome:       "ok",
			Channel:       ch,
			FromVersion:   cp.ActiveVersion,
			TargetVersion: rel.Version,
			TargetSlot:    targetSlot,
			SHA256:        gotSHA,
			KeyID:         gotKeyID,
			CheckpointID:  cpID,
			State:         st,
		}
		return nil
	})
	return res, err
}
