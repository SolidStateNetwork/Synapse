// Package stage6svc coordinates declarative, shell-free Stage 6 blueprints,
// bounded DAG playbooks with replay-protected webhooks, project governance,
// symlink-jailed lexicon documents and cartridges, and signed system update plans.
// Production files strictly obey N4 import isolation (stdlib + internal/{audit,events,probeguard,store}).
package stage6svc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxActorRunes  = 96
	maxReasonRunes = 240
)

var (
	slugPattern        = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	cartridgeIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
	hex64LowerPattern  = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type replayEntry struct {
	key       string
	expiresAt time.Time
}

// Service implements Stage 6 operational orchestration over secret-free SQLite metadata.
type Service struct {
	store       *store.Store
	audit       Audit
	outbox      Outbox
	secrets     SecretStore
	checkpoints CheckpointCoordinator
	applier     UpdateApplier
	verifier    SignatureVerifier
	approvals   ApprovalVerifier
	dataDir     string
	now         Clock

	stateMu     sync.Mutex
	fileMu      sync.Mutex
	replayMu    sync.Mutex
	replay      map[string]time.Time
	replayQueue []replayEntry
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// New validates required dependencies and constructs a Stage 6 Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("stage6: store, audit, and outbox are required")
	}
	secrets, checkpoints, applier, verifier, approvals := cfg.Secrets, cfg.Checkpoints, cfg.Applier, cfg.Verifier, cfg.Approvals
	if isNilInterface(secrets) {
		secrets = nil
	}
	if isNilInterface(checkpoints) {
		checkpoints = nil
	}
	if isNilInterface(applier) {
		applier = nil
	}
	if isNilInterface(verifier) {
		verifier = nil
	}
	if isNilInterface(approvals) {
		approvals = nil
	}
	now := cfg.Now
	if now == nil {
		now = func() time.Time { return time.Now().UTC() }
	}
	return &Service{
		store:       cfg.Store,
		audit:       cfg.Audit,
		outbox:      cfg.Outbox,
		secrets:     secrets,
		checkpoints: checkpoints,
		applier:     applier,
		verifier:    verifier,
		approvals:   approvals,
		dataDir:     strings.TrimSpace(cfg.DataDir),
		now:         now,
		replay:      make(map[string]time.Time),
	}, nil
}

func (s *Service) nowUTC() time.Time {
	return s.now().UTC()
}

func (s *Service) nowRFC3339() string {
	return s.nowUTC().Format(time.RFC3339)
}

// Status summarizes Stage 6 resources, governance, and capability availability.
func (s *Service) Status(ctx context.Context, projectID, nodeID string) (StatusView, error) {
	pid := defaultStr(strings.TrimSpace(projectID), DefaultProjectID)
	nid := defaultStr(strings.TrimSpace(nodeID), DefaultNodeID)
	if _, err := validateSlugID(pid); err != nil {
		return StatusView{}, err
	}
	if _, err := validateSlugID(nid); err != nil {
		return StatusView{}, err
	}
	bps, err := s.store.ListBlueprintDeployments(ctx, pid, nid, store.MaxStage6ListLimit)
	if err != nil {
		return StatusView{}, err
	}
	pbs, err := s.store.ListPlaybooks(ctx, pid, store.MaxStage6ListLimit)
	if err != nil {
		return StatusView{}, err
	}
	nodes, err := s.store.ListProjectNodeAssignments(ctx, pid, "", store.MaxStage6ListLimit)
	if err != nil {
		return StatusView{}, err
	}
	plans, err := s.store.ListSystemUpdatePlans(ctx, pid, store.MaxStage6ListLimit)
	if err != nil {
		return StatusView{}, err
	}
	vis, carts, err := s.loadGovernanceState(ctx, pid)
	if err != nil {
		return StatusView{}, err
	}
	return StatusView{
		ProjectID:                 pid,
		NodeID:                    nid,
		BlueprintCount:            len(bps),
		PlaybookCount:             len(pbs),
		AssignedNodeCount:         len(nodes),
		UpdatePlanCount:           len(plans),
		Visibility:                vis,
		ActiveCartridges:          carts,
		ApplierAvailable:          s.applier != nil,
		VaultAvailable:            s.secrets != nil,
		CheckpointAvailable:       s.checkpoints != nil,
		VerifierAvailable:         s.verifier != nil,
		ApprovalVerifierAvailable: s.approvals != nil,
	}, nil
}

func (s *Service) verifyTier3Approval(ctx context.Context, projectID, action, targetID, planSHA, approvalID string) error {
	clean := strings.TrimSpace(approvalID)
	if clean == "" || hasControl(clean) || len(clean) > 128 {
		return ErrApprovalRequired
	}
	if s.approvals == nil {
		return ErrApprovalRequired
	}
	if err := s.approvals.VerifyApproval(ctx, ApprovalCheck{
		ProjectID:  projectID,
		Action:     action,
		TargetID:   targetID,
		PlanSHA256: planSHA,
		ApprovalID: clean,
	}); err != nil {
		return ErrApprovalRequired
	}
	return nil
}

