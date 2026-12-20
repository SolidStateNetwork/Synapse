// Package opsguard implements declarative, shell-free Pre-Flight Checkpoints and
// Anti-Lockout firewall policy management for Synapse Core (ADR-002, ADR-004, Stage 5).
package opsguard

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/SolidStateNetwork/Synapse/internal/audit"
	"github.com/SolidStateNetwork/Synapse/internal/events"
	"github.com/SolidStateNetwork/Synapse/internal/store"
)

const (
	// DefaultProjectID is used when project_id is omitted from queries or inputs.
	DefaultProjectID = "default-project"
	// DefaultNodeID is used when node_id is omitted from queries or inputs.
	DefaultNodeID = "local-node"

	KindManual            = "manual"
	KindFirewallPreflight = "firewall_preflight"
	KindMCPPreflight      = "mcp_preflight"
	KindLegacyImport      = "legacy_import"

	ProfileWebStandard    = "web_standard"
	ProfileSynapseStealth = "synapse_stealth"
	ProfileCustom         = "custom"

	TopicCheckpointCreated    = "checkpoint.created"
	TopicCheckpointRolledBack = "checkpoint.rolled_back"
	TopicFirewallUpdated      = "firewall.policy.updated"

	// PurposeProjectSecrets matches internal/vault's domain-separated purpose for project secrets.
	PurposeProjectSecrets = "project-secrets"
	// MinRedactionSecretLen prevents scrubbing overly short coincidental substrings.
	MinRedactionSecretLen = 6
	// RedactedPlaceholder replaces detected or Vault-known secrets in stored text.
	RedactedPlaceholder = "[REDACTED_SECRET]"

	defaultSSHPort        = 22
	defaultRollbackGuardS = 15
	minRollbackGuardS     = 5
	maxRollbackGuardS     = 300
	maxActorLen           = 96
)

var (
	// ErrInvalidInput indicates a malformed identifier, parameter, or payload.
	ErrInvalidInput = errors.New("opsguard: invalid input")
	// ErrNotFound indicates the requested checkpoint or IP rule does not exist.
	ErrNotFound = store.ErrNotFound
	// ErrExists indicates a duplicate checkpoint or firewall rule identifier.
	ErrExists = store.ErrConflict
	// ErrCapacity indicates a hard per-node rule capacity ceiling was reached.
	ErrCapacity = store.ErrCapacityExceeded
	// ErrSelfLockout indicates an operation violates deterministic Anti-Lockout invariants (ADR-002).
	ErrSelfLockout = errors.New("opsguard: blocked by anti-lockout guard")

	slugIDPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,63}$`)
	checkpointIDPattern = regexp.MustCompile(`^chk-[a-z0-9-]+$`)

	pemBlockPattern = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	pemLinePattern  = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)
	bearerPattern   = regexp.MustCompile(`(?i)\bBearer\s+([^\s"';,]+)`)
	synTokenPattern = regexp.MustCompile(`\bsyn_[a-zA-Z0-9_-]{8,}\b`)
	ghTokenPattern  = regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{12,}|github_pat_[A-Za-z0-9_]{12,})\b`)
	skTokenPattern  = regexp.MustCompile(`\bsk-(?:proj-|ant-)?[A-Za-z0-9_-]{12,}\b`)
	akiaPattern     = regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)
	urlCredsPattern = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://[^/\s:@]+:)([^/\s@]+)(@)`)
	kvSecretPattern = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api_key|api-key)(\s*[:=]\s*)("([^"]+)"|'([^']+)'|([^\s"';,&]+))`)
)

// SecretStore supplies read-only Vault access for scrubbing active project secrets.
type SecretStore interface {
	ListKeys(ctx context.Context, scope string) ([]string, error)
	Get(ctx context.Context, purpose, scope, key string) ([]byte, error)
}

// Outbox publishes durable secret-free events into the Core SQLite outbox.
type Outbox interface {
	Publish(ctx context.Context, in events.PublishInput) (*events.Event, bool, error)
}

// Audit appends tamper-evident SHA-256 hash-chained records to SQLite audit_logs.
type Audit interface {
	Append(ctx context.Context, in audit.EntryInput) (*audit.Entry, error)
}

// Clock provides deterministic UTC timestamps for runtime and tests.
type Clock func() time.Time

// Config wires dependencies into a Core opsguard.Service instance.
type Config struct {
	Store   *store.Store
	Audit   Audit
	Outbox  Outbox
	Secrets SecretStore
	DataDir string
	Clock   Clock
}

// Service manages declarative checkpoints, firewall policies, Anti-Lockout invariants,
// and one-time read-only legacy JSON import without executing shells or Python scripts.
type Service struct {
	store   *store.Store
	audit   Audit
	outbox  Outbox
	secrets SecretStore
	dataDir string
	clock   Clock
	mu      sync.Mutex
}

func isNilInterface(v any) bool {
	if v == nil {
		return true
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Ptr, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan, reflect.Func:
		return rv.IsNil()
	default:
		return false
	}
}

