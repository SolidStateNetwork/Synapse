package mcp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	// Tier1Unleashed permits immediate execution of scope-authorized mutating tools.
	Tier1Unleashed = "TIER_1_UNLEASHED"
	// Tier2WorkspaceJail enforces workspace-jail path containment on mutating tools (default).
	Tier2WorkspaceJail = "TIER_2_WORKSPACE_JAIL"
	// Tier3Supervised pauses mutating tools until an admin approves the exact (tool, args_hash).
	Tier3Supervised = "TIER_3_SUPERVISED"

	// ApprovalStatusPending marks a Tier-3 approval awaiting admin review.
	ApprovalStatusPending = "pending"
	// ApprovalStatusApproved marks a Tier-3 approval cleared for single-use execution.
	ApprovalStatusApproved = "approved"
	// ApprovalStatusRejected marks a Tier-3 approval denied by an admin.
	ApprovalStatusRejected = "rejected"
	// ApprovalStatusConsumed marks an approved Tier-3 request that has already executed.
	ApprovalStatusConsumed = "consumed"

	maxApprovalRecords = 256
)

var (
	// ErrApprovalNotFound signals an unknown approval_id.
	ErrApprovalNotFound = errors.New("mcp: approval not found")
	// ErrApprovalMismatch signals an approval_id that is not approved, already consumed,
	// or bound to a different tool or arguments hash.
	ErrApprovalMismatch = errors.New("mcp: approval mismatch or not approved")
	// ErrApprovalInvalidState signals an invalid approval state transition.
	ErrApprovalInvalidState = errors.New("mcp: approval is not pending")
	// ErrWorkspaceJailViolation signals a path escaping the allowed workspace jail.
	ErrWorkspaceJailViolation = errors.New("mcp: path escapes TIER_2_WORKSPACE_JAIL")
)

// ApprovalRecord stores one sanitized Tier-3 supervised execution request.
type ApprovalRecord struct {
	ID            string         `json:"approval_id"`
	Tool          string         `json:"tool"`
	ProjectID     string         `json:"project_id"`
	RequestedBy   string         `json:"requested_by"`
	ArgsHash      string         `json:"args_hash"`
	SanitizedArgs map[string]any `json:"sanitized_args"`
	Status        string         `json:"status"`
	CreatedAt     string         `json:"created_at"`
	DecidedBy     string         `json:"decided_by,omitempty"`
	DecidedAt     string         `json:"decided_at,omitempty"`
}

// IsValidTier reports whether raw matches one of the three Synapse autonomy tiers.
func IsValidTier(raw string) bool {
	switch strings.TrimSpace(raw) {
	case Tier1Unleashed, Tier2WorkspaceJail, Tier3Supervised:
		return true
	default:
		return false
	}
}

// NormalizeTier validates raw and defaults empty input to TIER_2_WORKSPACE_JAIL.
func NormalizeTier(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return Tier2WorkspaceJail, nil
	}
	if !IsValidTier(trimmed) {
		return "", ErrInvalidParams
	}
	return trimmed, nil
}

func tierRank(tier string) int {
	switch tier {
	case Tier1Unleashed:
		return 1
	case Tier2WorkspaceJail:
		return 2
	case Tier3Supervised:
		return 3
	default:
		return 2
	}
}

func strictestTier(a, b string) string {
	if tierRank(b) > tierRank(a) {
		return b
	}
	return a
}

// ValidateWorkspaceJailPath rejects traversal segments, control characters, and
// absolute paths outside /workspace or dataDir under TIER_2_WORKSPACE_JAIL.
func ValidateWorkspaceJailPath(rawPath, dataDir string) error {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return nil
	}
	if hasControlChar(trimmed) || strings.ContainsRune(trimmed, '\\') {
		return ErrWorkspaceJailViolation
	}
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == ".." {
			return ErrWorkspaceJailViolation
		}
	}
	clean := filepath.Clean(trimmed)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return ErrWorkspaceJailViolation
	}
	if filepath.IsAbs(clean) {
		if clean == "/workspace" || strings.HasPrefix(clean, "/workspace/") {
			return nil
		}
		if dd := strings.TrimSpace(dataDir); dd != "" {
			cleanDD := filepath.Clean(dd)
			if clean == cleanDD || strings.HasPrefix(clean, cleanDD+string(filepath.Separator)) {
				return nil
			}
		}
		return ErrWorkspaceJailViolation
	}
	return nil
}

var workspacePathArgKeys = []string{
	"path",
	"file_path",
	"db_path",
	"compose_path",
	"target_dir",
}

func validateWorkspaceJailArgs(args map[string]any, dataDir string) error {
	for _, key := range workspacePathArgKeys {
		raw, ok := args[key]
		if !ok || raw == nil {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			continue
		}
		if err := ValidateWorkspaceJailPath(s, dataDir); err != nil {
			return err
		}
	}
	return nil
}

