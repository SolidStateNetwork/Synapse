package opsguard

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxCheckpointTitleRunes   = 200
	maxCheckpointSummaryRunes = 2000
	maxCheckpointFiles        = 64
	maxCheckpointFileLen      = 256
	maxCheckpointServices     = 64
	maxServiceNameLen         = 128
)

// CheckpointServiceItem captures a lightweight service entry stored with a checkpoint.
type CheckpointServiceItem struct {
	ServiceID string `json:"service_id"`
	Name      string `json:"name"`
	Port      int    `json:"port"`
	Healthy   bool   `json:"healthy"`
}

// FirewallPolicySnapshot stores declarative firewall state for deterministic rollback.
type FirewallPolicySnapshot struct {
	Policy  FirewallPolicyView   `json:"policy"`
	IPRules []FirewallIPRuleView `json:"ip_rules"`
}

// CheckpointView is the secret-free, rollback_cmd-free API view of a checkpoint.
type CheckpointView struct {
	ID             string                  `json:"id"`
	ProjectID      string                  `json:"project_id"`
	NodeID         string                  `json:"node_id"`
	Title          string                  `json:"title"`
	Actor          string                  `json:"actor"`
	Kind           string                  `json:"kind"`
	Summary        string                  `json:"summary"`
	Files          []string                `json:"files"`
	Services       []CheckpointServiceItem `json:"services"`
	HasPolicySnap  bool                    `json:"has_policy_snapshot"`
	CreatedAt      string                  `json:"created_at"`
	RestoredAt     string                  `json:"restored_at"`
	RestoreStatus  string                  `json:"restore_status"`
	policySnapshot string
}

// CreateCheckpointInput defines accepted fields for creating a manual or MCP pre-flight checkpoint.
// It deliberately omits rollback_cmd so strict JSON decoding rejects shell rollback strings.
type CreateCheckpointInput struct {
	ID        string                  `json:"id,omitempty"`
	ProjectID string                  `json:"project_id,omitempty"`
	NodeID    string                  `json:"node_id,omitempty"`
	Title     string                  `json:"title"`
	Kind      string                  `json:"kind,omitempty"`
	Summary   string                  `json:"summary,omitempty"`
	Files     []string                `json:"files,omitempty"`
	Services  []CheckpointServiceItem `json:"services,omitempty"`
}

