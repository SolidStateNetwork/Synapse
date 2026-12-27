package store

import (
	"context"
	"fmt"
)

// InsertCockpitGatewayCheckTx records a probe check and FIFO-prunes rows above 200.
func (s *Store) InsertCockpitGatewayCheckTx(ctx context.Context, tx *sqlTxAlias, c CockpitGatewayCheck) (CockpitGatewayCheck, error) {
	if err := rejectControlChars("display_name", c.DisplayName); err != nil {
		return CockpitGatewayCheck{}, err
	}
	ts, err := normalizeGateTimestamp(c.CheckedAt)
	if err != nil {
		return CockpitGatewayCheck{}, err
	}
	c.CheckedAt = ts
	_, err = tx.ExecContext(ctx, `INSERT INTO cockpit_gateway_checks (`+cockpitGwCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		c.ID, c.GatewayID, c.GatewayKind, c.DisplayName, boolToInt(c.Reachable),
		c.HealthStatus, c.ModelsStatus, c.LatencyMS, c.ModelCount, c.ErrorClass, c.CheckedAt)
	if isUniqueConstraintErr(err) {
		return CockpitGatewayCheck{}, ErrConflict
	}
	if err != nil {
		return CockpitGatewayCheck{}, fmt.Errorf("store: insert cockpit_gateway_checks: %w", err)
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM cockpit_gateway_checks`).Scan(&total); err != nil {
		return CockpitGatewayCheck{}, err
	}
	if excess := total - MaxCockpitGatewayChecks; excess > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM cockpit_gateway_checks WHERE rowid IN (SELECT rowid FROM cockpit_gateway_checks ORDER BY rowid ASC LIMIT ?)`, excess); err != nil {
			return CockpitGatewayCheck{}, err
		}
	}
	return c, nil
}

// ListCockpitGatewayChecks lists gateway checks newest first.
func (s *Store) ListCockpitGatewayChecks(ctx context.Context, gatewayID string, limit int) ([]CockpitGatewayCheck, error) {
	q := `SELECT ` + cockpitGwCols + ` FROM cockpit_gateway_checks`
	var args []any
	if gatewayID != "" {
		q += ` WHERE gateway_id=?`
		args = append(args, gatewayID)
	}
	q += ` ORDER BY checked_at DESC, id ASC LIMIT ?`
	args = append(args, clampCockpitLimit(limit))
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]CockpitGatewayCheck, 0)
	for rows.Next() {
		var c CockpitGatewayCheck
		var r int
		if err := rows.Scan(&c.ID, &c.GatewayID, &c.GatewayKind, &c.DisplayName, &r,
			&c.HealthStatus, &c.ModelsStatus, &c.LatencyMS, &c.ModelCount, &c.ErrorClass, &c.CheckedAt); err != nil {
			return nil, err
		}
		c.Reachable = r != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// InsertERPUsageExportTx records N2 usage export metadata and FIFO-prunes rows above 200.
func (s *Store) InsertERPUsageExportTx(ctx context.Context, tx *sqlTxAlias, e ERPUsageExport) (ERPUsageExport, error) {
	if err := rejectControlChars("actor", e.Actor); err != nil {
		return ERPUsageExport{}, err
	}
	pStart, err := normalizeGateTimestamp(e.PeriodStart)
	if err != nil {
		return ERPUsageExport{}, err
	}
	pEnd, err := normalizeGateTimestamp(e.PeriodEnd)
	if err != nil {
		return ERPUsageExport{}, err
	}
	created, err := normalizeGateTimestamp(e.CreatedAt)
	if err != nil {
		return ERPUsageExport{}, err
	}
	e.PeriodStart, e.PeriodEnd, e.CreatedAt = pStart, pEnd, created
	_, err = tx.ExecContext(ctx, `INSERT INTO erp_usage_exports (`+erpExportCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.TenantID, e.PeriodStart, e.PeriodEnd, e.Format,
		e.TotalAIUnits, e.TotalCostMicroUSD, e.HostMetricSamples, e.ProbeSamples, e.ArchiveRollups,
		e.RowCount, e.ContentHash, e.Actor, e.CreatedAt)
	if isUniqueConstraintErr(err) {
		return ERPUsageExport{}, ErrConflict
	}
	if err != nil {
		return ERPUsageExport{}, fmt.Errorf("store: insert erp_usage_exports: %w", err)
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM erp_usage_exports`).Scan(&total); err != nil {
		return ERPUsageExport{}, err
	}
	if excess := total - MaxERPUsageExports; excess > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE FROM erp_usage_exports WHERE rowid IN (SELECT rowid FROM erp_usage_exports ORDER BY rowid ASC LIMIT ?)`, excess); err != nil {
			return ERPUsageExport{}, err
		}
	}
	return e, nil
}

// ListERPUsageExports lists persisted N2 ERP usage exports newest first.
func (s *Store) ListERPUsageExports(ctx context.Context, tenantID string, limit int) ([]ERPUsageExport, error) {
	q := `SELECT ` + erpExportCols + ` FROM erp_usage_exports`
	var args []any
	if tenantID != "" {
		q += ` WHERE tenant_id=?`
		args = append(args, tenantID)
	}
	q += ` ORDER BY created_at DESC, id ASC LIMIT ?`
	args = append(args, clampCockpitLimit(limit))
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ERPUsageExport, 0)
	for rows.Next() {
		var e ERPUsageExport
		if err := rows.Scan(&e.ID, &e.TenantID, &e.PeriodStart, &e.PeriodEnd, &e.Format,
			&e.TotalAIUnits, &e.TotalCostMicroUSD, &e.HostMetricSamples, &e.ProbeSamples, &e.ArchiveRollups,
			&e.RowCount, &e.ContentHash, &e.Actor, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
