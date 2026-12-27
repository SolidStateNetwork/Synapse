package cockpitsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// RegisterServiceUnitInput specifies a declarative host service unit to register.
// Protected life-support units may be registered for visibility with server-computed life_support=true.
type RegisterServiceUnitInput struct {
	ID          string `json:"id"`
	ProjectID   string `json:"project_id"`
	NodeID      string `json:"node_id"`
	UnitName    string `json:"unit_name"`
	DisplayName string `json:"display_name"`
}

// ServiceActionInput requests a reload or restart on a registered service unit.
type ServiceActionInput struct {
	UnitID     string `json:"unit_id"`
	Action     string `json:"action"`
	ApprovalID string `json:"approval_id"`
}

// ServiceActionOutcome reports the persisted result of a declarative service action.
type ServiceActionOutcome struct {
	Unit         store.CockpitServiceUnit `json:"unit"`
	CheckpointID string                   `json:"checkpoint_id"`
	PlanSHA256   string                   `json:"plan_sha256"`
	AutonomyTier string                   `json:"autonomy_tier"`
}

// CreateUpgradePlanInput defines a declarative OS package upgrade plan.
type CreateUpgradePlanInput struct {
	ID           string   `json:"id"`
	ProjectID    string   `json:"project_id"`
	NodeID       string   `json:"node_id"`
	Mode         string   `json:"mode"`
	RebootPolicy string   `json:"reboot_policy"`
	Packages     []string `json:"packages"`
}

// RegisterServiceUnit validates and persists a declarative service unit record.
func (s *Service) RegisterServiceUnit(ctx context.Context, actor string, in RegisterServiceUnitInput) (store.CockpitServiceUnit, error) {
	if !isValidSlug(in.ProjectID) || !isValidSlug(in.NodeID) {
		return store.CockpitServiceUnit{}, fmt.Errorf("%w: invalid project_id or node_id", ErrInvalidInput)
	}
	unitName, err := ValidateUnitName(in.UnitName)
	if err != nil {
		return store.CockpitServiceUnit{}, err
	}
	display, err := sanitizeDisplayName(in.DisplayName)
	if err != nil {
		return store.CockpitServiceUnit{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = randomID("svc")
	} else if !isValidSlug(id) {
		return store.CockpitServiceUnit{}, fmt.Errorf("%w: invalid unit id", ErrInvalidInput)
	}
	lifeSupport := IsLifeSupportUnit(unitName)
	tier := AutonomyTier2
	if lifeSupport {
		tier = AutonomyTier3
	}
	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return store.CockpitServiceUnit{}, err
	}
	rec, err := s.store.InsertCockpitServiceUnitTx(ctx, tx, store.CockpitServiceUnit{
		ID:           id,
		ProjectID:    in.ProjectID,
		NodeID:       in.NodeID,
		UnitName:     unitName,
		DisplayName:  display,
		AutonomyTier: tier,
		LifeSupport:  lifeSupport,
		LastStatus:   "registered",
		UpdatedAt:    s.nowRFC3339(),
	})
	if err != nil {
		_ = tx.Rollback()
		return store.CockpitServiceUnit{}, mapStoreErr(err)
	}
	if err := tx.Commit(); err != nil {
		return store.CockpitServiceUnit{}, err
	}
	s.appendAudit(ctx, actor, "cockpit.service.register", rec.ID, "ok", map[string]any{
		"project_id":   rec.ProjectID,
		"node_id":      rec.NodeID,
		"unit_name":    rec.UnitName,
		"life_support": rec.LifeSupport,
	})
	return rec, nil
}

// ListServiceUnits returns registered service units with optional filters.
func (s *Service) ListServiceUnits(ctx context.Context, projectID, nodeID string, limit int) ([]store.CockpitServiceUnit, error) {
	return s.store.ListCockpitServiceUnits(ctx, strings.TrimSpace(projectID), strings.TrimSpace(nodeID), limit)
}

