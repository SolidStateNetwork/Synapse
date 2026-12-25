package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxEdgeAdapterTargets caps total persisted edge adapter target rows.
	MaxEdgeAdapterTargets = 50
	// MaxEdgeRoutes caps total persisted edge route rows.
	MaxEdgeRoutes = 200
	// MaxEdgeDNSRecords caps total persisted edge DNS record rows.
	MaxEdgeDNSRecords = 200
	// DefaultEdgeListLimit is the default page size for edge list queries.
	DefaultEdgeListLimit = 200
	// MaxEdgeListLimit is the maximum page size accepted by edge list queries.
	MaxEdgeListLimit = 500

	edgeAdapterColumns = `id,tenant_id,name,kind,node_id,auth_scheme,enabled,last_reachable,last_error_class,last_summary_json,last_checked_at,created_at,updated_at`
	edgeRouteColumns   = `id,tenant_id,project_id,node_id,domain,path_prefix,upstream_service,upstream_port,tls_mode,strip_prefix,autonomy_tier,approval_id,checkpoint_id,plan_sha256,current_status,status_reason,source,created_at,updated_at`
	edgeDNSColumns     = `id,tenant_id,project_id,zone,name,record_type,value,ttl_seconds,proxied,autonomy_tier,approval_id,checkpoint_id,plan_sha256,current_status,status_reason,created_at,updated_at`
)

// EdgeAdapterTargetRecord represents a secret-free row in edge_adapter_targets.
type EdgeAdapterTargetRecord struct {
	ID              string `json:"id"`
	TenantID        string `json:"tenant_id"`
	Name            string `json:"name"`
	Kind            string `json:"kind"`
	NodeID          string `json:"node_id"`
	AuthScheme      string `json:"auth_scheme"`
	Enabled         bool   `json:"enabled"`
	LastReachable   bool   `json:"last_reachable"`
	LastErrorClass  string `json:"last_error_class"`
	LastSummaryJSON string `json:"last_summary_json"`
	LastCheckedAt   string `json:"last_checked_at"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// EdgeRouteRecord represents a secret-free row in edge_routes.
type EdgeRouteRecord struct {
	ID              string `json:"id"`
	TenantID        string `json:"tenant_id"`
	ProjectID       string `json:"project_id"`
	NodeID          string `json:"node_id"`
	Domain          string `json:"domain"`
	PathPrefix      string `json:"path_prefix"`
	UpstreamService string `json:"upstream_service"`
	UpstreamPort    int    `json:"upstream_port"`
	TLSMode         string `json:"tls_mode"`
	StripPrefix     bool   `json:"strip_prefix"`
	AutonomyTier    string `json:"autonomy_tier"`
	ApprovalID      string `json:"approval_id"`
	CheckpointID    string `json:"checkpoint_id"`
	PlanSHA256      string `json:"plan_sha256"`
	CurrentStatus   string `json:"current_status"`
	StatusReason    string `json:"status_reason"`
	Source          string `json:"source"`
	CreatedAt       string `json:"created_at"`
	UpdatedAt       string `json:"updated_at"`
}

// EdgeDNSRecord represents a secret-free row in edge_dns_records.
type EdgeDNSRecord struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id"`
	ProjectID     string `json:"project_id"`
	Zone          string `json:"zone"`
	Name          string `json:"name"`
	RecordType    string `json:"record_type"`
	Value         string `json:"value"`
	TTLSeconds    int    `json:"ttl_seconds"`
	Proxied       bool   `json:"proxied"`
	AutonomyTier  string `json:"autonomy_tier"`
	ApprovalID    string `json:"approval_id"`
	CheckpointID  string `json:"checkpoint_id"`
	PlanSHA256    string `json:"plan_sha256"`
	CurrentStatus string `json:"current_status"`
	StatusReason  string `json:"status_reason"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

func clampEdgeListLimit(limit int) int {
	if limit <= 0 {
		return DefaultEdgeListLimit
	}
	if limit > MaxEdgeListLimit {
		return MaxEdgeListLimit
	}
	return limit
}

func scanEdgeAdapterTarget(row rowScanner) (EdgeAdapterTargetRecord, error) {
	var rec EdgeAdapterTargetRecord
	var enabled, reachable int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.Name, &rec.Kind, &rec.NodeID, &rec.AuthScheme,
		&enabled, &reachable, &rec.LastErrorClass, &rec.LastSummaryJSON,
		&rec.LastCheckedAt, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return EdgeAdapterTargetRecord{}, err
	}
	rec.Enabled, rec.LastReachable = enabled != 0, reachable != 0
	return rec, nil
}

func scanEdgeRoute(row rowScanner) (EdgeRouteRecord, error) {
	var rec EdgeRouteRecord
	var strip int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.NodeID, &rec.Domain, &rec.PathPrefix,
		&rec.UpstreamService, &rec.UpstreamPort, &rec.TLSMode, &strip, &rec.AutonomyTier,
		&rec.ApprovalID, &rec.CheckpointID, &rec.PlanSHA256, &rec.CurrentStatus,
		&rec.StatusReason, &rec.Source, &rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return EdgeRouteRecord{}, err
	}
	rec.StripPrefix = strip != 0
	return rec, nil
}

func scanEdgeDNS(row rowScanner) (EdgeDNSRecord, error) {
	var rec EdgeDNSRecord
	var proxied int
	if err := row.Scan(
		&rec.ID, &rec.TenantID, &rec.ProjectID, &rec.Zone, &rec.Name, &rec.RecordType,
		&rec.Value, &rec.TTLSeconds, &proxied, &rec.AutonomyTier, &rec.ApprovalID,
		&rec.CheckpointID, &rec.PlanSHA256, &rec.CurrentStatus, &rec.StatusReason,
		&rec.CreatedAt, &rec.UpdatedAt,
	); err != nil {
		return EdgeDNSRecord{}, err
	}
	rec.Proxied = proxied != 0
	return rec, nil
}

func checkEdgeCapacity(ctx context.Context, tx *sql.Tx, table string, capLimit int) error {
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM `+table).Scan(&total); err != nil {
		return err
	}
	if total >= capLimit {
		return ErrCapacityExceeded
	}
	return nil
}

