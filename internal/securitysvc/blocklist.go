package securitysvc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func blocklistToNormalized(rec store.SecurityBlocklistRecord) *NormalizedBlocklistEntry {
	return &NormalizedBlocklistEntry{
		EntryID:   rec.ID,
		ProjectID: rec.ProjectID,
		NodeID:    rec.NodeID,
		CIDROrIP:  rec.CIDROrIP,
		Protocol:  rec.Protocol,
		Port:      rec.Port,
		Reason:    rec.Reason,
	}
}

// GetBlocklistEntry returns a single stored blocklist entry (works offline per Z5).
func (s *Service) GetBlocklistEntry(ctx context.Context, id string) (store.SecurityBlocklistRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.SecurityBlocklistRecord{}, err
	}
	return s.store.GetSecurityBlocklistEntry(ctx, cleanID)
}

// ListBlocklistEntries lists stored blocklist entries optionally filtered by scope and status.
func (s *Service) ListBlocklistEntries(ctx context.Context, projectID, nodeID, status string, limit int) ([]store.SecurityBlocklistRecord, error) {
	return s.store.ListSecurityBlocklistEntries(ctx, strings.TrimSpace(projectID), strings.TrimSpace(nodeID), strings.TrimSpace(status), limit)
}

func validateRequiredTierAndApproval(tier, approvalID string) error {
	switch strings.TrimSpace(tier) {
	case "", AutonomyTier3Supervised:
		if approvalID == "" {
			return ErrApprovalRequired
		}
		return nil
	default:
		return ErrValidationFailed
	}
}

func sameBlocklistTuple(a, b NormalizedBlocklistEntry) bool {
	return a.NodeID == b.NodeID && a.CIDROrIP == b.CIDROrIP && a.Protocol == b.Protocol && a.Port == b.Port
}