// hashApprovalArgs computes a deterministic SHA-256 hex digest of args excluding approval_id.
func hashApprovalArgs(args map[string]any) (string, error) {
	filtered := make(map[string]any, len(args))
	for k, v := range args {
		if k == "approval_id" {
			continue
		}
		filtered[k] = v
	}
	canonical, err := json.Marshal(filtered)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

func randomHexToken(numBytes int) string {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%08x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func sanitizeArgsMap(args map[string]any, knownSecrets []string) map[string]any {
	if len(args) == 0 {
		return map[string]any{}
	}
	filtered := make(map[string]any, len(args))
	for k, v := range args {
		if k == "approval_id" {
			continue
		}
		// Never retain plaintext secret values in approval or checkpoint records.
		if strings.EqualFold(k, "value") || isSecretFieldName(k) {
			filtered[k] = RedactedPlaceholder
			continue
		}
		filtered[k] = v
	}
	scrubbed, ok := ScrubValue(filtered, knownSecrets).(map[string]any)
	if !ok {
		return map[string]any{}
	}
	return scrubbed
}

// ApprovalStore manages Tier-3 supervised execution approvals in a bounded, thread-safe store.
type ApprovalStore struct {
	mu      sync.RWMutex
	clock   func() time.Time
	order   []string
	records map[string]*ApprovalRecord
}

// NewApprovalStore constructs an ApprovalStore with an optional deterministic clock.
func NewApprovalStore(clock func() time.Time) *ApprovalStore {
	if clock == nil {
		clock = time.Now
	}
	return &ApprovalStore{
		clock:   clock,
		order:   []string{},
		records: map[string]*ApprovalRecord{},
	}
}

// CreatePending records a sanitized pending Tier-3 approval request.
func (a *ApprovalStore) CreatePending(
	tool string,
	projectID string,
	actor string,
	args map[string]any,
	knownSecrets []string,
) (ApprovalRecord, error) {
	argsHash, err := hashApprovalArgs(args)
	if err != nil {
		return ApprovalRecord{}, err
	}
	now := a.clock().UTC()
	id := fmt.Sprintf("apr-%d-%s", now.Unix(), randomHexToken(4))
	rec := &ApprovalRecord{
		ID:            id,
		Tool:          tool,
		ProjectID:     projectID,
		RequestedBy:   actor,
		ArgsHash:      argsHash,
		SanitizedArgs: sanitizeArgsMap(args, knownSecrets),
		Status:        ApprovalStatusPending,
		CreatedAt:     now.Format(time.RFC3339),
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.order) >= maxApprovalRecords {
		evictID := a.order[0]
		a.order = a.order[1:]
		delete(a.records, evictID)
	}
	a.order = append(a.order, id)
	a.records[id] = rec
	return *rec, nil
}

// List returns approval records (newest first), optionally filtered by projectID.
func (a *ApprovalStore) List(projectID string) []ApprovalRecord {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]ApprovalRecord, 0, len(a.order))
	for i := len(a.order) - 1; i >= 0; i-- {
		rec, ok := a.records[a.order[i]]
		if !ok {
			continue
		}
		if projectID != "" && rec.ProjectID != projectID {
			continue
		}
		out = append(out, *rec)
	}
	return out
}

// Approve transitions a pending approval record to approved.
func (a *ApprovalStore) Approve(id, actor string) (ApprovalRecord, error) {
	return a.decide(id, "", actor, ApprovalStatusApproved)
}

// Reject transitions a pending approval record to rejected.
func (a *ApprovalStore) Reject(id, actor string) (ApprovalRecord, error) {
	return a.decide(id, "", actor, ApprovalStatusRejected)
}

// ApproveForProject transitions a pending approval record owned by projectID to approved.
func (a *ApprovalStore) ApproveForProject(id, projectID, actor string) (ApprovalRecord, error) {
	return a.decide(id, projectID, actor, ApprovalStatusApproved)
}

// RejectForProject transitions a pending approval record owned by projectID to rejected.
func (a *ApprovalStore) RejectForProject(id, projectID, actor string) (ApprovalRecord, error) {
	return a.decide(id, projectID, actor, ApprovalStatusRejected)
}

func (a *ApprovalStore) decide(id, projectID, actor, targetStatus string) (ApprovalRecord, error) {
	cleanID := strings.TrimSpace(id)
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.records[cleanID]
	if !ok {
		return ApprovalRecord{}, ErrApprovalNotFound
	}
	if projectID != "" && rec.ProjectID != projectID {
		return ApprovalRecord{}, ErrApprovalNotFound
	}
	if rec.Status != ApprovalStatusPending {
		return ApprovalRecord{}, ErrApprovalInvalidState
	}
	rec.Status = targetStatus
	rec.DecidedBy = actor
	rec.DecidedAt = a.clock().UTC().Format(time.RFC3339)
	return *rec, nil
}

// VerifyAndConsume atomically verifies that id is approved for (tool, args_hash)
// and marks it consumed so it cannot be replayed.
func (a *ApprovalStore) VerifyAndConsume(id, tool string, args map[string]any) error {
	return a.verifyAndConsume(id, tool, "", args)
}

// VerifyAndConsumeForProject atomically verifies that id is approved for (tool, projectID, args_hash)
// and marks it consumed so it cannot be replayed across tools, projects, or arguments.
func (a *ApprovalStore) VerifyAndConsumeForProject(id, tool, projectID string, args map[string]any) error {
	return a.verifyAndConsume(id, tool, projectID, args)
}

func (a *ApprovalStore) verifyAndConsume(id, tool, projectID string, args map[string]any) error {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return ErrApprovalMismatch
	}
	argsHash, err := hashApprovalArgs(args)
	if err != nil {
		return ErrApprovalMismatch
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	rec, ok := a.records[cleanID]
	if !ok {
		return ErrApprovalMismatch
	}
	if projectID != "" && rec.ProjectID != projectID {
		return ErrApprovalMismatch
	}
	if rec.Status != ApprovalStatusApproved || rec.Tool != tool || rec.ArgsHash != argsHash {
		return ErrApprovalMismatch
	}
	rec.Status = ApprovalStatusConsumed
	return nil
}
