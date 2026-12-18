package aisvc

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	maxMCPKeyLabelRunes = 80
	mcpKeyRandomBytes   = 32
)

func hashMCPKey(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return hex.EncodeToString(sum[:])
}

func isValidMCPScope(sc string) bool {
	return sc == "read" || sc == "execute" || sc == "admin"
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isHexAlpha := c >= 'a' && c <= 'f'
		if !isDigit && !isHexAlpha {
			return false
		}
	}
	return true
}

// CreateMCPKey generates a cryptographically random syn_mcp_<hex> API key,
// persists ONLY its SHA-256 hex digest in ai_mcp_keys, and returns plaintext once.
func (s *Service) CreateMCPKey(ctx context.Context, actor, label string, scopes []string, expiresAt string) (CreatedMCPKey, error) {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return CreatedMCPKey{}, err
	}
	cleanLabel := strings.TrimSpace(label)
	if cleanLabel == "" || utf8.RuneCountInString(cleanLabel) > maxMCPKeyLabelRunes || hasControl(cleanLabel) {
		return CreatedMCPKey{}, ErrInvalidInput
	}
	if len(scopes) == 0 {
		return CreatedMCPKey{}, ErrInvalidInput
	}
	normScopes := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		clean := strings.TrimSpace(sc)
		if !isValidMCPScope(clean) {
			return CreatedMCPKey{}, ErrInvalidInput
		}
		if !slices.Contains(normScopes, clean) {
			normScopes = append(normScopes, clean)
		}
	}

	now := s.clock().UTC()
	var expiresPtr *string
	if rawExp := strings.TrimSpace(expiresAt); rawExp != "" {
		parsed, parseErr := time.Parse(time.RFC3339Nano, rawExp)
		if parseErr != nil || !parsed.After(now) {
			return CreatedMCPKey{}, ErrInvalidInput
		}
		formatted := stamp(parsed)
		expiresPtr = &formatted
	}

	id, err := generateSlugID("mcpk")
	if err != nil {
		return CreatedMCPKey{}, err
	}

	rawRand := make([]byte, mcpKeyRandomBytes)
	if _, err := rand.Read(rawRand); err != nil {
		return CreatedMCPKey{}, err
	}
	plaintext := MCPKeyPrefix + hex.EncodeToString(rawRand)
	digest := hashMCPKey(plaintext)
	clear(rawRand)

	rec := MCPKeyMetadata{
		ID:            id,
		Label:         cleanLabel,
		KeyHashSHA256: digest,
		Scopes:        normScopes,
		CreatedBy:     cleanActor,
		ExpiresAt:     expiresPtr,
		CreatedAt:     stamp(now),
	}
	if err := s.store.InsertAIMCPKey(ctx, rec); err != nil {
		return CreatedMCPKey{}, err
	}
	if err := s.auditAction(ctx, cleanActor, "ai.mcp_key.created", id, "MCP API key created", map[string]any{
		"key_id": id,
		"scopes": normScopes,
	}); err != nil {
		return CreatedMCPKey{}, err
	}
	stored, err := s.store.GetAIMCPKey(ctx, id)
	if err != nil {
		return CreatedMCPKey{}, err
	}
	return CreatedMCPKey{Key: stored, PlaintextKey: plaintext}, nil
}

// VerifyMCPKey validates rawKey by constant-time SHA-256 comparison plus revocation
// and expiry checks, updating last_used_at on success.
func (s *Service) VerifyMCPKey(ctx context.Context, rawKey string) (MCPKeyMetadata, error) {
	trimmed := strings.TrimSpace(rawKey)
	if !strings.HasPrefix(trimmed, MCPKeyPrefix) {
		return MCPKeyMetadata{}, ErrInvalidMCPKey
	}
	body := strings.TrimPrefix(trimmed, MCPKeyPrefix)
	if len(body) != mcpKeyRandomBytes*2 || !isLowerHex(body) {
		return MCPKeyMetadata{}, ErrInvalidMCPKey
	}
	candHash := hashMCPKey(trimmed)
	rec, err := s.store.GetAIMCPKeyByHash(ctx, candHash)
	if errors.Is(err, store.ErrNotFound) {
		return MCPKeyMetadata{}, ErrInvalidMCPKey
	}
	if err != nil {
		return MCPKeyMetadata{}, err
	}
	if subtle.ConstantTimeCompare([]byte(rec.KeyHashSHA256), []byte(candHash)) != 1 {
		return MCPKeyMetadata{}, ErrInvalidMCPKey
	}
	if rec.RevokedAt != nil && *rec.RevokedAt != "" {
		return MCPKeyMetadata{}, ErrInvalidMCPKey
	}
	now := s.clock().UTC()
	if rec.ExpiresAt != nil && *rec.ExpiresAt != "" {
		exp, parseErr := time.Parse(time.RFC3339Nano, *rec.ExpiresAt)
		if parseErr != nil || !exp.After(now) {
			return MCPKeyMetadata{}, ErrInvalidMCPKey
		}
	}
	nowStr := stamp(now)
	if err := s.store.TouchAIMCPKey(ctx, rec.ID, nowStr); err != nil {
		return MCPKeyMetadata{}, err
	}
	rec.LastUsedAt = &nowStr
	return rec, nil
}

// RevokeMCPKey permanently marks an MCP API key revoked and records an audit entry.
func (s *Service) RevokeMCPKey(ctx context.Context, actor, id string) error {
	cleanActor, err := validateActor(actor)
	if err != nil {
		return err
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	if err := s.store.RevokeAIMCPKey(ctx, id, stamp(s.clock())); err != nil {
		return err
	}
	return s.auditAction(ctx, cleanActor, "ai.mcp_key.revoked", id, "MCP API key revoked", map[string]any{
		"key_id": id,
	})
}

// GetMCPKey fetches secret-free metadata for a single MCP API key.
func (s *Service) GetMCPKey(ctx context.Context, id string) (MCPKeyMetadata, error) {
	if err := ValidateID(id); err != nil {
		return MCPKeyMetadata{}, err
	}
	return s.store.GetAIMCPKey(ctx, id)
}

// ListMCPKeys returns metadata for all MCP API keys (never plaintext keys or hashes).
func (s *Service) ListMCPKeys(ctx context.Context) ([]MCPKeyMetadata, error) {
	return s.store.ListAIMCPKeys(ctx)
}