// New validates required dependencies and constructs an opsguard.Service.
func New(cfg Config) (*Service, error) {
	if cfg.Store == nil || isNilInterface(cfg.Audit) || isNilInterface(cfg.Outbox) {
		return nil, errors.New("opsguard: store, audit, and outbox are required")
	}
	secrets := cfg.Secrets
	if isNilInterface(secrets) {
		secrets = nil
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		dataDir = strings.TrimSpace(cfg.Store.DataDir())
	}
	return &Service{
		store:   cfg.Store,
		audit:   cfg.Audit,
		outbox:  cfg.Outbox,
		secrets: secrets,
		dataDir: dataDir,
		clock:   clock,
	}, nil
}

func stamp(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

func generateID(prefix string, now time.Time) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%d-%s", prefix, now.UTC().Unix(), hex.EncodeToString(b[:]))
}

func hasControlOrInvalidUTF8(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	return strings.ContainsFunc(s, unicode.IsControl)
}

// ValidateSlugID enforces lowercase slug IDs matching ^[a-z0-9][a-z0-9-]{1,63}$ without "..".
func ValidateSlugID(raw string) error {
	if hasControlOrInvalidUTF8(raw) || raw != strings.TrimSpace(raw) {
		return ErrInvalidInput
	}
	if !slugIDPattern.MatchString(raw) || strings.Contains(raw, "..") {
		return ErrInvalidInput
	}
	return nil
}

// ValidateCheckpointID enforces checkpoint IDs matching ^chk-[a-z0-9-]+$ (length 5..96, no "..").
func ValidateCheckpointID(raw string) error {
	if hasControlOrInvalidUTF8(raw) || raw != strings.TrimSpace(raw) {
		return ErrInvalidInput
	}
	if len(raw) < 5 || len(raw) > 96 || strings.Contains(raw, "..") || !checkpointIDPattern.MatchString(raw) {
		return ErrInvalidInput
	}
	return nil
}

func normalizeOptionalSlug(raw, fallback string) (string, error) {
	if hasControlOrInvalidUTF8(raw) {
		return "", ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback, nil
	}
	if err := ValidateSlugID(trimmed); err != nil {
		return "", err
	}
	return trimmed, nil
}

func validateActor(raw string) (string, error) {
	if hasControlOrInvalidUTF8(raw) {
		return "", ErrInvalidInput
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "system", nil
	}
	if utf8.RuneCountInString(trimmed) > maxActorLen {
		return "", ErrInvalidInput
	}
	return trimmed, nil
}

func (s *Service) auditAction(
	ctx context.Context,
	actor, action, target, summary string,
	details map[string]any,
) error {
	_, err := s.audit.Append(ctx, audit.EntryInput{
		Timestamp: s.clock().UTC(),
		Actor:     actor,
		Action:    action,
		Target:    target,
		Status:    "ok",
		Summary:   summary,
		Details:   details,
	})
	return err
}

func (s *Service) publishEvent(ctx context.Context, topic, idemKey string, payload map[string]any) error {
	_, _, err := s.outbox.Publish(ctx, events.PublishInput{
		Topic:          topic,
		IdempotencyKey: idemKey,
		Payload:        payload,
	})
	return err
}

// resolveKnownSecrets loads active project secrets read-only for redaction, clearing buffers immediately.
func (s *Service) resolveKnownSecrets(ctx context.Context) []string {
	if s.secrets == nil {
		return nil
	}
	scopes, err := s.store.ListVaultScopesByPurpose(ctx, PurposeProjectSecrets)
	if err != nil || len(scopes) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	out := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		keys, listErr := s.secrets.ListKeys(ctx, scope)
		if listErr != nil {
			continue
		}
		for _, key := range keys {
			plain, getErr := s.secrets.Get(ctx, PurposeProjectSecrets, scope, key)
			if getErr != nil {
				continue
			}
			trimmed := strings.TrimSpace(string(plain))
			clear(plain)
			if len(trimmed) >= MinRedactionSecretLen && trimmed != RedactedPlaceholder && !seen[trimmed] {
				seen[trimmed] = true
				out = append(out, trimmed)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func scrubText(input string, knownSecrets []string) string {
	cleaned := stripControlChars(strings.ToValidUTF8(input, ""))
	for _, secret := range knownSecrets {
		if strings.Contains(cleaned, secret) {
			cleaned = strings.ReplaceAll(cleaned, secret, RedactedPlaceholder)
		}
	}
	cleaned = pemBlockPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = pemLinePattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = bearerPattern.ReplaceAllStringFunc(cleaned, func(match string) string {
		idx := strings.IndexAny(match, " \t")
		if idx < 0 {
			return RedactedPlaceholder
		}
		return match[:idx+1] + RedactedPlaceholder
	})
	cleaned = synTokenPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = ghTokenPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = skTokenPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = akiaPattern.ReplaceAllString(cleaned, RedactedPlaceholder)
	cleaned = urlCredsPattern.ReplaceAllString(cleaned, "${1}"+RedactedPlaceholder+"${3}")
	cleaned = kvSecretPattern.ReplaceAllString(cleaned, "${1}${2}"+RedactedPlaceholder)
	return cleaned
}

func stripControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\t' || r == '\n' {
			b.WriteRune(' ')
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}
