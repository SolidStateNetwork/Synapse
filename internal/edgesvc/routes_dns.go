package edgesvc

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

func routeToNormalized(rec store.EdgeRouteRecord) *NormalizedRoute {
	return &NormalizedRoute{
		RouteID: rec.ID, ProjectID: rec.ProjectID, Domain: rec.Domain,
		PathPrefix: rec.PathPrefix, UpstreamService: rec.UpstreamService,
		UpstreamPort: rec.UpstreamPort, TLSMode: rec.TLSMode, StripPrefix: rec.StripPrefix,
	}
}

func dnsToNormalized(rec store.EdgeDNSRecord) *NormalizedDNSRecord {
	return &NormalizedDNSRecord{
		RecordID: rec.ID, ProjectID: rec.ProjectID, Zone: rec.Zone, Name: rec.Name,
		RecordType: rec.RecordType, Value: rec.Value, TTLSeconds: rec.TTLSeconds, Proxied: rec.Proxied,
	}
}

func shaPrefix(sum string) string {
	if len(sum) >= 12 {
		return sum[:12]
	}
	return sum
}

func validationErr(violations []string) error {
	if len(violations) == 0 {
		return ErrValidationFailed
	}
	return fmt.Errorf("%w: %s", ErrValidationFailed, strings.Join(violations, ","))
}

// GetRoute returns a single stored edge route (works offline per Z5).
func (s *Service) GetRoute(ctx context.Context, id string) (store.EdgeRouteRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.EdgeRouteRecord{}, err
	}
	return s.store.GetEdgeRoute(ctx, cleanID)
}

// ListRoutes returns stored edge routes optionally filtered by projectID (works offline per Z5).
func (s *Service) ListRoutes(ctx context.Context, projectID string, limit int) ([]store.EdgeRouteRecord, error) {
	return s.store.ListEdgeRoutes(ctx, strings.TrimSpace(projectID), limit)
}

// GetDNSRecord returns a single stored DNS record (works offline per Z5).
func (s *Service) GetDNSRecord(ctx context.Context, id string) (store.EdgeDNSRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.EdgeDNSRecord{}, err
	}
	return s.store.GetEdgeDNSRecord(ctx, cleanID)
}

// ListDNSRecords returns stored DNS records optionally filtered by projectID and zone (works offline per Z5).
func (s *Service) ListDNSRecords(ctx context.Context, projectID, zone string, limit int) ([]store.EdgeDNSRecord, error) {
	return s.store.ListEdgeDNSRecords(ctx, strings.TrimSpace(projectID), strings.TrimSpace(zone), limit)
}

func validateApprovalAndNode(approvalRaw, nodeRaw string) (approvalID, nodeID string, err error) {
	if hasControl(approvalRaw) || hasControl(nodeRaw) {
		return "", "", ErrInvalidInput
	}
	approvalID = strings.TrimSpace(approvalRaw)
	if len(approvalID) > 128 {
		return "", "", ErrInvalidInput
	}
	nodeID = defaultStr(strings.TrimSpace(nodeRaw), "local-node")
	if len(nodeID) > 64 {
		return "", "", ErrInvalidInput
	}
	return approvalID, nodeID, nil
}

