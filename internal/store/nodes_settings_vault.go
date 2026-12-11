package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// NodeRecord represents an Axon node inventory entry persisted in SQLite.
type NodeRecord struct {
	NodeID        string `json:"node_id"`
	Tier          string `json:"tier"`
	Hostname      string `json:"hostname"`
	OSArch        string `json:"os_arch"`
	RemoteAddr    string `json:"remote_addr"`
	Online        bool   `json:"online"`
	CertSerialHex string `json:"cert_serial_hex,omitempty"`
	LastSeenAt    string `json:"last_seen_at,omitempty"`
	MetadataJSON  string `json:"metadata_json,omitempty"`
	UpdatedAt     string `json:"updated_at"`
}

// Setting represents a key/JSON-value configuration entry in settings.
type Setting struct {
	Key       string `json:"key"`
	ValueJSON string `json:"value_json"`
	UpdatedAt string `json:"updated_at"`
}

// VaultRecord represents an encrypted secret row persisted in vault_entries.
type VaultRecord struct {
	Scope      string
	SecretKey  string
	Purpose    string
	Nonce      []byte
	Ciphertext []byte
	CreatedAt  string
	UpdatedAt  string
}

const upsertNodeSQL = `INSERT INTO nodes (node_id, tier, hostname, os_arch, remote_addr, online, cert_serial_hex, last_seen_at, metadata_json, updated_at)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(node_id) DO UPDATE SET
	  tier = excluded.tier,
	  hostname = excluded.hostname,
	  os_arch = excluded.os_arch,
	  remote_addr = excluded.remote_addr,
	  online = excluded.online,
	  cert_serial_hex = excluded.cert_serial_hex,
	  last_seen_at = excluded.last_seen_at,
	  metadata_json = excluded.metadata_json,
	  updated_at = excluded.updated_at`

// UpsertNode inserts or updates an Axon node inventory row using a pre-compiled writer statement.
func (s *Store) UpsertNode(ctx context.Context, n NodeRecord) error {
	nodeID := strings.TrimSpace(n.NodeID)
	if nodeID == "" {
		return errors.New("store: node_id is required")
	}
	meta := strings.TrimSpace(n.MetadataJSON)
	if meta == "" {
		meta = "{}"
	}
	onlineInt := 0
	if n.Online {
		onlineInt = 1
	}
	nowUTC := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.upsertNodeStmt.ExecContext(
		ctx,
		nodeID,
		n.Tier,
		n.Hostname,
		n.OSArch,
		n.RemoteAddr,
		onlineInt,
		n.CertSerialHex,
		n.LastSeenAt,
		meta,
		nowUTC,
	)
	if err != nil {
		return fmt.Errorf("upsert node %s: %w", nodeID, err)
	}
	return nil
}

// GetNode retrieves a single node record by nodeID.
func (s *Store) GetNode(ctx context.Context, nodeID string) (*NodeRecord, error) {
	row := s.reader.QueryRowContext(
		ctx,
		`SELECT node_id, tier, hostname, os_arch, remote_addr, online, cert_serial_hex, last_seen_at, metadata_json, updated_at
		 FROM nodes WHERE node_id = ?`,
		strings.TrimSpace(nodeID),
	)
	var rec NodeRecord
	var onlineInt int
	if err := row.Scan(
		&rec.NodeID,
		&rec.Tier,
		&rec.Hostname,
		&rec.OSArch,
		&rec.RemoteAddr,
		&onlineInt,
		&rec.CertSerialHex,
		&rec.LastSeenAt,
		&rec.MetadataJSON,
		&rec.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("get node %s: %w", nodeID, err)
	}
	rec.Online = onlineInt != 0
	return &rec, nil
}

