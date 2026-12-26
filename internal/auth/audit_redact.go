package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/netip"
	"regexp"
	"strings"
)

const (
	auditIPVaultPurpose   = "auth-audit-ip-v1"
	auditIPDomainPrefix   = "synapse-auth-audit-ip-v1:"
	auditIPUnavailableTag = "ip-unavailable"
)

// secretUsernamePatterns mirrors the token families checked by modules/archive/scrub.go
// on word boundaries so embedded tokens (for example "u-syn_..." or "a.ghp_...") cannot
// poison audit_logs.target and break archive snapshot sealing.
var secretUsernamePatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bsyn_[a-z0-9_-]{8,}\b`),
	regexp.MustCompile(`(?i)\b(?:gh[pousr]_[a-z0-9]{12,}|github_pat_[a-z0-9_]{12,})\b`),
	regexp.MustCompile(`(?i)\bglpat-[a-z0-9_-]{12,}\b`),
	regexp.MustCompile(`(?i)\bxox[baprs]-[a-z0-9-]{10,}\b`),
	regexp.MustCompile(`(?i)\bsk-(?:proj-|ant-)?[a-z0-9_-]{12,}\b`),
	regexp.MustCompile(`(?i)\b(?:akia|asia)[0-9a-z]{16}\b`),
	regexp.MustCompile(`(?i)\baiza[0-9a-z_-]{20,}\b`),
	regexp.MustCompile(`(?i)\beyj[a-z0-9_-]{8,}\.eyj[a-z0-9_-]{8,}\.[a-z0-9_-]{8,}\b`),
}

func canonicalizeClientIP(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil && strings.TrimSpace(host) != "" {
		trimmed = strings.TrimSpace(host)
	}
	if len(trimmed) > 2 && trimmed[0] == '[' && trimmed[len(trimmed)-1] == ']' {
		trimmed = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return addr.WithZone("").Unmap().String()
	}
	return trimmed
}

// redactAuditIP converts a client IP address into a deterministic, non-invertible
// Vault-HKDF-keyed HMAC-SHA256 clean-room tag suitable for append-only
// audit_logs.details_json (no raw IPv4/IPv6). If the Vault subkey is unavailable,
// it fails closed to the explicit "ip-unavailable" sentinel rather than emitting
// an unkeyed, brute-forceable SHA-256 digest.
// In-memory rate limiting and session metadata continue to receive the original address.
func (s *Service) redactAuditIP(rawIP string) string {
	canonical := canonicalizeClientIP(rawIP)
	if canonical == "" {
		return "none"
	}
	if s == nil || s.vault == nil {
		return auditIPUnavailableTag
	}
	subkey, err := s.vault.DeriveSubkey(auditIPVaultPurpose)
	if err != nil || len(subkey) == 0 {
		if len(subkey) > 0 {
			clear(subkey)
		}
		return auditIPUnavailableTag
	}
	defer clear(subkey)
	mac := hmac.New(sha256.New, subkey)
	_, _ = mac.Write([]byte(auditIPDomainPrefix))
	_, _ = mac.Write([]byte(canonical))
	sum := mac.Sum(nil)
	defer clear(sum)
	return "ip-" + hex.EncodeToString(sum[:16])
}

func containsEmbeddedIPv4(s string) bool {
	for i := 0; i < len(s); {
		if s[i] < '0' || s[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(s) && ((s[j] >= '0' && s[j] <= '9') || s[j] == '.') {
			j++
		}
		if addr, err := netip.ParseAddr(s[i:j]); err == nil && addr.Is4() {
			return true
		}
		i = j
	}
	return false
}

// auditUserTarget ensures unauthenticated login attempts cannot inject raw IP literals,
// embedded secret-token patterns, or malformed paths into audit_logs.target.
func auditUserTarget(rawUsername string) string {
	clean := strings.TrimSpace(rawUsername)
	if !usernamePattern.MatchString(clean) {
		return "users/redacted"
	}
	if _, err := netip.ParseAddr(clean); err == nil {
		return "users/redacted"
	}
	if containsEmbeddedIPv4(clean) {
		return "users/redacted"
	}
	for _, pat := range secretUsernamePatterns {
		if pat.MatchString(clean) {
			return "users/redacted"
		}
	}
	return "users/" + clean
}