// UpsertRoute plans via modules/edge, enforces TIER_3 approval + Pre-Flight Checkpoint,
// applies when applier is available (or persists disabled shadow state), and emits outbox events.
func (s *Service) UpsertRoute(ctx context.Context, in RouteUpsertInput) (store.EdgeRouteRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.EdgeRouteRecord{}, err
	}
	approvalID, nodeID, err := validateApprovalAndNode(in.ApprovalID, in.NodeID)
	if err != nil {
		return store.EdgeRouteRecord{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return store.EdgeRouteRecord{}, ErrModuleUnavailable
	}
	var existing *store.EdgeRouteRecord
	var prev *NormalizedRoute
	if ex, gerr := s.store.GetEdgeRoute(ctx, strings.TrimSpace(in.RouteID)); gerr == nil {
		existing, prev = &ex, routeToNormalized(ex)
	}
	if existing != nil && existing.CurrentStatus == "applied" && existing.NodeID != "" && existing.NodeID != nodeID {
		return store.EdgeRouteRecord{}, ErrConflict
	}
	var plan RoutePlanResponse
	if err := s.callModule(ctx, "/v1/plan-route", RoutePlanRequest{
		Action: "upsert", RouteID: in.RouteID, ProjectID: in.ProjectID, Domain: in.Domain,
		PathPrefix: in.PathPrefix, UpstreamService: in.UpstreamService, UpstreamPort: in.UpstreamPort,
		TLSMode: in.TLSMode, StripPrefix: in.StripPrefix, PreviousRoute: prev,
	}, &plan, DefaultPlanTimeout); err != nil {
		return store.EdgeRouteRecord{}, err
	}
	if !plan.Valid || plan.NormalizedRoute == nil {
		return store.EdgeRouteRecord{}, validationErr(plan.Violations)
	}
	if plan.RequiredAutonomyTier == AutonomyTier3Supervised && approvalID == "" {
		return store.EdgeRouteRecord{}, ErrApprovalRequired
	}
	applierOnline := s.ApplierAvailable(ctx, nodeID)
	desiredStatus := "disabled"
	if applierOnline {
		desiredStatus = "applied"
	}
	if plan.Noop && existing != nil && existing.CurrentStatus == desiredStatus {
		return *existing, nil
	}
	nr := *plan.NormalizedRoute
	now := s.nowRFC3339()
	rec := store.EdgeRouteRecord{
		ID: nr.RouteID, TenantID: defaultStr(strings.TrimSpace(in.TenantID), "default"),
		ProjectID: nr.ProjectID, NodeID: nodeID, Domain: nr.Domain, PathPrefix: nr.PathPrefix,
		UpstreamService: nr.UpstreamService, UpstreamPort: nr.UpstreamPort, TLSMode: nr.TLSMode,
		StripPrefix: nr.StripPrefix, AutonomyTier: defaultStr(plan.RequiredAutonomyTier, AutonomyTier2WorkspaceJail),
		ApprovalID: approvalID, PlanSHA256: plan.PlanSHA256, Source: "native", CreatedAt: now, UpdatedAt: now,
	}
	var applyErr error
	appliedOK := false
	if !applierOnline {
		rec.CurrentStatus, rec.StatusReason = "disabled", "edge_applier_unavailable"
	} else {
		chkID, cerr := s.requireCheckpoint(ctx, rec.ProjectID, nodeID, "Edge route upsert "+rec.ID, "pre-flight before applying route", []string{})
		if cerr != nil {
			return store.EdgeRouteRecord{}, cerr
		}
		rec.CheckpointID = chkID
		if aerr := s.applier.ApplyRoute(ctx, nodeID, nr); aerr != nil {
			applyErr = aerr
			rec.CurrentStatus, rec.StatusReason = "failed", truncateRunes(s.scrubSecrets(ctx, rec.ProjectID, aerr.Error()), maxReasonRunes)
		} else {
			appliedOK, rec.CurrentStatus, rec.StatusReason = true, "applied", ""
		}
	}
	idemKey := fmt.Sprintf("edge:route:%s:upsert:%s:%d", rec.ID, shaPrefix(rec.PlanSHA256), s.nowUTC().UnixNano())
	committed, cerr := s.store.CommitEdgeRouteTx(ctx, rec, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: rec.TenantID, Topic: TopicEdgeRouteUpdated, IdempotencyKey: idemKey,
			Payload: map[string]any{"route_id": rec.ID, "project_id": rec.ProjectID, "action": "upsert", "status": rec.CurrentStatus, "plan_sha256": rec.PlanSHA256},
		})
		return perr
	})
	if cerr != nil {
		if appliedOK {
			_ = s.applier.RemoveRoute(ctx, nodeID, nr)
			s.appendAudit(ctx, actor, "edge.route.commit_failed", rec.ID, "error", rec.ProjectID, "DB commit failed after route apply; compensation attempted", map[string]any{"error": cerr.Error()})
		}
		return store.EdgeRouteRecord{}, cerr
	}
	status := "success"
	if applyErr != nil {
		status = "error"
	}
	s.appendAudit(ctx, actor, "edge.route.upserted", rec.ID, status, rec.ProjectID, "edge route "+rec.CurrentStatus, map[string]any{
		"status": rec.CurrentStatus, "tls_mode": rec.TLSMode, "autonomy_tier": rec.AutonomyTier, "checkpoint_id": rec.CheckpointID,
	})
	if applyErr != nil {
		return committed, fmt.Errorf("%w: %s", ErrApplierFailed, rec.StatusReason)
	}
	return committed, nil
}