func getEdgeByID[T any](ctx context.Context, db *sql.DB, table, cols, id string, scan func(rowScanner) (T, error)) (T, error) {
	rec, err := scan(db.QueryRowContext(ctx, `SELECT `+cols+` FROM `+table+` WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		var zero T
		return zero, ErrNotFound
	}
	return rec, err
}

func listEdgeRows[T any](ctx context.Context, db *sql.DB, table, cols string, clauses []string, args []any, limit int, scan func(rowScanner) (T, error)) ([]T, error) {
	query := `SELECT ` + cols + ` FROM ` + table
	if len(clauses) > 0 {
		query += ` WHERE ` + strings.Join(clauses, " AND ")
	}
	query += ` ORDER BY id ASC LIMIT ?`
	rows, err := db.QueryContext(ctx, query, append(args, clampEdgeListLimit(limit))...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []T{}
	for rows.Next() {
		rec, scanErr := scan(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func deleteEdgeTx[T any](ctx context.Context, db *sql.DB, table, cols, id string, scan func(rowScanner) (T, error), publishTx func(*sql.Tx) error) (T, error) {
	var zero T
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback() }()
	rec, err := scan(tx.QueryRowContext(ctx, `SELECT `+cols+` FROM `+table+` WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return zero, ErrNotFound
	}
	if err != nil {
		return zero, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE id=?`, id); err != nil {
		return zero, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return zero, err
	}
	return rec, nil
}

func runEdgePublishCommit(tx *sql.Tx, publishTx func(*sql.Tx) error) error {
	if publishTx != nil {
		if err := publishTx(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CreateEdgeAdapterTarget inserts an edge adapter target while enforcing MaxEdgeAdapterTargets.
func (s *Store) CreateEdgeAdapterTarget(ctx context.Context, rec EdgeAdapterTargetRecord) error {
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM edge_adapter_targets WHERE id=?`, rec.ID).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return ErrConflict
	}
	if err := checkEdgeCapacity(ctx, tx, "edge_adapter_targets", MaxEdgeAdapterTargets); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx,
		`INSERT INTO edge_adapter_targets (`+edgeAdapterColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		rec.ID, defaultIfEmpty(rec.TenantID, "default"), rec.Name, rec.Kind,
		defaultIfEmpty(rec.NodeID, "local-node"), defaultIfEmpty(rec.AuthScheme, "none"),
		boolToInt(rec.Enabled), boolToInt(rec.LastReachable), rec.LastErrorClass,
		defaultIfEmpty(rec.LastSummaryJSON, "{}"), rec.LastCheckedAt, rec.CreatedAt, rec.UpdatedAt,
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return err
	}
	return tx.Commit()
}

// GetEdgeAdapterTarget returns an edge adapter target by ID or ErrNotFound.
func (s *Store) GetEdgeAdapterTarget(ctx context.Context, id string) (EdgeAdapterTargetRecord, error) {
	return getEdgeByID(ctx, s.reader, "edge_adapter_targets", edgeAdapterColumns, id, scanEdgeAdapterTarget)
}

