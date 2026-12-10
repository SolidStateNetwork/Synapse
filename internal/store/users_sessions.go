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

// User represents a persisted RBAC account in the users table.
type User struct {
	ID                string
	Username          string
	PasswordHash      string
	Role              string
	TOTPEnabled       bool
	TOTPLastStep      int64
	RecoveryCodeHashs []string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// Session represents a persisted server-side session keyed by SHA-256 token_hash.
type Session struct {
	ID            string
	TokenHash     string
	CSRFTokenHash string
	UserID        string
	Role          string
	IPAddress     string
	UserAgent     string
	CreatedAt     time.Time
	LastActiveAt  time.Time
	ExpiresAt     time.Time
}

// CreateUser inserts a new user record.
func (s *Store) CreateUser(ctx context.Context, u User) error {
	now := time.Now().UTC()
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	if u.UpdatedAt.IsZero() {
		u.UpdatedAt = u.CreatedAt
	}
	codes := u.RecoveryCodeHashs
	if codes == nil {
		codes = []string{}
	}
	codesJSON, err := json.Marshal(codes)
	if err != nil {
		return fmt.Errorf("marshal recovery codes: %w", err)
	}
	totpInt := 0
	if u.TOTPEnabled {
		totpInt = 1
	}
	_, err = s.writer.ExecContext(
		ctx,
		`INSERT INTO users (id, username, password_hash, role, totp_enabled, totp_last_step, recovery_codes_json, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID,
		strings.TrimSpace(u.Username),
		u.PasswordHash,
		u.Role,
		totpInt,
		u.TOTPLastStep,
		string(codesJSON),
		u.CreatedAt.UTC().Format(time.RFC3339Nano),
		u.UpdatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return fmt.Errorf("%w: username %q", ErrConflict, u.Username)
		}
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

// GetUserByUsername fetches a user by exact username.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	row := s.reader.QueryRowContext(
		ctx,
		`SELECT id, username, password_hash, role, totp_enabled, totp_last_step, recovery_codes_json, created_at, updated_at
		 FROM users WHERE username = ?`,
		strings.TrimSpace(username),
	)
	return scanUserRow(row)
}

// GetUserByID fetches a user by primary key ID.
func (s *Store) GetUserByID(ctx context.Context, id string) (*User, error) {
	row := s.reader.QueryRowContext(
		ctx,
		`SELECT id, username, password_hash, role, totp_enabled, totp_last_step, recovery_codes_json, created_at, updated_at
		 FROM users WHERE id = ?`,
		strings.TrimSpace(id),
	)
	return scanUserRow(row)
}

// CountUsers returns the total number of persisted user accounts.
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return count, nil
}

// ListUsers returns all users ordered by username ascending.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.reader.QueryContext(
		ctx,
		`SELECT id, username, password_hash, role, totp_enabled, totp_last_step, recovery_codes_json, created_at, updated_at
		 FROM users ORDER BY username ASC`,
	)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	var out []User
	for rows.Next() {
		u, scanErr := scanUserRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// UpdateUserPassword updates a user's Argon2id password_hash.
func (s *Store) UpdateUserPassword(ctx context.Context, userID, passwordHash string) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		passwordHash,
		time.Now().UTC().Format(time.RFC3339Nano),
		userID,
	)
	return expectOneAffected(res, err)
}

// UpdateUserTOTP updates TOTP status, last accepted step counter, and recovery code digests.
func (s *Store) UpdateUserTOTP(ctx context.Context, userID string, enabled bool, lastStep int64, recoveryHashes []string) error {
	if recoveryHashes == nil {
		recoveryHashes = []string{}
	}
	codesJSON, err := json.Marshal(recoveryHashes)
	if err != nil {
		return fmt.Errorf("marshal recovery hashes: %w", err)
	}
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE users SET totp_enabled = ?, totp_last_step = ?, recovery_codes_json = ?, updated_at = ? WHERE id = ?`,
		enabledInt,
		lastStep,
		string(codesJSON),
		time.Now().UTC().Format(time.RFC3339Nano),
		userID,
	)
	return expectOneAffected(res, err)
}

// CreateSession inserts a new session row.
func (s *Store) CreateSession(ctx context.Context, sess Session) error {
	_, err := s.writer.ExecContext(
		ctx,
		`INSERT INTO sessions (id, token_hash, csrf_token_hash, user_id, role, ip_address, user_agent, created_at, last_active_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		sess.ID,
		sess.TokenHash,
		sess.CSRFTokenHash,
		sess.UserID,
		sess.Role,
		sess.IPAddress,
		sess.UserAgent,
		sess.CreatedAt.UTC().Format(time.RFC3339Nano),
		sess.LastActiveAt.UTC().Format(time.RFC3339Nano),
		sess.ExpiresAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		if isSQLiteUniqueErr(err) {
			return ErrConflict
		}
		return fmt.Errorf("insert session: %w", err)
	}
	return nil
}

// GetSessionByTokenHash looks up a session by SHA-256 token_hash.
func (s *Store) GetSessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error) {
	row := s.reader.QueryRowContext(
		ctx,
		`SELECT id, token_hash, csrf_token_hash, user_id, role, ip_address, user_agent, created_at, last_active_at, expires_at
		 FROM sessions WHERE token_hash = ?`,
		tokenHash,
	)
	var sess Session
	var createdStr, activeStr, expiresStr string
	if err := row.Scan(
		&sess.ID,
		&sess.TokenHash,
		&sess.CSRFTokenHash,
		&sess.UserID,
		&sess.Role,
		&sess.IPAddress,
		&sess.UserAgent,
		&createdStr,
		&activeStr,
		&expiresStr,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan session: %w", err)
	}
	sess.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	sess.LastActiveAt, _ = time.Parse(time.RFC3339Nano, activeStr)
	sess.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expiresStr)
	return &sess, nil
}

// TouchSession updates last_active_at on an active session.
func (s *Store) TouchSession(ctx context.Context, tokenHash string, activeAt time.Time) error {
	res, err := s.writer.ExecContext(
		ctx,
		`UPDATE sessions SET last_active_at = ? WHERE token_hash = ?`,
		activeAt.UTC().Format(time.RFC3339Nano),
		tokenHash,
	)
	return expectOneAffected(res, err)
}

// DeleteSessionByTokenHash removes a session by its SHA-256 token_hash.
func (s *Store) DeleteSessionByTokenHash(ctx context.Context, tokenHash string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteSessionsByUserID revokes all sessions belonging to userID.
func (s *Store) DeleteSessionsByUserID(ctx context.Context, userID string) error {
	_, err := s.writer.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	return err
}

// PruneExpiredSessions removes all sessions whose expires_at is at or before now.
func (s *Store) PruneExpiredSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := s.writer.ExecContext(
		ctx,
		`DELETE FROM sessions WHERE expires_at <= ?`,
		now.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return 0, fmt.Errorf("prune expired sessions: %w", err)
	}
	return res.RowsAffected()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUserRow(scanner rowScanner) (*User, error) {
	var u User
	var totpInt int
	var codesRaw, createdStr, updatedStr string
	if err := scanner.Scan(
		&u.ID,
		&u.Username,
		&u.PasswordHash,
		&u.Role,
		&totpInt,
		&u.TOTPLastStep,
		&codesRaw,
		&createdStr,
		&updatedStr,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("scan user: %w", err)
	}
	u.TOTPEnabled = totpInt != 0
	if codesRaw != "" {
		_ = json.Unmarshal([]byte(codesRaw), &u.RecoveryCodeHashs)
	}
	u.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	u.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return &u, nil
}

func expectOneAffected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, affErr := res.RowsAffected()
	if affErr != nil {
		return affErr
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func isSQLiteUniqueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "primary key")
}