// CreateCheckpoint validates, scrubs secrets, persists a checkpoint with FIFO retention,
// writes a hash-chained audit record, and emits checkpoint.created.
func (s *Service) CreateCheckpoint(
	ctx context.Context,
	actor string,
	in CreateCheckpointInput,
) (CheckpointView, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return CheckpointView{}, err
	}
	projectID, err := normalizeOptionalSlug(in.ProjectID, DefaultProjectID)
	if err != nil {
		return CheckpointView{}, err
	}
	nodeID, err := normalizeOptionalSlug(in.NodeID, DefaultNodeID)
	if err != nil {
		return CheckpointView{}, err
	}
	now := s.clock().UTC()
	cpID := strings.TrimSpace(in.ID)
	if cpID == "" {
		cpID = generateID("chk", now)
	} else if err := ValidateCheckpointID(cpID); err != nil {
		return CheckpointView{}, err
	}
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = KindManual
	}
	if kind != KindManual && kind != KindMCPPreflight {
		return CheckpointView{}, ErrInvalidInput
	}
	if hasControlOrInvalidUTF8(in.Title) {
		return CheckpointView{}, ErrInvalidInput
	}
	titleRaw := strings.TrimSpace(in.Title)
	if titleRaw == "" || utf8.RuneCountInString(titleRaw) > maxCheckpointTitleRunes {
		return CheckpointView{}, ErrInvalidInput
	}
	if len(in.Files) > maxCheckpointFiles || len(in.Services) > maxCheckpointServices {
		return CheckpointView{}, ErrInvalidInput
	}
	if !utf8.ValidString(in.Summary) || utf8.RuneCountInString(in.Summary) > maxCheckpointSummaryRunes {
		return CheckpointView{}, ErrInvalidInput
	}

	known := s.resolveKnownSecrets(ctx)
	title := scrubText(titleRaw, known)
	summary := scrubText(strings.TrimSpace(in.Summary), known)
	files := make([]string, 0, len(in.Files))
	for _, f := range in.Files {
		clean := scrubText(strings.TrimSpace(f), known)
		if clean == "" || utf8.RuneCountInString(clean) > maxCheckpointFileLen {
			return CheckpointView{}, ErrInvalidInput
		}
		files = append(files, clean)
	}
	services := make([]CheckpointServiceItem, 0, len(in.Services))
	for _, svc := range in.Services {
		svcID := scrubText(strings.TrimSpace(svc.ServiceID), known)
		svcName := scrubText(strings.TrimSpace(svc.Name), known)
		if svcName == "" || utf8.RuneCountInString(svcName) > maxServiceNameLen || svc.Port < 1 || svc.Port > 65535 {
			return CheckpointView{}, ErrInvalidInput
		}
		services = append(services, CheckpointServiceItem{
			ServiceID: truncateRunes(svcID, maxServiceNameLen),
			Name:      svcName,
			Port:      svc.Port,
			Healthy:   svc.Healthy,
		})
	}

	filesBytes, err := json.Marshal(files)
	if err != nil {
		return CheckpointView{}, err
	}
	servicesBytes, err := json.Marshal(services)
	if err != nil {
		return CheckpointView{}, err
	}
	createdAt := stamp(now)
	rec := store.CheckpointRecord{
		ID:           cpID,
		ProjectID:    projectID,
		NodeID:       nodeID,
		Title:        title,
		Actor:        cleanActor,
		Kind:         kind,
		Summary:      summary,
		FilesJSON:    string(filesBytes),
		ServicesJSON: string(servicesBytes),
		CreatedAt:    createdAt,
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.store.InsertCheckpoint(ctx, rec); err != nil {
		return CheckpointView{}, err
	}
	if err := s.auditAction(
		ctx,
		cleanActor,
		"checkpoint.created",
		cpID,
		fmt.Sprintf("Created %s checkpoint on %s/%s", kind, projectID, nodeID),
		map[string]any{
			"checkpoint_id": cpID,
			"project_id":    projectID,
			"node_id":       nodeID,
			"kind":          kind,
		},
	); err != nil {
		return CheckpointView{}, err
	}
	if err := s.publishEvent(
		ctx,
		TopicCheckpointCreated,
		"opsguard:checkpoint:"+cpID+":created",
		map[string]any{
			"checkpoint_id": cpID,
			"project_id":    projectID,
			"node_id":       nodeID,
			"kind":          kind,
			"created_at":    createdAt,
		},
	); err != nil {
		return CheckpointView{}, err
	}
	return checkpointRecordToView(rec), nil
}

// GetCheckpoint fetches a single checkpoint by ID.
func (s *Service) GetCheckpoint(ctx context.Context, id string) (CheckpointView, error) {
	if err := ValidateCheckpointID(id); err != nil {
		return CheckpointView{}, err
	}
	rec, err := s.store.GetCheckpoint(ctx, id)
	if err != nil {
		return CheckpointView{}, err
	}
	return checkpointRecordToView(rec), nil
}

// ListCheckpoints returns checkpoints for projectID (optionally filtered by nodeID), newest first.
// Performs a one-time, strictly read-only legacy Checkpoints.json import when SQLite has zero rows for projectID.
func (s *Service) ListCheckpoints(
	ctx context.Context,
	projectID, nodeID string,
	limit int,
) (string, []CheckpointView, error) {
	cleanProj, err := normalizeOptionalSlug(projectID, DefaultProjectID)
	if err != nil {
		return "", nil, err
	}
	cleanNode := ""
	if hasControlOrInvalidUTF8(nodeID) {
		return "", nil, ErrInvalidInput
	}
	if trimmed := strings.TrimSpace(nodeID); trimmed != "" {
		if err := ValidateSlugID(trimmed); err != nil {
			return "", nil, err
		}
		cleanNode = trimmed
	}
	if limit == 0 {
		limit = store.DefaultCheckpointsListLimit
	}
	if limit < 1 || limit > store.MaxCheckpointsListLimit {
		return "", nil, ErrInvalidInput
	}

	s.mu.Lock()
	cnt, cntErr := s.store.CountCheckpointsByProject(ctx, cleanProj)
	if cntErr == nil && cnt == 0 {
		_ = s.importLegacyCheckpointsLocked(ctx, cleanProj)
	}
	s.mu.Unlock()

	recs, err := s.store.ListCheckpoints(ctx, cleanProj, cleanNode, limit)
	if err != nil {
		return "", nil, err
	}
	views := make([]CheckpointView, 0, len(recs))
	for _, rec := range recs {
		views = append(views, checkpointRecordToView(rec))
	}
	return cleanProj, views, nil
}