// UpdateEdgeAdapterTarget updates mutable configuration fields while preserving probe state.
func (s *Store) UpdateEdgeAdapterTarget(ctx context.Context, rec EdgeAdapterTargetRecord) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE edge_adapter_targets
		 SET tenant_id=?, name=?, kind=?, node_id=?, auth_scheme=?, enabled=?, updated_at=?
		 WHERE id=?`,
		defaultIfEmpty(rec.TenantID, "default"), rec.Name, rec.Kind,
		defaultIfEmpty(rec.NodeID, "local-node"), defaultIfEmpty(rec.AuthScheme, "none"),
		boolToInt(rec.Enabled), rec.UpdatedAt, rec.ID,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// UpdateEdgeAdapterProbeResult updates reachability and sanitized summary metadata from a probe.
func (s *Store) UpdateEdgeAdapterProbeResult(ctx context.Context, id string, reachable bool, errorClass, summaryJSON, checkedAt string) error {
	res, err := s.writer.ExecContext(ctx,
		`UPDATE edge_adapter_targets
		 SET last_reachable=?, last_error_class=?, last_summary_json=?, last_checked_at=?, updated_at=?
		 WHERE id=?`,
		boolToInt(reachable), errorClass, defaultIfEmpty(summaryJSON, "{}"), checkedAt, checkedAt, id,
	)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// DeleteEdgeAdapterTarget removes an edge adapter target by ID or returns ErrNotFound.
func (s *Store) DeleteEdgeAdapterTarget(ctx context.Context, id string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM edge_adapter_targets WHERE id=?`, id)
	if err != nil {
		return err
	}
	return requireAffected(res)
}

// ListEdgeAdapterTargets lists adapter targets optionally filtered by kind (bounded 1..500).
func (s *Store) ListEdgeAdapterTargets(ctx context.Context, kind string, limit int) ([]EdgeAdapterTargetRecord, error) {
	var clauses []string
	var args []any
	if kind != "" {
		clauses, args = []string{"kind=?"}, []any{kind}
	}
	return listEdgeRows(ctx, s.reader, "edge_adapter_targets", edgeAdapterColumns, clauses, args, limit, scanEdgeAdapterTarget)
}

// CommitEdgeRouteTx atomically upserts an edge route (preserving created_at on update,
// enforcing MaxEdgeRoutes on insert) and runs publishTx before committing.
func (s *Store) CommitEdgeRouteTx(ctx context.Context, rec EdgeRouteRecord, publishTx func(tx *sql.Tx) error) (EdgeRouteRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	rec.NodeID = defaultIfEmpty(rec.NodeID, "local-node")
	rec.PathPrefix = defaultIfEmpty(rec.PathPrefix, "/")
	rec.Source = defaultIfEmpty(rec.Source, "native")

	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return EdgeRouteRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreatedAt string
	err = tx.QueryRowContext(ctx, `SELECT created_at FROM edge_routes WHERE id=?`, rec.ID).Scan(&existingCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "edge_routes", MaxEdgeRoutes); err != nil {
			return EdgeRouteRecord{}, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO edge_routes (`+edgeRouteColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.NodeID, rec.Domain, rec.PathPrefix,
			rec.UpstreamService, rec.UpstreamPort, rec.TLSMode, boolToInt(rec.StripPrefix),
			rec.AutonomyTier, rec.ApprovalID, rec.CheckpointID, rec.PlanSHA256,
			rec.CurrentStatus, rec.StatusReason, rec.Source, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreatedAt
		_, err = tx.ExecContext(ctx,
			`UPDATE edge_routes
			 SET tenant_id=?, project_id=?, node_id=?, domain=?, path_prefix=?, upstream_service=?,
			     upstream_port=?, tls_mode=?, strip_prefix=?, autonomy_tier=?, approval_id=?,
			     checkpoint_id=?, plan_sha256=?, current_status=?, status_reason=?, source=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.NodeID, rec.Domain, rec.PathPrefix,
			rec.UpstreamService, rec.UpstreamPort, rec.TLSMode, boolToInt(rec.StripPrefix),
			rec.AutonomyTier, rec.ApprovalID, rec.CheckpointID, rec.PlanSHA256,
			rec.CurrentStatus, rec.StatusReason, rec.Source, rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return EdgeRouteRecord{}, ErrConflict
		}
		return EdgeRouteRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return EdgeRouteRecord{}, err
	}
	return rec, nil
}

// DeleteEdgeRouteTx deletes an edge route and runs publishTx atomically before committing.
func (s *Store) DeleteEdgeRouteTx(ctx context.Context, id string, publishTx func(tx *sql.Tx) error) (EdgeRouteRecord, error) {
	return deleteEdgeTx(ctx, s.writer, "edge_routes", edgeRouteColumns, id, scanEdgeRoute, publishTx)
}

