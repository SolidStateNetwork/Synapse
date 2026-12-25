package mcp

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxCheckpointRecords = 256

// Checkpoint captures sanitized pre-change metadata before a mutating MCP tool runs.
type Checkpoint struct {
	ID         string         `json:"checkpoint_id"`
	Tool       string         `json:"tool"`
	ProjectID  string         `json:"project_id"`
	Actor      string         `json:"actor"`
	Title      string         `json:"title,omitempty"`
	Summary    string         `json:"summary,omitempty"`
	CreatedAt  string         `json:"created_at"`
	Metadata   map[string]any `json:"metadata"`
	RolledBack bool           `json:"rolled_back"`
}

// CheckpointInput specifies fields for creating a Pre-Flight Time-Machine Checkpoint.
type CheckpointInput struct {
	Tool      string
	ProjectID string
	Actor     string
	Title     string
	Summary   string
	Metadata  map[string]any
}

// CheckpointStore stores Pre-Flight Time-Machine Checkpoints in a bounded, thread-safe ring.
type CheckpointStore struct {
	mu      sync.RWMutex
	clock   func() time.Time
	order   []string
	records map[string]*Checkpoint
}

// NewCheckpointStore constructs a CheckpointStore with an optional deterministic clock.
func NewCheckpointStore(clock func() time.Time) *CheckpointStore {
	if clock == nil {
		clock = time.Now
	}
	return &CheckpointStore{
		clock:   clock,
		order:   []string{},
		records: map[string]*Checkpoint{},
	}
}

// Create records a new chk-<unix>-<rand> checkpoint with secret-scrubbed metadata.
func (c *CheckpointStore) Create(in CheckpointInput, knownSecrets []string) Checkpoint {
	now := c.clock().UTC()
	id := fmt.Sprintf("chk-%d-%s", now.Unix(), randomHexToken(4))
	title, _ := ScrubText(strings.TrimSpace(in.Title), knownSecrets)
	summary, _ := ScrubText(strings.TrimSpace(in.Summary), knownSecrets)
	rec := &Checkpoint{
		ID:        id,
		Tool:      strings.TrimSpace(in.Tool),
		ProjectID: strings.TrimSpace(in.ProjectID),
		Actor:     strings.TrimSpace(in.Actor),
		Title:     title,
		Summary:   summary,
		CreatedAt: now.Format(time.RFC3339),
		Metadata:  sanitizeArgsMap(in.Metadata, knownSecrets),
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.order) >= maxCheckpointRecords {
		evictID := c.order[0]
		c.order = c.order[1:]
		delete(c.records, evictID)
	}
	c.order = append(c.order, id)
	c.records[id] = rec
	return *rec
}

// Get returns a single checkpoint by ID.
func (c *CheckpointStore) Get(id string) (Checkpoint, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	rec, ok := c.records[strings.TrimSpace(id)]
	if !ok {
		return Checkpoint{}, false
	}
	return *rec, true
}

// List returns checkpoints (newest first), optionally filtered by projectID.
func (c *CheckpointStore) List(projectID string) []Checkpoint {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Checkpoint, 0, len(c.order))
	for i := len(c.order) - 1; i >= 0; i-- {
		rec, ok := c.records[c.order[i]]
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

// MarkRolledBack marks an existing checkpoint as rolled back.
func (c *CheckpointStore) MarkRolledBack(id string) (Checkpoint, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.records[strings.TrimSpace(id)]
	if !ok {
		return Checkpoint{}, false
	}
	rec.RolledBack = true
	return *rec, true
}

type checkpointCtxKey struct{}

func withCheckpointID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, checkpointCtxKey{}, id)
}

func checkpointIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(checkpointCtxKey{}).(string)
	return id
}

func attachCheckpointID(out any, chkID string) {
	if chkID == "" {
		return
	}
	if m, ok := out.(map[string]any); ok {
		if _, exists := m["checkpoint_id"]; !exists {
			m["checkpoint_id"] = chkID
		}
	}
}