// UpsertBlocklistEntry plans via modules/security, serializes under blocklistMu, fails closed on
// autonomy tier, checks tuple collisions before applying, requires Pre-Flight Checkpoint (ADR-004),
// cleans up superseded tuples, compensates on DB commit failure, and emits alertsvc-compatible events.
func (s *Service) UpsertBlocklistEntry(ctx context.Context, in BlocklistUpsertInput) (store.SecurityBlocklistRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.SecurityBlocklistRecord{}, err
	}
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return store.SecurityBlocklistRecord{}, err
	}
	approvalID, nodeID, err := validateApprovalAndNode(in.ApprovalID, in.NodeID)
	if err != nil {
		return store.SecurityBlocklistRecord{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return store.SecurityBlocklistRecord{}, ErrModuleUnavailable
	}

	s.blocklistMu.Lock()
	defer s.blocklistMu.Unlock()

	var existing *store.SecurityBlocklistRecord
	var prev *NormalizedBlocklistEntry
	ex, gerr := s.store.GetSecurityBlocklistEntry(ctx, strings.TrimSpace(in.EntryID))
	if gerr == nil {
		existing, prev = &ex, blocklistToNormalized(ex)
	} else if !errors.Is(gerr, store.ErrNotFound) {
		return store.SecurityBlocklistRecord{}, gerr
	}
	if existing != nil && existing.CurrentStatus == "applied" && existing.NodeID != "" && existing.NodeID != nodeID {
		return store.SecurityBlocklistRecord{}, ErrConflict
	}

	var plan BlocklistPlanResponse
	if err := s.callModule(ctx, "/v1/plan-blocklist", BlocklistPlanRequest{
		Action: "upsert", EntryID: in.EntryID, ProjectID: in.ProjectID, NodeID: nodeID,
		CIDROrIP: in.CIDROrIP, Protocol: in.Protocol, Port: in.Port, SSHPort: in.SSHPort,
		Reason: in.Reason, ProtectedCIDRs: in.ProtectedCIDRs, PreviousEntry: prev,
	}, &plan, DefaultPlanTimeout); err != nil {
		return store.SecurityBlocklistRecord{}, err
	}
	if !plan.Valid || plan.NormalizedEntry == nil {
		return store.SecurityBlocklistRecord{}, validationErr(plan.Violations)
	}
	if err := validateRequiredTierAndApproval(plan.RequiredAutonomyTier, approvalID); err != nil {
		return store.SecurityBlocklistRecord{}, err
	}

	ne := *plan.NormalizedEntry
	// Pre-check UNIQUE(node_id, cidr_or_ip, protocol, port) before checkpoint/apply.
	owner, terr := s.store.GetSecurityBlocklistByTuple(ctx, ne.NodeID, ne.CIDROrIP, ne.Protocol, ne.Port)
	if terr == nil && owner.ID != ne.EntryID {
		return store.SecurityBlocklistRecord{}, ErrConflict
	} else if terr != nil && !errors.Is(terr, store.ErrNotFound) {
		return store.SecurityBlocklistRecord{}, terr
	}

	applierOnline := s.ApplierAvailable(ctx, nodeID)
	desiredStatus := "disabled"
	if applierOnline {
		desiredStatus = "applied"
	}
	if plan.Noop && existing != nil && existing.CurrentStatus == desiredStatus {
		return *existing, nil
	}

	now := s.nowRFC3339()
	rec := store.SecurityBlocklistRecord{
		ID: ne.EntryID, TenantID: tenantID, ProjectID: ne.ProjectID, NodeID: nodeID,
		CIDROrIP: ne.CIDROrIP, Protocol: ne.Protocol, Port: ne.Port,
		Reason:       truncateRunes(s.scrubSecrets(ctx, ne.ProjectID, ne.Reason), maxReasonRunes),
		AutonomyTier: defaultStr(strings.TrimSpace(plan.RequiredAutonomyTier), AutonomyTier3Supervised),
		ApprovalID:   approvalID, PlanSHA256: plan.PlanSHA256, CreatedAt: now, UpdatedAt: now,
	}
	var applyErr error
	appliedOK := false
	if !applierOnline {
		rec.CurrentStatus, rec.StatusReason = "disabled", "security_applier_unavailable"
	} else {
		chkID, cerr := s.requireCheckpoint(ctx, rec.ProjectID, nodeID, "Blocklist upsert "+rec.ID, "pre-flight before applying blocklist entry", []string{})
		if cerr != nil {
			return store.SecurityBlocklistRecord{}, cerr
		}
		rec.CheckpointID = chkID
		if aerr := s.applier.ApplyBlocklistEntry(ctx, nodeID, ne); aerr != nil {
			applyErr = aerr
			rec.CurrentStatus = "failed"
			rec.StatusReason = truncateRunes(s.scrubSecrets(ctx, rec.ProjectID, aerr.Error()), maxReasonRunes)
		} else {
			appliedOK, rec.CurrentStatus, rec.StatusReason = true, "applied", ""
		}
	}

	alertSev := "info"
	if rec.CurrentStatus == "failed" {
		alertSev = "warning"
	}
	entityID := sanitizeSlug(rec.ID, 64)
	safeNodeID := sanitizeSlug(nodeID, 64)
	// Never include blocked IP/CIDR inside alertsvc-facing summary.
	summary := fmt.Sprintf("Security blocklist entry %s %s (%s)", entityID, rec.CurrentStatus, rec.Protocol)
	summary = s.safeAlertSummary(ctx, rec.ProjectID, summary, "Security blocklist entry updated")
	idemKey := fmt.Sprintf("security:blocklist:%s:upsert:%s:%s", rec.ID, shaPrefix(rec.PlanSHA256), randomIdemSuffix())
	committed, cerr := s.store.CommitSecurityBlocklistTx(ctx, rec, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: rec.TenantID, Topic: TopicSecurityBlocklistUpdated, IdempotencyKey: idemKey,
			Payload: map[string]any{
				"entry_id": rec.ID, "project_id": rec.ProjectID, "node_id": safeNodeID,
				"entity_id": entityID, "action": "upsert", "status": rec.CurrentStatus,
				"severity": alertSev, "plan_sha256": rec.PlanSHA256, "summary": summary,
			},
		})
		return perr
	})
	if cerr != nil {
		if appliedOK {
			compOK := s.applier.RemoveBlocklistEntry(ctx, nodeID, ne) == nil
			s.appendAudit(ctx, actor, "security.blocklist.commit_failed", rec.ID, "error", rec.ProjectID, "DB commit failed after blocklist apply; compensation attempted", map[string]any{
				"error": cerr.Error(), "compensation_ok": compOK,
			})
		}
		return store.SecurityBlocklistRecord{}, cerr
	}
	// If updating an already-applied entry changed its tuple, remove the superseded rule.
	if appliedOK && prev != nil && existing.CurrentStatus == "applied" && !sameBlocklistTuple(*prev, ne) {
		if rerr := s.applier.RemoveBlocklistEntry(ctx, nodeID, *prev); rerr != nil {
			s.appendAudit(ctx, actor, "security.blocklist.stale_remove_failed", rec.ID, "error", rec.ProjectID, "failed removing superseded blocklist rule", map[string]any{"error": rerr.Error()})
		}
	}
	status := "success"
	if applyErr != nil {
		status = "error"
	}
	s.appendAudit(ctx, actor, "security.blocklist.upserted", rec.ID, status, rec.ProjectID, "security blocklist "+rec.CurrentStatus, map[string]any{
		"status": rec.CurrentStatus, "protocol": rec.Protocol, "port": rec.Port,
		"autonomy_tier": rec.AutonomyTier, "checkpoint_id": rec.CheckpointID,
	})
	if applyErr != nil {
		return committed, fmt.Errorf("%w: %s", ErrApplierFailed, rec.StatusReason)
	}
	return committed, nil
}