// DeleteRoute validates delete tier, removes applied route via applier, and commits delete + outbox event.
func (s *Service) DeleteRoute(ctx context.Context, id, approvalID, actor string) error {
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
	existing, err := s.store.GetEdgeRoute(ctx, cleanID)
	if err != nil {
		return err
	}
	nr := routeToNormalized(existing)
	var plan RoutePlanResponse
	if err := s.callModule(ctx, "/v1/plan-route", RoutePlanRequest{
		Action: "delete", RouteID: existing.ID, ProjectID: existing.ProjectID, Domain: existing.Domain,
		PathPrefix: existing.PathPrefix, UpstreamService: existing.UpstreamService,
		UpstreamPort: existing.UpstreamPort, TLSMode: existing.TLSMode, StripPrefix: existing.StripPrefix,
		PreviousRoute: nr,
	}, &plan, DefaultPlanTimeout); err != nil {
		return err
	}
	if !plan.Valid {
		return validationErr(plan.Violations)
	}
	if plan.RequiredAutonomyTier == AutonomyTier3Supervised && cleanApproval == "" {
		return ErrApprovalRequired
	}
	applierOnline := s.ApplierAvailable(ctx, existing.NodeID)
	if existing.CurrentStatus == "applied" && !applierOnline {
		return ErrApplierUnavailable
	}
	chkID, err := s.requireCheckpoint(ctx, existing.ProjectID, existing.NodeID, "Edge route delete "+existing.ID, "pre-flight before deleting route", []string{})
	if err != nil {
		return err
	}
	if existing.CurrentStatus == "applied" && applierOnline {
		if aerr := s.applier.RemoveRoute(ctx, existing.NodeID, *nr); aerr != nil {
			reason := truncateRunes(s.scrubSecrets(ctx, existing.ProjectID, aerr.Error()), maxReasonRunes)
			s.appendAudit(ctx, cleanActor, "edge.route.deleted", existing.ID, "error", existing.ProjectID, "edge route remove failed", map[string]any{"reason": reason, "checkpoint_id": chkID})
			return fmt.Errorf("%w: %s", ErrApplierFailed, reason)
		}
	}
	idemKey := fmt.Sprintf("edge:route:%s:delete:%s:%d", existing.ID, shaPrefix(plan.PlanSHA256), s.nowUTC().UnixNano())
	if _, err := s.store.DeleteEdgeRouteTx(ctx, cleanID, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: existing.TenantID, Topic: TopicEdgeRouteUpdated, IdempotencyKey: idemKey,
			Payload: map[string]any{
				"route_id": existing.ID, "project_id": existing.ProjectID, "action": "delete",
				"status": "deleted", "plan_sha256": plan.PlanSHA256,
			},
		})
		return perr
	}); err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "edge.route.deleted", existing.ID, "success", existing.ProjectID, "edge route deleted", map[string]any{
		"checkpoint_id": chkID, "approval_id": cleanApproval,
	})
	return nil
}