// DeleteServiceUnit removes a registered service unit.
func (s *Service) DeleteServiceUnit(ctx context.Context, actor, id string) error {
	if !isValidSlug(id) {
		return fmt.Errorf("%w: invalid unit id", ErrInvalidInput)
	}
	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := s.store.DeleteCockpitServiceUnitTx(ctx, tx, id); err != nil {
		_ = tx.Rollback()
		return mapStoreErr(err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.appendAudit(ctx, actor, "cockpit.service.delete", id, "ok", nil)
	return nil
}

// ExecuteServiceAction enforces ADR-002 anti-lockout (re-evaluated from canonical unit_name),
// TIER_3 approval on restart, and ADR-004 Pre-Flight Checkpoints before calling CockpitApplier.
func validateCheckpointID(raw string) (string, bool) {
	id := strings.TrimSpace(raw)
	if id == "" || len(id) > 128 || hasControlOrInvalidUTF8(id) {
		return "", false
	}
	return id, true
}

func (s *Service) ExecuteServiceAction(ctx context.Context, actor string, in ServiceActionInput) (ServiceActionOutcome, error) {
	if !isValidSlug(in.UnitID) {
		return ServiceActionOutcome{}, fmt.Errorf("%w: invalid unit id", ErrInvalidInput)
	}
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	unit, err := s.store.GetCockpitServiceUnit(ctx, in.UnitID)
	if err != nil {
		return ServiceActionOutcome{}, mapStoreErr(err)
	}
	// Always re-evaluate anti-lockout from canonical unit_name (never trust stored life_support).
	plan, err := PlanServiceAction(ServiceActionPlanRequest{
		ProjectID: unit.ProjectID,
		NodeID:    unit.NodeID,
		UnitName:  unit.UnitName,
		Action:    in.Action,
	})
	if err != nil {
		if errors.Is(err, ErrAntiLockout) {
			act := strings.ToLower(strings.TrimSpace(in.Action))
			if act != ActionReload && act != ActionRestart {
				act = unit.LastAction
			}
			if btx, bErr := s.store.WriterDB().BeginTx(ctx, nil); bErr == nil {
				if uErr := s.store.UpdateCockpitServiceUnitStatusTx(ctx, btx, unit.ID, act, "blocked", unit.LastCheckpointID, unit.LastPlanSHA256, s.nowRFC3339()); uErr == nil {
					_ = btx.Commit()
				} else {
					_ = btx.Rollback()
				}
			}
		}
		s.appendAudit(ctx, actor, "cockpit.service.action", unit.ID, "rejected", map[string]any{
			"unit_name": unit.UnitName,
			"action":    in.Action,
			"reason":    "anti_lockout_or_invalid",
		})
		return ServiceActionOutcome{}, err
	}
	approvalID := strings.TrimSpace(in.ApprovalID)
	if plan.RequiresApproval && (approvalID == "" || s.approvals == nil) {
		return ServiceActionOutcome{}, ErrApprovalRequired
	}
	if s.applier == nil || !s.applier.Available() {
		return ServiceActionOutcome{}, ErrRuntimeUnavailable
	}
	if s.checkpoints == nil {
		return ServiceActionOutcome{}, ErrCheckpointUnavailable
	}
	if plan.RequiresApproval {
		if vErr := s.approvals.VerifyApproval(ctx, unit.ProjectID, ApprovalActionServiceRestart, unit.ID, plan.PlanSHA256, approvalID); vErr != nil {
			return ServiceActionOutcome{}, fmt.Errorf("%w: %v", ErrApprovalRequired, vErr)
		}
	}
	rawChkID, err := s.checkpoints.CreatePreFlightCheckpoint(
		ctx, unit.ProjectID, unit.NodeID,
		"cockpit-"+plan.Action+"-"+unit.UnitName,
		"Pre-flight checkpoint before declarative service "+plan.Action,
		nil,
	)
	chkID, ok := validateCheckpointID(rawChkID)
	if err != nil || !ok {
		return ServiceActionOutcome{}, ErrCheckpointUnavailable
	}

	applyErr := s.applier.ApplyServiceAction(ctx, *plan, chkID)
	status := "reloaded"
	evType := "cockpit.service.reloaded"
	if plan.Action == ActionRestart {
		status = "restarted"
		evType = "cockpit.service.restarted"
	}
	if applyErr != nil {
		status = "failed"
		evType = "cockpit.service.failed"
	}

	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return ServiceActionOutcome{}, err
	}
	if uErr := s.store.UpdateCockpitServiceUnitStatusTx(ctx, tx, unit.ID, plan.Action, status, chkID, plan.PlanSHA256, s.nowRFC3339()); uErr != nil {
		_ = tx.Rollback()
		return ServiceActionOutcome{}, mapStoreErr(uErr)
	}
	if _, _, pErr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
		TenantID: "default",
		Topic:    evType,
		Payload: map[string]any{
			"project_id":    unit.ProjectID,
			"unit_id":       unit.ID,
			"node_id":       unit.NodeID,
			"unit_name":     unit.UnitName,
			"action":        plan.Action,
			"status":        status,
			"checkpoint_id": chkID,
			"plan_sha256":   plan.PlanSHA256,
		},
	}); pErr != nil {
		_ = tx.Rollback()
		return ServiceActionOutcome{}, pErr
	}
	if err := tx.Commit(); err != nil {
		return ServiceActionOutcome{}, err
	}
	resultLabel := "ok"
	if applyErr != nil {
		resultLabel = "failed"
	}
	s.appendAudit(ctx, actor, "cockpit.service."+plan.Action, unit.ID, resultLabel, map[string]any{
		"node_id":       unit.NodeID,
		"unit_name":     unit.UnitName,
		"checkpoint_id": chkID,
		"plan_sha256":   plan.PlanSHA256,
	})
	updated, _ := s.store.GetCockpitServiceUnit(ctx, unit.ID)
	if applyErr != nil {
		return ServiceActionOutcome{Unit: updated, CheckpointID: chkID, PlanSHA256: plan.PlanSHA256, AutonomyTier: plan.AutonomyTier}, fmt.Errorf("%w: %v", ErrApplierFailed, applyErr)
	}
	return ServiceActionOutcome{Unit: updated, CheckpointID: chkID, PlanSHA256: plan.PlanSHA256, AutonomyTier: plan.AutonomyTier}, nil
}