// RollbackCheckpoint performs deterministic declarative SQLite policy restoration without executing
// any shell command or script. Re-validates Anti-Lockout invariants before mutating SQLite.
func (s *Service) RollbackCheckpoint(
	ctx context.Context,
	actor, checkpointID string,
) (CheckpointView, bool, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return CheckpointView{}, false, err
	}
	if err := ValidateCheckpointID(checkpointID); err != nil {
		return CheckpointView{}, false, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, err := s.store.GetCheckpoint(ctx, checkpointID)
	if err != nil {
		return CheckpointView{}, false, err
	}

	now := s.clock().UTC()
	nowStr := stamp(now)

	var (
		restorePol   *store.FirewallPolicyRecord
		restoreRules []store.FirewallIPRuleRecord
		fwRestored   bool
	)
	if strings.TrimSpace(rec.PolicySnapshotJSON) != "" {
		var snap FirewallPolicySnapshot
		if err := json.Unmarshal([]byte(rec.PolicySnapshotJSON), &snap); err != nil {
			return CheckpointView{}, false, ErrInvalidInput
		}
		polRec, ruleRecs, valErr := validateAndBuildSnapshotRecords(rec.ProjectID, rec.NodeID, snap, nowStr)
		if valErr != nil {
			return CheckpointView{}, false, valErr
		}
		restorePol = &polRec
		restoreRules = ruleRecs
		fwRestored = true
	}

	updated, err := s.store.RollbackCheckpointTx(ctx, checkpointID, nowStr, restorePol, restoreRules)
	if err != nil {
		return CheckpointView{}, false, err
	}
	if err := s.auditAction(
		ctx,
		cleanActor,
		"checkpoint.rolled_back",
		checkpointID,
		fmt.Sprintf("Declarative rollback of checkpoint %s on %s/%s (firewall_restored=%t)", checkpointID, updated.ProjectID, updated.NodeID, fwRestored),
		map[string]any{
			"checkpoint_id":     checkpointID,
			"project_id":        updated.ProjectID,
			"node_id":           updated.NodeID,
			"firewall_restored": fwRestored,
		},
	); err != nil {
		return CheckpointView{}, false, err
	}
	if err := s.publishEvent(
		ctx,
		TopicCheckpointRolledBack,
		"opsguard:checkpoint:"+checkpointID+":rolled_back",
		map[string]any{
			"checkpoint_id":     checkpointID,
			"project_id":        updated.ProjectID,
			"node_id":           updated.NodeID,
			"firewall_restored": fwRestored,
			"restored_at":       nowStr,
		},
	); err != nil {
		return CheckpointView{}, false, err
	}
	return checkpointRecordToView(updated), fwRestored, nil
}

func checkpointRecordToView(rec store.CheckpointRecord) CheckpointView {
	files := []string{}
	if strings.TrimSpace(rec.FilesJSON) != "" {
		var decoded []string
		if json.Unmarshal([]byte(rec.FilesJSON), &decoded) == nil && decoded != nil {
			files = decoded
		}
	}
	services := []CheckpointServiceItem{}
	if strings.TrimSpace(rec.ServicesJSON) != "" {
		var decoded []CheckpointServiceItem
		if json.Unmarshal([]byte(rec.ServicesJSON), &decoded) == nil && decoded != nil {
			services = decoded
		}
	}
	return CheckpointView{
		ID:             rec.ID,
		ProjectID:      rec.ProjectID,
		NodeID:         rec.NodeID,
		Title:          rec.Title,
		Actor:          rec.Actor,
		Kind:           rec.Kind,
		Summary:        rec.Summary,
		Files:          files,
		Services:       services,
		HasPolicySnap:  strings.TrimSpace(rec.PolicySnapshotJSON) != "",
		CreatedAt:      rec.CreatedAt,
		RestoredAt:     rec.RestoredAt,
		RestoreStatus:  rec.RestoreStatus,
		policySnapshot: rec.PolicySnapshotJSON,
	}
}