// ListNodes returns all persisted node records ordered by node_id ascending.
func (s *Store) ListNodes(ctx context.Context) ([]NodeRecord, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT node_id, tier, hostname, os_arch, remote_addr, online, cert_serial_hex, last_seen_at, metadata_json, updated_at
		 FROM nodes ORDER BY node_id ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	defer rows.Close()

	var out []NodeRecord
	for rows.Next() {
		var rec NodeRecord
		var onlineInt int
		if err := rows.Scan(
			&rec.NodeID,
			&rec.Tier,
			&rec.Hostname,
			&rec.OSArch,
			&rec.RemoteAddr,
			&onlineInt,
			&rec.CertSerialHex,
			&rec.LastSeenAt,
			&rec.MetadataJSON,
			&rec.UpdatedAt,
		); err != nil {
			return nil, err
		}
		rec.Online = onlineInt != 0
		out = append(out, rec)
	}
	return out, rows.Err()
}

// DeleteNode deletes a node record by nodeID.
func (s *Store) DeleteNode(ctx context.Context, nodeID string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM nodes WHERE node_id = ?`, strings.TrimSpace(nodeID))
	return expectOneAffected(res, err)
}

// SetSetting upserts a key/JSON-value configuration entry.
func (s *Store) SetSetting(ctx context.Context, key, valueJSON string) error {
	cleanKey := strings.TrimSpace(key)
	if cleanKey == "" {
		return errors.New("store: setting key must not be empty")
	}
	nowUTC := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO settings (key, value_json, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value_json = excluded.value_json, updated_at = excluded.updated_at`,
		cleanKey,
		valueJSON,
		nowUTC,
	)
	return err
}

// GetSetting reads a setting by key.
func (s *Store) GetSetting(ctx context.Context, key string) (*Setting, error) {
	var st Setting
	err := s.reader.QueryRowContext(
		ctx,
		`SELECT key, value_json, updated_at FROM settings WHERE key = ?`,
		strings.TrimSpace(key),
	).Scan(&st.Key, &st.ValueJSON, &st.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &st, nil
}

// ListSettings lists all settings ordered by key ascending.
func (s *Store) ListSettings(ctx context.Context) ([]Setting, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT key, value_json, updated_at FROM settings ORDER BY key ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Setting
	for rows.Next() {
		var st Setting
		if err := rows.Scan(&st.Key, &st.ValueJSON, &st.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// DeleteSetting removes a setting by key.
func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	res, err := s.writer.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, strings.TrimSpace(key))
	return expectOneAffected(res, err)
}

// PutVaultEntry inserts or updates an encrypted Vault secret row.
func (s *Store) PutVaultEntry(ctx context.Context, rec VaultRecord) error {
	nowUTC := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO vault_entries (scope, secret_key, purpose, nonce, ciphertext, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(scope, secret_key) DO UPDATE SET
		   purpose = excluded.purpose,
		   nonce = excluded.nonce,
		   ciphertext = excluded.ciphertext,
		   updated_at = excluded.updated_at`,
		rec.Scope,
		rec.SecretKey,
		rec.Purpose,
		rec.Nonce,
		rec.Ciphertext,
		nowUTC,
		nowUTC,
	)
	return err
}

// GetVaultEntry retrieves an encrypted Vault secret row.
func (s *Store) GetVaultEntry(ctx context.Context, scope, secretKey string) (*VaultRecord, error) {
	var rec VaultRecord
	err := s.reader.QueryRowContext(
		ctx,
		`SELECT scope, secret_key, purpose, nonce, ciphertext, created_at, updated_at
		 FROM vault_entries WHERE scope = ? AND secret_key = ?`,
		scope,
		secretKey,
	).Scan(&rec.Scope, &rec.SecretKey, &rec.Purpose, &rec.Nonce, &rec.Ciphertext, &rec.CreatedAt, &rec.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &rec, nil
}

// ListVaultEntryKeys returns all secret_key names in a given scope ordered ascending.
func (s *Store) ListVaultEntryKeys(ctx context.Context, scope string) ([]string, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT secret_key FROM vault_entries WHERE scope = ? ORDER BY secret_key ASC`,
		scope,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// DeleteVaultEntry deletes a secret entry from vault_entries.
func (s *Store) DeleteVaultEntry(ctx context.Context, scope, secretKey string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`DELETE FROM vault_entries WHERE scope = ? AND secret_key = ?`,
		scope,
		secretKey,
	)
	return expectOneAffected(res, err)
}
