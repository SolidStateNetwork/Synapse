package archivesvc

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// CreatePolicy validates and persists a secret-free archive retention policy.
func (s *Service) CreatePolicy(ctx context.Context, in PolicyInput) (store.ArchivePolicyRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	id, err := validateSlug(in.ID)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	projectID, err := validateSlug(in.ProjectID)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	nodeID, err := validateSlug(defaultStr(strings.TrimSpace(in.NodeID), "local-node"))
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	name := strings.TrimSpace(in.Name)
	if name == "" || hasControl(name) || utf8.RuneCountInString(name) > maxNameRunes {
		return store.ArchivePolicyRecord{}, ErrInvalidInput
	}
	metric := strings.TrimSpace(in.MetricKind)
	window := strings.TrimSpace(in.WindowKind)
	if !isValidMetricKind(metric) || !isValidWindowKind(window) {
		return store.ArchivePolicyRecord{}, ErrInvalidInput
	}
	if in.RetentionDays < 1 || in.RetentionDays > 3650 {
		return store.ArchivePolicyRecord{}, ErrInvalidInput
	}

	now := s.nowRFC3339()
	rec := store.ArchivePolicyRecord{
		ID:            id,
		TenantID:      tenantID,
		ProjectID:     projectID,
		NodeID:        nodeID,
		Name:          name,
		MetricKind:    metric,
		WindowKind:    window,
		RetentionDays: in.RetentionDays,
		Enabled:       in.Enabled,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	s.policyMu.Lock()
	err = s.store.CreateArchivePolicy(ctx, rec)
	s.policyMu.Unlock()
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	s.appendAudit(ctx, actor, "archive.policy.created", id, "success", projectID, "archive policy created", map[string]any{
		"metric_kind": metric, "window_kind": window, "retention_days": in.RetentionDays,
	})
	return rec, nil
}

// GetPolicy returns a persisted archive retention policy by ID (works offline per Z5).
func (s *Service) GetPolicy(ctx context.Context, id string) (store.ArchivePolicyRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	return s.store.GetArchivePolicy(ctx, cleanID)
}

// ListPolicies lists archive retention policies optionally filtered by tenantID and projectID.
func (s *Service) ListPolicies(ctx context.Context, tenantID, projectID string, limit int) ([]store.ArchivePolicyRecord, error) {
	return s.store.ListArchivePolicies(ctx, strings.TrimSpace(tenantID), strings.TrimSpace(projectID), limit)
}

// PatchPolicy atomically updates mutable fields of a policy while keeping id, tenant_id, project_id, and created_at immutable.
func (s *Service) PatchPolicy(ctx context.Context, in PolicyPatchInput) (store.ArchivePolicyRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	id, err := validateSlug(in.ID)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}

	s.policyMu.Lock()
	defer s.policyMu.Unlock()

	cur, err := s.store.GetArchivePolicy(ctx, id)
	if err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	if in.NodeID != nil {
		nodeID, nErr := validateSlug(*in.NodeID)
		if nErr != nil {
			return store.ArchivePolicyRecord{}, nErr
		}
		cur.NodeID = nodeID
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" || hasControl(name) || utf8.RuneCountInString(name) > maxNameRunes {
			return store.ArchivePolicyRecord{}, ErrInvalidInput
		}
		cur.Name = name
	}
	if in.MetricKind != nil {
		m := strings.TrimSpace(*in.MetricKind)
		if !isValidMetricKind(m) {
			return store.ArchivePolicyRecord{}, ErrInvalidInput
		}
		cur.MetricKind = m
	}
	if in.WindowKind != nil {
		w := strings.TrimSpace(*in.WindowKind)
		if !isValidWindowKind(w) {
			return store.ArchivePolicyRecord{}, ErrInvalidInput
		}
		cur.WindowKind = w
	}
	if in.RetentionDays != nil {
		if *in.RetentionDays < 1 || *in.RetentionDays > 3650 {
			return store.ArchivePolicyRecord{}, ErrInvalidInput
		}
		cur.RetentionDays = *in.RetentionDays
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	cur.UpdatedAt = s.nowRFC3339()

	if err := s.store.UpdateArchivePolicy(ctx, cur); err != nil {
		return store.ArchivePolicyRecord{}, err
	}
	s.appendAudit(ctx, actor, "archive.policy.updated", id, "success", cur.ProjectID, "archive policy updated", map[string]any{
		"metric_kind": cur.MetricKind, "window_kind": cur.WindowKind, "retention_days": cur.RetentionDays, "enabled": cur.Enabled,
	})
	return cur, nil
}