func (s *Server) prepareToolExecution(
	ctx context.Context,
	caller Caller,
	actor string,
	projID string,
	tool RegisteredTool,
	args map[string]any,
) (context.Context, string, any, *RPCError) {
	if tool.Def.Annotations.ReadOnlyHint {
		return ctx, "", nil, nil
	}
	if adminActs := opsToolAdminActions[tool.Def.Name]; len(adminActs) > 0 {
		act, actErr := optionalStringArg(args, "action")
		if actErr != nil {
			return ctx, "", nil, &RPCError{Code: CodeInvalidParams, Message: "invalid action"}
		}
		if slices.Contains(adminActs, act) && !HasScope(caller.Scopes, ScopeAdmin) {
			_ = s.appendAudit(ctx, actor, "mcp.tool.denied", tool.Def.Name, "denied", "Admin scope required for requested tool action", map[string]any{
				"tool":   tool.Def.Name,
				"action": act,
			})
			return ctx, "", nil, &RPCError{Code: CodeForbidden, Message: "requested tool action is forbidden for caller scope"}
		}
	}
	tier := s.AutonomyTier()
	if strings.TrimSpace(caller.AutonomyTier) != "" {
		norm, err := NormalizeTier(caller.AutonomyTier)
		if err != nil {
			return ctx, "", nil, &RPCError{Code: CodeInvalidParams, Message: "invalid caller autonomy tier"}
		}
		tier = strictestTier(tier, norm)
	}

	if tier == Tier2WorkspaceJail {
		if err := validateWorkspaceJailArgs(args, s.dataDir); err != nil {
			_ = s.appendAudit(ctx, actor, "mcp.tool.denied", tool.Def.Name, "denied", "TIER_2_WORKSPACE_JAIL path escape blocked", map[string]any{
				"tool": tool.Def.Name,
				"tier": tier,
			})
			return ctx, "", nil, &RPCError{Code: CodeForbidden, Message: "path escapes TIER_2_WORKSPACE_JAIL"}
		}
	}

	if tool.Def.Name != "core_manage_approvals" {
		aprID, err := optionalStringArg(args, "approval_id")
		if err != nil {
			return ctx, "", nil, &RPCError{Code: CodeInvalidParams, Message: "invalid approval_id"}
		}
		if tier == Tier3Supervised && aprID == "" {
			knownSecrets, _ := s.resolveKnownSecrets(ctx)
			rec, createErr := s.approvals.CreatePending(tool.Def.Name, projID, actor, args, knownSecrets)
			if createErr != nil {
				return ctx, "", nil, &RPCError{Code: CodeInternalError, Message: "failed to record pending approval"}
			}
			_ = s.appendAudit(ctx, actor, "mcp.tool.pending_approval", tool.Def.Name, "pending", "Paused mutating tool under TIER_3_SUPERVISED", map[string]any{
				"tool":        tool.Def.Name,
				"approval_id": rec.ID,
				"tier":        Tier3Supervised,
			})
			return ctx, "", map[string]any{
				"ok":          true,
				"status":      "pending_approval",
				"approval_id": rec.ID,
				"tier":        Tier3Supervised,
				"message":     "Execution paused pending admin approval under TIER_3_SUPERVISED",
			}, nil
		}
		if aprID != "" {
			if err := s.approvals.VerifyAndConsumeForProject(aprID, tool.Def.Name, projID, args); err != nil {
				_ = s.appendAudit(ctx, actor, "mcp.tool.denied", tool.Def.Name, "denied", "Invalid or unverified approval_id rejected", map[string]any{
					"tool":        tool.Def.Name,
					"approval_id": aprID,
				})
				return ctx, "", nil, &RPCError{Code: CodeForbidden, Message: "approval_id is not approved, already used, or does not match tool/project/arguments"}
			}
		}
	}

	if tool.Def.Name == "core_manage_approvals" || tool.Def.Name == "core_manage_checkpoint" {
		return ctx, "", nil, nil
	}
	knownSecrets, _ := s.resolveKnownSecrets(ctx)
	chk := s.checkpoints.Create(CheckpointInput{
		Tool:      tool.Def.Name,
		ProjectID: projID,
		Actor:     actor,
		Title:     "Pre-flight checkpoint: " + tool.Def.Name,
		Metadata:  args,
	}, knownSecrets)
	return withCheckpointID(ctx, chk.ID), chk.ID, nil, nil
}