// UpsertDNSRecord plans via modules/edge, enforces TIER_3 approval + Pre-Flight Checkpoint,
// applies when applier is available (or persists disabled state), and emits outbox events.
func (s *Service) UpsertDNSRecord(ctx context.Context, in DNSRecordUpsertInput) (store.EdgeDNSRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.EdgeDNSRecord{}, err
	}
	approvalID, _, err := validateApprovalAndNode(in.ApprovalID, "local-node")
	if err != nil {
		return store.EdgeDNSRecord{}, err
	}
	if !s.ModuleAvailable(ctx) {
		return store.EdgeDNSRecord{}, ErrModuleUnavailable
	}
	var existing *store.EdgeDNSRecord
	var prev *NormalizedDNSRecord
	if ex, gerr := s.store.GetEdgeDNSRecord(ctx, strings.TrimSpace(in.RecordID)); gerr == nil {
		existing, prev = &ex, dnsToNormalized(ex)
	}
	var plan DNSPlanResponse
	if err := s.callModule(ctx, "/v1/plan-dns", DNSPlanRequest{
		Action: "upsert", RecordID: in.RecordID, ProjectID: in.ProjectID, Zone: in.Zone,
		Name: in.Name, RecordType: in.RecordType, Value: in.Value, TTLSeconds: in.TTLSeconds,
		Proxied: in.Proxied, PreviousRecord: prev,
	}, &plan, DefaultPlanTimeout); err != nil {
		return store.EdgeDNSRecord{}, err
	}
	if !plan.Valid || plan.NormalizedRecord == nil {
		return store.EdgeDNSRecord{}, validationErr(plan.Violations)
	}
	if plan.RequiredAutonomyTier == AutonomyTier3Supervised && approvalID == "" {
		return store.EdgeDNSRecord{}, ErrApprovalRequired
	}
	applierOnline := s.ApplierAvailable(ctx, "local-node")
	desiredStatus := "disabled"
	if applierOnline {
		desiredStatus = "applied"
	}
	if plan.Noop && existing != nil && existing.CurrentStatus == desiredStatus {
		return *existing, nil
	}
	nr := *plan.NormalizedRecord
	now := s.nowRFC3339()
	rec := store.EdgeDNSRecord{
		ID: nr.RecordID, TenantID: defaultStr(strings.TrimSpace(in.TenantID), "default"),
		ProjectID: nr.ProjectID, Zone: nr.Zone, Name: nr.Name, RecordType: nr.RecordType,
		Value: nr.Value, TTLSeconds: nr.TTLSeconds, Proxied: nr.Proxied,
		AutonomyTier: defaultStr(plan.RequiredAutonomyTier, AutonomyTier2WorkspaceJail),
		ApprovalID:   approvalID, PlanSHA256: plan.PlanSHA256, CreatedAt: now, UpdatedAt: now,
	}
	var applyErr error
	appliedOK := false
	if !applierOnline {
		rec.CurrentStatus, rec.StatusReason = "disabled", "edge_applier_unavailable"
	} else {
		chkID, cerr := s.requireCheckpoint(ctx, rec.ProjectID, "local-node", "Edge DNS upsert "+rec.ID, "pre-flight before applying DNS record", []string{})
		if cerr != nil {
			return store.EdgeDNSRecord{}, cerr
		}
		rec.CheckpointID = chkID
		if aerr := s.applier.ApplyDNSRecord(ctx, nr); aerr != nil {
			applyErr = aerr
			rec.CurrentStatus, rec.StatusReason = "failed", truncateRunes(s.scrubSecrets(ctx, rec.ProjectID, aerr.Error()), maxReasonRunes)
		} else {
			appliedOK, rec.CurrentStatus, rec.StatusReason = true, "applied", ""
		}
	}
	idemKey := fmt.Sprintf("edge:dns:%s:upsert:%s:%d", rec.ID, shaPrefix(rec.PlanSHA256), s.nowUTC().UnixNano())
	committed, cerr := s.store.CommitEdgeDNSRecordTx(ctx, rec, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: rec.TenantID, Topic: TopicEdgeDNSChanged, IdempotencyKey: idemKey,
			Payload: map[string]any{"record_id": rec.ID, "project_id": rec.ProjectID, "action": "upsert", "status": rec.CurrentStatus, "record_type": rec.RecordType, "plan_sha256": rec.PlanSHA256},
		})
		return perr
	})
	if cerr != nil {
		if appliedOK {
			_ = s.applier.RemoveDNSRecord(ctx, nr)
			s.appendAudit(ctx, actor, "edge.dns.commit_failed", rec.ID, "error", rec.ProjectID, "DB commit failed after DNS apply; compensation attempted", map[string]any{"error": cerr.Error()})
		}
		return store.EdgeDNSRecord{}, cerr
	}
	status := "success"
	if applyErr != nil {
		status = "error"
	}
	s.appendAudit(ctx, actor, "edge.dns.upserted", rec.ID, status, rec.ProjectID, "edge dns "+rec.CurrentStatus, map[string]any{
		"status": rec.CurrentStatus, "record_type": rec.RecordType, "autonomy_tier": rec.AutonomyTier, "checkpoint_id": rec.CheckpointID,
	})
	if applyErr != nil {
		return committed, fmt.Errorf("%w: %s", ErrApplierFailed, rec.StatusReason)
	}
	return committed, nil
}