// DeletePolicy deletes a policy (cascading dependent SQLite rows) and unlinks cascaded snapshot artifacts from disk.
func (s *Service) DeletePolicy(ctx context.Context, id, actorRaw string) error {
	actor, err := validateActor(actorRaw)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	s.policyMu.Lock()
	s.snapshotMu.Lock()
	paths, err := s.store.DeleteArchivePolicy(ctx, cleanID)
	if err != nil {
		s.snapshotMu.Unlock()
		s.policyMu.Unlock()
		return err
	}
	removed, failed := s.cleanupArtifactsLocked(ctx, paths)
	s.snapshotMu.Unlock()
	s.policyMu.Unlock()
	s.appendAudit(ctx, actor, "archive.policy.deleted", cleanID, "success", "", "archive policy deleted", map[string]any{
		"files_unlinked": removed, "files_failed": failed,
	})
	return nil
}

// CompactRollup validates inputs, calls modules/archive POST /v1/compact-rollup, persists the rollup, and audits.
func (s *Service) CompactRollup(ctx context.Context, in CompactRollupInput) (store.ArchiveRollupRecord, error) {
	actor, err := validateActor(in.Actor)
	if err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	tenantID, err := validateTenantID(in.TenantID)
	if err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	projectID, err := validateSlug(in.ProjectID)
	if err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	nodeID, err := validateSlug(defaultStr(strings.TrimSpace(in.NodeID), "local-node"))
	if err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	metric := strings.TrimSpace(in.MetricKind)
	window := strings.TrimSpace(in.WindowKind)
	if !isValidMetricKind(metric) || !isValidWindowKind(window) || len(in.Samples) == 0 {
		return store.ArchiveRollupRecord{}, ErrInvalidInput
	}
	rollupID := strings.TrimSpace(in.ID)
	if rollupID == "" {
		rollupID = generateID("rl")
	} else if rollupID, err = validateSlug(rollupID); err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	policyID := strings.TrimSpace(in.PolicyID)
	if policyID != "" {
		if policyID, err = validateSlug(policyID); err != nil {
			return store.ArchiveRollupRecord{}, err
		}
		if err = s.validatePolicyTenant(ctx, policyID, tenantID); err != nil {
			return store.ArchiveRollupRecord{}, err
		}
	}
	if !s.ModuleAvailable(ctx) {
		return store.ArchiveRollupRecord{}, ErrModuleUnavailable
	}

	var resp CompactRollupResponse
	if err := s.callModule(ctx, endpointCompactRollup, CompactRollupRequest{
		TenantID:    tenantID,
		ProjectID:   projectID,
		NodeID:      nodeID,
		MetricKind:  metric,
		WindowKind:  window,
		BucketStart: strings.TrimSpace(in.BucketStart),
		BucketEnd:   strings.TrimSpace(in.BucketEnd),
		Samples:     in.Samples,
	}, &resp); err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	if !resp.OK {
		return store.ArchiveRollupRecord{}, ErrValidationFailed
	}

	rl := resp.Rollup
	if rl.TenantID != tenantID || rl.ProjectID != projectID || rl.NodeID != nodeID ||
		rl.MetricKind != metric || rl.WindowKind != window ||
		!sameRFC3339Instant(rl.BucketStart, strings.TrimSpace(in.BucketStart)) ||
		!sameRFC3339Instant(rl.BucketEnd, strings.TrimSpace(in.BucketEnd)) {
		return store.ArchiveRollupRecord{}, ErrValidationFailed
	}
	rec := store.ArchiveRollupRecord{
		ID:           rollupID,
		TenantID:     rl.TenantID,
		ProjectID:    rl.ProjectID,
		NodeID:       rl.NodeID,
		PolicyID:     policyID,
		MetricKind:   rl.MetricKind,
		WindowKind:   rl.WindowKind,
		BucketStart:  rl.BucketStart,
		BucketEnd:    rl.BucketEnd,
		SampleCount:  rl.SampleCount,
		MinValue:     rl.MinValue,
		MaxValue:     rl.MaxValue,
		AvgValue:     rl.AvgValue,
		P95Value:     rl.P95Value,
		RollupSHA256: rl.RollupSHA256,
		CreatedAt:    s.nowRFC3339(),
	}
	saved, err := s.store.CommitArchiveRollupTx(ctx, rec, nil)
	if err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	s.appendAudit(ctx, actor, "archive.rollup.compacted", saved.ID, "success", projectID, "metric rollup compacted", map[string]any{
		"metric_kind": saved.MetricKind, "window_kind": saved.WindowKind, "sample_count": saved.SampleCount,
	})
	return saved, nil
}

