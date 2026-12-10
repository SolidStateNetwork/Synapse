package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ModuleUIEntry describes a module navigation entry persisted in module_states.
type ModuleUIEntry struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Route    string `json:"route"`
	Category string `json:"category,omitempty"`
}

// ModuleStateRecord represents the durable SQLite status snapshot for a supervised module.v1 process.
type ModuleStateRecord struct {
	Name            string          `json:"name"`
	TenantID        string          `json:"tenant_id"`
	Enabled         bool            `json:"enabled"`
	Status          string          `json:"status"`
	Version         string          `json:"version"`
	ContractVersion string          `json:"contract_version"`
	Transport       string          `json:"transport"`
	Endpoint        string          `json:"endpoint"`
	PID             int             `json:"pid"`
	Rights          []string        `json:"rights"`
	UIEntries       []ModuleUIEntry `json:"ui_entries"`
	RestartCount    int             `json:"restart_count"`
	CircuitState    string          `json:"circuit_state"`
	LastError       string          `json:"last_error,omitempty"`
	LastHeartbeatAt string          `json:"last_heartbeat_at,omitempty"`
	StartedAt       string          `json:"started_at,omitempty"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// UpsertModuleState inserts or updates a supervised module state record in SQLite.
func (s *Store) UpsertModuleState(ctx context.Context, rec ModuleStateRecord) error {
	cleanName := strings.TrimSpace(rec.Name)
	if cleanName == "" {
		return errors.New("store: module name must not be empty")
	}
	tenantID := strings.TrimSpace(rec.TenantID)
	if tenantID == "" {
		tenantID = "default"
	}
	status := strings.TrimSpace(rec.Status)
	if status == "" {
		status = "stopped"
	}
	circuit := strings.TrimSpace(rec.CircuitState)
	if circuit == "" {
		circuit = "closed"
	}
	rights := rec.Rights
	if rights == nil {
		rights = []string{}
	}
	rightsBytes, err := json.Marshal(rights)
	if err != nil {
		return fmt.Errorf("marshal module rights: %w", err)
	}
	uiEntries := rec.UIEntries
	if uiEntries == nil {
		uiEntries = []ModuleUIEntry{}
	}
	uiBytes, err := json.Marshal(uiEntries)
	if err != nil {
		return fmt.Errorf("marshal module ui_entries: %w", err)
	}
	updatedAt := rec.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	} else {
		updatedAt = updatedAt.UTC()
	}
	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}

	_, err = s.writer.ExecContext(
		ctx,
		`INSERT INTO module_states (
			name, tenant_id, enabled, status, version, contract_version, transport, endpoint,
			pid, rights_json, ui_entries_json, restart_count, circuit_state, last_error,
			last_heartbeat_at, started_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET
			tenant_id = excluded.tenant_id,
			enabled = excluded.enabled,
			status = excluded.status,
			version = excluded.version,
			contract_version = excluded.contract_version,
			transport = excluded.transport,
			endpoint = excluded.endpoint,
			pid = excluded.pid,
			rights_json = excluded.rights_json,
			ui_entries_json = excluded.ui_entries_json,
			restart_count = excluded.restart_count,
			circuit_state = excluded.circuit_state,
			last_error = excluded.last_error,
			last_heartbeat_at = excluded.last_heartbeat_at,
			started_at = excluded.started_at,
			updated_at = excluded.updated_at`,
		cleanName,
		tenantID,
		enabledInt,
		status,
		strings.TrimSpace(rec.Version),
		strings.TrimSpace(rec.ContractVersion),
		strings.TrimSpace(rec.Transport),
		strings.TrimSpace(rec.Endpoint),
		rec.PID,
		string(rightsBytes),
		string(uiBytes),
		rec.RestartCount,
		circuit,
		strings.TrimSpace(rec.LastError),
		strings.TrimSpace(rec.LastHeartbeatAt),
		strings.TrimSpace(rec.StartedAt),
		updatedAt.Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("upsert module_state %s: %w", cleanName, err)
	}
	return nil
}

// GetModuleState fetches a single module_states row by canonical module name.
func (s *Store) GetModuleState(ctx context.Context, name string) (*ModuleStateRecord, error) {
	row := s.reader.QueryRowContext(
		ctx,
		`SELECT name, tenant_id, enabled, status, version, contract_version, transport, endpoint,
		        pid, rights_json, ui_entries_json, restart_count, circuit_state, last_error,
		        last_heartbeat_at, started_at, updated_at
		 FROM module_states WHERE name = ?`,
		strings.TrimSpace(name),
	)
	rec, err := scanModuleState(row.Scan)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &rec, nil
}

// ListModuleStates returns all persisted module_states ordered alphabetically by name.
func (s *Store) ListModuleStates(ctx context.Context) ([]ModuleStateRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT name, tenant_id, enabled, status, version, contract_version, transport, endpoint,
		        pid, rights_json, ui_entries_json, restart_count, circuit_state, last_error,
		        last_heartbeat_at, started_at, updated_at
		 FROM module_states ORDER BY name ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list module_states: %w", err)
	}
	defer rows.Close()

	out := make([]ModuleStateRecord, 0)
	for rows.Next() {
		rec, scanErr := scanModuleState(rows.Scan)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteModuleState removes a module_states record by name.
func (s *Store) DeleteModuleState(ctx context.Context, name string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM module_states WHERE name = ?`, strings.TrimSpace(name))
	if err != nil {
		return fmt.Errorf("delete module_state %s: %w", name, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func scanModuleState(scanFn func(dest ...any) error) (ModuleStateRecord, error) {
	var rec ModuleStateRecord
	var enabledInt int
	var rightsJSON, uiJSON, updatedRaw string
	if err := scanFn(
		&rec.Name,
		&rec.TenantID,
		&enabledInt,
		&rec.Status,
		&rec.Version,
		&rec.ContractVersion,
		&rec.Transport,
		&rec.Endpoint,
		&rec.PID,
		&rightsJSON,
		&uiJSON,
		&rec.RestartCount,
		&rec.CircuitState,
		&rec.LastError,
		&rec.LastHeartbeatAt,
		&rec.StartedAt,
		&updatedRaw,
	); err != nil {
		return ModuleStateRecord{}, err
	}
	rec.Enabled = enabledInt != 0
	rec.Rights = []string{}
	if rightsJSON != "" {
		_ = json.Unmarshal([]byte(rightsJSON), &rec.Rights)
	}
	rec.UIEntries = []ModuleUIEntry{}
	if uiJSON != "" {
		_ = json.Unmarshal([]byte(uiJSON), &rec.UIEntries)
	}
	if parsed, err := time.Parse(time.RFC3339Nano, updatedRaw); err == nil {
		rec.UpdatedAt = parsed
	}
	return rec, nil
}