// DeleteDNSRecord validates delete tier, removes applied record via applier, and commits delete + outbox event.
func (s *Service) DeleteDNSRecord(ctx context.Context, id, approvalID, actor string) error {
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
	existing, err := s.store.GetEdgeDNSRecord(ctx, cleanID)
	if err != nil {
		return err
	}
	nr := dnsToNormalized(existing)
	var plan DNSPlanResponse
	if err := s.callModule(ctx, "/v1/plan-dns", DNSPlanRequest{
		Action: "delete", RecordID: existing.ID, ProjectID: existing.ProjectID, Zone: existing.Zone,
		Name: existing.Name, RecordType: existing.RecordType, Value: existing.Value,
		TTLSeconds: existing.TTLSeconds, Proxied: existing.Proxied, PreviousRecord: nr,
	}, &plan, DefaultPlanTimeout); err != nil {
		return err
	}
	if !plan.Valid {
		return validationErr(plan.Violations)
	}
	if plan.RequiredAutonomyTier == AutonomyTier3Supervised && cleanApproval == "" {
		return ErrApprovalRequired
	}
	applierOnline := s.ApplierAvailable(ctx, "local-node")
	if existing.CurrentStatus == "applied" && !applierOnline {
		return ErrApplierUnavailable
	}
	chkID, err := s.requireCheckpoint(ctx, existing.ProjectID, "local-node", "Edge DNS delete "+existing.ID, "pre-flight before deleting DNS record", []string{})
	if err != nil {
		return err
	}
	if existing.CurrentStatus == "applied" && applierOnline {
		if aerr := s.applier.RemoveDNSRecord(ctx, *nr); aerr != nil {
			reason := truncateRunes(s.scrubSecrets(ctx, existing.ProjectID, aerr.Error()), maxReasonRunes)
			s.appendAudit(ctx, cleanActor, "edge.dns.deleted", existing.ID, "error", existing.ProjectID, "edge dns remove failed", map[string]any{"reason": reason, "checkpoint_id": chkID})
			return fmt.Errorf("%w: %s", ErrApplierFailed, reason)
		}
	}
	idemKey := fmt.Sprintf("edge:dns:%s:delete:%s:%d", existing.ID, shaPrefix(plan.PlanSHA256), s.nowUTC().UnixNano())
	if _, err := s.store.DeleteEdgeDNSRecordTx(ctx, cleanID, func(tx *sql.Tx) error {
		_, _, perr := s.outbox.PublishTx(ctx, tx, events.PublishInput{
			TenantID: existing.TenantID, Topic: TopicEdgeDNSChanged, IdempotencyKey: idemKey,
			Payload: map[string]any{
				"record_id": existing.ID, "project_id": existing.ProjectID, "action": "delete",
				"status": "deleted", "plan_sha256": plan.PlanSHA256,
			},
		})
		return perr
	}); err != nil {
		return err
	}
	s.appendAudit(ctx, cleanActor, "edge.dns.deleted", existing.ID, "success", existing.ProjectID, "edge dns deleted", map[string]any{
		"checkpoint_id": chkID, "approval_id": cleanApproval,
	})
	return nil
}

func isConflictErr(err error) bool {
	return errors.Is(err, ErrConflict)
}