// CreateUpgradePlan validates and persists a planned TIER_3_SUPERVISED upgrade plan.
func (s *Service) CreateUpgradePlan(ctx context.Context, actor string, in CreateUpgradePlanInput) (store.CockpitUpgradePlan, error) {
	plan, err := PlanPackageUpgrade(UpgradePlanRequest{
		ProjectID:    in.ProjectID,
		NodeID:       in.NodeID,
		Mode:         in.Mode,
		RebootPolicy: in.RebootPolicy,
		Packages:     in.Packages,
	})
	if err != nil {
		return store.CockpitUpgradePlan{}, err
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = randomID("upg")
	} else if !isValidSlug(id) {
		return store.CockpitUpgradePlan{}, fmt.Errorf("%w: invalid plan id", ErrInvalidInput)
	}
	pkgsBytes, err := json.Marshal(plan.Packages)
	if err != nil {
		return store.CockpitUpgradePlan{}, err
	}
	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return store.CockpitUpgradePlan{}, err
	}
	rec, err := s.store.InsertCockpitUpgradePlanTx(ctx, tx, store.CockpitUpgradePlan{
		ID:           id,
		ProjectID:    plan.ProjectID,
		NodeID:       plan.NodeID,
		Mode:         plan.Mode,
		RebootPolicy: plan.RebootPolicy,
		PackagesJSON: string(pkgsBytes),
		PackageCount: plan.PackageCount,
		AutonomyTier: AutonomyTier3,
		PlanSHA256:   plan.PlanSHA256,
		Status:       "planned",
		Actor:        normalizeActor(actor),
		CreatedAt:    s.nowRFC3339(),
	})
	if err != nil {
		_ = tx.Rollback()
		return store.CockpitUpgradePlan{}, mapStoreErr(err)
	}
	if err := tx.Commit(); err != nil {
		return store.CockpitUpgradePlan{}, err
	}
	s.appendAudit(ctx, actor, "cockpit.upgrade.plan", rec.ID, "ok", map[string]any{
		"node_id":     rec.NodeID,
		"mode":        rec.Mode,
		"plan_sha256": rec.PlanSHA256,
	})
	return rec, nil
}

// ListUpgradePlans returns persisted upgrade plans newest first.
func (s *Service) ListUpgradePlans(ctx context.Context, projectID string, limit int) ([]store.CockpitUpgradePlan, error) {
	return s.store.ListCockpitUpgradePlans(ctx, strings.TrimSpace(projectID), limit)
}