// GetRollup returns a persisted metric rollup by ID (works offline per Z5).
func (s *Service) GetRollup(ctx context.Context, id string) (store.ArchiveRollupRecord, error) {
	cleanID, err := validateSlug(id)
	if err != nil {
		return store.ArchiveRollupRecord{}, err
	}
	return s.store.GetArchiveRollup(ctx, cleanID)
}

// ListRollups lists persisted metric rollups matching optional filters.
func (s *Service) ListRollups(ctx context.Context, tenantID, projectID, nodeID, metricKind, windowKind string, limit int) ([]store.ArchiveRollupRecord, error) {
	return s.store.ListArchiveRollups(ctx,
		strings.TrimSpace(tenantID), strings.TrimSpace(projectID), strings.TrimSpace(nodeID),
		strings.TrimSpace(metricKind), strings.TrimSpace(windowKind), limit,
	)
}

// DeleteRollup removes a persisted metric rollup by ID and audits.
func (s *Service) DeleteRollup(ctx context.Context, id, actorRaw string) error {
	actor, err := validateActor(actorRaw)
	if err != nil {
		return err
	}
	cleanID, err := validateSlug(id)
	if err != nil {
		return err
	}
	if err := s.store.DeleteArchiveRollup(ctx, cleanID); err != nil {
		return err
	}
	s.appendAudit(ctx, actor, "archive.rollup.deleted", cleanID, "success", "", "metric rollup deleted", map[string]any{})
	return nil
}

func sameRFC3339Instant(a, b string) bool {
	if a == b {
		return true
	}
	ta, errA := time.Parse(time.RFC3339Nano, a)
	tb, errB := time.Parse(time.RFC3339Nano, b)
	return errA == nil && errB == nil && ta.UTC().Equal(tb.UTC())
}

// PruneExpired prunes expired archive rows and disk snapshot artifacts according to policy retention_days.
// When policyID is empty, all enabled policies are pruned.
func (s *Service) PruneExpired(ctx context.Context, policyID, actorRaw string) (PruneResult, error) {
	actor, err := validateActor(actorRaw)
	if err != nil {
		return PruneResult{}, err
	}
	s.policyMu.Lock()
	s.snapshotMu.Lock()

	var policies []store.ArchivePolicyRecord
	if strings.TrimSpace(policyID) != "" {
		cleanID, vErr := validateSlug(policyID)
		if vErr != nil {
			s.snapshotMu.Unlock()
			s.policyMu.Unlock()
			return PruneResult{}, vErr
		}
		p, gErr := s.store.GetArchivePolicy(ctx, cleanID)
		if gErr != nil {
			s.snapshotMu.Unlock()
			s.policyMu.Unlock()
			return PruneResult{}, gErr
		}
		policies = []store.ArchivePolicyRecord{p}
	} else {
		all, lErr := s.store.ListArchivePolicies(ctx, "", "", store.MaxArchivePolicies)
		if lErr != nil {
			s.snapshotMu.Unlock()
			s.policyMu.Unlock()
			return PruneResult{}, lErr
		}
		for _, p := range all {
			if p.Enabled {
				policies = append(policies, p)
			}
		}
	}

	nowTime := s.nowUTC()
	var out PruneResult
	for _, p := range policies {
		res, pErr := s.store.PruneArchivePolicyExpired(ctx, p.ID, nowTime)
		if pErr != nil {
			s.snapshotMu.Unlock()
			s.policyMu.Unlock()
			return out, pErr
		}
		out.PoliciesPruned++
		out.RollupsDeleted += res.RollupsDeleted
		out.DigestsDeleted += res.DigestsDeleted
		out.ReportsDeleted += res.ReportsDeleted
		removed, failed := s.cleanupArtifactsLocked(ctx, res.PrunedPaths)
		out.FilesRemoved += removed
		out.FilesFailed += failed
	}
	s.snapshotMu.Unlock()
	s.policyMu.Unlock()

	s.appendAudit(ctx, actor, "archive.retention.pruned", defaultStr(strings.TrimSpace(policyID), "all"), "success", "", "archive retention prune completed", map[string]any{
		"policies_pruned": out.PoliciesPruned,
		"rollups_deleted": out.RollupsDeleted,
		"digests_deleted": out.DigestsDeleted,
		"reports_deleted": out.ReportsDeleted,
		"files_removed":   out.FilesRemoved,
		"files_failed":    out.FilesFailed,
	})
	return out, nil
}
