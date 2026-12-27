package cockpitsvc

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

// UsageExportRequest defines a tenant-scoped N2 ERP usage export request.
type UsageExportRequest struct {
	TenantID    string
	PeriodStart time.Time
	PeriodEnd   time.Time
	Format      string
}

// PersistedUsageExport combines the rendered N2 bytes with the persisted SQLite metadata row.
type PersistedUsageExport struct {
	Export store.ERPUsageExport `json:"export"`
	Result *UsageExportResult   `json:"result"`
}

func (s *Service) buildUsageFromStore(ctx context.Context, req UsageExportRequest) (*UsageExportResult, error) {
	tenantID := strings.TrimSpace(req.TenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	if !isValidSlug(tenantID) {
		return nil, fmt.Errorf("%w: invalid tenant_id", ErrInvalidInput)
	}
	pStart := req.PeriodStart.UTC()
	pEnd := req.PeriodEnd.UTC()
	if pStart.IsZero() || pEnd.IsZero() || !pStart.Before(pEnd) {
		return nil, fmt.Errorf("%w: invalid period bounds", ErrInvalidInput)
	}
	if pEnd.Sub(pStart) > MaxExportWindow {
		return nil, fmt.Errorf("%w: export window exceeds 366 days", ErrInvalidInput)
	}
	tel, err := s.store.QueryCockpitUsageTelemetry(ctx, tenantID, pStart, pEnd)
	if err != nil {
		return nil, err
	}
	aiInputs := make([]UsageAIInput, 0, len(tel.AIRows))
	for _, r := range tel.AIRows {
		aiInputs = append(aiInputs, UsageAIInput{
			Scope:            r.Scope,
			ProviderID:       r.ProviderID,
			ProviderKind:     r.ProviderKind,
			Model:            r.Model,
			TotalTokens:      r.TotalTokens,
			EstimatedCostUSD: r.EstimatedCostUSD,
			ErrorClass:       r.ErrorClass,
		})
	}
	return BuildUsageExport(UsageExportInput{
		TenantID:          tenantID,
		PeriodStart:       pStart,
		PeriodEnd:         pEnd,
		Format:            req.Format,
		AIRows:            aiInputs,
		HostMetricSamples: int64(tel.HostMetricSamples),
		ProbeSamples:      int64(tel.ProbeSamples),
		ArchiveRollups:    int64(tel.ArchiveRollups),
		GeneratedAt:       pEnd, // Deterministic per export window (ADR-041 §1).
	})
}

// DownloadUsageExport renders a read-only deterministic N2 export without mutating SQLite.
func (s *Service) DownloadUsageExport(ctx context.Context, req UsageExportRequest) (*UsageExportResult, error) {
	return s.buildUsageFromStore(ctx, req)
}

// GenerateUsageExport renders a deterministic N2 export and persists metadata, outbox event, and audit entry.
func (s *Service) GenerateUsageExport(ctx context.Context, actor string, req UsageExportRequest) (PersistedUsageExport, error) {
	res, err := s.buildUsageFromStore(ctx, req)
	if err != nil {
		return PersistedUsageExport{}, err
	}
	tx, err := s.store.WriterDB().BeginTx(ctx, nil)
	if err != nil {
		return PersistedUsageExport{}, err
	}
	row, err := s.store.InsertERPUsageExportTx(ctx, tx, store.ERPUsageExport{
		ID:                randomID("exp"),
		TenantID:          res.TenantID,
		PeriodStart:       res.PeriodStart,
		PeriodEnd:         res.PeriodEnd,
		Format:            res.Format,
		TotalAIUnits:      res.TotalAIUnits,
		TotalCostMicroUSD: res.TotalCostMicroUSD,
		HostMetricSamples: int(res.HostMetricSamples),
		ProbeSamples:      int(res.ProbeSamples),
		ArchiveRollups:    int(res.ArchiveRollups),
		RowCount:          res.RowCount,
		ContentHash:       res.ContentHash,
		Actor:             normalizeActor(actor),
		CreatedAt:         s.nowRFC3339(),
	})
	if err != nil {
		_ = tx.Rollback()
		return PersistedUsageExport{}, mapStoreErr(err)
	}
	if _, _, err := s.outbox.PublishTx(ctx, tx, events.PublishInput{
		TenantID: row.TenantID,
		Topic:    "cockpit.usage.exported",
		Payload: map[string]any{
			"export_id":    row.ID,
			"tenant_id":    row.TenantID,
			"format":       row.Format,
			"row_count":    row.RowCount,
			"content_hash": row.ContentHash,
		},
	}); err != nil {
		_ = tx.Rollback()
		return PersistedUsageExport{}, err
	}
	if err := tx.Commit(); err != nil {
		return PersistedUsageExport{}, err
	}
	s.appendAudit(ctx, actor, "cockpit.usage.export", row.ID, "ok", map[string]any{
		"tenant_id":    row.TenantID,
		"format":       row.Format,
		"row_count":    row.RowCount,
		"content_hash": row.ContentHash,
	})
	return PersistedUsageExport{Export: row, Result: res}, nil
}

// ListUsageExports returns persisted N2 usage export metadata rows newest first.
func (s *Service) ListUsageExports(ctx context.Context, tenantID string, limit int) ([]store.ERPUsageExport, error) {
	return s.store.ListERPUsageExports(ctx, strings.TrimSpace(tenantID), limit)
}