// DeleteBlocklistEntry validates remove tier under blocklistMu, requires checkpoint + applier if applied,
// compensates on DB commit failure, and emits alertsvc-compatible outbox event atomically.
func (s *Service) DeleteBlocklistEntry(ctx context.Context, id, approvalID, actor string) error {
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	cleanApproval, _, err := validateApprovalAndNode(approvalID, "local-node")
	if err != nil {
		return err
	}
	if !s.ModuleAvailable(ctx) {
		return ErrModuleUnavailable
	}

	s.blocklistMu.Lock()
	defer s.blocklistMu.Unlock()

	existing, err := s.store.GetSecurityBlocklistEntry(ctx, cleanID)
	if err != nil {
		return err
	}
	ne := blocklistToNormalized(existing)
	var plan BlocklistPlanResponse
	if err := s.callModule(ctx, "/v1/plan-blocklist", BlocklistPlanRequest{
		Action: "remove", EntryID: existing.ID, ProjectID: existing.ProjectID,
		NodeID: existing.NodeID, CIDROrIP: existing.CIDROrIP, Protocol: existing.Protocol,
		Port: existing.Port, Reason: existing.Reason, PreviousEntry: ne,
	}, &plan, DefaultPlanTimeout); err != nil {
		return err
	}
	if !plan.Valid {
		return validationErr(plan.Violations)
	}
	if err := validateRequiredTierAndApproval(plan.RequiredAutonomyTier, cleanApproval); err != nil {
		return err
	}
	var chkID string
	removedLive := false
	if existing.CurrentStatus == "applied" {
		if !s.ApplierAvailable(ctx, existing.NodeID) {
			return ErrApplierUnavailable
		}
		chkID, err = s.requireCheckpoint(ctx, existing.ProjectID, existing.NodeID, "Blocklist remove "+existing.ID, "pre-flight before removing blocklist entry", []string{})
		if err != nil {
			return err
		}
		if aerr := s.applier.RemoveBlocklistEntry(ctx, existing.NodeID, *ne); aerr != nil {
			reason := truncateRunes(s.scrubSecrets(ctx, existing.ProjectID, aerr.Error()), maxReasonRunes)
			s.appendAudit(ctx, cleanActor, "security.blocklist.remove_failed", existing.ID, "error", existing.ProjectID, "failed removing blocklist entry", map[string]any{"error": reason})
			return fmt.Errorf("%w: %s", ErrApplierFailed, reason)
		}
		removedLive = true
	}
	entityID := sanitizeSlug(existing.ID, 64)
	safeNodeID := sanitizeSlug(existing.NodeID, 64)
	summary := s.safeAlertSummary(ctx, existing.ProjectID, fmt.Sprintf("Security blocklist entry %s removed", entityID), "Security blocklist entry removed")
	idemKey := fmt.Sprintf("security:blocklist:%s:remove:%s:%s", existing.ID, shaPrefix(plan.PlanSHA256), randomIdemSuffix())
	if _, err := s.store.CommitSecurityBlocklistDeleteTx(ctx, existing.ID, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: existing.TenantID, Topic: TopicSecurityBlocklistUpdated, IdempotencyKey: idemKey,
			Payload: map[string]any{
				"entry_id": existing.ID, "project_id": existing.ProjectID, "node_id": safeNodeID,
				"entity_id": entityID, "action": "remove", "status": "removed",
				"severity": "info", "plan_sha256": plan.PlanSHA256, "summary": summary,
			},
		})
		return perr
	}); err != nil {
		if removedLive {
			compOK := s.applier.ApplyBlocklistEntry(ctx, existing.NodeID, *ne) == nil
			s.appendAudit(ctx, cleanActor, "security.blocklist.delete_commit_failed", existing.ID, "error", existing.ProjectID, "DB delete failed after blocklist removal; compensation attempted", map[string]any{
				"error": err.Error(), "compensation_ok": compOK,
			})
		}
		return err
	}
	s.appendAudit(ctx, cleanActor, "security.blocklist.removed", existing.ID, "success", existing.ProjectID, "security blocklist removed", map[string]any{
		"checkpoint_id": chkID, "node_id": existing.NodeID, "approval_id": cleanApproval,
	})
	return nil
}