// GetEdgeRoute returns a single edge route by ID or ErrNotFound.
func (s *Store) GetEdgeRoute(ctx context.Context, id string) (EdgeRouteRecord, error) {
	return getEdgeByID(ctx, s.reader, "edge_routes", edgeRouteColumns, id, scanEdgeRoute)
}

// ListEdgeRoutes lists edge routes optionally filtered by projectID (bounded 1..500).
func (s *Store) ListEdgeRoutes(ctx context.Context, projectID string, limit int) ([]EdgeRouteRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = []string{"project_id=?"}, []any{projectID}
	}
	return listEdgeRows(ctx, s.reader, "edge_routes", edgeRouteColumns, clauses, args, limit, scanEdgeRoute)
}

// CommitEdgeDNSRecordTx atomically upserts an edge DNS record and runs publishTx before commit.
func (s *Store) CommitEdgeDNSRecordTx(ctx context.Context, rec EdgeDNSRecord, publishTx func(tx *sql.Tx) error) (EdgeDNSRecord, error) {
	rec.TenantID = defaultIfEmpty(rec.TenantID, "default")
	tx, err := s.writer.BeginTx(ctx, nil)
	if err != nil {
		return EdgeDNSRecord{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var existingCreatedAt string
	err = tx.QueryRowContext(ctx, `SELECT created_at FROM edge_dns_records WHERE id=?`, rec.ID).Scan(&existingCreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		if err := checkEdgeCapacity(ctx, tx, "edge_dns_records", MaxEdgeDNSRecords); err != nil {
			return EdgeDNSRecord{}, err
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO edge_dns_records (`+edgeDNSColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			rec.ID, rec.TenantID, rec.ProjectID, rec.Zone, rec.Name, rec.RecordType, rec.Value,
			rec.TTLSeconds, boolToInt(rec.Proxied), rec.AutonomyTier, rec.ApprovalID,
			rec.CheckpointID, rec.PlanSHA256, rec.CurrentStatus, rec.StatusReason, rec.CreatedAt, rec.UpdatedAt,
		)
	} else if err == nil {
		rec.CreatedAt = existingCreatedAt
		_, err = tx.ExecContext(ctx,
			`UPDATE edge_dns_records
			 SET tenant_id=?, project_id=?, zone=?, name=?, record_type=?, value=?, ttl_seconds=?,
			     proxied=?, autonomy_tier=?, approval_id=?, checkpoint_id=?, plan_sha256=?,
			     current_status=?, status_reason=?, updated_at=?
			 WHERE id=?`,
			rec.TenantID, rec.ProjectID, rec.Zone, rec.Name, rec.RecordType, rec.Value,
			rec.TTLSeconds, boolToInt(rec.Proxied), rec.AutonomyTier, rec.ApprovalID,
			rec.CheckpointID, rec.PlanSHA256, rec.CurrentStatus, rec.StatusReason, rec.UpdatedAt, rec.ID,
		)
	}
	if err != nil {
		return EdgeDNSRecord{}, err
	}
	if err := runEdgePublishCommit(tx, publishTx); err != nil {
		return EdgeDNSRecord{}, err
	}
	return rec, nil
}

// DeleteEdgeDNSRecordTx deletes an edge DNS record and runs publishTx atomically before commit.
func (s *Store) DeleteEdgeDNSRecordTx(ctx context.Context, id string, publishTx func(tx *sql.Tx) error) (EdgeDNSRecord, error) {
	return deleteEdgeTx(ctx, s.writer, "edge_dns_records", edgeDNSColumns, id, scanEdgeDNS, publishTx)
}

// GetEdgeDNSRecord returns a single edge DNS record by ID or ErrNotFound.
func (s *Store) GetEdgeDNSRecord(ctx context.Context, id string) (EdgeDNSRecord, error) {
	return getEdgeByID(ctx, s.reader, "edge_dns_records", edgeDNSColumns, id, scanEdgeDNS)
}

// ListEdgeDNSRecords lists edge DNS records optionally filtered by projectID and zone (bounded 1..500).
func (s *Store) ListEdgeDNSRecords(ctx context.Context, projectID, zone string, limit int) ([]EdgeDNSRecord, error) {
	var clauses []string
	var args []any
	if projectID != "" {
		clauses, args = append(clauses, "project_id=?"), append(args, projectID)
	}
	if zone != "" {
		clauses, args = append(clauses, "zone=?"), append(args, zone)
	}
	return listEdgeRows(ctx, s.reader, "edge_dns_records", edgeDNSColumns, clauses, args, limit, scanEdgeDNS)
}
