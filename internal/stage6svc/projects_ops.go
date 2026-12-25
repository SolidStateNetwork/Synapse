package stage6svc

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	publicBannerLine  = "> VISIBILITY: PUBLIC (Clean-Room Guard active)"
	privateBannerLine = "> VISIBILITY: PRIVATE"
)

func tierRank(tier string) int {
	switch tier {
	case AutonomyTier1:
		return 1
	case AutonomyTier2:
		return 2
	case AutonomyTier3:
		return 3
	default:
		return 0
	}
}

func (s *Service) loadGovernanceState(ctx context.Context, projectID string) (visibility string, cartridges []string, err error) {
	rec, err := s.store.GetProjectGovernance(ctx, projectID)
	if errors.Is(err, ErrNotFound) {
		return "private", make([]string, 0), nil
	}
	if err != nil {
		return "", nil, err
	}
	carts := make([]string, 0)
	_ = json.Unmarshal([]byte(rec.ActiveCartridgesJSON), &carts)
	return rec.Visibility, carts, nil
}

func (s *Service) publishProjectUpdated(ctx context.Context, tx *sql.Tx, projectID, kind string) error {
	_, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{
		TenantID:       "default",
		Topic:          TopicProjectUpdated,
		IdempotencyKey: "proj-" + projectID + "-" + kind + "-" + randomIdemSuffix(),
		Payload: map[string]any{
			"project_id": projectID,
			"kind":       kind,
		},
	})
	return err
}

// ListProjectNodes lists assigned nodes for projectID.
func (s *Service) ListProjectNodes(ctx context.Context, projectID string, limit int) ([]ProjectNodeView, error) {
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return nil, err
	}
	rows, err := s.store.ListProjectNodeAssignments(ctx, pid, "", limit)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectNodeView, 0, len(rows))
	for _, r := range rows {
		out = append(out, ProjectNodeView{
			ProjectID:    r.ProjectID,
			NodeID:       r.NodeID,
			AutonomyTier: r.AutonomyTier,
			AssignedBy:   r.AssignedBy,
			CreatedAt:    r.CreatedAt,
			UpdatedAt:    r.UpdatedAt,
		})
	}
	return out, nil
}

// AssignProjectNode assigns or updates a node's autonomy tier on a project.
// Relaxing a node's autonomy tier to a more permissive tier (lower rank, e.g. TIER_3 -> TIER_2)
// requires TIER_3_SUPERVISED approval.
func (s *Service) AssignProjectNode(ctx context.Context, actor string, in ProjectNodeInput) (ProjectNodeView, error) {
	act := validateActor(actor)
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(in.ProjectID), DefaultProjectID))
	if err != nil {
		return ProjectNodeView{}, err
	}
	nid, err := validateSlugID(in.NodeID)
	if err != nil {
		return ProjectNodeView{}, err
	}
	tier := defaultStr(strings.TrimSpace(in.AutonomyTier), AutonomyTier2)
	newRank := tierRank(tier)
	if newRank == 0 {
		return ProjectNodeView{}, ErrInvalidInput
	}
	if existing, gerr := s.store.GetProjectNodeAssignment(ctx, pid, nid); gerr == nil {
		if newRank < tierRank(existing.AutonomyTier) {
			planSHA := canonicalSHA256(map[string]any{"project_id": pid, "node_id": nid, "from": existing.AutonomyTier, "to": tier})
			if err := s.verifyTier3Approval(ctx, pid, "project.relax_tier", nid, planSHA, in.ApprovalID); err != nil {
				return ProjectNodeView{}, err
			}
		}
	} else if !errors.Is(gerr, ErrNotFound) {
		return ProjectNodeView{}, gerr
	}
	now := s.nowRFC3339()
	saved, err := s.store.CommitProjectNodeAssignmentTx(ctx, store.ProjectNodeAssignmentRecord{
		ProjectID:    pid,
		NodeID:       nid,
		AutonomyTier: tier,
		AssignedBy:   act,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, func(tx *sql.Tx) error {
		return s.publishProjectUpdated(ctx, tx, pid, "node_assigned")
	})
	if err != nil {
		return ProjectNodeView{}, err
	}
	if err := s.syncStateJSON(ctx); err != nil {
		return ProjectNodeView{}, err
	}
	s.appendAudit(ctx, act, "stage6.project.node_assign", pid+"/"+nid, "ok", pid, "Assigned node "+nid+" as "+tier, map[string]any{"autonomy_tier": tier})
	return ProjectNodeView{
		ProjectID:    saved.ProjectID,
		NodeID:       saved.NodeID,
		AutonomyTier: saved.AutonomyTier,
		AssignedBy:   saved.AssignedBy,
		CreatedAt:    saved.CreatedAt,
		UpdatedAt:    saved.UpdatedAt,
	}, nil
}

// UnassignProjectNode removes a node assignment from a project and updates State.json.
func (s *Service) UnassignProjectNode(ctx context.Context, actor, projectID, nodeID string) error {
	act := validateActor(actor)
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return err
	}
	nid, err := validateSlugID(nodeID)
	if err != nil {
		return err
	}
	if _, err := s.store.CommitProjectNodeUnassignTx(ctx, pid, nid, func(tx *sql.Tx) error {
		return s.publishProjectUpdated(ctx, tx, pid, "node_unassigned")
	}); err != nil {
		return err
	}
	if err := s.syncStateJSON(ctx); err != nil {
		return err
	}
	s.appendAudit(ctx, act, "stage6.project.node_unassign", pid+"/"+nid, "ok", pid, "Unassigned node "+nid, nil)
	return nil
}