// DeleteUpgradePlan removes a non-applied upgrade plan (returning ErrConflict if applied).
func (s *Service) DeleteUpgradePlan(ctx context.Context, actor, id string) error {
	if !isValidSlug(id) {
		return fmt.Errorf("%w: invalid plan id", ErrInvalidInput)
	}
	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := s.store.DeleteCockpitUpgradePlanTx(ctx, tx, id); err != nil {
		_ = tx.Rollback()
		return mapStoreErr(err)
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.appendAudit(ctx, actor, "cockpit.upgrade.delete", id, "ok", nil)
	return nil
}

// ApplyUpgradePlan enforces TIER_3 approval bound to recomputed plan_sha256 and Pre-Flight Checkpoints.
func (s *Service) ApplyUpgradePlan(ctx context.Context, actor, planID, approvalID string) (store.CockpitUpgradePlan, error) {
	if !isValidSlug(planID) {
		return store.CockpitUpgradePlan{}, fmt.Errorf("%w: invalid plan id", ErrInvalidInput)
	}
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	rec, err := s.store.GetCockpitUpgradePlan(ctx, planID)
	if err != nil {
		return store.CockpitUpgradePlan{}, mapStoreErr(err)
	}
	if rec.Status == "applied" {
		return store.CockpitUpgradePlan{}, ErrConflict
	}
	var pkgs []string
	if err := json.Unmarshal([]byte(rec.PackagesJSON), &pkgs); err != nil {
		return store.CockpitUpgradePlan{}, fmt.Errorf("%w: corrupt packages_json", ErrInvalidInput)
	}
	plan, err := PlanPackageUpgrade(UpgradePlanRequest{
		ProjectID: rec.ProjectID, NodeID: rec.NodeID, Mode: rec.Mode, RebootPolicy: rec.RebootPolicy, Packages: pkgs,
	})
	if err != nil || plan.PlanSHA256 != rec.PlanSHA256 {
		return store.CockpitUpgradePlan{}, ErrConflict
	}
	aprID := strings.TrimSpace(approvalID)
	if aprID == "" || s.approvals == nil {
		return store.CockpitUpgradePlan{}, ErrApprovalRequired
	}
	if s.applier == nil || !s.applier.Available() {
		return store.CockpitUpgradePlan{}, ErrRuntimeUnavailable
	}
	if s.checkpoints == nil {
		return store.CockpitUpgradePlan{}, ErrCheckpointUnavailable
	}
	if vErr := s.approvals.VerifyApproval(ctx, rec.ProjectID, ApprovalActionUpgradeApply, rec.ID, plan.PlanSHA256, aprID); vErr != nil {
		return store.CockpitUpgradePlan{}, fmt.Errorf("%w: %v", ErrApprovalRequired, vErr)
	}
	rawChkID, err := s.checkpoints.CreatePreFlightCheckpoint(
		ctx, rec.ProjectID, rec.NodeID,
		"cockpit-upgrade-"+rec.ID,
		"Pre-flight checkpoint before package upgrade plan "+rec.Mode,
		nil,
	)
	chkID, ok := validateCheckpointID(rawChkID)
	if err != nil || !ok {
		return store.CockpitUpgradePlan{}, ErrCheckpointUnavailable
	}
	applyErr := s.applier.ApplyPackageUpgrade(ctx, *plan, chkID)
	status := "applied"
	evType := "cockpit.upgrade.applied"
	appliedAt := s.nowRFC3339()
	if applyErr != nil {
		status = "failed"
		evType = "cockpit.upgrade.failed"
		appliedAt = ""
	}
	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return store.CockpitUpgradePlan{}, err
	}
	if uErr := s.store.UpdateCockpitUpgradePlanStatusTx(ctx, tx, rec.ID, status, aprID, chkID, appliedAt); uErr != nil {
		_ = tx.Rollback()
		return store.CockpitUpgradePlan{}, mapStoreErr(uErr)
	}
	if _, _, pErr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
		TenantID: "default",
		Topic:    evType,
		Payload: map[string]any{
			"project_id":    rec.ProjectID,
			"plan_id":       rec.ID,
			"node_id":       rec.NodeID,
			"mode":          rec.Mode,
			"status":        status,
			"checkpoint_id": chkID,
			"plan_sha256":   rec.PlanSHA256,
		},
	}); pErr != nil {
		_ = tx.Rollback()
		return store.CockpitUpgradePlan{}, pErr
	}
	if err := tx.Commit(); err != nil {
		return store.CockpitUpgradePlan{}, err
	}
	resLabel := "ok"
	if applyErr != nil {
		resLabel = "failed"
	}
	s.appendAudit(ctx, actor, "cockpit.upgrade.apply", rec.ID, resLabel, map[string]any{
		"node_id":       rec.NodeID,
		"checkpoint_id": chkID,
		"plan_sha256":   rec.PlanSHA256,
	})
	updated, _ := s.store.GetCockpitUpgradePlan(ctx, rec.ID)
	if applyErr != nil {
		return updated, fmt.Errorf("%w: %v", ErrApplierFailed, applyErr)
	}
	return updated, nil
}