func (s *Service) requireCheckpoint(ctx context.Context, projectID, nodeID, title, summary string, files []string) (string, error) {
	if s.checkpoints == nil {
		return "", ErrCheckpointUnavailable
	}
	id, err := s.checkpoints.CreatePreFlightCheckpoint(ctx, projectID, nodeID, title, summary, files)
	if err != nil || strings.TrimSpace(id) == "" {
		return "", ErrCheckpointUnavailable
	}
	return strings.TrimSpace(id), nil
}

func (s *Service) safeAlertSummary(ctx context.Context, projectID, msg string, maxRunes int) string {
	vals, cleanup := s.collectKnownSecrets(ctx, projectID)
	defer cleanup()
	return safeAlertSummaryWithSecrets(msg, vals, maxRunes)
}

func (s *Service) appendAudit(ctx context.Context, actor, action, target, status, projectID, summary string, details map[string]any) {
	vals, cleanup := s.collectKnownSecrets(ctx, projectID)
	defer cleanup()
	safeSummary := truncateRunes(scrubWithKnownSecrets(summary, vals), maxReasonRunes)
	cleanDetails := make(map[string]any, len(details))
	for k, v := range details {
		cleanDetails[k] = scrubDetailValue(v, vals)
	}
	_, _ = s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.nowUTC(),
		Actor:     defaultStr(strings.TrimSpace(actor), "system"),
		Action:    action,
		Target:    target,
		Status:    status,
		Summary:   safeSummary,
		Details:   cleanDetails,
	})
}

type stateJSONSnapshot struct {
	UpdatedAt string                              `json:"updated_at"`
	Projects  map[string]stateJSONProjectSnapshot `json:"projects"`
}

type stateJSONProjectSnapshot struct {
	Visibility       string   `json:"visibility"`
	ActiveCartridges []string `json:"active_cartridges"`
	Nodes            []string `json:"nodes"`
}

// syncStateJSON writes <DataDir>/State.json atomically with 0600 permissions under s.stateMu.
func (s *Service) syncStateJSON(ctx context.Context) error {
	if s.dataDir == "" {
		return nil
	}
	s.stateMu.Lock()
	defer s.stateMu.Unlock()

	if _, err := ensureSafeDir(s.dataDir); err != nil {
		return err
	}
	govs, err := s.store.ListAllProjectGovernance(ctx)
	if err != nil {
		return err
	}
	assigns, err := s.store.ListAllProjectNodeAssignments(ctx)
	if err != nil {
		return err
	}
	snap := stateJSONSnapshot{
		UpdatedAt: s.nowRFC3339(),
		Projects:  make(map[string]stateJSONProjectSnapshot),
	}
	for _, g := range govs {
		var carts []string
		_ = json.Unmarshal([]byte(g.ActiveCartridgesJSON), &carts)
		if carts == nil {
			carts = make([]string, 0)
		}
		snap.Projects[g.ProjectID] = stateJSONProjectSnapshot{
			Visibility:       g.Visibility,
			ActiveCartridges: carts,
			Nodes:            make([]string, 0),
		}
	}
	for _, a := range assigns {
		entry := snap.Projects[a.ProjectID]
		if entry.Visibility == "" {
			entry.Visibility = "private"
		}
		if entry.ActiveCartridges == nil {
			entry.ActiveCartridges = make([]string, 0)
		}
		entry.Nodes = append(entry.Nodes, a.NodeID)
		snap.Projects[a.ProjectID] = entry
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(s.dataDir, "State.json"), append(data, '\n'), 0o600)
}

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".synapse-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	success = true
	return nil
}

func hasControl(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl)
}

func validateSlugID(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if !slugPattern.MatchString(clean) || strings.Contains(clean, "..") {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateCartridgeID(raw string) (string, error) {
	if hasControl(raw) {
		return "", ErrInvalidInput
	}
	clean := strings.TrimSpace(raw)
	if !cartridgeIDPattern.MatchString(clean) || strings.Contains(clean, "..") {
		return "", ErrInvalidInput
	}
	return clean, nil
}

func validateActor(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" || hasControl(clean) {
		return "system"
	}
	return truncateRunes(clean, maxActorRunes)
}

func defaultStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func truncateRunes(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxLen {
		return s
	}
	return string([]rune(s)[:maxLen])
}

func derivedID(prefix string, parts ...string) string {
	joined := prefix + "-" + strings.Join(parts, "-")
	var b strings.Builder
	for _, r := range strings.ToLower(joined) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) <= 64 {
		return out
	}
	sum := sha256.Sum256([]byte(joined))
	return strings.TrimRight(out[:51], "-_") + "-" + hex.EncodeToString(sum[:])[:12]
}

func canonicalSHA256(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// randomHexToken generates a CSPRNG hex token with the given prefix.
// The intermediate byte buffer is cleared before returning; note that Go strings are immutable.
func randomHexToken(prefix string, byteLen int) (string, error) {
	buf := make([]byte, byteLen)
	defer clear(buf)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func randomIdemSuffix() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return hex.EncodeToString(buf[:])
	}
	sum := sha256.Sum256([]byte(time.Now().UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:8])
}