// GetProjectVisibility returns the project's visibility mode and active cartridges.
func (s *Service) GetProjectVisibility(ctx context.Context, projectID string) (ProjectVisibilityView, error) {
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return ProjectVisibilityView{}, err
	}
	rec, err := s.store.GetProjectGovernance(ctx, pid)
	if errors.Is(err, ErrNotFound) {
		return ProjectVisibilityView{ProjectID: pid, Visibility: "private", ActiveCartridges: make([]string, 0)}, nil
	}
	if err != nil {
		return ProjectVisibilityView{}, err
	}
	carts := make([]string, 0)
	_ = json.Unmarshal([]byte(rec.ActiveCartridgesJSON), &carts)
	return ProjectVisibilityView{
		ProjectID:        pid,
		Visibility:       rec.Visibility,
		ActiveCartridges: carts,
		UpdatedBy:        rec.UpdatedBy,
		UpdatedAt:        rec.UpdatedAt,
	}, nil
}

// SetProjectVisibility updates project visibility. Switching to "public" runs the
// Clean-Room Guard over existing lexicon docs and updates the AGENTS.md banner atomically.
func (s *Service) SetProjectVisibility(ctx context.Context, actor, projectID, visibility string) (ProjectVisibilityView, error) {
	act := validateActor(actor)
	pid, err := validateSlugID(defaultStr(strings.TrimSpace(projectID), DefaultProjectID))
	if err != nil {
		return ProjectVisibilityView{}, err
	}
	vis := strings.TrimSpace(visibility)
	if vis != "private" && vis != "public" {
		return ProjectVisibilityView{}, ErrInvalidInput
	}
	if vis == "public" && s.dataDir != "" {
		dir, derr := ensureSafeDir(s.dataDir, "projects", pid)
		if derr != nil {
			return ProjectVisibilityView{}, derr
		}
		for docName := range allowedLexiconDocs {
			docPath := filepath.Join(dir, docName)
			if err := checkSafeFileNoSymlink(docPath); err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return ProjectVisibilityView{}, err
			}
			raw, rerr := readFileCapped(docPath, MaxDocBytes)
			if rerr != nil {
				return ProjectVisibilityView{}, rerr
			}
			if cerr := checkCleanRoomContent(string(raw)); cerr != nil {
				return ProjectVisibilityView{}, fmt.Errorf("%w: %s", ErrCleanRoomViolation, docName)
			}
		}
	}
	_, carts, err := s.loadGovernanceState(ctx, pid)
	if err != nil {
		return ProjectVisibilityView{}, err
	}
	cartsJSON, _ := json.Marshal(carts)
	now := s.nowRFC3339()
	saved, err := s.store.CommitProjectGovernanceTx(ctx, store.ProjectGovernanceRecord{
		ProjectID:            pid,
		Visibility:           vis,
		ActiveCartridgesJSON: string(cartsJSON),
		UpdatedBy:            act,
		CreatedAt:            now,
		UpdatedAt:            now,
	}, func(tx *sql.Tx) error {
		return s.publishProjectUpdated(ctx, tx, pid, "visibility")
	})
	if err != nil {
		return ProjectVisibilityView{}, err
	}
	if s.dataDir != "" {
		if err := s.updateAgentsVisibilityBanner(pid, vis); err != nil {
			return ProjectVisibilityView{}, err
		}
		if err := s.syncStateJSON(ctx); err != nil {
			return ProjectVisibilityView{}, err
		}
	}
	s.appendAudit(ctx, act, "stage6.project.visibility", pid, "ok", pid, "Set visibility to "+vis, map[string]any{"visibility": vis})
	return ProjectVisibilityView{
		ProjectID:        pid,
		Visibility:       saved.Visibility,
		ActiveCartridges: carts,
		UpdatedBy:        saved.UpdatedBy,
		UpdatedAt:        saved.UpdatedAt,
	}, nil
}

func (s *Service) updateAgentsVisibilityBanner(projectID, visibility string) error {
	dir, err := ensureSafeDir(s.dataDir, "projects", projectID)
	if err != nil {
		return err
	}
	banner := privateBannerLine
	if visibility == "public" {
		banner = publicBannerLine
	}
	docPath := filepath.Join(dir, "AGENTS.md")
	existing := ""
	if err := checkSafeFileNoSymlink(docPath); err == nil {
		raw, rerr := readFileCapped(docPath, MaxDocBytes)
		if rerr != nil {
			return rerr
		}
		existing = string(raw)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var updated string
	switch {
	case strings.Contains(existing, publicBannerLine):
		updated = strings.Replace(existing, publicBannerLine, banner, 1)
	case strings.Contains(existing, privateBannerLine):
		updated = strings.Replace(existing, privateBannerLine, banner, 1)
	case existing == "":
		updated = "# AGENTS.md\n\n" + banner + "\n"
	default:
		updated = banner + "\n\n" + existing
	}
	return atomicWriteFile(docPath, []byte(updated), 0o600)
}
